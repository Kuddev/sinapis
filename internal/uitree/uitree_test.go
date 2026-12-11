package uitree

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleIOSNestedTree = `{
  "foreground_app": "com.apple.Preferences",
  "tree": {
    "type": "XCUIElementTypeWindow",
    "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
    "children": [
      {
        "type": "XCUIElementTypeNavigationBar",
        "label": "设置",
        "frame": {"x": 0, "y": 47, "width": 390, "height": 44}
      },
      {
        "type": "XCUIElementTypeTextField",
        "identifier": "search_bar",
        "label": "搜索",
        "value": "Wi-Fi",
        "focused": true,
        "frame": {"x": 16, "y": 96, "width": 358, "height": 36}
      },
      {
        "type": "XCUIElementTypeSecureTextField",
        "identifier": "passcode",
        "label": "密码",
        "value": "hunter2",
        "frame": {"x": 16, "y": 140, "width": 358, "height": 36}
      },
      {
        "type": "XCUIElementTypeAlert",
        "label": "允许通知",
        "frame": {"x": 60, "y": 320, "width": 270, "height": 140},
        "children": [
          {
            "type": "XCUIElementTypeButton",
            "identifier": "deny_btn",
            "label": "不允许",
            "frame": {"x": 60, "y": 416, "width": 135, "height": 44}
          },
          {
            "type": "XCUIElementTypeButton",
            "identifier": "allow_btn",
            "label": "允许",
            "frame": {"x": 195, "y": 416, "width": 135, "height": 44}
          }
        ]
      }
    ]
  }
}`

func TestParseNormalizeRedactAndFormatDOM(t *testing.T) {
	snap, err := Parse(json.RawMessage(sampleIOSNestedTree))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if snap.ForegroundApp != "com.apple.Preferences" {
		t.Fatalf("foreground_app=%q, want com.apple.Preferences", snap.ForegroundApp)
	}
	if len(snap.Nodes) != 7 {
		t.Fatalf("node count=%d, want 7", len(snap.Nodes))
	}

	// Secure text field must be redacted.
	pwMatches, err := snap.Find(Query{Selector: "#passcode"})
	if err != nil || len(pwMatches) != 1 {
		t.Fatalf("find #passcode: %v (len=%d)", err, len(pwMatches))
	}
	if !pwMatches[0].Redacted || pwMatches[0].Value != "[redacted]" {
		t.Fatalf("secure field not redacted: %+v", pwMatches[0])
	}

	dom, count, trunc := FormatDOM(snap, FormatOptions{})
	if count != 7 || trunc {
		t.Fatalf("FormatDOM count=%d trunc=%v", count, trunc)
	}
	for _, want := range []string{
		`app=com.apple.Preferences`,
		`[window]`,
		`[textfield] "搜索" id="search_bar" val="Wi-Fi"`,
		`[securetextfield] "密码" id="passcode" val="[redacted]"`,
		`[button] "允许" id="allow_btn"`,
	} {
		if !strings.Contains(dom, want) {
			t.Fatalf("FormatDOM missing %q:\n%s", want, dom)
		}
	}
}

func TestSelectorsPlaywrightAndCSS(t *testing.T) {
	snap, err := Parse(json.RawMessage(sampleIOSNestedTree))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	cases := []struct {
		sel    string
		wantID string
		count  int
	}{
		{sel: `alert button:has-text("允许")`, wantID: "deny_btn", count: 2}, // "不允许" and "允许" both contain "允许"
		{sel: `alert button:text("允许")`, wantID: "allow_btn", count: 1},
		{sel: `button#allow_btn`, wantID: "allow_btn", count: 1},
		{sel: `input[id="search_bar"]:focused`, wantID: "search_bar", count: 1},
		{sel: `text="允许"`, wantID: "allow_btn", count: 1},
		{sel: `role=button[id*="allow"]`, wantID: "allow_btn", count: 1},
		{sel: `input`, wantID: "search_bar", count: 2},
	}

	for _, tc := range cases {
		matches, err := snap.Find(Query{Selector: tc.sel})
		if err != nil {
			t.Fatalf("Find(%q): %v", tc.sel, err)
		}
		if len(matches) != tc.count {
			t.Fatalf("Find(%q) count=%d, want %d", tc.sel, len(matches), tc.count)
		}
		if matches[0].ID != tc.wantID {
			t.Fatalf("Find(%q)[0].ID=%q, want %q", tc.sel, matches[0].ID, tc.wantID)
		}
	}

	// Verify exact center coordinate on allow_btn (195 + 135/2 = 262.5, 416 + 44/2 = 438).
	allow, _ := snap.Find(Query{Selector: "#allow_btn"})
	if allow[0].Center.X != 262.5 || allow[0].Center.Y != 438 {
		t.Fatalf("allow_btn center=%+v, want {262.5 438}", allow[0].Center)
	}
}

