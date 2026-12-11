// Package uitree normalizes iOS guest accessibility trees (vphoned ui.tree)
// into a DOM-like semantic element tree with stable refs, Playwright/CSS-style
// selectors, compact text snapshots, and incremental structural diffs so AI
// agents and CLI tests can inspect and drive the VM without screenshots.
package uitree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
)

// Rect is a logical bounding box in guest display coordinates.
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Center returns the midpoint of the rectangle for tap targeting.
func (r Rect) Center() (float64, float64) {
	return r.X + r.Width/2, r.Y + r.Height/2
}

// Empty reports whether the rectangle has non-positive area.
func (r Rect) Empty() bool {
	return r.Width <= 0 || r.Height <= 0
}

// Point represents a 2D coordinate.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Node is a normalized UI element in the semantic element tree.
type Node struct {
	Ref         string   `json:"ref"`
	Parent      string   `json:"parent,omitempty"`
	Depth       int      `json:"depth"`
	Role        string   `json:"role"`
	RawRole     string   `json:"raw_role,omitempty"`
	ID          string   `json:"id,omitempty"`
	Label       string   `json:"label,omitempty"`
	Title       string   `json:"title,omitempty"`
	Value       string   `json:"value,omitempty"`
	Redacted    bool     `json:"redacted,omitempty"`
	Bounds      Rect     `json:"bounds"`
	Center      Point    `json:"center"`
	Enabled     bool     `json:"enabled"`
	Visible     bool     `json:"visible"`
	Focused     bool     `json:"focused,omitempty"`
	Selected    bool     `json:"selected,omitempty"`
	Interactive bool     `json:"interactive"`
	Actions     []string `json:"actions,omitempty"`
	Children    []*Node  `json:"-"`

	// stableKey tracks object identity across snapshots in the same epoch.
	stableKey string
	parentPtr *Node
}

// DisplayText returns the primary human-readable text for the node.
func (n *Node) DisplayText() string {
	if n.Label != "" {
		return n.Label
	}
	if n.Title != "" {
		return n.Title
	}
	if !n.Redacted && n.Value != "" {
		return n.Value
	}
	return ""
}

// Snapshot is a normalized capture of the guest UI tree.
type Snapshot struct {
	Epoch         string  `json:"epoch,omitempty"`
	Cursor        string  `json:"cursor,omitempty"`
	ForegroundApp string  `json:"foreground_app,omitempty"`
	DisplayWidth  float64 `json:"display_width,omitempty"`
	DisplayHeight float64 `json:"display_height,omitempty"`
	Roots         []*Node `json:"-"`
	Nodes         []*Node `json:"nodes"`
	Truncated     bool    `json:"truncated,omitempty"`
	byRef         map[string]*Node
}

// ByRef looks up a node by its ref (e.g. "@e4" or "e4").
func (s *Snapshot) ByRef(ref string) (*Node, bool) {
	if s == nil || s.byRef == nil {
		return nil, false
	}
	r := normalizeRef(ref)
	n, ok := s.byRef[r]
	return n, ok
}

func normalizeRef(ref string) string {
	r := strings.TrimSpace(ref)
	if r == "" {
		return ""
	}
	if !strings.HasPrefix(r, "@") {
		r = "@" + r
	}
	return r
}

