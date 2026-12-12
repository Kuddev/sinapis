package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

type fakeBackend struct {
	uiTreeDelay time.Duration
	typedText   string
	tapped      [2]float64
	swiped      [4]float64
}

func (f *fakeBackend) ListVMs(context.Context) ([]uiapi.Device, error) {
	return []uiapi.Device{{ID: "vm-1", Name: "iPhone 26", State: "running", Endpoint: "vsock://3:1339"}}, nil
}
func (f *fakeBackend) StartVM(_ context.Context, id string, _ bool) (uiapi.Device, error) {
	return uiapi.Device{ID: id, State: "running"}, nil
}
func (f *fakeBackend) StopVM(_ context.Context, id string) (uiapi.Device, error) {
	return uiapi.Device{ID: id, State: "stopped"}, nil
}
func (f *fakeBackend) CreateSnapshot(_ context.Context, _, name string) (vm.SnapshotRecord, error) {
	return vm.SnapshotRecord{Name: name, OverlayBytes: 4096}, nil
}
func (f *fakeBackend) ListSnapshots(context.Context, string) ([]vm.SnapshotRecord, error) {
	return []vm.SnapshotRecord{{Name: "clean", OverlayBytes: 4096}}, nil
}
func (f *fakeBackend) RestoreSnapshot(_ context.Context, _, name string) (vm.SnapshotRecord, error) {
	return vm.SnapshotRecord{Name: name, OverlayBytes: 4096}, nil
}
func (f *fakeBackend) DeleteSnapshot(context.Context, string, string) error { return nil }
func (f *fakeBackend) IOSHealth(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`{"ok":true}`), nil
}
func (f *fakeBackend) IOSApps(context.Context, string, string, string, int) (guest.AppsPage, error) {
	return guest.AppsPage{}, nil
}
func (f *fakeBackend) IOSInstall(_ context.Context, _, path string, launch bool) (map[string]any, error) {
	return map[string]any{"ipa": path, "launched": launch}, nil
}
func (f *fakeBackend) IOSLaunch(_ context.Context, _, _ string) (guest.LaunchResult, error) {
	return guest.LaunchResult{PID: 4242, FrontmostVerified: true}, nil
}
func (f *fakeBackend) IOSTerminate(_ context.Context, _, bundleID string) (json.RawMessage, error) {
	return json.RawMessage(`{"killed":"` + bundleID + `"}`), nil
}
func (f *fakeBackend) IOSScreenshot(context.Context, string, int) (guest.Screenshot, error) {
	return guest.Screenshot{MIMEType: "image/jpeg", Width: 393, Height: 852, Bytes: 4, Data: []byte{0xff, 0xd8, 0xff, 0xd9}}, nil
}
func (f *fakeBackend) IOSTap(_ context.Context, _ string, x, y float64) (json.RawMessage, error) {
	f.tapped = [2]float64{x, y}
	return json.RawMessage(`{"tapped":true}`), nil
}
func (f *fakeBackend) IOSSwipe(_ context.Context, _ string, x1, y1, x2, y2 float64, _ int) (json.RawMessage, error) {
	f.swiped = [4]float64{x1, y1, x2, y2}
	return json.RawMessage(`{"swiped":true}`), nil
}
func (f *fakeBackend) IOSType(_ context.Context, _, text string) error {
	f.typedText = text
	return nil
}
func (f *fakeBackend) IOSLogs(context.Context, string, guest.LogOptions) (json.RawMessage, error) {
	return json.RawMessage(`{"entries":[],"count":0,"truncated":false}`), nil
}
func (f *fakeBackend) IOSCrashes(context.Context, string, string, string, int) (json.RawMessage, error) {
	return json.RawMessage(`{"reports":[]}`), nil
}
func (f *fakeBackend) IOSUITree(ctx context.Context, _ string) (json.RawMessage, error) {
	if f.uiTreeDelay > 0 {
		select {
		case <-time.After(f.uiTreeDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return json.RawMessage(`{"root":{"role":"Application"}}`), nil
}

func TestMCPStdioLifecycleAndAllTools(t *testing.T) {
	fb := &fakeBackend{}
	srv := NewServer(fb)

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"vm_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"vm_snapshot_create","arguments":{"vm_id":"vm-1","name":"clean"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ios_screenshot","arguments":{"max_dimension":1024}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"ios_tap","arguments":{"x":120,"y":340}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"ios_type","arguments":{"text":"hello sinapis"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"unknown_tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"vm_snapshot_delete","arguments":{"vm_id":"vm-1","name":"clean"}}}`,
	}

	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(strings.Join(requests, "\n")+"\n"), &out); err != nil {
		t.Fatalf("Serve failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 9 {
		t.Fatalf("expected 9 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}
	var deleted struct{ Result toolResult }
	if err := json.Unmarshal([]byte(lines[8]), &deleted); err != nil || len(deleted.Result.Content) != 1 || !strings.Contains(deleted.Result.Content[0].Text, `"clean"`) {
		t.Fatal(lines[8], err)
	}

	var listResp struct {
		Result struct {
			Tools []toolDefinition `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Result.Tools) != 26 {
		t.Fatalf("expected 26 MCP tools, got %d", len(listResp.Result.Tools))
	}

	// Verify ios_screenshot returns multimodal base64 image block.
	var shotResp struct {
		Result toolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &shotResp); err != nil {
		t.Fatal(err)
	}
	if len(shotResp.Result.Content) != 2 || shotResp.Result.Content[1].Type != "image" {
		t.Fatalf("expected text+image screenshot blocks, got %+v", shotResp.Result.Content)
	}
	decoded, err := base64.StdEncoding.DecodeString(shotResp.Result.Content[1].Data)
	if err != nil || len(decoded) != 4 {
		t.Fatalf("invalid screenshot base64 payload: %v len=%d", err, len(decoded))
	}
	if fb.tapped != [2]float64{120, 340} || fb.typedText != "hello sinapis" {
		t.Fatalf("input tools did not reach backend: tapped=%v typed=%q", fb.tapped, fb.typedText)
	}

	// Verify unknown tool returns JSON-RPC method-not-found error.
	var errResp rpcResponse
	if err := json.Unmarshal([]byte(lines[7]), &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != -32601 {
		t.Fatalf("expected -32601 for unknown tool, got %+v", errResp)
	}
}

func TestMCPUITreeTimeoutSuggestsScreenshotFallback(t *testing.T) {
	fb := &fakeBackend{uiTreeDelay: 200 * time.Millisecond}
	srv := NewServer(fb)
	srv.UITreeTimeout = 30 * time.Millisecond

	resp := srv.HandleMessage(context.Background(), []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"ios_ui_tree","arguments":{}}}`))
	if resp == nil || resp.Error != nil {
		t.Fatalf("expected structured tool result error, got %+v", resp)
	}
	tr, ok := resp.Result.(toolResult)
	if !ok || !tr.IsError || len(tr.Content) == 0 {
		t.Fatalf("expected IsError toolResult, got %#v", resp.Result)
	}
	if !strings.Contains(tr.Content[0].Text, "ios_screenshot") {
		t.Fatalf("timeout guidance missing ios_screenshot fallback: %s", tr.Content[0].Text)
	}
}

func TestMCPServeHonorsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := NewServer(&fakeBackend{})
	pr, pw := make(chan struct{}), &blockingReader{done: make(chan struct{})}
	_ = pr
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
		close(pw.done)
	}()
	err := srv.Serve(ctx, pw, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

type blockingReader struct{ done chan struct{} }

func (r *blockingReader) Read([]byte) (int, error) {
	<-r.done
	return 0, context.Canceled
}
