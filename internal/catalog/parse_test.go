package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestChangedSourceSchemaAndUnmatchedPairingsFailClosed(t *testing.T) {
	for _, test := range []struct{ name, matrix, swift string }{
		{"schema", strings.Replace(matrixFixture, `"schemaVersion":1`, `"schemaVersion":2`, 1), swiftFixture},
		{"model", matrixFixture, strings.ReplaceAll(swiftFixture, "iPhone17,3", "iPhone19,4")},
		{"syntax", matrixFixture, strings.Replace(swiftFixture, "cloudosURL: cloud264", "cloudosURL: dynamicLookup()", 1)},
		{"wrong-build", strings.Replace(matrixFixture, `"build":"23G90"`, `"build":"23G91"`, 1), swiftFixture},
		{"missing-cloud", matrixFixture, strings.Replace(swiftFixture, "static let cloud264", "static let cloud900", 1)},
		{"no-tested-entries", strings.ReplaceAll(matrixFixture, `"linuxTested":true`, `"linuxTested":false`), swiftFixture},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseSources([]byte(test.matrix), []byte(test.swift), false); !errors.Is(err, ErrSourceFormat) {
				t.Fatalf("unexpected source accepted: %v", err)
			}
		})
	}
}

func TestAppleDomainValidation(t *testing.T) {
	for _, address := range []string{
		"https://updates.cdn-apple.com.evil.test/x_Restore.ipsw",
		"https://evil-updates.cdn-apple.com/x_Restore.ipsw",
		"https://updates.cdn-apple.com@evil.test/x_Restore.ipsw",
		"https://user:pass@updates.cdn-apple.com/x_Restore.ipsw",
		"https://updates.cdn-apple.com:8443/x_Restore.ipsw",
		"http://updates.cdn-apple.com/x_Restore.ipsw",
		"file:///x_Restore.ipsw",
		"https://updates.cdn-apple.com/x_Restore.ipsw?token=other",
		"https://updates.cdn-apple.com/x_Restore.ipsw#other",
		"https://updates.cdn-apple.com/not-firmware",
	} {
		if err := validateAppleURL(address); err == nil {
			t.Errorf("untrusted URL accepted: %s", address)
		}
	}
	for _, address := range []string{"https://updates.cdn-apple.com/x_Restore.ipsw", "https://updates.cdn-apple.com/private-cloud-compute/test"} {
		if err := validateAppleURL(address); err != nil {
			t.Errorf("official URL refused: %v", err)
		}
	}
	badSource := strings.Replace(swiftFixture, "updates.cdn-apple.com", "updates.cdn-apple.com.evil.test", 1)
	if _, err := parseSources([]byte(matrixFixture), []byte(badSource), false); err == nil {
		t.Fatal("untrusted URL escaped source parsing")
	}
}

func TestHEADAcceptsOnlyExplicitSHA256(t *testing.T) {
	digest := sha256.Sum256([]byte("synthetic firmware checksum"))
	encoded := base64.StdEncoding.EncodeToString(digest[:])
	client := fixtureClient(t, matrixFixture, swiftFixture, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "42")
		w.Header().Set("Content-Digest", "sha-256=:"+encoded+":")
		w.WriteHeader(200)
	})
	versions, err := client.List(context.Background(), "ios", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range versions {
		for _, image := range []Image{version.Image, version.PCC} {
			if image.Checksum != ChecksumProvided || image.SHA256 != hex.EncodeToString(digest[:]) {
				t.Fatalf("explicit digest lost: %+v", image)
			}
		}
	}
	for _, header := range []http.Header{
		{"Content-Digest": []string{"sha-256=:broken:"}},
		{"Digest": []string{"sha-256=" + base64.StdEncoding.EncodeToString([]byte("too short"))}},
		{"Content-Digest": []string{"sha-256=" + encoded}},
		{"Content-Digest": []string{"sha-256=:" + encoded + ":"}, "Digest": []string{"sha-256=" + base64.StdEncoding.EncodeToString(make([]byte, 32))}},
	} {
		if _, err := responseDigest(header); err == nil {
			t.Fatalf("invalid digest accepted: %v", header)
		}
	}
}

func TestRedirectCannotChangeFirmwareOrigin(t *testing.T) {
	client := fixtureClient(t, matrixFixture, swiftFixture, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://updates.cdn-apple.com.evil.test/x_Restore.ipsw")
		w.WriteHeader(http.StatusFound)
	})
	versions, err := client.List(context.Background(), "ios", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range versions {
		if version.Bytes != -1 || version.MetadataError == "" {
			t.Fatalf("untrusted redirect accepted: %+v", version)
		}
	}
}

func TestPinnedSourceRedirectIsRejected(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.Contains(r.URL.Path, LinuxCommit) && !strings.Contains(r.URL.Path, CLICommit) {
			t.Errorf("redirect was requested: %s", r.URL.Path)
		}
		w.Header().Set("Location", "https://raw.githubusercontent.com/other/repo/main/catalog")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	client := New(&http.Client{Transport: routingTransport{target: target, base: server.Client().Transport}})
	if _, err := client.List(context.Background(), "ios", "linux", "amd64"); err == nil {
		t.Fatal("pinned source followed changed revision")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected only the two pinned sources: %d calls", calls.Load())
	}
}
