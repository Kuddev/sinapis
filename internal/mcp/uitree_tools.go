package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/uitree"
)

func (s *Server) uiSession(endpoint string) *uitree.Session {
	key := strings.TrimSpace(endpoint)
	if key == "" {
		key = "__default__"
	}
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]*uitree.Session{}
	}
	sess, ok := s.sessions[key]
	if !ok {
		sess = uitree.NewSession()
		s.sessions[key] = sess
	}
	return sess
}

func (s *Server) resetAllUISessions() {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	for _, sess := range s.sessions {
		sess.Reset()
	}
}

func (s *Server) uiTreeTimeout() time.Duration {
	if s.UITreeTimeout > 0 {
		return s.UITreeTimeout
	}
	return 10 * time.Second
}

func (s *Server) uiTreePollInterval() time.Duration {
	if s.UITreePollInterval > 0 {
		return s.UITreePollInterval
	}
	return 150 * time.Millisecond
}

// fetchUITree retrieves and parses the live guest UI tree bounded by the
// tighter of ctx's deadline and s.uiTreeTimeout(). When commit is true it
// advances the session cursor and diff baseline; when commit is false it only
// projects existing refs so read-only probes never clobber diff baselines or
// evict live refs during transition animations.
func (s *Server) fetchUITree(ctx context.Context, endpoint string, commit bool) (*uitree.Snapshot, *uitree.Diff, *toolResult) {
	timeout := s.uiTreeTimeout()
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem < timeout {
			timeout = rem
		}
	}
	if timeout <= 0 {
		timeout = time.Millisecond
	}
	treeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	raw, err := s.Backend.IOSUITree(treeCtx, endpoint)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			res := errorResult(ctx.Err().Error())
			return nil, nil, &res
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(treeCtx.Err(), context.DeadlineExceeded) {
			payload := map[string]any{
				"code":            "timeout",
				"error":           "guest ui.tree timed out waiting for accessibility hierarchy",
				"fallback_tool":   "ios_screenshot",
				"recommendation":  "Use ios_screenshot to inspect visual layout and interact via ios_tap / ios_swipe.",
				"timeout_seconds": timeout.Seconds(),
			}
			res := jsonResult(payload)
			res.IsError = true
			return nil, nil, &res
		}
		res := errorResult(err.Error())
		return nil, nil, &res
	}

	snap, err := uitree.Parse(raw)
	if err != nil {
		res := errorResult(fmt.Sprintf("parse ui tree: %v", err))
		return nil, nil, &res
	}
	sess := s.uiSession(endpoint)
	if commit {
		diff := sess.Record(snap)
		return snap, diff, nil
	}
	sess.Project(snap)
	return snap, nil, nil
}

func normalizeRawJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || !json.Valid(raw) {
		return json.RawMessage(`{}`)
	}
	return raw
}

