package ui

import (
	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/components"
	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/markdown"
	"github.com/Kuddev/mujica-ui/text"
)

type MarkdownMode uint8

const (
	MarkdownLive MarkdownMode = iota
	MarkdownSource
	MarkdownRead
)

// MarkdownEditorState binds three presentations to one caller-owned text.Editor.
// Switching modes never serializes Markdown or replaces the editor's history.
// Keep the state on the window thread, outside Memo, like Handlers.
type MarkdownEditorState struct {
	Editor *text.Editor
	Mode   MarkdownMode
	Size   float32
	Image  func(string) (gfx.Bitmap, bool)
	// OpenLink runs on the window thread after a reading link is activated.
	OpenLink func(string)
	// ImageRevision invalidates reading layout when background image loads finish.
	ImageRevision                     uint64
	imageSeen                         uint64
	readSize                          float32
	handlers                          Handlers
	input                             app.TextInput
	id                                gfx.ID
	live                              components.MarkdownEditor
	code                              components.CodeEditor
	reader                            components.MarkdownView
	document                          markdown.Document
	readValue                         string
	readWidth, readHeight, readScroll float32
	readReady                         bool
	readReveal                        bool
	readViewport                      float32
	previous                          MarkdownMode
	draw                              func(*DrawContext)
}

func MarkdownEditor(c C, state *MarkdownEditorState, label string) Box {
	if state == nil || state.Editor == nil {
		panic("ui: MarkdownEditor needs a caller-owned text.Editor")
	}
	if state.draw == nil {
		state.draw = state.paint
		state.handlers = Handlers{Role: gfx.RoleTextField, Key: state.key, Scroll: state.scroll, Pointer: state.pointer, Text: state.textInput}
	}
	state.handlers.Role = gfx.RoleTextField
	if state.Mode == MarkdownRead {
		state.handlers.Role = gfx.RoleGroup
	}
	box := Control(c, label, &state.handlers)
	state.id = box.n().id
	if state.Mode == MarkdownRead && state.OpenLink != nil {
		if i, clicked := c.Canvas().ClickedIn(state.handlers.Parts()); clicked {
			if destination := state.reader.Link(i); destination != "" {
				c.After(func() { state.OpenLink(destination) })
			}
		}
	}
	// 绘制器发布包含源码映射的同一个主 ID，避免子命中绕过原生输入路由。
	box.n().flags &^= flagHasHit
	return box.Draw(state.draw)
}

func (s *MarkdownEditorState) textInput(context app.TextInputContext) *app.TextInput {
	if s.Mode == MarkdownRead {
		return nil
	}
	s.input.Editor = s.Editor
	return &s.input
}

// Reveal follows an externally moved caret, including an outline/search result.
func (s *MarkdownEditorState) Reveal() {
	s.live.Reveal()
	if s.Editor != nil {
		s.code.Reveal(s.Editor.ByteOffset(s.Editor.Caret()))
	}
	s.readReveal = true
}

