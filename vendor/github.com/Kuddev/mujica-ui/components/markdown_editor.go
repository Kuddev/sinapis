package components

import (
	"sort"
	"strings"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/markdown"
)

// MarkdownEditorSnapshot uses original UTF-8 byte offsets, just like CodeEditor.
// The caller owns text, history and IME; this view owns only projection/layout.
type MarkdownEditorSnapshot struct {
	ID                                  gfx.ID
	Label, Value                        string
	Caret, SelectionStart, SelectionEnd int
	CompositionStart, CompositionEnd    int
	Focused                             bool
	Size                                float32
}

type manuscriptRun struct {
	start, end  int
	x, y, width float32
	style       markdown.Style
	link        bool
}

type manuscriptLine struct {
	source                    string
	start, end                int
	top, height, size, weight float32
	active, code, quote       bool
	level                     int
	width                     float32
	runs                      []manuscriptRun
}

// MarkdownEditor lays out native editable prose. The selected source lines show
// their markup; other lines hide delimiters using parser-owned source ranges.
// Each logical line retains its shaped rows. A caret move only reflows the lines
// whose markup visibility changed. Paint visits only the visible line range.
type MarkdownEditor struct {
	doc                     markdown.Document
	inline                  markdown.Inline
	value                   string
	lines                   []manuscriptLine
	canvas                  *gfx.Canvas
	area                    gfx.Rect
	scroll, height          float32
	caret                   gfx.Rect
	caretValid              bool
	followed                int
	followValid             bool
	goal                    float32
	goalOffset              int
	goalValid               bool
	holding                 bool
	last                    MarkdownEditorSnapshot
	lastWidth, lastSize     float32
	activeFirst, activeLast int
}

func (v *MarkdownEditor) prepare(canvas *gfx.Canvas, s MarkdownEditorSnapshot, width float32) {
	v.canvas = canvas
	if v.holding {
		s.Caret, s.SelectionStart, s.SelectionEnd = v.last.Caret, v.last.SelectionStart, v.last.SelectionEnd
	} else {
		v.last = s
	}
	changed := v.value != s.Value || len(v.lines) == 0
	if changed {
		v.doc.Parse(s.Value)
		v.value = s.Value
	}
	selectedStart, selectedEnd := textareaRange(s.Value, s.SelectionStart, s.SelectionEnd)
	size := s.Size
	if size <= 0 {
		size = 16
	}
	if !changed {
		lineOf := func(offset int) int {
			return max(0, sort.Search(len(v.lines), func(i int) bool { return v.lines[i].start > offset })-1)
		}
		first, last := lineOf(s.Caret), lineOf(s.Caret)
		if selectedStart != selectedEnd {
			first = min(first, lineOf(selectedStart))
			last = max(last, lineOf(selectedEnd-1))
		}
		if width == v.lastWidth && size == v.lastSize && first == v.activeFirst && last == v.activeLast {
			return
		}
	}
	v.lastWidth, v.lastSize = width, size
	pos, index, block, top := 0, 0, 0, float32(0)
	for {
		end := strings.IndexByte(s.Value[pos:], '\n')
		if end < 0 {
			end = len(s.Value)
		} else {
			end += pos
		}
		raw := strings.TrimSuffix(s.Value[pos:end], "\r")
		for block < len(v.doc.Blocks) && v.doc.Blocks[block].End < pos {
			block++
		}
		level, code, quote := 0, false, false
		if block < len(v.doc.Blocks) {
			b := &v.doc.Blocks[block]
			if pos >= b.Start && pos <= b.End {
				if b.Kind == markdown.Heading {
					level = b.Level
				}
				code = b.Kind == markdown.Code || b.Kind == markdown.Table || b.Kind == markdown.Rule
				quote = b.Quote > 0
			}
		}
		active := s.Caret >= pos && s.Caret <= end || selectedStart != selectedEnd && selectedStart <= end && selectedEnd > pos
		if index >= len(v.lines) {
			v.lines = append(v.lines, manuscriptLine{})
		}
		line := &v.lines[index]
		fontSize, weight := size, gfx.WeightRegular
		if level > 0 {
			fontSize = size * [...]float32{1, 1.875, 1.5, 1.25, 1.125, 1, 1}[level]
			weight = gfx.WeightSemibold
		}
		if line.source != raw || line.width != width || line.active != active || line.size != fontSize || line.level != level || line.code != code || line.quote != quote || len(line.runs) == 0 {
			line.source, line.width, line.active = raw, width, active
			line.size, line.weight, line.level, line.code, line.quote = fontSize, weight, level, code, quote
			v.layoutLine(line)
		}
		line.start, line.end, line.top = pos, end, top
		line.source = raw
		top += line.height
		index++
		if end == len(s.Value) {
			break
		}
		pos = end + 1
	}
	// 不让删除后的行缓存继续持有旧文稿；活跃行的数组仍复用。
	clear(v.lines[index:])
	v.lines = v.lines[:index]
	v.height = top
	lineOf := func(offset int) int {
		return max(0, sort.Search(len(v.lines), func(i int) bool { return v.lines[i].start > offset })-1)
	}
	v.activeFirst, v.activeLast = lineOf(s.Caret), lineOf(s.Caret)
	if selectedStart != selectedEnd {
		v.activeFirst = min(v.activeFirst, lineOf(selectedStart))
		v.activeLast = max(v.activeLast, lineOf(selectedEnd-1))
	}
}

