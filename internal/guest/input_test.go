package guest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTypeTextReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, text, result string
		ok                 bool
	}{
		{"explicit", "a", `{"accepted":true}`, true},
		{"ascii", "fast", `{"method":"unicode_hid","sent":4}`, true},
		{"unicode", "芥子e\u0301👩🏽‍💻🇨🇳\r\n", `{"method":"unicode_hid","sent":6}`, true},
		{"code points", "e\u0301", `{"method":"unicode_hid","sent":2}`, false},
		{"partial", "输入", `{"method":"unicode_hid","sent":1}`, false},
		{"too many", "a", `{"method":"unicode_hid","sent":2}`, false},
		{"missing method", "a", `{"sent":1}`, false},
		{"unknown method", "a", `{"method":"other","sent":1}`, false},
		{"missing count", "a", `{"method":"unicode_hid"}`, false},
		{"invalid count", "a", `{"method":"unicode_hid","sent":"1"}`, false},
		{"rejected", "a", `{"accepted":false,"method":"unicode_hid","sent":1}`, false},
		{"null acceptance", "a", `{"accepted":null,"method":"unicode_hid","sent":1}`, false},
		{"conflicting count", "a", `{"accepted":true,"method":"unicode_hid","sent":0}`, false},
		{"empty", "a", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": json.RawMessage(tc.result)})
			}))
			defer server.Close()
			client, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.TypeText(t.Context(), tc.text); (err == nil) != tc.ok {
				t.Fatalf("unexpected acknowledgement for %s: %v", tc.result, err)
			}
		})
	}
}

func TestEdgeTouchRequiresMatchingReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Write([]byte(`{"status":"ok","capabilities":["touch_edge"]}`))
			return
		}
		var req struct {
			Method string
			Params struct {
				Phase      string
				Edge       int
				Normalized bool
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "input.touch" || !req.Params.Normalized {
			t.Error("invalid edge request", err, req)
		}
		w.Write([]byte(`{"result":{"edge":2,"phase":"down"}}`))
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.SupportsEdgeTouch() {
		t.Fatal("unverified capability")
	}
	if _, err := client.Health(t.Context()); err != nil || !client.SupportsEdgeTouch() {
		t.Fatal("edge capability missing", err)
	}
	if err := client.EdgeTouch(t.Context(), 2, "down", .5, 1); err != nil {
		t.Fatal(err)
	}
	if client.EdgeTouch(t.Context(), 1, "down", .5, 0) == nil || client.EdgeTouch(t.Context(), 2, "up", .5, .5) == nil {
		t.Fatal("wrong edge or phase acknowledged")
	}
}

func TestEdgeTouchDoesNotBlockBehindHealth(t *testing.T) {
	healthStarted := make(chan struct{})
	releaseHealth := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseHealth) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			startOnce.Do(func() { close(healthStarted) })
			<-releaseHealth
			_, _ = w.Write([]byte(`{"status":"ok","capabilities":["touch_edge"]}`))
			return
		}
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
			Params struct {
				Phase string `json:"phase"`
				Edge  int    `json:"edge"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "input.touch" {
			t.Errorf("unexpected rpc request: %v %+v", err, req)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     req.ID,
			"result": map[string]any{"edge": req.Params.Edge, "phase": req.Params.Phase},
		})
	}))
	defer server.Close()
	defer release()

	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	healthErr := make(chan error, 1)
	go func() {
		_, err := client.Health(t.Context())
		healthErr <- err
	}()
	<-healthStarted

	touchCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := client.EdgeTouch(touchCtx, 2, "down", .5, 1); err != nil {
		t.Fatalf("edge touch blocked behind health: %v", err)
	}
	if err := client.EdgeTouch(touchCtx, 2, "up", .5, .5); err != nil {
		t.Fatalf("edge touch release blocked behind health: %v", err)
	}
	release()
	if err := <-healthErr; err != nil {
		t.Fatalf("health failed: %v", err)
	}
}

func TestTypeTextCommitsUTF8WithoutChangingCharacters(t *testing.T) {
	want := "中文输入法 Shift + ! @ #"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.Method != "input.type" || request.Params["text"] != want {
			t.Errorf("request = %+v", request)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "result": map[string]bool{"accepted": true}})
	}))
	defer server.Close()
	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.TypeText(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", string([]byte{0xff}), string(make([]byte, 64<<10+1))} {
		if err := client.TypeText(context.Background(), invalid); err == nil {
			t.Fatal("invalid text input accepted")
		}
	}
}

func TestTouchTransportLazyInitSharedSequenceAndClose(t *testing.T) {
	var ids []uint64
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			_, _ = w.Write([]byte(`{"status":"ok","capabilities":["touch_edge"]}`))
			return
		}
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
			Params struct {
				Phase string `json:"phase"`
				Edge  int    `json:"edge"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		mu.Lock()
		ids = append(ids, req.ID)
		mu.Unlock()
		switch req.Method {
		case "input.touch":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"edge": req.Params.Edge, "phase": req.Params.Phase},
			})
		case "input.type":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"accepted": true},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
		}
	}))
	defer server.Close()

	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := client.TypeText(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}
	// Non-touch traffic must not allocate the dedicated touch transport.
	client.touchMu.Lock()
	allocatedBeforeTouch := client.touch != nil
	client.touchMu.Unlock()
	if allocatedBeforeTouch {
		t.Fatal("touch transport allocated before any touch RPC")
	}

	if err := client.EdgeTouch(t.Context(), 1, "down", 0.5, 0.01); err != nil {
		t.Fatal(err)
	}
	client.touchMu.Lock()
	allocatedAfterTouch := client.touch != nil
	client.touchMu.Unlock()
	if !allocatedAfterTouch {
		t.Fatal("touch transport not lazily allocated on first touch RPC")
	}
	if err := client.TypeText(t.Context(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := client.EdgeTouch(t.Context(), 1, "up", 0.5, 0.2); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	gotIDs := append([]uint64(nil), ids...)
	mu.Unlock()
	if len(gotIDs) != 4 || gotIDs[0] != 1 || gotIDs[1] != 2 || gotIDs[2] != 3 || gotIDs[3] != 4 {
		t.Fatalf("expected monotonic shared RPC ids [1 2 3 4], got %v", gotIDs)
	}

	client.Close()
	client.touchMu.Lock()
	stillAllocated := client.touch != nil
	client.touchMu.Unlock()
	if stillAllocated {
		t.Fatal("touch transport not cleared on Close")
	}
	if err := client.EdgeTouch(t.Context(), 1, "down", 0.5, 0.01); err == nil {
		t.Fatal("expected error when sending touch after Close")
	}
}

func TestEdgeTouchDoesNotBlockBehindDeviceInfoOrUpload(t *testing.T) {
	infoStarted := make(chan struct{})
	uploadStarted := make(chan struct{})
	release := make(chan struct{})
	var infoOnce, uploadOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/v1/files/content" {
			uploadOnce.Do(func() { close(uploadStarted) })
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"path": "/tmp/a.bin", "size": 4}})
			return
		}
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
			Params struct {
				Phase string `json:"phase"`
				Edge  int    `json:"edge"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if req.Method == "device.info" {
			infoOnce.Do(func() { close(infoStarted) })
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": map[string]any{"model": "iPhone"}})
			return
		}
		if req.Method == "input.touch" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"edge": req.Params.Edge, "phase": req.Params.Phase},
			})
			return
		}
		http.Error(w, "unexpected", http.StatusBadRequest)
	}))
	defer server.Close()
	defer unblock()

	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	done := make(chan error, 2)
	go func() {
		_, err := client.RPC(t.Context(), "device.info", map[string]any{})
		done <- err
	}()
	go func() {
		done <- client.Upload(t.Context(), "/tmp/a.bin", strings.NewReader("data"), 4)
	}()
	<-infoStarted
	<-uploadStarted

	touchCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := client.EdgeTouch(touchCtx, 2, "down", 0.5, 0.99); err != nil {
		t.Fatalf("edge touch blocked behind device.info/upload: %v", err)
	}
	if err := client.EdgeTouch(touchCtx, 2, "up", 0.5, 0.6); err != nil {
		t.Fatalf("edge touch release blocked: %v", err)
	}
	unblock()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("background request failed: %v", err)
		}
	}
}

func TestEdgeTouchNeverAutoRetriesOnConnectionDrop(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		http.Error(w, "fail", http.StatusInternalServerError)
	}))
	defer server.Close()

	client, err := New(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if err := client.EdgeTouch(t.Context(), 1, "down", 0.5, 0.01); err == nil {
		t.Fatal("expected transport error on dropped connection")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("touch RPC was retried: attempts=%d, want 1", got)
	}
}
