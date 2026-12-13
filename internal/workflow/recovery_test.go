package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

type retryGuest struct {
	lookups  int
	failures []error
	uploads  [][]byte
	installs int
	partial  bool
	bundle   string
}

func (g *retryGuest) Upload(ctx context.Context, _ string, r io.Reader, n int64) error {
	if g.partial && len(g.uploads) == 0 {
		b, err := io.ReadAll(io.LimitReader(r, n/2))
		g.uploads = append(g.uploads, b)
		return errors.Join(err, io.ErrUnexpectedEOF)
	}
	b, err := io.ReadAll(r)
	g.uploads = append(g.uploads, b)
	return err
}
func (g *retryGuest) RPC(ctx context.Context, method string, _ any) (json.RawMessage, error) {
	if method == "device.info" {
		g.lookups++
		return json.RawMessage(`{"ios_version":"27.0.1"}`), nil
	}
	if method != "apps.install" {
		return nil, errors.New("unexpected method")
	}
	g.installs++
	if g.installs <= len(g.failures) {
		return nil, g.failures[g.installs-1]
	}
	return installAcknowledgement(g.bundle), nil
}

func TestInstallRetryBounds(t *testing.T) {
	data := testfixture.IPA(t, plist.BinaryFormat)
	src := testfixture.File(t, data)
	busy := &guest.RPCRejection{Method: "apps.install", Code: "MIInstallerBusy"}
	g := &retryGuest{partial: true, failures: []error{busy}, bundle: "dev.sinapis.example"}
	result, err := Install(t.Context(), g, src, false, nil)
	if err != nil || !result.Installed || len(g.uploads) != 2 || g.installs != 2 || !bytes.Equal(g.uploads[1], data) {
		t.Fatal(result, err, g.installs)
	}
	for _, tc := range []struct {
		cause error
		calls int
		hint  string
	}{
		{busy, 2, "仍忙"},
		{errors.New("MIInstallerBusy"), 1, "仍忙"},
		{errors.New("0xe8008016"), 1, "权限"},
		{errors.New("ENOSPC"), 1, "空间"},
		{errors.New("wrongarchitecture"), 1, "架构"},
		{context.DeadlineExceeded, 1, ""},
	} {
		g = &retryGuest{failures: []error{tc.cause, tc.cause, tc.cause}}
		result, err := InstallWithFallback(t.Context(), g, src, false, ipa.Options{Signer: "should-never-execute"}, nil)
		if !errors.Is(err, tc.cause) || !strings.Contains(err.Error(), tc.hint) || result.Installed || result.FallbackReason != "" || g.installs != tc.calls || len(g.uploads) != 1 {
			t.Fatal(tc, result, err, g.installs)
		}
	}
	for stage, attempts := range map[string]int{"等待客体确认 IPA 写入": 0, "等待 iOS 安装服务空闲": 1} {
		ctx, cancel := context.WithCancel(t.Context())
		g = &retryGuest{failures: []error{busy}}
		_, err = Install(ctx, g, src, false, func(current string, _ float32) {
			if current == stage {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) || g.installs != attempts {
			t.Fatal(stage, err, g.installs)
		}
	}
}

func TestInstallFallbackReasonOnPreparationFailure(t *testing.T) {
	src := testfixture.File(t, testfixture.IPA(t, plist.BinaryFormat))
	for _, reason := range []string{"InvalidEntitlements", "0xe800801c"} {
		g := &retryGuest{failures: []error{&guest.RPCRejection{Method: "apps.install", Code: reason}}}
		result, err := InstallWithFallback(t.Context(), g, src, false, ipa.Options{Signer: "invalid"}, nil)
		if err == nil || result.FallbackReason != reason || result.Prepared != nil || g.installs != 1 || result.Installed {
			t.Fatal(result, err, g.installs)
		}
	}
	if fallbackReason(ipa.ErrUnsigned, ipa.Options{}) != "unsigned" || fallbackReason(errors.New("InvalidSignature"), ipa.Options{}) != "" {
		t.Fatal("fallback must require a typed rejection or preflight error")
	}
}

func TestInstallResignOnce(t *testing.T) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		t.Skip("requires rcodesign and a development IPA")
	}
	info, err := ipa.Inspect(src)
	if err != nil {
		t.Fatal(err)
	}
	reject := &guest.RPCRejection{Method: "apps.install", Code: "InvalidEntitlements"}
	for _, n := range []int{1, 2} {
		g := &retryGuest{failures: []error{reject, reject}[:n], bundle: info.BundleID}
		result, err := InstallWithFallback(t.Context(), g, src, false, ipa.Options{Signer: signer}, nil)
		if (err != nil) != (n == 2) || result.Installed != (n == 1) || result.FallbackReason != reject.Code || result.Prepared == nil || result.Prepared.Output != "" || !result.Prepared.AdHocSigned || g.installs != 2 || len(g.uploads) != 2 || g.lookups != 1 {
			t.Fatal(result, err, g.installs, g.lookups)
		}
		signed := g.uploads[1]
		app, err := ipa.Read(bytes.NewReader(signed), int64(len(signed)))
		if err != nil || !app.CodeSigned || app.BundleID != info.BundleID || result.App.Bytes != int64(len(signed)) {
			t.Fatal("wrong signed upload", app, err)
		}
	}
}

func TestInstallDeviceFactsScopedToDeployment(t *testing.T) {
	meta := testfixture.Metadata()
	meta["MinimumOSVersion"] = "17.0"
	const root = "Payload/Example.app/"
	src := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: root + "Info.plist", Data: testfixture.Plist(t, meta, plist.BinaryFormat)},
		testfixture.Entry{Name: root + "Example", Data: testfixture.MachO(false)}))
	rejected := &guest.RPCRejection{Method: "apps.install", Code: "InvalidEntitlements"}
	g := &retryGuest{failures: []error{rejected, rejected}}
	for deployment := 1; deployment <= 2; deployment++ {
		r, err := InstallWithFallback(t.Context(), g, src, false, ipa.Options{Signer: "invalid", Device: ipa.Device{Version: "1.0"}}, nil)
		if err == nil || !errors.Is(err, rejected) || r.FallbackReason != "InvalidEntitlements" || g.lookups != deployment || g.installs != deployment {
			t.Fatal("guest facts must come from one RPC per deployment", err, g.lookups, g.installs)
		}
	}
}