// Parse normalizes raw JSON returned by vphoned ui.tree (or compatible AX tree
// formats) into a Snapshot. It supports nested tree objects, flat node arrays
// with parent pointers (with cycle detection), and wrapper envelopes ({tree},
// {root}, {nodes}, {elements}).
func Parse(raw json.RawMessage) (*Snapshot, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, errors.New("empty ui tree payload")
	}
	var top any
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("parse ui tree json: %w", err)
	}

	snap := &Snapshot{byRef: map[string]*Node{}}
	switch v := top.(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				n := parseNestedNode(m, nil, 0)
				snap.Roots = append(snap.Roots, n)
			}
		}
	case map[string]any:
		snap.ForegroundApp = firstString(v, "foreground_app", "bundle_id", "app", "bundleId", "application")
		if disp, ok := v["display"].(map[string]any); ok {
			snap.DisplayWidth = firstFloat(disp, "width", "w")
			snap.DisplayHeight = firstFloat(disp, "height", "h")
		}
		if arr, ok := v["nodes"].([]any); ok {
			if isFlatNodeList(arr) {
				parseFlatNodes(snap, arr)
			} else {
				for _, item := range arr {
					if m, ok := item.(map[string]any); ok {
						snap.Roots = append(snap.Roots, parseNestedNode(m, nil, 0))
					}
				}
			}
		} else if rootObj, ok := v["tree"].(map[string]any); ok {
			snap.Roots = append(snap.Roots, parseNestedNode(rootObj, nil, 0))
		} else if rootArr, ok := v["tree"].([]any); ok {
			for _, item := range rootArr {
				if m, ok := item.(map[string]any); ok {
					snap.Roots = append(snap.Roots, parseNestedNode(m, nil, 0))
				}
			}
		} else if rootObj, ok := v["root"].(map[string]any); ok {
			snap.Roots = append(snap.Roots, parseNestedNode(rootObj, nil, 0))
		} else if elems, ok := v["elements"].([]any); ok {
			for _, item := range elems {
				if m, ok := item.(map[string]any); ok {
					snap.Roots = append(snap.Roots, parseNestedNode(m, nil, 0))
				}
			}
		} else if looksLikeNode(v) {
			snap.Roots = append(snap.Roots, parseNestedNode(v, nil, 0))
		} else {
			return nil, errors.New("unrecognized ui tree JSON structure")
		}
	default:
		return nil, errors.New("ui tree root must be a JSON object or array")
	}

	// Flatten depth-first and compute collision-free length-prefixed stable keys.
	visited := map[*Node]bool{}
	var walk func(n *Node, parentKey string, siblingIdx map[string]int)
	walk = func(n *Node, parentKey string, siblingIdx map[string]int) {
		if n == nil || visited[n] {
			return
		}
		visited[n] = true
		baseSig := nodeSignatureHash(n)
		occ := siblingIdx[baseSig]
		siblingIdx[baseSig] = occ + 1
		n.stableKey = deriveStableKey(parentKey, baseSig, occ)
		snap.Nodes = append(snap.Nodes, n)
		childIdx := map[string]int{}
		for _, ch := range n.Children {
			if visited[ch] {
				continue
			}
			ch.parentPtr = n
			ch.Depth = n.Depth + 1
			walk(ch, n.stableKey, childIdx)
		}
	}
	rootIdx := map[string]int{}
	for _, r := range snap.Roots {
		r.Depth = 0
		walk(r, "", rootIdx)
	}

	// Assign default sequential @e1..@eN refs if not already mapped by a Session.
	usedRefs := map[string]bool{}
	nextSeq := 1
	for _, n := range snap.Nodes {
		if n.Ref != "" {
			r := normalizeRef(n.Ref)
			if !usedRefs[r] {
				n.Ref = r
				usedRefs[r] = true
				continue
			}
		}
		for {
			cand := fmt.Sprintf("@e%d", nextSeq)
			nextSeq++
			if !usedRefs[cand] {
				n.Ref = cand
				usedRefs[cand] = true
				break
			}
		}
	}
	for _, n := range snap.Nodes {
		if n.parentPtr != nil {
			n.Parent = n.parentPtr.Ref
		} else {
			n.Parent = ""
		}
		snap.byRef[n.Ref] = n
	}

	// Infer display dimensions from the first root window if missing.
	if snap.DisplayWidth == 0 && len(snap.Roots) > 0 && !snap.Roots[0].Bounds.Empty() {
		snap.DisplayWidth = snap.Roots[0].Bounds.Width
		snap.DisplayHeight = snap.Roots[0].Bounds.Height
	}
	return snap, nil
}

func isFlatNodeList(arr []any) bool {
	if len(arr) == 0 {
		return true
	}
	sawFlatMarker := false
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return false
		}
		for _, childKey := range []string{"children", "subviews", "elements"} {
			if _, hasNested := m[childKey]; hasNested {
				return false
			}
		}
		for _, flatKey := range []string{"ref", "node_id", "parent", "parent_ref"} {
			if _, ok := m[flatKey]; ok {
				sawFlatMarker = true
			}
		}
	}
	return sawFlatMarker
}

