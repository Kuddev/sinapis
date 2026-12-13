package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestGuestInstallFallback(t *testing.T) {
	signer, src := os.Getenv("SINAPIS_TEST_RCODESIGN"), os.Getenv("SINAPIS_TEST_SIGN_IPA")
	if signer == "" || src == "" {
		t.Skip("requires rcodesign and a development IPA")
	}
	info, err := ipa.Inspect(src)
	if err != nil {
		t.Fatal(err)
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/files/content" {
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
			}
			io.WriteString(w, `{"ok":true}`)
			return
		}
		var req struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		res := map[string]any{"id": req.ID}
		switch req.Method {
		case "device.info":
			res["result"] = map[string]string{"ios_version": "27.0"}
		case "apps.install":
			if attempts.Add(1) == 1 {
				res["error"] = map[string]string{"code": "InvalidEntitlements"}
			} else {
				res["result"] = guest.InstallResult{BundleID: info.BundleID, BundlePath: "/Applications/Example.app", Method: "install", Registration: "User", Plugins: []json.RawMessage{}, UnregisteredPlugins: []json.RawMessage{}}
			}
		case "apps.launch":
			res["result"] = guest.LaunchResult{PID: 41}
		default:
			t.Error(req.Method)
		}
		json.NewEncoder(w).Encode(res)
	}))
	defer srv.Close()
	service := New(t.TempDir())
	req := uiapi.Request{Action: "ipa.install", Endpoint: srv.URL, Path: src, Launch: true}
	t.Setenv("SINAPIS_IPA_FALLBACK_SIGNER", "")
	if event, err := service.Run(t.Context(), req, nil); err == nil || event.Installed || event.IPASigningFallback != nil || attempts.Load() != 1 {
		t.Fatal(event, err)
	}
	attempts.Store(0)
	t.Setenv("SINAPIS_IPA_FALLBACK_SIGNER", signer)
	event, err := service.Run(t.Context(), req, nil)
	var audit struct {
		Prepared            ipa.Prepared
		Fallback            *uiapi.IPASigningFallback `json:"ipa_signing_fallback"`
		Installed, Launched bool
	}
	if err != nil || !event.Installed || !event.Launched || event.Frontmost || attempts.Load() != 2 || json.Unmarshal(event.ResultJSON, &audit) != nil || !audit.Installed || !audit.Launched || !audit.Prepared.AdHocSigned || audit.Prepared.Output != "" {
		t.Fatal(event, err)
	}
	a := event.IPASigningFallback
	if a == nil || !a.AdHocSigned || !a.Installed || !a.Launched || a.FrontmostVerified || a.Reason != "InvalidEntitlements" || a.Outcome != "completed" {
		t.Fatal(a)
	}
	snap, err := service.Load(t.Context())
	if err != nil || len(snap.RecentIPASigningFallbacks) != 1 || !reflect.DeepEqual(a, snap.RecentIPASigningFallbacks[0]) || !reflect.DeepEqual(a, audit.Fallback) {
		t.Fatal(a, snap.RecentIPASigningFallbacks, audit.Fallback, err)
	}
}
