package uitree

import (
	"fmt"
	"strings"
)

// Query filters nodes in a Snapshot using a Playwright/CSS-style selector
// and/or structured fields.
type Query struct {
	Selector        string `json:"selector,omitempty"`
	Role            string `json:"role,omitempty"`
	ID              string `json:"id,omitempty"`
	Text            string `json:"text,omitempty"`
	TextContains    string `json:"text_contains,omitempty"`
	Value           string `json:"value,omitempty"`
	Enabled         *bool  `json:"enabled,omitempty"`
	Visible         *bool  `json:"visible,omitempty"`
	InteractiveOnly bool   `json:"interactive_only,omitempty"`
	Limit           int    `json:"limit,omitempty"`
}

// Selector is a parsed chain of descendant compound selectors (e.g.
// `alert button:has-text("允许")` or `#login_btn[enabled=true]`).
type Selector struct {
	Raw   string
	Parts []compoundSelector
}

type compoundSelector struct {
	ref             string
	role            string
	id              string
	hasTextExact    bool
	textExact       string
	hasTextContains bool
	textContains    string
	attrs           []attrFilter
}

type attrFilter struct {
	key      string
	op       string // "=" or "*="
	val      string
	hasValue bool
	boolVal  bool
	isBool   bool
}

// ParseSelector parses a CSS/Playwright-like selector string.
// Supported forms:
//   - @e4                                (direct ref)
//   - #login_btn                         (accessibility identifier)
//   - button, textfield, input, text, *  (role / alias)
//   - role=button / role="button"        (Playwright role shorthand)
//   - text="登录" / text*="登录"          (Playwright text shorthand)
//   - button:has-text("设置")             (contains text)
//   - button:text("设置")                 (exact text)
//   - [id="ok"][enabled=true][label*="允"] (attribute predicates)
//   - alert button:has-text("允许")       (descendant combinator)
func ParseSelector(raw string) (*Selector, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("empty selector")
	}
	tokens, err := splitDescendantTokens(s)
	if err != nil {
		return nil, err
	}
	parts := make([]compoundSelector, 0, len(tokens))
	for _, tok := range tokens {
		cs, err := parseCompound(tok)
		if err != nil {
			return nil, fmt.Errorf("invalid selector %q: %w", raw, err)
		}
		parts = append(parts, cs)
	}
	return &Selector{Raw: s, Parts: parts}, nil
}

// splitDescendantTokens splits on whitespace outside quotes, brackets, and parens,
// properly handling backslash escapes (including trailing \\").
func splitDescendantTokens(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	bracketDepth := 0
	parenDepth := 0

	for _, r := range s {
		if quote != 0 {
			cur.WriteRune(r)
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == quote {
				quote = 0
			}
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
			cur.WriteRune(r)
		case '[':
			bracketDepth++
			cur.WriteRune(r)
		case ']':
			if bracketDepth == 0 {
				return nil, fmt.Errorf("unmatched ']' in selector %q", s)
			}
			bracketDepth--
			cur.WriteRune(r)
		case '(':
			parenDepth++
			cur.WriteRune(r)
		case ')':
			if parenDepth == 0 {
				return nil, fmt.Errorf("unmatched ')' in selector %q", s)
			}
			parenDepth--
			cur.WriteRune(r)
		case ' ', '\t', '\n', '\r':
			if bracketDepth == 0 && parenDepth == 0 {
				if cur.Len() > 0 {
					out = append(out, cur.String())
					cur.Reset()
				}
			} else {
				cur.WriteRune(r)
			}
		default:
			cur.WriteRune(r)
		}
	}
	if quote != 0 || bracketDepth != 0 || parenDepth != 0 {
		return nil, fmt.Errorf("unterminated delimiter in selector %q", s)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty selector")
	}
	return out, nil
}

func scanQuotedOrBare(tok string, start int) (string, int, error) {
	n := len(tok)
	if start >= n {
		return "", start, nil
	}
	if tok[start] == '"' || tok[start] == '\'' {
		quote := tok[start]
		escaped := false
		for i := start + 1; i < n; i++ {
			c := tok[i]
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				return unquote(tok[start : i+1]), i + 1, nil
			}
		}
		return "", start, fmt.Errorf("unclosed quote")
	}
	i := start
	for i < n && tok[i] != '#' && tok[i] != '[' && tok[i] != ':' {
		i++
	}
	return tok[start:i], i, nil
}

func isValidIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func parseCompound(tok string) (compoundSelector, error) {
	var cs compoundSelector
	i := 0
	n := len(tok)

	// Reject unsupported standalone CSS combinators early.
	if tok == ">" || tok == "+" || tok == "~" || tok == "," {
		return cs, fmt.Errorf("unsupported CSS combinator %q", tok)
	}

	switch {
	case strings.HasPrefix(tok, "@"):
		i = 1
		refStart := i
		for i < n && tok[i] != '#' && tok[i] != '[' && tok[i] != ':' {
			i++
		}
		if i == refStart {
			return cs, fmt.Errorf("empty ref after '@'")
		}
		cs.ref = normalizeRef(tok[refStart:i])

	case strings.HasPrefix(tok, "text*="):
		val, next, err := scanQuotedOrBare(tok, len("text*="))
		if err != nil {
			return cs, err
		}
		if val == "" {
			return cs, fmt.Errorf("text*= requires non-empty value")
		}
		cs.hasTextContains = true
		cs.textContains = val
		i = next

	case strings.HasPrefix(tok, "text="):
		val, next, err := scanQuotedOrBare(tok, len("text="))
		if err != nil {
			return cs, err
		}
		if val == "" {
			return cs, fmt.Errorf("text= requires non-empty value")
		}
		cs.hasTextExact = true
		cs.textExact = val
		i = next

	case strings.HasPrefix(tok, "id="):
		val, next, err := scanQuotedOrBare(tok, len("id="))
		if err != nil {
			return cs, err
		}
		if val == "" {
			return cs, fmt.Errorf("id= requires non-empty value")
		}
		cs.id = val
		i = next

	case strings.HasPrefix(tok, "role="):
		val, next, err := scanQuotedOrBare(tok, len("role="))
		if err != nil {
			return cs, err
		}
		if !isValidIdentifier(val) {
			return cs, fmt.Errorf("invalid role %q", val)
		}
		cs.role = normalizeRole(val)
		i = next

	default:
		// Optional leading role/tag or '*'.
		start := i
		for i < n && tok[i] != '#' && tok[i] != '[' && tok[i] != ':' {
			i++
		}
		if i > start {
			tag := strings.TrimSpace(tok[start:i])
			if tag != "*" {
				if !isValidIdentifier(tag) {
					return cs, fmt.Errorf("unsupported selector token %q", tag)
				}
				cs.role = normalizeRole(tag)
			}
		}
	}

	for i < n {
		switch tok[i] {
		case '#':
			i++
			idStart := i
			for i < n && tok[i] != '#' && tok[i] != '[' && tok[i] != ':' {
				i++
			}
			if i == idStart {
				return cs, fmt.Errorf("empty id after '#'")
			}
			cs.id = tok[idStart:i]

		case '[':
			end := findClosing(tok, i, '[', ']')
			if end < 0 {
				return cs, fmt.Errorf("unclosed '['")
			}
			body := strings.TrimSpace(tok[i+1 : end])
			af, err := parseAttr(body)
			if err != nil {
				return cs, err
			}
			cs.attrs = append(cs.attrs, af)
			i = end + 1

		case ':':
			i++
			pStart := i
			for i < n && tok[i] != '(' && tok[i] != '[' && tok[i] != '#' && tok[i] != ':' {
				i++
			}
			pseudo := strings.ToLower(strings.TrimSpace(tok[pStart:i]))
			if i < n && tok[i] == '(' {
				end := findClosing(tok, i, '(', ')')
				if end < 0 {
					return cs, fmt.Errorf("unclosed '(' in :%s", pseudo)
				}
				arg := unquote(strings.TrimSpace(tok[i+1 : end]))
				if arg == "" {
					return cs, fmt.Errorf(":%s() requires non-empty argument", pseudo)
				}
				switch pseudo {
				case "has-text", "contains":
					cs.hasTextContains = true
					cs.textContains = arg
				case "text", "text-is":
					cs.hasTextExact = true
					cs.textExact = arg
				default:
					return cs, fmt.Errorf("unsupported pseudo-selector :%s", pseudo)
				}
				i = end + 1
			} else {
				switch pseudo {
				case "enabled":
					cs.attrs = append(cs.attrs, attrFilter{key: "enabled", op: "=", hasValue: true, isBool: true, boolVal: true})
				case "disabled":
					cs.attrs = append(cs.attrs, attrFilter{key: "enabled", op: "=", hasValue: true, isBool: true, boolVal: false})
				case "visible":
					cs.attrs = append(cs.attrs, attrFilter{key: "visible", op: "=", hasValue: true, isBool: true, boolVal: true})
				case "hidden":
					cs.attrs = append(cs.attrs, attrFilter{key: "visible", op: "=", hasValue: true, isBool: true, boolVal: false})
				case "focused":
					cs.attrs = append(cs.attrs, attrFilter{key: "focused", op: "=", hasValue: true, isBool: true, boolVal: true})
				case "selected":
					cs.attrs = append(cs.attrs, attrFilter{key: "selected", op: "=", hasValue: true, isBool: true, boolVal: true})
				default:
					return cs, fmt.Errorf("unsupported pseudo-selector :%s", pseudo)
				}
			}

		default:
			return cs, fmt.Errorf("unexpected character %q", tok[i])
		}
	}
	return cs, nil
}