func parseFlatNodes(snap *Snapshot, arr []any) {
	byOrigRef := make(map[string]*Node, len(arr)*2)
	ordered := make([]*Node, 0, len(arr))
	parentRefs := make([]string, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		n := parseNodeFields(m)
		origRef := firstString(m, "ref", "node_id")
		if origRef != "" {
			n.Ref = normalizeRef(origRef)
			if _, exists := byOrigRef[origRef]; !exists {
				byOrigRef[origRef] = n
			}
			if _, exists := byOrigRef[n.Ref]; !exists {
				byOrigRef[n.Ref] = n
			}
		}
		ordered = append(ordered, n)
		parentRefs = append(parentRefs, firstString(m, "parent", "parent_ref"))
	}

	// Link children while breaking both direct and multi-node cycles cleanly.
	createsCycle := func(child, candidateParent *Node) bool {
		for cur := candidateParent; cur != nil; cur = cur.parentPtr {
			if cur == child {
				return true
			}
		}
		return false
	}

	for i, n := range ordered {
		pRef := parentRefs[i]
		var parent *Node
		if pRef != "" {
			if p, ok := byOrigRef[pRef]; ok {
				parent = p
			} else if p, ok := byOrigRef[normalizeRef(pRef)]; ok {
				parent = p
			}
		}
		if parent != nil && !createsCycle(n, parent) {
			n.parentPtr = parent
			parent.Children = append(parent.Children, n)
		} else {
			snap.Roots = append(snap.Roots, n)
		}
	}
}

