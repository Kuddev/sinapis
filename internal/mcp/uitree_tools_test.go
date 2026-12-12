package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uitree"
)

func TestHiddenTargetNamesRoleOnce(t *testing.T) {
	for _, node := range []uitree.Node{
		{Role: "button"}, {Role: "button", ID: "submit"}, {Role: "button", Ref: "@e1"},
	} {
		result := checkActionableTarget(&node)
		if result == nil || !result.IsError || len(result.Content) == 0 {
			t.Fatal("hidden target accepted", node)
		}
		var message struct{ Error string }
		if err := json.Unmarshal([]byte(result.Content[0].Text), &message); err != nil || strings.Count(message.Error, node.Role) != 1 {
			t.Fatal(message.Error, err)
		}
	}
}

type domFakeBackend struct {
	fakeBackend
	mu          sync.Mutex
	trees       []json.RawMessage
	treeIdx     int
	taps        [][2]float64
	typed       []string
	onTapSwitch bool
}

func (d *domFakeBackend) IOSUITree(_ context.Context, _ string) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.trees) == 0 {
		return json.RawMessage(`{}`), nil
	}
	idx := d.treeIdx
	if idx >= len(d.trees) {
		idx = len(d.trees) - 1
	}
	return d.trees[idx], nil
}

func (d *domFakeBackend) IOSTap(_ context.Context, _ string, x, y float64) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.taps = append(d.taps, [2]float64{x, y})
	if d.onTapSwitch && d.treeIdx+1 < len(d.trees) {
		d.treeIdx++
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func (d *domFakeBackend) IOSType(_ context.Context, _ string, text string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.typed = append(d.typed, text)
	return nil
}

const domTreeInitial = `{
  "foreground_app": "dev.sinapis.demo",
  "tree": {
    "type": "XCUIElementTypeWindow",
    "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
    "children": [
      {"type": "XCUIElementTypeTextField", "identifier": "email_input", "label": "邮箱", "value": "", "frame": {"x": 20, "y": 160, "width": 350, "height": 44}},
      {"type": "XCUIElementTypeButton", "identifier": "submit_btn", "label": "登录", "frame": {"x": 20, "y": 240, "width": 350, "height": 48}}
    ]
  }
}`

const domTreeAfterLogin = `{
  "foreground_app": "dev.sinapis.demo",
  "tree": {
    "type": "XCUIElementTypeWindow",
    "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
    "children": [
      {"type": "XCUIElementTypeStaticText", "identifier": "welcome_banner", "label": "欢迎回来", "frame": {"x": 20, "y": 120, "width": 350, "height": 32}},
      {"type": "XCUIElementTypeButton", "identifier": "logout_btn", "label": "退出", "frame": {"x": 20, "y": 300, "width": 120, "height": 44}}
    ]
  }
}`

func callToolJSON(t *testing.T, srv *Server, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	})
	resp := srv.HandleMessage(context.Background(), payload)
	if resp == nil || resp.Error != nil {
		t.Fatalf("tool %s rpc error: %+v", name, resp)
	}
	tr, ok := resp.Result.(toolResult)
	if !ok || len(tr.Content) == 0 {
		t.Fatalf("unexpected toolResult for %s: %+v", name, resp.Result)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(tr.Content[0].Text), &out); err != nil {
		t.Fatalf("decode tool %s result %q: %v", name, tr.Content[0].Text, err)
	}
	return out, tr.IsError
}