func (v *MarkdownEditor) layoutLine(line *manuscriptLine) {
	line.runs = line.runs[:0]
	inset := float32(0)
	if line.quote {
		inset = 12
	}
	x, y := inset, float32(0)
	lineHeight := line.size * 1.7
	add := func(start, end int, style markdown.Style, link bool) {
		font := v.style(line, manuscriptRun{style: style}, gfx.Theme{})
		// 同一字形的绘制、换行和命中都使用相同字号/字重。
		for from := start; from < end; {
			remaining := max(1, line.width-x)
			row, next := v.canvas.WrapRowStyle(line.source[from:end], 0, font, remaining)
			to := from + row.End
			if to <= from {
				break
			}
			w := v.canvas.TextWidthStyle(line.source[from:to], font)
			line.runs = append(line.runs, manuscriptRun{start: from, end: to, x: x, y: y, width: w, style: style, link: link})
			x += w
			from = to
			if next >= 0 {
				x = inset
				y += lineHeight
			}
		}
	}
	if line.active || line.code || gfx.TextDirectionOf(line.source) == gfx.DirectionRTL {
		add(0, len(line.source), 0, false)
	} else {
		prefix, end := 0, len(line.source)
		if line.quote {
			for prefix < len(line.source) && (line.source[prefix] == '>' || line.source[prefix] == ' ' || line.source[prefix] == '\t') {
				prefix++
			}
		}
		if line.level > 0 {
			prefix += len(line.source[prefix:]) - len(strings.TrimLeft(line.source[prefix:], " \t"))
			// 只移除解析器认定的标题标记，正文里的 #tag 必须保留。
			prefix = min(prefix+line.level, end)
			prefix += len(line.source[prefix:]) - len(strings.TrimLeft(line.source[prefix:], " \t"))
			end = prefix + len(strings.TrimRight(line.source[prefix:], " \t"))
			cut := end
			for cut > prefix && line.source[cut-1] == '#' {
				cut--
			}
			if cut < end && (cut == prefix || line.source[cut-1] == ' ' || line.source[cut-1] == '\t') {
				end = prefix + len(strings.TrimRight(line.source[prefix:cut], " \t"))
			}
		}
		v.inline.Parse(line.source[prefix:end])
		for i, span := range v.inline.Spans() {
			r := v.inline.Ranges()[i]
			add(prefix+r.Start, prefix+r.End, span.Style, span.Link != "")
		}
	}
	if len(line.runs) == 0 {
		line.runs = append(line.runs, manuscriptRun{x: inset})
	}
	line.height = y + lineHeight
	if line.source == "" {
		line.height = line.size
	}
	if line.level > 0 {
		line.height += 8
	}
}