func looksLikeNode(m map[string]any) bool {
	for _, k := range []string{"role", "type", "class", "elementType", "label", "title", "identifier", "id", "frame", "bounds", "children", "subviews"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func parseNestedNode(m map[string]any, parent *Node, depth int) *Node {
	n := parseNodeFields(m)
	n.parentPtr = parent
	n.Depth = depth
	for _, childKey := range []string{"children", "elements", "subviews", "nodes"} {
		if arr, ok := m[childKey].([]any); ok {
			for _, rawChild := range arr {
				if cm, ok := rawChild.(map[string]any); ok {
					n.Children = append(n.Children, parseNestedNode(cm, n, depth+1))
				}
			}
			break
		}
	}
	return n
}

func parseNodeFields(m map[string]any) *Node {
	rawRole := firstString(m, "role", "type", "elementType", "class", "ax_role")
	role := normalizeRole(rawRole)
	id := firstString(m, "identifier", "accessibilityIdentifier", "accessibility_id", "id", "resource_id", "name_id")
	label := firstString(m, "label", "accessibilityLabel", "text", "name")
	title := firstString(m, "title")
	if label == "" && title != "" {
		label = title
	}
	val := firstString(m, "value", "accessibilityValue")

	bounds := parseRect(m)
	cx, cy := bounds.Center()

	enabled := true
	if b, ok := lookupBool(m, "enabled", "isEnabled", "is_enabled"); ok {
		enabled = b
	}
	visible := !bounds.Empty()
	if b, ok := lookupBool(m, "visible", "isVisible", "is_visible", "hittable", "isHittable"); ok {
		visible = b
	}
	if hidden, ok := lookupBool(m, "hidden", "isHidden", "is_hidden"); ok && hidden {
		visible = false
	}
	focused, _ := lookupBool(m, "focused", "hasFocus", "isFocused", "is_focused")
	selected, _ := lookupBool(m, "selected", "isSelected", "is_selected")

	if states, ok := m["states"].([]any); ok {
		for _, s := range states {
			st := strings.ToLower(strings.TrimSpace(fmt.Sprint(s)))
			switch st {
			case "enabled":
				enabled = true
			case "disabled":
				enabled = false
			case "visible":
				visible = true
			case "hidden", "invisible":
				visible = false
			case "focused":
				focused = true
			case "selected":
				selected = true
			}
		}
	}
	// Elements with non-positive area cannot be visually rendered or tapped.
	if bounds.Empty() {
		visible = false
	}

	// Redact sensitive values (password / secure text fields).
	redacted, _ := lookupBool(m, "redacted", "secure", "isSecure", "sensitive")
	if role == "securetextfield" {
		redacted = true
	}
	if redacted && val != "" {
		val = "[redacted]"
	}

	var actions []string
	if rawActs, ok := m["actions"].([]any); ok {
		for _, a := range rawActs {
			if s := strings.TrimSpace(fmt.Sprint(a)); s != "" {
				actions = append(actions, s)
			}
		}
	}
	interactive := isInteractiveRole(role) || len(actions) > 0
	if len(actions) == 0 && interactive && enabled {
		actions = defaultActionsForRole(role)
	}

	return &Node{
		Role:        role,
		RawRole:     rawRole,
		ID:          id,
		Label:       label,
		Title:       title,
		Value:       val,
		Redacted:    redacted,
		Bounds:      bounds,
		Center:      Point{X: round1(cx), Y: round1(cy)},
		Enabled:     enabled,
		Visible:     visible,
		Focused:     focused,
		Selected:    selected,
		Interactive: interactive,
		Actions:     actions,
	}
}

func normalizeRole(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "element"
	}
	for _, prefix := range []string{"XCUIElementType", "UIA", "AX", "UI"} {
		if strings.HasPrefix(s, prefix) && len(s) > len(prefix) {
			s = s[len(prefix):]
			break
		}
	}
	s = strings.ToLower(s)
	switch s {
	case "statictext", "label":
		return "text"
	case "navigationbar":
		return "navbar"
	case "tabbar":
		return "tabbar"
	case "tableview", "table":
		return "table"
	case "collectionview":
		return "collection"
	case "toggle":
		return "switch"
	default:
		return s
	}
}

func isInteractiveRole(role string) bool {
	switch role {
	case "button", "link", "textfield", "securetextfield", "searchfield", "textview",
		"switch", "slider", "stepper", "cell", "tab", "segmentedcontrol", "picker",
		"menuitem", "checkbox", "radio", "icon":
		return true
	default:
		return false
	}
}

func defaultActionsForRole(role string) []string {
	switch role {
	case "textfield", "securetextfield", "searchfield", "textview":
		return []string{"tap", "type"}
	case "scrollview", "table", "collection":
		return []string{"scroll"}
	default:
		return []string{"tap"}
	}
}

func parseRect(m map[string]any) Rect {
	for _, key := range []string{"bounds", "frame", "rect"} {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case map[string]any:
			r := Rect{
				X:      firstFloat(v, "x", "left"),
				Y:      firstFloat(v, "y", "top"),
				Width:  firstFloat(v, "width", "w"),
				Height: firstFloat(v, "height", "h"),
			}
			if orig, ok := v["origin"].(map[string]any); ok {
				r.X = firstFloat(orig, "x")
				r.Y = firstFloat(orig, "y")
			}
			if sz, ok := v["size"].(map[string]any); ok {
				r.Width = firstFloat(sz, "width", "w")
				r.Height = firstFloat(sz, "height", "h")
			}
			return r
		case []any:
			if len(v) == 4 {
				return Rect{
					X:      toFloat(v[0]),
					Y:      toFloat(v[1]),
					Width:  toFloat(v[2]),
					Height: toFloat(v[3]),
				}
			}
		}
	}
	return Rect{
		X:      firstFloat(m, "x"),
		Y:      firstFloat(m, "y"),
		Width:  firstFloat(m, "width", "w"),
		Height: firstFloat(m, "height", "h"),
	}
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch s := v.(type) {
			case string:
				if t := strings.TrimSpace(s); t != "" {
					return t
				}
			case float64:
				return fmt.Sprintf("%g", s)
			case bool:
				if s {
					return "true"
				}
				return "false"
			}
		}
	}
	return ""
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return toFloat(v)
		}
	}
	return 0
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func lookupBool(m map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if b, ok := v.(bool); ok {
				return b, true
			}
		}
	}
	return false, false
}