func TestMCPDOMElementTreeEndToEndFlow(t *testing.T) {
	b := &domFakeBackend{
		trees:       []json.RawMessage{json.RawMessage(domTreeInitial), json.RawMessage(domTreeAfterLogin)},
		onTapSwitch: true,
	}
	srv := NewServer(b)
	srv.UITreePollInterval = 10 * time.Millisecond

	// 1. Snapshot returns compact DOM tree with stable refs (no screenshot needed).
	snapRes, isErr := callToolJSON(t, srv, "ios_ui_snapshot", map[string]any{"interactive_only": true})
	if isErr {
		t.Fatalf("ios_ui_snapshot error: %+v", snapRes)
	}
	dom, _ := snapRes["dom"].(string)
	if !strings.Contains(dom, `id="email_input"`) || !strings.Contains(dom, `id="submit_btn"`) {
		t.Fatalf("DOM missing expected nodes:\n%s", dom)
	}
	if snapRes["epoch"] != "ep1" || snapRes["cursor"] != "c1" {
		t.Fatalf("unexpected snapshot cursor/epoch: %+v", snapRes)
	}

	// 2. Fill email input by CSS selector (no manual coordinates).
	b.onTapSwitch = false
	fillRes, isErr := callToolJSON(t, srv, "ios_ui_fill", map[string]any{
		"selector": `input#email_input`,
		"text":     "dev@sinapis.app",
	})
	if isErr {
		t.Fatalf("ios_ui_fill error: %+v", fillRes)
	}
	if len(b.taps) != 1 || b.taps[0] != [2]float64{195, 182} {
		t.Fatalf("expected fill tap at (195,182), got %+v", b.taps)
	}
	if len(b.typed) != 1 || b.typed[0] != "dev@sinapis.app" {
		t.Fatalf("expected typed text, got %+v", b.typed)
	}

	// 3. Query submit button to get its stable ref, then click by ref with post-click diff!
	qRes, isErr := callToolJSON(t, srv, "ios_ui_query", map[string]any{
		"selector": `button:text("登录")`,
	})
	if isErr || qRes["count"] != float64(1) {
		t.Fatalf("ios_ui_query failed: %+v", qRes)
	}
	matches := qRes["matches"].([]any)
	submitRef := matches[0].(map[string]any)["ref"].(string)

	b.onTapSwitch = true
	clickRes, isErr := callToolJSON(t, srv, "ios_ui_click", map[string]any{
		"ref":         submitRef,
		"return_diff": true,
		"settle_ms":   5,
	})
	if isErr {
		t.Fatalf("ios_ui_click error: %+v", clickRes)
	}
	diffObj, ok := clickRes["diff"].(map[string]any)
	if !ok || diffObj["has_changes"] != true {
		t.Fatalf("expected post-click diff with has_changes=true, got %+v", clickRes["diff"])
	}

	// 4. Attempting to click the old submitRef now must fail cleanly with stale_ref!
	staleRes, isErr := callToolJSON(t, srv, "ios_ui_click", map[string]any{"ref": submitRef})
	if !isErr || staleRes["code"] != "stale_ref" {
		t.Fatalf("expected stale_ref error, got isErr=%v res=%+v", isErr, staleRes)
	}

	// 5. Playwright-style assertions on the new screen.
	assertOK, isErr := callToolJSON(t, srv, "ios_ui_assert", map[string]any{
		"selector":  "#welcome_banner",
		"assertion": "text_contains",
		"expected":  "欢迎",
	})
	if isErr || assertOK["pass"] != true {
		t.Fatalf("ios_ui_assert text_contains failed: %+v", assertOK)
	}
	assertFail, isErr := callToolJSON(t, srv, "ios_ui_assert", map[string]any{
		"selector":  "#submit_btn",
		"assertion": "exists",
	})
	if !isErr || assertFail["pass"] != false {
		t.Fatalf("expected failed assertion for vanished #submit_btn, got %+v", assertFail)
	}
}

func TestMCPWaitForAppearsDynamically(t *testing.T) {
	b := &domFakeBackend{
		trees: []json.RawMessage{json.RawMessage(domTreeInitial), json.RawMessage(domTreeAfterLogin)},
	}
	srv := NewServer(b)
	srv.UITreePollInterval = 10 * time.Millisecond

	// Simulate UI transitioning to welcome_banner after 30ms without screenshots.
	go func() {
		time.Sleep(30 * time.Millisecond)
		b.mu.Lock()
		b.treeIdx = 1
		b.mu.Unlock()
	}()

	waitRes, isErr := callToolJSON(t, srv, "ios_ui_wait_for", map[string]any{
		"selector":   `text:has-text("欢迎回来")`,
		"state":      "visible",
		"timeout_ms": 1000,
	})
	if isErr || waitRes["ok"] != true {
		t.Fatalf("ios_ui_wait_for failed: isErr=%v res=%+v", isErr, waitRes)
	}
}