func TestSessionStableRefsAndIncrementalDiff(t *testing.T) {
	sess := NewSession()

	snap1, err := Parse(json.RawMessage(sampleIOSNestedTree))
	if err != nil {
		t.Fatalf("Parse 1: %v", err)
	}
	diff1 := sess.Record(snap1)
	if !diff1.HasChanges || len(diff1.Added) != 7 || snap1.Cursor != "c1" || snap1.Epoch != "ep1" {
		t.Fatalf("unexpected first diff: %+v", diff1)
	}
	search1, _ := snap1.Find(Query{Selector: "#search_bar"})
	allow1, _ := snap1.Find(Query{Selector: "#allow_btn"})
	searchRef := search1[0].Ref
	allowRef := allow1[0].Ref

	// Second snapshot: alert dismissed, search bar value updated, new status banner added.
	updatedTree := `{
      "foreground_app": "com.apple.Preferences",
      "tree": {
        "type": "XCUIElementTypeWindow",
        "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
        "children": [
          {"type": "XCUIElementTypeNavigationBar", "label": "设置", "frame": {"x": 0, "y": 47, "width": 390, "height": 44}},
          {"type": "XCUIElementTypeTextField", "identifier": "search_bar", "label": "搜索", "value": "蓝牙", "focused": true, "frame": {"x": 16, "y": 96, "width": 358, "height": 36}},
          {"type": "XCUIElementTypeSecureTextField", "identifier": "passcode", "label": "密码", "value": "hunter2", "frame": {"x": 16, "y": 140, "width": 358, "height": 36}},
          {"type": "XCUIElementTypeStaticText", "identifier": "toast", "label": "已允许通知", "frame": {"x": 20, "y": 200, "width": 200, "height": 30}}
        ]
      }
    }`
	snap2, err := Parse(json.RawMessage(updatedTree))
	if err != nil {
		t.Fatalf("Parse 2: %v", err)
	}
	diff2 := sess.Record(snap2)
	if !diff2.HasChanges || diff2.FromCursor != "c1" || diff2.ToCursor != "c2" {
		t.Fatalf("unexpected diff2 metadata: %+v", diff2)
	}
	// Surviving search_bar must retain its exact ref!
	search2, _ := snap2.Find(Query{Selector: "#search_bar"})
	if search2[0].Ref != searchRef {
		t.Fatalf("search_bar ref drifted: got %s, want %s", search2[0].Ref, searchRef)
	}
	// Destroyed allow_btn ref must NOT be recycled for the newly added toast!
	toast2, _ := snap2.Find(Query{Selector: "#toast"})
	if toast2[0].Ref == allowRef {
		t.Fatalf("destroyed ref %s was recycled for #toast", allowRef)
	}
	if len(diff2.Added) != 1 || diff2.Added[0].ID != "toast" {
		t.Fatalf("expected 1 added node (#toast), got %+v", diff2.Added)
	}
	if len(diff2.Removed) != 3 { // alert + deny_btn + allow_btn
		t.Fatalf("expected 3 removed nodes, got %d", len(diff2.Removed))
	}
	if len(diff2.Updated) != 1 || diff2.Updated[0].ID != "search_bar" {
		t.Fatalf("expected 1 updated node (#search_bar), got %+v", diff2.Updated)
	}

	// Resetting session advances epoch.
	sess.Reset()
	snap3, _ := Parse(json.RawMessage(updatedTree))
	sess.Record(snap3)
	if snap3.Epoch != "ep2" || snap3.Cursor != "c1" {
		t.Fatalf("expected ep2/c1 after Reset, got %s/%s", snap3.Epoch, snap3.Cursor)
	}
}

func TestParseFlatNodesAIAPICompat(t *testing.T) {
	flat := `{
      "foreground_app": "dev.sinapis.hello",
      "nodes": [
        {"ref": "n1", "role": "window", "bounds": {"x": 0, "y": 0, "width": 390, "height": 844}, "states": ["enabled", "visible"]},
        {"ref": "n2", "parent": "n1", "role": "button", "label": "继续", "bounds": {"x": 20, "y": 420, "width": 200, "height": 44}, "states": ["enabled", "visible"], "actions": ["tap"]}
      ]
    }`
	snap, err := Parse(json.RawMessage(flat))
	if err != nil {
		t.Fatalf("Parse flat: %v", err)
	}
	matches, err := snap.Find(Query{Selector: `window button:text("继续")`})
	if err != nil || len(matches) != 1 {
		t.Fatalf("flat descendant query failed: %v len=%d", err, len(matches))
	}
	if matches[0].Ref != "@n2" || matches[0].Parent != "@n1" {
		t.Fatalf("unexpected flat refs: %+v", matches[0])
	}
}

