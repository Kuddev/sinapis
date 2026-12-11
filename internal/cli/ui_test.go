package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCLI_IOS_UI_SnapshotClickFillAssert(t *testing.T) {
	var mu sync.Mutex
	var taps [][2]float64
	var typed []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     uint64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "ui.tree":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": req.ID,
				"result": map[string]any{
					"foreground_app": "dev.sinapis.demo",
					"tree": map[string]any{
						"type":  "XCUIElementTypeWindow",
						"frame": map[string]any{"x": 0, "y": 0, "width": 390, "height": 844},
						"children": []any{
							map[string]any{"type": "XCUIElementTypeTextField", "identifier": "q_input", "label": "搜索", "frame": map[string]any{"x": 10, "y": 100, "width": 300, "height": 40}},
							map[string]any{"type": "XCUIElementTypeButton", "identifier": "go_btn", "label": "确定", "frame": map[string]any{"x": 10, "y": 160, "width": 100, "height": 44}},
						},
					},
				},
			})
		case "input.tap":
			mu.Lock()
			taps = append(taps, [2]float64{req.Params["x"].(float64), req.Params["y"].(float64)})
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": map[string]any{"ok": true}})
		case "input.type":
			mu.Lock()
			typed = append(typed, req.Params["text"].(string))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": map[string]any{"accepted": true}})
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	// 1. snapshot
	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"ios", "ui", "snapshot", "--endpoint", srv.URL, "--interactive"}, &out, &errOut); err != nil {
		t.Fatalf("ui snapshot: %v (%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), `id="go_btn"`) || !strings.Contains(out.String(), `id="q_input"`) {
		t.Fatalf("unexpected snapshot output:\n%s", out.String())
	}

	// 2. fill
	out.Reset()
	if err := Run(context.Background(), []string{"ios", "ui", "fill", "--endpoint", srv.URL, "--selector", "#q_input", "--text", "Sinapis"}, &out, &errOut); err != nil {
		t.Fatalf("ui fill: %v", err)
	}
	// 3. click
	out.Reset()
	if err := Run(context.Background(), []string{"ios", "ui", "click", "--endpoint", srv.URL, "--selector", `button:text("确定")`}, &out, &errOut); err != nil {
		t.Fatalf("ui click: %v", err)
	}
	// 4. assert pass & fail
	out.Reset()
	if err := Run(context.Background(), []string{"ios", "ui", "assert", "--endpoint", srv.URL, "--selector", "#go_btn", "--expect", "text_equals", "--text", "确定"}, &out, &errOut); err != nil {
		t.Fatalf("ui assert pass: %v", err)
	}
	out.Reset()
	if err := Run(context.Background(), []string{"ios", "ui", "assert", "--endpoint", srv.URL, "--selector", "#missing", "--expect", "exists"}, &out, &errOut); err == nil {
		t.Fatal("expected ui assert on #missing to fail")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(taps) != 2 || taps[0] != [2]float64{160, 120} || taps[1] != [2]float64{60, 182} {
		t.Fatalf("unexpected taps: %+v", taps)
	}
	if len(typed) != 1 || typed[0] != "Sinapis" {
		t.Fatalf("unexpected typed: %+v", typed)
	}
}