func TestMCPReviewRegressions(t *testing.T) {
	// 1. Post-reset stale_ref must NEVER collide with newly issued refs.
	b := &domFakeBackend{
		trees: []json.RawMessage{json.RawMessage(domTreeInitial)},
	}
	srv := NewServer(b)
	srv.UITreePollInterval = 10 * time.Millisecond

	qRes, isErr := callToolJSON(t, srv, "ios_ui_query", map[string]any{"selector": "#submit_btn"})
	if isErr {
		t.Fatalf("query failed: %+v", qRes)
	}
	oldRef := qRes["matches"].([]any)[0].(map[string]any)["ref"].(string)

	// Simulate VM restart/restore resetting session epoch.
	srv.resetAllUISessions()
	staleRes, isErr := callToolJSON(t, srv, "ios_ui_click", map[string]any{"ref": oldRef})
	if !isErr || staleRes["code"] != "stale_ref" {
		t.Fatalf("expected stale_ref after session reset, got isErr=%v res=%+v", isErr, staleRes)
	}
	if len(b.taps) != 0 {
		t.Fatalf("stale_ref must not issue tap, got %+v", b.taps)
	}

	// 2. Hidden / disabled elements must be rejected without tapping.
	hiddenDisabledTree := `{
      "tree": {
        "type": "XCUIElementTypeWindow",
        "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
        "children": [
          {"type": "XCUIElementTypeButton", "identifier": "hidden_btn", "label": "隐藏", "visible": false, "frame": {"x": 10, "y": 10, "width": 100, "height": 44}},
          {"type": "XCUIElementTypeButton", "identifier": "disabled_btn", "label": "禁用", "enabled": false, "frame": {"x": 10, "y": 60, "width": 100, "height": 44}}
        ]
      }
    }`
	b.trees = []json.RawMessage{json.RawMessage(hiddenDisabledTree)}
	hRes, isErr := callToolJSON(t, srv, "ios_ui_click", map[string]any{"selector": "#hidden_btn"})
	if !isErr || hRes["code"] != "not_visible" {
		t.Fatalf("expected not_visible on hidden_btn, got isErr=%v res=%+v", isErr, hRes)
	}
	dRes, isErr := callToolJSON(t, srv, "ios_ui_click", map[string]any{"selector": "#disabled_btn"})
	if !isErr || dRes["code"] != "disabled" {
		t.Fatalf("expected disabled on disabled_btn, got isErr=%v res=%+v", isErr, dRes)
	}
	if len(b.taps) != 0 {
		t.Fatalf("hidden/disabled elements must not be tapped, got %+v", b.taps)
	}

	// 3. ios_ui_fill with empty text must fail RPC validation BEFORE tapping.
	b.trees = []json.RawMessage{json.RawMessage(domTreeInitial)}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 99, "method": "tools/call",
		"params": map[string]any{"name": "ios_ui_fill", "arguments": map[string]any{"selector": "#email_input", "text": ""}},
	})
	resp := srv.HandleMessage(context.Background(), payload)
	if resp == nil || resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("expected -32602 on empty fill text, got %+v", resp)
	}
	if len(b.taps) != 0 {
		t.Fatalf("empty fill text must not tap, got %+v", b.taps)
	}

	// 4. Read-only ios_ui_assert / ios_ui_wait_for must NOT clobber ios_ui_diff baseline!
	b.trees = []json.RawMessage{json.RawMessage(domTreeInitial), json.RawMessage(domTreeAfterLogin)}
	b.treeIdx = 0
	_, _ = callToolJSON(t, srv, "ios_ui_snapshot", map[string]any{})
	b.treeIdx = 1
	assertRes, isErr := callToolJSON(t, srv, "ios_ui_assert", map[string]any{"selector": "#welcome_banner", "assertion": "exists"})
	if isErr || assertRes["pass"] != true {
		t.Fatalf("assert failed: %+v", assertRes)
	}
	diffRes, isErr := callToolJSON(t, srv, "ios_ui_diff", map[string]any{})
	if isErr || diffRes["has_changes"] != true {
		t.Fatalf("ios_ui_diff baseline was clobbered by ios_ui_assert: %+v", diffRes)
	}

	// 5. ios_ui_snapshot include_nodes must match filtered/truncated count.
	snapRes, isErr := callToolJSON(t, srv, "ios_ui_snapshot", map[string]any{
		"interactive_only": true, "max_nodes": 1, "include_nodes": true,
	})
	if isErr {
		t.Fatalf("snapshot failed: %+v", snapRes)
	}
	nodes := snapRes["nodes"].([]any)
	if len(nodes) != 1 || snapRes["emitted_nodes"] != float64(1) {
		t.Fatalf("include_nodes mismatch: len=%d emitted=%v", len(nodes), snapRes["emitted_nodes"])
	}

	// 6. Cold-start click with selector="@e1" must NOT bypass stale_ref by forging temporary refs.
	freshB := &domFakeBackend{trees: []json.RawMessage{json.RawMessage(domTreeInitial)}}
	freshSrv := NewServer(freshB)
	coldRes, isErr := callToolJSON(t, freshSrv, "ios_ui_click", map[string]any{"selector": "@e1"})
	if !isErr || coldRes["code"] != "not_found" {
		t.Fatalf("expected cold-start selector=@e1 to fail not_found, got isErr=%v res=%+v", isErr, coldRes)
	}
	if len(freshB.taps) != 0 {
		t.Fatalf("cold-start selector=@e1 must not tap, got %+v", freshB.taps)
	}
}