// nodeSignatureHash hashes node identity fields with explicit length prefixes
// so arbitrary characters ('/', '#', ':') in labels/IDs can never collide.
func nodeSignatureHash(n *Node) string {
	h := sha256.New()
	writeLP := func(tag, val string) {
		fmt.Fprintf(h, "%s:%d:%s;", tag, len(val), val)
	}
	writeLP("r", n.Role)
	if n.ID != "" {
		writeLP("i", n.ID)
	} else if n.Label != "" {
		writeLP("l", n.Label)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func deriveStableKey(parentKey, sig string, occ int) string {
	h := sha256.New()
	fmt.Fprintf(h, "p:%d:%s;s:%d:%s;o:%d", len(parentKey), parentKey, len(sig), sig, occ)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func round1(f float64) float64 {
	return math.Round(f*10) / 10
}

// FormatOptions controls how FilterNodes and FormatDOM render a Snapshot.
type FormatOptions struct {
	MaxDepth        int
	MaxNodes        int
	InteractiveOnly bool
	VisibleOnly     bool
}

// FilterNodes returns the subset of snap.Nodes matching opts and whether
// truncation occurred.
func FilterNodes(snap *Snapshot, opts FormatOptions) ([]*Node, bool) {
	if snap == nil {
		return nil, false
	}
	out := make([]*Node, 0, len(snap.Nodes))
	truncated := false
	for _, n := range snap.Nodes {
		if opts.MaxDepth > 0 && n.Depth >= opts.MaxDepth {
			continue
		}
		if opts.VisibleOnly && (!n.Visible || n.Bounds.Empty()) {
			continue
		}
		if opts.InteractiveOnly && !n.Interactive {
			continue
		}
		if opts.MaxNodes > 0 && len(out) >= opts.MaxNodes {
			truncated = true
			break
		}
		out = append(out, n)
	}
	return out, truncated
}

// FormatDOM renders the snapshot as a compact, token-efficient indented DOM-like
// tree string with @eN refs, roles, text, IDs, bounds, and state flags.
func FormatDOM(snap *Snapshot, opts FormatOptions) (string, int, bool) {
	if snap == nil {
		return "", 0, false
	}
	filtered, truncated := FilterNodes(snap, opts)
	return FormatNodes(snap, filtered, truncated), len(filtered), truncated
}

// FormatNodes renders a pre-filtered slice of nodes as indented DOM text.
func FormatNodes(snap *Snapshot, nodes []*Node, truncated bool) string {
	if snap == nil {
		return ""
	}
	var b strings.Builder
	header := "# ui-tree"
	if snap.ForegroundApp != "" {
		header += " app=" + snap.ForegroundApp
	}
	if snap.Cursor != "" {
		header += " cursor=" + snap.Cursor
	}
	if snap.DisplayWidth > 0 && snap.DisplayHeight > 0 {
		header += fmt.Sprintf(" screen=%.0fx%.0f", snap.DisplayWidth, snap.DisplayHeight)
	}
	b.WriteString(header)
	b.WriteByte('\n')

	for _, n := range nodes {
		indent := strings.Repeat("  ", n.Depth)
		fmt.Fprintf(&b, "%s%s [%s]", indent, n.Ref, n.Role)
		if txt := n.Label; txt != "" {
			fmt.Fprintf(&b, " %q", truncateRunes(txt, 80))
		} else if n.Title != "" {
			fmt.Fprintf(&b, " %q", truncateRunes(n.Title, 80))
		}
		if n.ID != "" {
			fmt.Fprintf(&b, " id=%q", n.ID)
		}
		if n.Value != "" && n.Value != n.Label {
			fmt.Fprintf(&b, " val=%q", truncateRunes(n.Value, 60))
		}
		if !n.Bounds.Empty() {
			fmt.Fprintf(&b, " (%.0f,%.0f %.0fx%.0f)", n.Bounds.X, n.Bounds.Y, n.Bounds.Width, n.Bounds.Height)
		}
		var flags []string
		if !n.Enabled {
			flags = append(flags, "disabled")
		}
		if !n.Visible {
			flags = append(flags, "hidden")
		}
		if n.Focused {
			flags = append(flags, "focused")
		}
		if n.Selected {
			flags = append(flags, "selected")
		}
		if len(flags) > 0 {
			fmt.Fprintf(&b, " [%s]", strings.Join(flags, ","))
		}
		b.WriteByte('\n')
	}
	if truncated {
		b.WriteString("... (truncated)\n")
	}
	return b.String()
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// NodeChange describes a field-level mutation on an existing element.
type NodeChange struct {
	Ref     string         `json:"ref"`
	Role    string         `json:"role"`
	ID      string         `json:"id,omitempty"`
	Label   string         `json:"label,omitempty"`
	Changes map[string]any `json:"changes"`
}

// Diff summarizes incremental changes between two UI snapshots.
type Diff struct {
	Epoch             string       `json:"epoch"`
	FromCursor        string       `json:"from_cursor,omitempty"`
	ToCursor          string       `json:"to_cursor"`
	ForegroundChanged bool         `json:"foreground_changed,omitempty"`
	ForegroundApp     string       `json:"foreground_app,omitempty"`
	Added             []*Node      `json:"added,omitempty"`
	Removed           []*Node      `json:"removed,omitempty"`
	Updated           []NodeChange `json:"updated,omitempty"`
	HasChanges        bool         `json:"has_changes"`
}

// Session tracks stable semantic refs, cursor progression, and incremental
// diffs across consecutive UI snapshots for an endpoint.
type Session struct {
	mu           sync.Mutex
	epochSeq     uint64
	cursorSeq    uint64
	nextRefID    uint64 // monotonically increasing across epochs so refs never collide after Reset
	activeByKey  map[string]string
	lastSnapshot *Snapshot
}

// NewSession creates a fresh semantic ref tracking session.
func NewSession() *Session {
	return &Session{
		epochSeq:    1,
		activeByKey: map[string]string{},
	}
}

// Reset starts a new epoch (e.g. after VM reboot or snapshot rollback),
// invalidating all prior refs without recycling ref numbers so stale clicks
// can never misdirect onto new elements.
func (s *Session) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epochSeq++
	s.cursorSeq = 0
	// Intentionally do NOT reset nextRefID so previously issued @eN refs can never be reissued.
	s.activeByKey = map[string]string{}
	s.lastSnapshot = nil
}

// HasActiveRef reports whether ref was issued in the current epoch and exists
// in the last committed snapshot.
func (s *Session) HasActiveRef(ref string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSnapshot == nil {
		return false
	}
	_, ok := s.lastSnapshot.ByRef(ref)
	return ok
}

// Project assigns currently known stable refs onto snap WITHOUT advancing the
// cursor, mutating activeByKey, or overwriting lastSnapshot. Used by read-only
// probes (wait_for polling, assert, live ref re-verification) so transient
// frames never clobber diff baselines or evict live refs.
func (s *Session) Project(snap *Snapshot) {
	if snap == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap.Epoch = fmt.Sprintf("ep%d", s.epochSeq)
	if s.cursorSeq > 0 {
		snap.Cursor = fmt.Sprintf("c%d", s.cursorSeq)
	}
	usedRefs := make(map[string]bool, len(snap.Nodes))
	snap.byRef = make(map[string]*Node, len(snap.Nodes))
	tempSeq := s.nextRefID
	for _, n := range snap.Nodes {
		if existingRef, ok := s.activeByKey[n.stableKey]; ok && !usedRefs[existingRef] {
			n.Ref = existingRef
		} else {
			tempSeq++
			n.Ref = fmt.Sprintf("@e%d", tempSeq)
		}
		usedRefs[n.Ref] = true
		snap.byRef[n.Ref] = n
	}
	for _, n := range snap.Nodes {
		if n.parentPtr != nil {
			n.Parent = n.parentPtr.Ref
		} else {
			n.Parent = ""
		}
	}
}

// Record assigns stable @eN refs to snap, commits the cursor/baseline, and
// returns the incremental Diff relative to the prior committed snapshot.
func (s *Session) Record(snap *Snapshot) *Diff {
	if snap == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.cursorSeq++
	epoch := fmt.Sprintf("ep%d", s.epochSeq)
	cursor := fmt.Sprintf("c%d", s.cursorSeq)
	snap.Epoch = epoch
	snap.Cursor = cursor

	// Assign stable refs: surviving stableKeys keep their exact ref; destroyed
	// keys are retired and never reused; duplicate keys within a snapshot never
	// receive the same ref.
	nextActive := make(map[string]string, len(snap.Nodes))
	usedRefs := make(map[string]bool, len(snap.Nodes))
	snap.byRef = make(map[string]*Node, len(snap.Nodes))
	for _, n := range snap.Nodes {
		if existingRef, ok := s.activeByKey[n.stableKey]; ok && !usedRefs[existingRef] {
			n.Ref = existingRef
		} else {
			s.nextRefID++
			n.Ref = fmt.Sprintf("@e%d", s.nextRefID)
		}
		usedRefs[n.Ref] = true
		if _, exists := nextActive[n.stableKey]; !exists {
			nextActive[n.stableKey] = n.Ref
		}
		snap.byRef[n.Ref] = n
	}
	for _, n := range snap.Nodes {
		if n.parentPtr != nil {
			n.Parent = n.parentPtr.Ref
		} else {
			n.Parent = ""
		}
	}

	diff := computeDiff(s.lastSnapshot, snap)
	s.activeByKey = nextActive
	s.lastSnapshot = snap
	return diff
}

// LastSnapshot returns the most recent recorded snapshot, if any.
func (s *Session) LastSnapshot() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastSnapshot
}

func computeDiff(before, after *Snapshot) *Diff {
	d := &Diff{
		Epoch:         after.Epoch,
		ToCursor:      after.Cursor,
		ForegroundApp: after.ForegroundApp,
	}
	if before == nil {
		d.Added = append(d.Added, after.Nodes...)
		d.HasChanges = len(d.Added) > 0
		return d
	}
	d.FromCursor = before.Cursor
	if before.ForegroundApp != after.ForegroundApp {
		d.ForegroundChanged = true
	}

	for _, n := range after.Nodes {
		prev, existed := before.byRef[n.Ref]
		if !existed {
			d.Added = append(d.Added, n)
			continue
		}
		changes := map[string]any{}
		if prev.Label != n.Label {
			changes["label"] = map[string]string{"from": prev.Label, "to": n.Label}
		}
		if prev.Value != n.Value {
			changes["value"] = map[string]string{"from": prev.Value, "to": n.Value}
		}
		if prev.Enabled != n.Enabled {
			changes["enabled"] = map[string]bool{"from": prev.Enabled, "to": n.Enabled}
		}
		if prev.Visible != n.Visible {
			changes["visible"] = map[string]bool{"from": prev.Visible, "to": n.Visible}
		}
		if prev.Focused != n.Focused {
			changes["focused"] = map[string]bool{"from": prev.Focused, "to": n.Focused}
		}
		if prev.Selected != n.Selected {
			changes["selected"] = map[string]bool{"from": prev.Selected, "to": n.Selected}
		}
		if math.Abs(prev.Bounds.X-n.Bounds.X) > 1 || math.Abs(prev.Bounds.Y-n.Bounds.Y) > 1 ||
			math.Abs(prev.Bounds.Width-n.Bounds.Width) > 1 || math.Abs(prev.Bounds.Height-n.Bounds.Height) > 1 {
			changes["bounds"] = map[string]Rect{"from": prev.Bounds, "to": n.Bounds}
		}
		if len(changes) > 0 {
			d.Updated = append(d.Updated, NodeChange{
				Ref:     n.Ref,
				Role:    n.Role,
				ID:      n.ID,
				Label:   n.Label,
				Changes: changes,
			})
		}
	}

	for _, prev := range before.Nodes {
		if _, stillThere := after.byRef[prev.Ref]; !stillThere {
			d.Removed = append(d.Removed, prev)
		}
	}

	d.HasChanges = d.ForegroundChanged || len(d.Added) > 0 || len(d.Removed) > 0 || len(d.Updated) > 0
	return d
}