func TestSecurityAndEdgeCaseRegressions(t *testing.T) {
	// 1. Delimiter characters ('/', '#', ':') in labels must not collide across nodes.
	tricky := `{
      "tree": {
        "type": "XCUIElementTypeWindow",
        "frame": {"x": 0, "y": 0, "width": 390, "height": 844},
        "children": [
          {"type": "XCUIElementTypeStaticText", "label": "a#0/text:b", "frame": {"x": 0, "y": 0, "width": 100, "height": 20}},
          {"type": "XCUIElementTypeStaticText", "label": "a", "frame": {"x": 0, "y": 20, "width": 100, "height": 20}, "children": [
            {"type": "XCUIElementTypeStaticText", "label": "b", "frame": {"x": 0, "y": 20, "width": 50, "height": 20}}
          ]}
        ]
      }
    }`
	sess := NewSession()
	s1, err := Parse(json.RawMessage(tricky))
	if err != nil {
		t.Fatalf("Parse tricky: %v", err)
	}
	sess.Record(s1)
	s2, _ := Parse(json.RawMessage(tricky))
	diff := sess.Record(s2)
	if diff.HasChanges {
		t.Fatalf("expected no changes on identical tricky tree, got %+v", diff)
	}
	seen := map[string]bool{}
	for _, n := range s2.Nodes {
		if seen[n.Ref] {
			t.Fatalf("duplicate ref %s assigned within single snapshot", n.Ref)
		}
		seen[n.Ref] = true
	}

	// 2. Session.Reset must NEVER recycle prior @eN refs.
	oldMax := len(s1.Nodes)
	sess.Reset()
	if sess.HasActiveRef("@e1") {
		t.Fatal("HasActiveRef must be false after Reset")
	}
	s3, _ := Parse(json.RawMessage(tricky))
	sess.Record(s3)
	for _, n := range s3.Nodes {
		if n.Ref == "@e1" || n.Ref == "@e2" || n.Ref == "@e3" {
			t.Fatalf("ref %s recycled after Reset (oldMax=%d)", n.Ref, oldMax)
		}
	}

	// 3. Session.Record(nil) must not panic.
	if got := sess.Record(nil); got != nil {
		t.Fatalf("Record(nil) = %+v, want nil", got)
	}

	// 4. Flat nodes cycle must not silently drop nodes or recurse infinitely.
	cyclic := `{"nodes": [
      {"ref": "n1", "parent": "n2", "role": "group", "frame": {"x": 0, "y": 0, "width": 100, "height": 100}},
      {"ref": "n2", "parent": "n1", "role": "group", "frame": {"x": 0, "y": 0, "width": 100, "height": 100}},
      {"ref": "n3", "parent": "n1", "role": "button", "label": "OK", "frame": {"x": 0, "y": 0, "width": 50, "height": 30}}
    ]}`
	sc, err := Parse(json.RawMessage(cyclic))
	if err != nil || len(sc.Nodes) != 3 {
		t.Fatalf("cyclic flat parse: err=%v nodes=%d", err, len(sc.Nodes))
	}

	// 5. Redacted fields must not match :has-text("redacted") or [value*="red"].
	snap, _ := Parse(json.RawMessage(sampleIOSNestedTree))
	for _, sel := range []string{`input:has-text("redacted")`, `text*="red"`, `[value*="red"]`} {
		m, err := snap.Find(Query{Selector: sel})
		if err != nil {
			t.Fatalf("Find(%q): %v", sel, err)
		}
		if len(m) != 0 {
			t.Fatalf("selector %q matched redacted placeholder: %+v", sel, m)
		}
	}

	// 6. Empty shorthands, invalid bools, unknown attrs, unsupported combinators must error.
	for _, bad := range []string{
		`text=""`, `text=`, `text*=""`, `id=""`, `role=`, `@`,
		`button:text("")`, `button:has-text("")`,
		`[enabled=yes]`, `[bogus=1]`, `[=foo]`, `alert > button`, `button.primary`,
	} {
		if _, err := ParseSelector(bad); err == nil {
			t.Fatalf("expected ParseSelector(%q) to fail, but succeeded", bad)
		}
	}

	// 7. Quoted values containing '*=' or escaped trailing backslash must parse cleanly.
	sel, err := ParseSelector(`role="button"[label="a*=b"]`)
	if err != nil || sel == nil {
		t.Fatalf("ParseSelector quoted *= failed: %v", err)
	}
	selEsc, err := ParseSelector(`button:has-text("C:\\")`)
	if err != nil || selEsc.Parts[0].textContains != `C:\` {
		t.Fatalf("ParseSelector escaped backslash failed: err=%v parts=%+v", err, selEsc)
	}
}
