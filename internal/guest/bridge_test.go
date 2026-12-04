package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBridgePreservesUploadAndRPC(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/files/content" {
			if r.URL.Query().Get("path") != "/var/root/cache/a b.ipa" {
				t.Error("bridge changed encoded path")
			}
			data, _ := io.ReadAll(r.Body)
			if !bytes.Equal(data, []byte("synthetic upload")) {
				t.Error("bridge changed upload")
			}
			io.WriteString(w, `{"ok":true}`)
			return
		}
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		json.NewEncoder(w).Encode(map[string]any{"id": request["id"], "result": map[string]any{"ok": true}})
	}))
	defer upstream.Close()
	backend, err := New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	bridge := httptest.NewServer(backend.BridgeHandler())
	defer bridge.Close()
	client, err := New(bridge.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Upload(context.Background(), "/var/root/cache/a b.ipa", bytes.NewReader([]byte("synthetic upload")), 16); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RPC(context.Background(), "apps.launch", map[string]string{"bundle_id": "dev.sinapis.example"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, origin string
		status       int
	}{{"/admin", "", 404}, {"/v1/health", "https://example.com", 403}} {
		req, _ := http.NewRequest(http.MethodGet, bridge.URL+tc.path, nil)
		req.Header.Set("Origin", tc.origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("status %d, want %d", resp.StatusCode, tc.status)
		}
	}
}
