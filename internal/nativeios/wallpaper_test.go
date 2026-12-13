package nativeios

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Kuddev/sinapis/internal/guest"
)

func TestDefaultGuestWallpaperPNGValidAndRich(t *testing.T) {
	data, err := DefaultGuestWallpaperPNG()
	if err != nil {
		t.Fatalf("DefaultGuestWallpaperPNG failed: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeConfig failed: %v", err)
	}
	if cfg.Width != guestWallpaperWidth || cfg.Height != guestWallpaperH {
		t.Fatalf("unexpected PNG size: %dx%d", cfg.Width, cfg.Height)
	}
	t.Logf("MEASURED guest default wallpaper PNG: %dx%d (%d bytes)", cfg.Width, cfg.Height, len(data))
}

func TestApplyDefaultWallpaperUploadsAndInvokesEval(t *testing.T) {
	var uploadedBytes atomic.Int64
	var evalCalled atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/files/content":
			body, _ := io.ReadAll(r.Body)
			uploadedBytes.Store(int64(len(body)))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/rpc":
			var req struct {
				ID     uint64 `json:"id"`
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Method == "script.eval" {
				evalCalled.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"ok": true, "result": true},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := guest.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	applied, err := ApplyDefaultWallpaper(context.Background(), client)
	if err != nil {
		t.Fatalf("ApplyDefaultWallpaper failed: %v", err)
	}
	if !applied {
		t.Fatal("expected applied=true")
	}
	if uploadedBytes.Load() == 0 {
		t.Fatal("wallpaper PNG was not uploaded")
	}
	if evalCalled.Load() != 1 {
		t.Fatalf("expected 1 script.eval call, got %d", evalCalled.Load())
	}
}