func (v *MarkdownEditor) Paint(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect, s MarkdownEditorSnapshot) {
	v.area = gfx.Rect{X: bounds.X + 24, Y: bounds.Y + 16, Width: max(1, bounds.Width-48), Height: max(1, bounds.Height-32)}
	v.prepare(canvas, s, v.area.Width)
	v.scroll = min(max(0, v.scroll), max(0, v.height-v.area.Height))
	caret, ok := v.caretAt(s.Caret)
	if ok && (!v.followValid || v.followed != s.Caret) {
		if caret.Y < v.area.Y {
			v.scroll -= v.area.Y - caret.Y
		}
		if caret.Y+caret.Height > v.area.Y+v.area.Height {
			v.scroll += caret.Y + caret.Height - v.area.Y - v.area.Height
		}
		v.scroll = min(max(0, v.scroll), max(0, v.height-v.area.Height))
		v.followed, v.followValid = s.Caret, true
	}
	v.caret, v.caretValid = v.caretAt(s.Caret)
	canvas.Clip(v.area)
	start := sort.Search(len(v.lines), func(i int) bool { return v.lines[i].top+v.lines[i].height >= v.scroll })
	selection, _ := selectionColors(theme)
	for i := start; i < len(v.lines); i++ {
		line := &v.lines[i]
		y := v.area.Y + line.top - v.scroll
		if y > v.area.Y+v.area.Height {
			break
		}
		if line.code {
			canvas.Fill(gfx.Rect{X: v.area.X, Y: y, Width: v.area.Width, Height: line.height}, theme.Muted)
		}
		if line.quote {
			canvas.Fill(gfx.Rect{X: v.area.X, Y: y + 4, Width: 2, Height: max(1, line.height-8)}, theme.Border)
		}
		for _, r := range line.runs {
			style := v.style(line, r, theme)
			value := line.source[r.start:r.end]
			rect := gfx.Rect{X: v.area.X + r.x, Y: y + r.y, Width: max(1, r.width+2), Height: line.size * 1.7}
			a, b := max(s.SelectionStart, line.start+r.start), min(s.SelectionEnd, line.start+r.end)
			if b > a {
				var scratch [8]gfx.TextSpan
				for _, span := range canvas.TextSelectionStyle(scratch[:0], value, style, a-line.start-r.start, b-line.start-r.start) {
					canvas.Fill(gfx.Rect{X: rect.X + span.X, Y: rect.Y + 1, Width: span.Width, Height: rect.Height - 2}, selection)
				}
			}
			canvas.Label(value, rect, style)
			if r.style&markdown.Strike != 0 {
				canvas.Fill(gfx.Rect{X: rect.X, Y: rect.Y + rect.Height*.52, Width: r.width, Height: 1}, style.Color)
			}
			if r.style&markdown.Mono != 0 || r.link {
				canvas.Fill(gfx.Rect{X: rect.X, Y: rect.Y + rect.Height - 3, Width: r.width, Height: 1}, theme.Border)
			}
			a, b = max(s.CompositionStart, line.start+r.start), min(s.CompositionEnd, line.start+r.end)
			if b > a {
				x1 := canvas.TextCaretStyle(value, style, a-line.start-r.start)
				x2 := canvas.TextCaretStyle(value, style, b-line.start-r.start)
				canvas.Fill(gfx.Rect{X: rect.X + x1, Y: rect.Y + rect.Height - 2, Width: max(1, x2-x1), Height: 1}, theme.Foreground)
			}
		}
	}
	if s.Focused && v.caretValid {
		canvas.Fill(v.caret, theme.Foreground)
	}
	canvas.Unclip()
	if v.height > v.area.Height {
		h := max(24, v.area.Height*v.area.Height/v.height)
		y := v.area.Y + (v.area.Height-h)*v.scroll/max(1, v.height-v.area.Height)
		canvas.Fill(gfx.Rect{X: bounds.X + bounds.Width - 6, Y: y, Width: 3, Height: h}, theme.Border)
	}
	canvas.HitWithOptions(s.ID, bounds, s.Label, gfx.HitOptions{Role: gfx.RoleTextField, Value: s.Value, Multiline: true, TextBounds: v.area, TextSize: 16, HideNativeOverlays: true, Placement: v, Cursor: gfx.PointerCursorText})
}

func (v *MarkdownEditor) style(line *manuscriptLine, r manuscriptRun, theme gfx.Theme) gfx.TextStyle {
	weight := line.weight
	if r.style&markdown.Bold != 0 {
		weight = gfx.WeightBold
	}
	color := theme.Foreground
	if r.link {
		color = theme.Primary
	}
	if line.quote {
		color = theme.MutedForeground
	}
	return gfx.TextStyle{Size: line.size, Weight: weight, Color: color, Italic: r.style&markdown.Italic != 0, Mono: line.code || r.style&markdown.Mono != 0}
}