func (s *Server) uiToolDefinitions(obj func(map[string]any, ...string) map[string]any, epProp map[string]any) []toolDefinition {
	selProp := map[string]any{
		"type":        "string",
		"description": "Playwright/CSS-like selector (e.g. '@e4', '#login_btn', 'button:has-text(\"允许\")', 'alert button:text(\"好\")', 'input[focused=true]').",
	}
	refProp := map[string]any{
		"type":        "string",
		"description": "Stable element ref from a prior ios_ui_snapshot/ios_ui_query (e.g. '@e4').",
	}
	return []toolDefinition{
		{
			Name:        "ios_ui_snapshot",
			Description: "Capture the live iOS element tree as a compact HTML/DOM-like indented snapshot with stable @eN refs (zero screenshots, millisecond latency).",
			InputSchema: obj(map[string]any{
				"endpoint":         epProp,
				"interactive_only": map[string]any{"type": "boolean", "description": "Only include interactive elements (buttons, inputs, switches, cells, links)."},
				"visible_only":     map[string]any{"type": "boolean", "description": "Only include visible elements with non-empty bounds."},
				"max_depth":        map[string]any{"type": "integer", "description": "Maximum tree depth to emit (0 = unlimited)."},
				"max_nodes":        map[string]any{"type": "integer", "description": "Maximum nodes to emit (default 250)."},
				"include_nodes":    map[string]any{"type": "boolean", "description": "Also include structured filtered node JSON alongside the compact DOM text."},
			}),
		},
		{
			Name:        "ios_ui_query",
			Description: "Query live iOS UI elements using a Playwright/CSS selector or structured attributes (role, id, text, text_contains, enabled, visible).",
			InputSchema: obj(map[string]any{
				"endpoint":         epProp,
				"selector":         selProp,
				"role":             map[string]any{"type": "string"},
				"id":               map[string]any{"type": "string"},
				"text":             map[string]any{"type": "string"},
				"text_contains":    map[string]any{"type": "string"},
				"value":            map[string]any{"type": "string"},
				"enabled":          map[string]any{"type": "boolean"},
				"visible":          map[string]any{"type": "boolean"},
				"interactive_only": map[string]any{"type": "boolean"},
				"limit":            map[string]any{"type": "integer"},
			}),
		},
		{
			Name:        "ios_ui_click",
			Description: "Click a visible, enabled iOS UI element directly by @eN ref or Playwright/CSS selector (re-verifies live bounds before tapping; no screenshot needed).",
			InputSchema: obj(map[string]any{
				"endpoint":    epProp,
				"ref":         refProp,
				"selector":    selProp,
				"index":       map[string]any{"type": "integer", "description": "Match index when selector matches multiple elements (default 0)."},
				"return_diff": map[string]any{"type": "boolean", "description": "Capture and return incremental UI diff after clicking."},
				"settle_ms":   map[string]any{"type": "integer", "description": "Wait milliseconds before capturing post-click diff (default 200, max 5000)."},
			}),
		},
		{
			Name:        "ios_ui_fill",
			Description: "Focus a visible, enabled iOS input element by @eN ref or selector and type non-empty UTF-8 text into it.",
			InputSchema: obj(map[string]any{
				"endpoint": epProp,
				"ref":      refProp,
				"selector": selProp,
				"index":    map[string]any{"type": "integer"},
				"text":     map[string]any{"type": "string", "description": "Non-empty UTF-8 text to type into the element."},
			}, "text"),
		},
		{
			Name:        "ios_ui_wait_for",
			Description: "Poll the iOS element tree (zero screenshots) until a selector reaches state: visible (default), attached, hidden, or detached.",
			InputSchema: obj(map[string]any{
				"endpoint":   epProp,
				"selector":   selProp,
				"state":      map[string]any{"type": "string", "description": "Target state: visible, attached, hidden, or detached (default visible)."},
				"timeout_ms": map[string]any{"type": "integer", "description": "Wait deadline in ms (default 5000, max 30000)."},
			}, "selector"),
		},
		{
			Name:        "ios_ui_assert",
			Description: "Run a Playwright-style assertion on the live iOS element tree (exists, not_exists, visible, enabled, text_equals, text_contains, count).",
			InputSchema: obj(map[string]any{
				"endpoint":  epProp,
				"selector":  selProp,
				"assertion": map[string]any{"type": "string", "description": "Assertion kind: exists, not_exists, visible, enabled, text_equals, text_contains, count."},
				"expected":  map[string]any{"type": "string", "description": "Expected text for text_equals / text_contains."},
				"count":     map[string]any{"type": "integer", "description": "Expected match count for count assertion."},
			}, "selector", "assertion"),
		},
		{
			Name:        "ios_ui_diff",
			Description: "Capture the live iOS element tree and return only incremental changes (added, updated, removed) since the previous committed snapshot.",
			InputSchema: obj(map[string]any{
				"endpoint": epProp,
			}),
		},
	}
}

