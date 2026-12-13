package mcp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Kuddev/sinapis/internal/ipa"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestIOSInstallRequiresCompatibleGuestBeforeUpload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			http.NotFound(w, r)
			return
		}
		var call struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if json.NewDecoder(r.Body).Decode(&call) != nil || call.Method != "device.info" {
			t.Error("unexpected RPC or upload", r.URL)
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": map[string]string{"ios_version": "16.0"}})
	}))
	defer srv.Close()
	path := testfixture.File(t, testfixture.IPA(t, plist.BinaryFormat))
	_, err := (&LocalBackend{}).IOSInstall(t.Context(), srv.URL, path, true)
	if !errors.Is(err, ipa.ErrMinimumOS) {
		t.Fatal(err)
	}
}