func (v *MarkdownEditor) caretAt(offset int) (gfx.Rect, bool) {
	if len(v.lines) == 0 || v.canvas == nil {
		return gfx.Rect{}, false
	}
	i := sort.Search(len(v.lines), func(i int) bool { return v.lines[i].start > offset }) - 1
	i = max(0, i)
	line := &v.lines[i]
	local := min(max(0, offset-line.start), len(line.source))
	run := line.runs[len(line.runs)-1]
	for _, r := range line.runs {
		if local <= r.end {
			run = r
			break
		}
	}
	style := v.style(line, run, gfx.Theme{})
	x := v.canvas.TextCaretStyle(line.source[run.start:run.end], style, max(0, min(local-run.start, run.end-run.start)))
	return gfx.Rect{X: v.area.X + run.x + x, Y: v.area.Y + line.top + run.y - v.scroll + 3, Width: 1, Height: line.size*1.7 - 6}, true
}

func (v *MarkdownEditor) CaretBounds() (gfx.Rect, bool) { return v.caret, v.caretValid }

func (v *MarkdownEditor) OffsetAt(point gfx.Point) (int, bool) {
	if len(v.lines) == 0 || v.canvas == nil {
		return 0, false
	}
	y := point.Y - v.area.Y + v.scroll
	i := sort.Search(len(v.lines), func(i int) bool { return v.lines[i].top+v.lines[i].height > y })
	i = min(i, len(v.lines)-1)
	line := &v.lines[i]
	row := max(0, int((y-line.top)/(line.size*1.7)))
	chosen := line.runs[len(line.runs)-1]
	for _, r := range line.runs {
		if int(r.y/(line.size*1.7)) > row {
			break
		}
		chosen = r
		if int(r.y/(line.size*1.7)) == row && point.X-v.area.X <= r.x+r.width {
			break
		}
	}
	style := v.style(line, chosen, gfx.Theme{})
	offset := v.canvas.TextOffsetAtStyle(line.source[chosen.start:chosen.end], style, point.X-v.area.X-chosen.x)
	return line.start + chosen.start + offset, true
}

func (v *MarkdownEditor) Scroll(event gfx.ScrollEvent) gfx.EventResult {
	before := v.scroll
	v.scroll = min(max(0, v.scroll+event.StepY(28)), max(0, v.height-v.area.Height))
	return gfx.EventResult{Handled: true, Repaint: v.scroll != before}
}

func (v *MarkdownEditor) Reveal() { v.followValid = false }

// Pointer keeps the projection fixed while the runtime resolves down/move/up.
// 显隐只能在手势结束后改变，否则原地抬起也会落到不同的源码字符。
func (v *MarkdownEditor) Pointer(event gfx.PointerEvent) gfx.EventResult {
	if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
		v.holding = true
	}
	if event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit && !event.Captured {
		v.holding = false
	}
	return gfx.EventResult{}
}

func (v *MarkdownEditor) Move(caret int, movement TextareaMovement) int {
	if movement == TextareaMoveTextStart {
		return 0
	}
	if movement == TextareaMoveTextEnd {
		return len(v.value)
	}
	r, ok := v.caretAt(caret)
	if !ok {
		return caret
	}
	x, y := r.X, r.Y+r.Height/2
	switch movement {
	case TextareaMoveLineStart:
		x = v.area.X - 1
	case TextareaMoveLineEnd:
		x = v.area.X + v.area.Width + 1
	case TextareaMoveUp:
		y -= r.Height + 6
	case TextareaMoveDown:
		y += r.Height + 6
	case TextareaMovePageUp:
		y -= v.area.Height
	case TextareaMovePageDown:
		y += v.area.Height
	}
	vertical := movement == TextareaMoveUp || movement == TextareaMoveDown || movement == TextareaMovePageUp || movement == TextareaMovePageDown
	if vertical {
		if v.goalValid && v.goalOffset == caret {
			x = v.goal
		} else {
			v.goal = x
		}
	}
	to, _ := v.OffsetAt(gfx.Point{X: x, Y: y})
	v.goalOffset, v.goalValid = to, vertical
	return to
}