func (s *Server) callUITool(ctx context.Context, name string, rawArgs json.RawMessage) (toolResult, *rpcError, bool) {
	switch name {
	case "ios_ui_snapshot":
		var a struct {
			Endpoint        string `json:"endpoint"`
			InteractiveOnly bool   `json:"interactive_only"`
			VisibleOnly     bool   `json:"visible_only"`
			MaxDepth        int    `json:"max_depth"`
			MaxNodes        int    `json:"max_nodes"`
			IncludeNodes    bool   `json:"include_nodes"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		if a.MaxDepth < 0 || a.MaxNodes < 0 {
			return toolResult{}, &rpcError{Code: -32602, Message: "max_depth and max_nodes must be >= 0"}, true
		}
		if a.MaxNodes == 0 {
			a.MaxNodes = 250
		}
		snap, _, errRes := s.fetchUITree(ctx, a.Endpoint, true)
		if errRes != nil {
			return *errRes, nil, true
		}
		filtered, truncated := uitree.FilterNodes(snap, uitree.FormatOptions{
			MaxDepth:        a.MaxDepth,
			MaxNodes:        a.MaxNodes,
			InteractiveOnly: a.InteractiveOnly,
			VisibleOnly:     a.VisibleOnly,
		})
		dom := uitree.FormatNodes(snap, filtered, truncated)
		out := map[string]any{
			"epoch":          snap.Epoch,
			"cursor":         snap.Cursor,
			"foreground_app": snap.ForegroundApp,
			"total_nodes":    len(snap.Nodes),
			"emitted_nodes":  len(filtered),
			"truncated":      truncated,
			"dom":            dom,
		}
		if a.IncludeNodes {
			out["nodes"] = filtered
		}
		return jsonResult(out), nil, true

	case "ios_ui_query":
		var a struct {
			Endpoint string `json:"endpoint"`
			uitree.Query
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		if strings.TrimSpace(a.Selector) != "" {
			if _, err := uitree.ParseSelector(a.Selector); err != nil {
				return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
			}
		}
		// Commit so returned refs are valid for immediate subsequent ios_ui_click(ref).
		snap, _, errRes := s.fetchUITree(ctx, a.Endpoint, true)
		if errRes != nil {
			return *errRes, nil, true
		}
		matches, err := snap.Find(a.Query)
		if err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		if matches == nil {
			matches = []*uitree.Node{}
		}
		return jsonResult(map[string]any{
			"epoch":          snap.Epoch,
			"cursor":         snap.Cursor,
			"foreground_app": snap.ForegroundApp,
			"count":          len(matches),
			"matches":        matches,
		}), nil, true

	case "ios_ui_click":
		var a struct {
			Endpoint   string `json:"endpoint"`
			Ref        string `json:"ref"`
			Selector   string `json:"selector"`
			Index      int    `json:"index"`
			ReturnDiff bool   `json:"return_diff"`
			SettleMS   int    `json:"settle_ms"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		if strings.TrimSpace(a.Ref) == "" && strings.TrimSpace(a.Selector) == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_ui_click requires ref or selector"}, true
		}
		target, snap, errRes, rpcErr := s.resolveLiveTarget(ctx, a.Endpoint, a.Ref, a.Selector, a.Index)
		if rpcErr != nil {
			return toolResult{}, rpcErr, true
		}
		if errRes != nil {
			return *errRes, nil, true
		}
		if guard := checkActionableTarget(target); guard != nil {
			return *guard, nil, true
		}
		tapRes, err := s.Backend.IOSTap(ctx, a.Endpoint, target.Center.X, target.Center.Y)
		if err != nil {
			return errorResult(err.Error()), nil, true
		}
		out := map[string]any{
			"clicked": target,
			"point":   target.Center,
			"epoch":   snap.Epoch,
			"cursor":  snap.Cursor,
			"tap":     normalizeRawJSON(tapRes),
		}
		if a.ReturnDiff {
			settle := a.SettleMS
			if settle <= 0 {
				settle = 200
			}
			if settle > 5000 {
				settle = 5000
			}
			select {
			case <-ctx.Done():
				return errorResult(ctx.Err().Error()), nil, true
			case <-time.After(time.Duration(settle) * time.Millisecond):
			}
			_, diff, diffErr := s.fetchUITree(ctx, a.Endpoint, true)
			if diffErr != nil {
				out["diff_error"] = diffErr.Content[0].Text
			} else if diff != nil {
				out["diff"] = diff
			}
		}
		return jsonResult(out), nil, true

	case "ios_ui_fill":
		var a struct {
			Endpoint string `json:"endpoint"`
			Ref      string `json:"ref"`
			Selector string `json:"selector"`
			Index    int    `json:"index"`
			Text     string `json:"text"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		if strings.TrimSpace(a.Ref) == "" && strings.TrimSpace(a.Selector) == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_ui_fill requires ref or selector"}, true
		}
		if a.Text == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_ui_fill requires non-empty text"}, true
		}
		target, snap, errRes, rpcErr := s.resolveLiveTarget(ctx, a.Endpoint, a.Ref, a.Selector, a.Index)
		if rpcErr != nil {
			return toolResult{}, rpcErr, true
		}
		if errRes != nil {
			return *errRes, nil, true
		}
		if guard := checkActionableTarget(target); guard != nil {
			return *guard, nil, true
		}
		if _, err := s.Backend.IOSTap(ctx, a.Endpoint, target.Center.X, target.Center.Y); err != nil {
			return errorResult(err.Error()), nil, true
		}
		if err := s.Backend.IOSType(ctx, a.Endpoint, a.Text); err != nil {
			return errorResult(err.Error()), nil, true
		}
		return jsonResult(map[string]any{
			"filled": target,
			"point":  target.Center,
			"text":   a.Text,
			"epoch":  snap.Epoch,
			"cursor": snap.Cursor,
		}), nil, true

	case "ios_ui_wait_for":
		var a struct {
			Endpoint  string `json:"endpoint"`
			Selector  string `json:"selector"`
			State     string `json:"state"`
			TimeoutMS int    `json:"timeout_ms"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || strings.TrimSpace(a.Selector) == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_ui_wait_for requires non-empty selector"}, true
		}
		if _, err := uitree.ParseSelector(a.Selector); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		state := strings.ToLower(strings.TrimSpace(a.State))
		if state == "" {
			state = "visible"
		}
		switch state {
		case "visible", "attached", "hidden", "detached":
		default:
			return toolResult{}, &rpcError{Code: -32602, Message: fmt.Sprintf("unsupported wait state %q", state)}, true
		}
		timeoutMS := a.TimeoutMS
		if timeoutMS <= 0 {
			timeoutMS = 5000
		}
		if timeoutMS > 30000 {
			timeoutMS = 30000
		}

		start := time.Now()
		deadline := start.Add(time.Duration(timeoutMS) * time.Millisecond)
		waitCtx, cancelWait := context.WithDeadline(ctx, deadline)
		defer cancelWait()
		poll := s.uiTreePollInterval()

		for {
			// Read-only probe during polling so transient animation frames never
			// evict live refs or clobber ios_ui_diff baselines.
			snap, _, errRes := s.fetchUITree(waitCtx, a.Endpoint, false)
			if errRes != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return errorResult(ctx.Err().Error()), nil, true
				}
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
					res := jsonResult(map[string]any{
						"code":       "timeout",
						"ok":         false,
						"selector":   a.Selector,
						"state":      state,
						"elapsed_ms": time.Since(start).Milliseconds(),
						"error":      fmt.Sprintf("timed out after %dms waiting for %q to become %s", timeoutMS, a.Selector, state),
					})
					res.IsError = true
					return res, nil, true
				}
				return *errRes, nil, true
			}
			matches, err := snap.Find(uitree.Query{Selector: a.Selector})
			if err != nil {
				return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
			}
			satisfied, matched := checkWaitState(state, matches)
			if satisfied {
				return jsonResult(map[string]any{
					"ok":         true,
					"selector":   a.Selector,
					"state":      state,
					"elapsed_ms": time.Since(start).Milliseconds(),
					"epoch":      snap.Epoch,
					"cursor":     snap.Cursor,
					"matched":    matched,
				}), nil, true
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				res := jsonResult(map[string]any{
					"code":       "timeout",
					"ok":         false,
					"selector":   a.Selector,
					"state":      state,
					"elapsed_ms": time.Since(start).Milliseconds(),
					"error":      fmt.Sprintf("timed out after %dms waiting for %q to become %s", timeoutMS, a.Selector, state),
				})
				res.IsError = true
				return res, nil, true
			}
			wait := poll
			if remaining < wait {
				wait = remaining
			}
			select {
			case <-ctx.Done():
				return errorResult(ctx.Err().Error()), nil, true
			case <-time.After(wait):
			}
		}

	case "ios_ui_assert":
		var a struct {
			Endpoint  string `json:"endpoint"`
			Selector  string `json:"selector"`
			Assertion string `json:"assertion"`
			Expected  string `json:"expected"`
			Count     int    `json:"count"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil || strings.TrimSpace(a.Selector) == "" || strings.TrimSpace(a.Assertion) == "" {
			return toolResult{}, &rpcError{Code: -32602, Message: "ios_ui_assert requires selector and assertion"}, true
		}
		if _, err := uitree.ParseSelector(a.Selector); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		// Read-only probe so asserting doesn't clobber ios_ui_diff baseline.
		snap, _, errRes := s.fetchUITree(ctx, a.Endpoint, false)
		if errRes != nil {
			return *errRes, nil, true
		}
		matches, err := snap.Find(uitree.Query{Selector: a.Selector})
		if err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		pass, actual, expected, rpcErr := evaluateAssertion(a.Assertion, matches, a.Expected, a.Count)
		if rpcErr != nil {
			return toolResult{}, rpcErr, true
		}
		out := map[string]any{
			"pass":        pass,
			"assertion":   a.Assertion,
			"selector":    a.Selector,
			"match_count": len(matches),
			"actual":      actual,
			"expected":    expected,
			"epoch":       snap.Epoch,
			"cursor":      snap.Cursor,
		}
		if len(matches) > 0 {
			out["first_match"] = matches[0]
		}
		res := jsonResult(out)
		res.IsError = !pass
		return res, nil, true

	case "ios_ui_diff":
		var a struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return toolResult{}, &rpcError{Code: -32602, Message: err.Error()}, true
		}
		_, diff, errRes := s.fetchUITree(ctx, a.Endpoint, true)
		if errRes != nil {
			return *errRes, nil, true
		}
		return jsonResult(diff), nil, true

	default:
		return toolResult{}, nil, false
	}
}

func describeTarget(target *uitree.Node) string {
	if target.Ref != "" {
		return fmt.Sprintf("%s (%s)", target.Ref, target.Role)
	}
	if target.ID != "" {
		return fmt.Sprintf("#%s (%s)", target.ID, target.Role)
	}
	return target.Role
}

func checkActionableTarget(target *uitree.Node) *toolResult {
	if target.Bounds.Empty() || !target.Visible {
		res := jsonResult(map[string]any{
			"code":  "not_visible",
			"error": fmt.Sprintf("element %s is hidden or has empty bounds", describeTarget(target)),
			"node":  target,
		})
		res.IsError = true
		return &res
	}
	if !target.Enabled {
		res := jsonResult(map[string]any{
			"code":  "disabled",
			"error": fmt.Sprintf("element %s is disabled", describeTarget(target)),
			"node":  target,
		})
		res.IsError = true
		return &res
	}
	return nil
}

func (s *Server) resolveLiveTarget(ctx context.Context, endpoint, ref, selector string, index int) (*uitree.Node, *uitree.Snapshot, *toolResult, *rpcError) {
	if index < 0 {
		return nil, nil, nil, &rpcError{Code: -32602, Message: "index must be >= 0"}
	}
	if strings.TrimSpace(ref) != "" {
		// Reject refs that were not issued in the current epoch (prevents
		// cross-reboot / post-rollback misdirected clicks and unissued ref probes).
		sess := s.uiSession(endpoint)
		if !sess.HasActiveRef(ref) {
			res := jsonResult(map[string]any{
				"code":  "stale_ref",
				"error": fmt.Sprintf("element ref %q is stale or from a previous epoch; call ios_ui_snapshot again", ref),
			})
			res.IsError = true
			return nil, nil, &res, nil
		}
		snap, _, errRes := s.fetchUITree(ctx, endpoint, false)
		if errRes != nil {
			return nil, nil, errRes, nil
		}
		node, ok := snap.ByRef(ref)
		if !ok {
			res := jsonResult(map[string]any{
				"code":   "stale_ref",
				"error":  fmt.Sprintf("element ref %q is no longer present in the live UI tree; call ios_ui_snapshot again", ref),
				"epoch":  snap.Epoch,
				"cursor": snap.Cursor,
			})
			res.IsError = true
			return nil, snap, &res, nil
		}
		return node, snap, nil, nil
	}

	if _, err := uitree.ParseSelector(selector); err != nil {
		return nil, nil, nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	snap, _, errRes := s.fetchUITree(ctx, endpoint, false)
	if errRes != nil {
		return nil, nil, errRes, nil
	}
	matches, err := snap.Find(uitree.Query{Selector: selector})
	if err != nil {
		return nil, snap, nil, &rpcError{Code: -32602, Message: err.Error()}
	}
	if len(matches) == 0 {
		res := jsonResult(map[string]any{
			"code":     "not_found",
			"error":    fmt.Sprintf("no element matched selector %q", selector),
			"selector": selector,
			"epoch":    snap.Epoch,
			"cursor":   snap.Cursor,
		})
		res.IsError = true
		return nil, snap, &res, nil
	}
	if index >= len(matches) {
		res := jsonResult(map[string]any{
			"code":        "index_out_of_range",
			"error":       fmt.Sprintf("selector %q matched %d elements, index %d out of range", selector, len(matches), index),
			"match_count": len(matches),
		})
		res.IsError = true
		return nil, snap, &res, nil
	}
	return matches[index], snap, nil, nil
}

func checkWaitState(state string, matches []*uitree.Node) (bool, *uitree.Node) {
	switch state {
	case "attached":
		if len(matches) > 0 {
			return true, matches[0]
		}
		return false, nil
	case "visible":
		for _, m := range matches {
			if m.Visible && !m.Bounds.Empty() {
				return true, m
			}
		}
		return false, nil
	case "detached":
		return len(matches) == 0, nil
	case "hidden":
		for _, m := range matches {
			if m.Visible && !m.Bounds.Empty() {
				return false, nil
			}
		}
		return true, nil
	default:
		return false, nil
	}
}

func evaluateAssertion(kind string, matches []*uitree.Node, expected string, wantCount int) (bool, any, any, *rpcError) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "exists":
		return len(matches) > 0, len(matches), ">0", nil
	case "not_exists":
		return len(matches) == 0, len(matches), 0, nil
	case "visible":
		vis := false
		for _, m := range matches {
			if m.Visible && !m.Bounds.Empty() {
				vis = true
				break
			}
		}
		return vis, vis, true, nil
	case "enabled":
		en := len(matches) > 0 && matches[0].Enabled
		return en, en, true, nil
	case "count":
		return len(matches) == wantCount, len(matches), wantCount, nil
	case "text_equals":
		actual := ""
		if len(matches) > 0 {
			actual = matches[0].DisplayText()
		}
		return len(matches) > 0 && actual == expected, actual, expected, nil
	case "text_contains":
		actual := ""
		if len(matches) > 0 {
			actual = matches[0].DisplayText()
		}
		return len(matches) > 0 && strings.Contains(strings.ToLower(actual), strings.ToLower(expected)), actual, expected, nil
	default:
		return false, nil, nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unsupported assertion %q", kind)}
	}
}
