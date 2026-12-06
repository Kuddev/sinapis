package catalog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fixtures preserve upstream's schema and exact Swift declaration shape.
// URLs below are fixture paths; no firmware is fetched by any test.
const matrixFixture = `{
 "_meta":{"schemaVersion":1},
 "devices":[{"id":"iPhone17,3","name":"iPhone 16"}],
 "pairings":[
  {"device":"iPhone17,3","osVersion":"26.6.2","build":"23G90","ipsw":"iPhone17,3_26.6.2_23G90_Restore.ipsw","cloudOS":"26.4-23E5207q","preset":"standard","linuxTested":true,"macTested":true,"recommended":true},
  {"device":"iPhone17,3","osVersion":"27.0.1","build":"24A446","ipsw":"iPhone17,3_27.0.1_24A446_Restore.ipsw","cloudOS":"26.4-23E5207q","preset":"standard","linuxTested":true,"macTested":true},
  {"device":"iPhone17,3","osVersion":"27.0","build":"24A435","ipsw":"iPhone17,3_27.0_24A435_Restore.ipsw","cloudOS":"26.4-23E5207q","preset":"standard","linuxTested":false,"macTested":true},
  {"device":"iPhone17,3","osVersion":"27.1","build":"unknown","ipsw":null,"cloudOS":"26.4-23E5207q","preset":"standard","linuxTested":false,"macTested":false,"unsupported":true},
  {"device":"iPhone17,3","osVersion":"26.6","build":"23G71","ipsw":"iPhone17,3_26.6_23G71_Restore.ipsw","cloudOS":"26.6-23G71","preset":"standard","linuxTested":false,"macTested":true},
  {"device":"iPhone19,4","osVersion":"27.1","build":"24A94425","ipsw":"iPhone19,4_27.1_24A94425_Restore.ipsw","cloudOS":"26.4-23E5207q","preset":"standard","linuxTested":true,"macTested":false}
 ]
}`
const swiftFixture = `public enum VPhoneFirmwareCatalog {
 public static let device = "iPhone17,3"
 static let cloud264 = "https://updates.cdn-apple.com/private-cloud-compute/fixture-pcc"
 public static let pairings: [VPhoneFirmwarePairing] = [
  .init(iosName: "iOS 26.6.2", iosURL: "https://updates.cdn-apple.com/fixtures/iPhone17,3_26.6.2_23G90_Restore.ipsw", cloudosName: "cloudOS 26.4", cloudosURL: cloud264),
  .init(iosName: "iOS 27.0.1", iosURL: "https://updates.cdn-apple.com/fixtures/iPhone17,3_27.0.1_24A446_Restore.ipsw", cloudosName: "cloudOS 26.4", cloudosURL: cloud264),
  .init(iosName: "iOS 27.0 RC", iosURL: "https://updates.cdn-apple.com/fixtures/iPhone17,3_27.0_24A435_Restore.ipsw", cloudosName: "cloudOS 26.4", cloudosURL: cloud264),
 ]
}`

type routingTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (r routingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	u := *req.URL
	copy.URL = &u
	copy.URL.Scheme, copy.URL.Host = r.target.Scheme, r.target.Host
	copy.Header.Set("X-Fixture-Host", req.URL.Host)
	return r.base.RoundTrip(copy)
}

func fixtureClient(t *testing.T, matrix, swift string, head http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Fixture-Host") {
		case "raw.githubusercontent.com":
			if r.Method != http.MethodGet {
				t.Errorf("source method=%s", r.Method)
			}
			if strings.Contains(r.URL.Path, LinuxCommit) {
				_, _ = w.Write([]byte(matrix))
				return
			}
			if strings.Contains(r.URL.Path, CLICommit) {
				_, _ = w.Write([]byte(swift))
				return
			}
			t.Errorf("unpinned source: %s", r.URL.Path)
			http.NotFound(w, r)
		case "updates.cdn-apple.com":
			if r.Method != http.MethodHead {
				t.Errorf("firmware body requested: %s", r.Method)
			}
			if head != nil {
				head(w, r)
				return
			}
			w.Header().Set("Content-Length", "1024")
			w.Header().Set("ETag", `"not-a-checksum-12"`)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request host: %s", r.Header.Get("X-Fixture-Host"))
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	return New(&http.Client{Transport: routingTransport{target: target, base: server.Client().Transport}})
}