func isKnownAttr(key string) (bool, bool) {
	switch key {
	case "id", "identifier", "role", "type", "label", "title", "text", "value", "val":
		return true, false
	case "enabled", "visible", "focused", "selected", "interactive":
		return true, true
	default:
		return false, false
	}
}

// parseAttr scans for '=' / '*=' outside quotes so quoted values containing
// '*=' or '=' parse intact, and validates attribute names and boolean literals.
func parseAttr(body string) (attrFilter, error) {
	if body == "" {
		return attrFilter{}, fmt.Errorf("empty attribute selector []")
	}
	eqIdx := -1
	var quote byte
	escaped := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '=' {
			eqIdx = i
			break
		}
	}

	var key, op, rawVal string
	hasValue := false
	if eqIdx >= 0 {
		hasValue = true
		if eqIdx > 0 && body[eqIdx-1] == '*' {
			op = "*="
			key = strings.ToLower(strings.TrimSpace(body[:eqIdx-1]))
		} else {
			op = "="
			key = strings.ToLower(strings.TrimSpace(body[:eqIdx]))
		}
		rawVal = strings.TrimSpace(body[eqIdx+1:])
	} else {
		key = strings.ToLower(strings.TrimSpace(body))
	}

	known, isBool := isKnownAttr(key)
	if !known {
		return attrFilter{}, fmt.Errorf("unsupported attribute %q", key)
	}
	af := attrFilter{key: key, op: op, hasValue: hasValue, isBool: isBool}
	if hasValue {
		if rawVal == "" {
			return attrFilter{}, fmt.Errorf("attribute %q requires a value", key)
		}
		af.val = unquote(rawVal)
		if isBool {
			if op != "=" {
				return attrFilter{}, fmt.Errorf("boolean attribute %q does not support %s", key, op)
			}
			switch strings.ToLower(af.val) {
			case "true", "1":
				af.boolVal = true
			case "false", "0":
				af.boolVal = false
			default:
				return attrFilter{}, fmt.Errorf("invalid boolean value %q for attribute %q", af.val, key)
			}
		}
	}
	return af, nil
}