func (s *MarkdownEditorState) paint(d *DrawContext) {
	ed := s.Editor
	value := ed.String()
	selection := ed.Selection()
	caret, start, end := ed.ByteOffset(ed.Caret()), ed.ByteOffset(selection.Start), ed.ByteOffset(selection.End)
	compStart, compEnd := 0, 0
	if composition, ok := ed.Composition(); ok {
		compStart, compEnd = ed.ByteOffset(composition.Start), ed.ByteOffset(composition.End)
	}
	size := s.Size
	if size <= 0 {
		size = 16
	}
	if s.Mode != s.previous {
		s.Reveal()
		s.previous = s.Mode
	}
	switch s.Mode {
	case MarkdownSource:
		s.code.Paint(d.Canvas, *d.Theme, d.Rect, components.CodeEditorSnapshot{ID: s.id, Label: d.Label, Value: value, Caret: caret, SelectionStart: start, SelectionEnd: end, CompositionStart: compStart, CompositionEnd: compEnd, Focused: d.State.Focused, ShowCaret: true, FontSize: size, Wrap: true, LineNumbers: true, ScrollbarID: s.handlers.Parts().At(1)})
	case MarkdownRead:
		width := max(1, d.Rect.Width-48)
		s.readViewport = max(1, d.Rect.Height-32)
		if !s.readReady {
			s.readReveal = true
		}
		if !s.readReady || s.readValue != value || s.readWidth != width || s.readSize != size || s.imageSeen != s.ImageRevision {
			s.document.Parse(value)
			s.readHeight = s.reader.Layout(d.Canvas, components.MarkdownStyle{Size: size, LineHeight: size * 1.7, Image: s.Image}, &s.document, width)
			s.readValue, s.readWidth, s.readReady = value, width, true
			s.readSize, s.imageSeen = size, s.ImageRevision
		}
		if s.readReveal {
			if y, ok := s.reader.YAtSource(value, caret); ok {
				// 只在显式跳转或切换视图时跟随，阅读滚动由用户控制。
				s.readScroll = y - min(48, s.readViewport/4)
			}
			s.readReveal = false
		}
		s.readScroll = min(max(0, s.readScroll), max(0, s.readHeight-s.readViewport))
		d.Canvas.HitWithOptions(s.id, d.Rect, d.Label, gfx.HitOptions{Role: gfx.RoleGroup, Value: value, ReadOnly: true})
		var links gfx.Scope
		if s.OpenLink != nil {
			links = s.handlers.Parts()
		}
		s.reader.Paint(d.Canvas, components.MarkdownPaint{X: d.Rect.X + 24, Y: d.Rect.Y + 16 - s.readScroll, Clip: d.Rect, Look: components.MarkdownLookFor(*d.Theme), Links: links})
	default:
		s.live.Paint(d.Canvas, *d.Theme, d.Rect, components.MarkdownEditorSnapshot{ID: s.id, Label: d.Label, Value: value, Caret: caret, SelectionStart: start, SelectionEnd: end, CompositionStart: compStart, CompositionEnd: compEnd, Focused: d.State.Focused, Size: size})
	}
}

func (s *MarkdownEditorState) key(event gfx.KeyEvent) gfx.EventResult {
	if s.Mode == MarkdownRead {
		return s.readKey(event)
	}
	if _, composing := s.Editor.Composition(); composing {
		return gfx.EventResult{}
	}
	movement, extend := components.TextareaMovementForKey(event.Key, event.Modifiers)
	if movement != components.TextareaMoveNone {
		caret := s.Editor.ByteOffset(s.Editor.Caret())
		to := caret
		if s.Mode == MarkdownSource {
			to = s.code.Move(s.Editor.String(), caret, movement)
		} else {
			to = s.live.Move(caret, movement)
		}
		s.Editor.MoveTo(s.Editor.RuneIndex(to), extend)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (s *MarkdownEditorState) pointer(event gfx.PointerEvent) gfx.EventResult {
	if s.Mode == MarkdownRead {
		return gfx.EventResult{}
	}
	if s.Mode == MarkdownSource {
		return s.code.Pointer(event)
	}
	return s.live.Pointer(event)
}

func (s *MarkdownEditorState) scroll(event gfx.ScrollEvent) gfx.EventResult {
	switch s.Mode {
	case MarkdownSource:
		return s.code.Scroll(event)
	case MarkdownRead:
		return s.scrollRead(s.readScroll + event.StepY(max(16, s.Size)*1.7))
	default:
		return s.live.Scroll(event)
	}
}

func (s *MarkdownEditorState) scrollRead(to float32) gfx.EventResult {
	before := s.readScroll
	s.readScroll = min(max(0, to), max(0, s.readHeight-s.readViewport))
	changed := before != s.readScroll
	return gfx.EventResult{Handled: changed, Repaint: changed}
}

func (s *MarkdownEditorState) readKey(event gfx.KeyEvent) gfx.EventResult {
	if event.Modifiers&(gfx.ModifierAlt|gfx.ModifierMeta) != 0 {
		return gfx.EventResult{}
	}
	to, line := s.readScroll, max(16, s.Size)*1.7
	switch event.Key {
	case gfx.KeyUp:
		to -= line
	case gfx.KeyDown:
		to += line
	case gfx.KeyPageUp:
		to -= max(line, s.readViewport-line)
	case gfx.KeyPageDown:
		to += max(line, s.readViewport-line)
	case gfx.KeyHome:
		to = 0
	case gfx.KeyEnd:
		to = s.readHeight
	default:
		return gfx.EventResult{}
	}
	result := s.scrollRead(to)
	result.Handled = true
	return result
}