func TestListUsesTestedPairingsForEachHost(t *testing.T) {
	for _, host := range []struct {
		os, arch string
		count    int
		runtime  string
		wsl      bool
	}{
		{"linux", "amd64", 2, "vphone-linux", false},
		{"windows", "amd64", 2, "vphone-linux", true},
		{"darwin", "arm64", 3, "vphone-cli", false},
	} {
		t.Run(host.os, func(t *testing.T) {
			var mu sync.Mutex
			calls := map[string]int{}
			client := fixtureClient(t, matrixFixture, swiftFixture, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				calls[r.URL.Path]++
				mu.Unlock()
				w.Header().Set("Content-Length", "1024")
				w.Header().Set("ETag", strings.Repeat("a", 64))
				w.WriteHeader(200)
			})
			versions, err := client.List(context.Background(), "ios", host.os, host.arch)
			if err != nil {
				t.Fatal(err)
			}
			if len(versions) != host.count {
				t.Fatalf("versions=%+v", versions)
			}
			if !versions[0].Recommended || versions[0].Build != "23G90" {
				t.Fatalf("recommendation=%+v", versions[0])
			}
			for _, v := range versions {
				if v.Model != "iPhone17,3" || v.PCCBuild != "23E5207q" || v.Preset != "standard" {
					t.Fatalf("unadmitted pair=%+v", v)
				}
				if v.Runtime != host.runtime || v.RequiresWSL != host.wsl {
					t.Fatalf("host route=%+v", v)
				}
				if v.LinuxSource != LinuxCommit || v.CLISource != CLICommit {
					t.Fatal("missing pinned provenance")
				}
				if v.Checksum != ChecksumMissing || v.SHA256 != "" || v.PCC.Checksum != ChecksumMissing || v.PCC.SHA256 != "" {
					t.Fatal("invented checksum from URL or ETag")
				}
				if total, known := v.DownloadBytes(); !known || total != 2048 {
					t.Fatalf("total=%d known=%v", total, known)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if calls["/private-cloud-compute/fixture-pcc"] != 1 {
				t.Fatalf("repeated shared image probe: %v", calls)
			}
		})
	}
}

func TestUnknownSizeOrUnavailableMetadataKeepsCatalog(t *testing.T) {
	for _, code := range []int{200, 403, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			client := fixtureClient(t, matrixFixture, swiftFixture, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
			versions, err := client.List(context.Background(), "ios", "windows", "amd64")
			if err != nil || len(versions) != 2 {
				t.Fatalf("metadata failure removed versions: %v %v", versions, err)
			}
			for _, v := range versions {
				if v.Bytes != -1 || v.PCC.Bytes != -1 {
					t.Fatalf("unknown size reported as known: %+v", v)
				}
				if _, known := v.DownloadBytes(); known {
					t.Fatal("unknown total reported as known")
				}
				if code != 200 && v.MetadataError == "" {
					t.Fatal("missing metadata error")
				}
			}
		})
	}
}

func TestMetadataTimeoutKeepsChoices(t *testing.T) {
	client := fixtureClient(t, matrixFixture, swiftFixture, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	client.http.Timeout = 30 * time.Millisecond
	versions, err := client.List(context.Background(), "ios", "linux", "amd64")
	if err != nil || len(versions) != 2 {
		t.Fatalf("timeout removed choices: %v", err)
	}
	for _, v := range versions {
		if v.Bytes != -1 || v.MetadataError == "" {
			t.Fatalf("timeout result=%+v", v)
		}
	}
}

func TestUnsupportedHostAndSystemDoNotFetch(t *testing.T) {
	client := New(&http.Client{Transport: rejectTransport{t}})
	for _, host := range []struct{ os, arch string }{{"darwin", "amd64"}, {"linux", "arm64"}, {"windows", "arm64"}, {"freebsd", "amd64"}} {
		if _, err := client.List(context.Background(), "ios", host.os, host.arch); !errors.Is(err, ErrUnsupportedHost) {
			t.Fatalf("%s/%s: %v", host.os, host.arch, err)
		}
	}
	if _, err := client.List(context.Background(), "macos", "darwin", "arm64"); !errors.Is(err, ErrUnsupportedSystem) {
		t.Fatalf("macOS: %v", err)
	}
}

type rejectTransport struct{ t *testing.T }

func (r rejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.t.Error("unexpected network request")
	return nil, errors.New("unexpected request")
}

func TestSourceLimitAndCancellation(t *testing.T) {
	client := fixtureClient(t, strings.Repeat("x", maxSourceBytes+1), swiftFixture, nil)
	if _, err := client.List(context.Background(), "ios", "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("source size limit: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.List(ctx, "ios", "linux", "amd64"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestBundledCatalogResolvesWithoutNetworkAndReturnsOwnedCopies(t *testing.T) {
	start := time.Now()
	versions, err := Bundled("ios", "windows", "amd64")
	if err != nil || len(versions) != 2 {
		t.Fatalf("bundled catalog: %+v %v", versions, err)
	}
	t.Logf("cold bundled lookup: %s", time.Since(start))
	selected := versions[0]
	if !selected.Recommended || selected.ModelName != "iPhone 16" || selected.Version != "26.6.2" {
		t.Fatal(selected)
	}
	for _, key := range []string{selected.ID, selected.Version} {
		v, err := Resolve("ios", "windows", "amd64", selected.Model, key)
		if err != nil || v.URL != selected.URL || v.PCC.URL == "" {
			t.Fatal(v, err)
		}
	}
	versions[0].Model = "changed"
	again, err := Bundled("ios", "windows", "amd64")
	if err != nil || again[0].Model != selected.Model {
		t.Fatal("caller mutated bundled catalog")
	}
	if _, err := Resolve("ios", "windows", "amd64", "iPhone19,4", selected.ID); err == nil {
		t.Fatal("unsupported pairing accepted")
	}
}