func findClosing(s string, openIdx int, openCh, closeCh byte) int {
	var quote byte
	escaped := false
	depth := 0
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == openCh {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		inner := s[1 : len(s)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				next := inner[i+1]
				if next == '\\' || next == '"' || next == '\'' {
					b.WriteByte(next)
					i++
					continue
				}
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	return s
}

// Match reports whether node n matches this selector (including ancestor
// chain for descendant selectors).
func (sel *Selector) Match(n *Node) bool {
	if sel == nil || len(sel.Parts) == 0 || n == nil {
		return false
	}
	last := len(sel.Parts) - 1
	if !sel.Parts[last].matchNode(n) {
		return false
	}
	if last == 0 {
		return true
	}
	idx := last - 1
	for cur := n.parentPtr; cur != nil && idx >= 0; cur = cur.parentPtr {
		if sel.Parts[idx].matchNode(cur) {
			idx--
		}
	}
	return idx < 0
}

func nodeContainsText(n *Node, needle string) bool {
	lc := strings.ToLower(needle)
	if strings.Contains(strings.ToLower(n.Label), lc) {
		return true
	}
	if strings.Contains(strings.ToLower(n.Title), lc) {
		return true
	}
	if !n.Redacted && strings.Contains(strings.ToLower(n.Value), lc) {
		return true
	}
	return false
}

func (cs compoundSelector) matchNode(n *Node) bool {
	if cs.ref != "" && n.Ref != cs.ref {
		return false
	}
	if cs.role != "" && !roleMatches(n.Role, cs.role) {
		return false
	}
	if cs.id != "" && n.ID != cs.id {
		return false
	}
	if cs.hasTextExact && n.DisplayText() != cs.textExact && n.Label != cs.textExact && n.Title != cs.textExact {
		return false
	}
	if cs.hasTextContains && !nodeContainsText(n, cs.textContains) {
		return false
	}
	for _, a := range cs.attrs {
		if !matchAttr(n, a) {
			return false
		}
	}
	return true
}

func roleMatches(nodeRole, wantRole string) bool {
	if nodeRole == wantRole {
		return true
	}
	switch wantRole {
	case "input":
		return nodeRole == "textfield" || nodeRole == "securetextfield" || nodeRole == "searchfield" || nodeRole == "textview"
	case "text", "statictext":
		return nodeRole == "text"
	case "nav", "navbar":
		return nodeRole == "navbar"
	}
	return false
}

func matchAttr(n *Node, a attrFilter) bool {
	switch a.key {
	case "id", "identifier":
		return matchStr(n.ID, a)
	case "role", "type":
		if a.op == "=" {
			return roleMatches(n.Role, normalizeRole(a.val))
		}
		return matchStr(n.Role, a)
	case "label":
		return matchStr(n.Label, a)
	case "title":
		return matchStr(n.Title, a)
	case "text":
		return matchStr(n.DisplayText(), a)
	case "value", "val":
		if n.Redacted {
			return false
		}
		return matchStr(n.Value, a)
	case "enabled":
		return matchBool(n.Enabled, a)
	case "visible":
		return matchBool(n.Visible, a)
	case "focused":
		return matchBool(n.Focused, a)
	case "selected":
		return matchBool(n.Selected, a)
	case "interactive":
		return matchBool(n.Interactive, a)
	default:
		return false
	}
}

func matchStr(actual string, a attrFilter) bool {
	if !a.hasValue {
		return actual != ""
	}
	if a.op == "*=" {
		return strings.Contains(strings.ToLower(actual), strings.ToLower(a.val))
	}
	return actual == a.val
}

func matchBool(actual bool, a attrFilter) bool {
	if !a.hasValue {
		return actual
	}
	return actual == a.boolVal
}

// Find returns all nodes matching q in depth-first order.
func (s *Snapshot) Find(q Query) ([]*Node, error) {
	if s == nil {
		return nil, nil
	}
	var sel *Selector
	if strings.TrimSpace(q.Selector) != "" {
		var err error
		sel, err = ParseSelector(q.Selector)
		if err != nil {
			return nil, err
		}
	}
	wantRole := ""
	if strings.TrimSpace(q.Role) != "" {
		wantRole = normalizeRole(q.Role)
	}
	wantContains := strings.TrimSpace(q.TextContains)

	var out []*Node
	for _, n := range s.Nodes {
		if sel != nil && !sel.Match(n) {
			continue
		}
		if wantRole != "" && !roleMatches(n.Role, wantRole) {
			continue
		}
		if q.ID != "" && n.ID != q.ID {
			continue
		}
		if q.Text != "" && n.DisplayText() != q.Text && n.Label != q.Text && n.Title != q.Text {
			continue
		}
		if wantContains != "" && !nodeContainsText(n, wantContains) {
			continue
		}
		if q.Value != "" && (n.Redacted || n.Value != q.Value) {
			continue
		}
		if q.Enabled != nil && n.Enabled != *q.Enabled {
			continue
		}
		if q.Visible != nil && n.Visible != *q.Visible {
			continue
		}
		if q.InteractiveOnly && !n.Interactive {
			continue
		}
		out = append(out, n)
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}
