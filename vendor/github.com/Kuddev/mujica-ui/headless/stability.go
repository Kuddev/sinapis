//go:build darwin || windows || linux

package headless

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Kuddev/mujica-ui/app"
	"github.com/Kuddev/mujica-ui/gfx"
)

// UI uses the real driver, renderer and declaration tree for layout stability checks.
type UI struct {
	*Session
	page  GeometrySource
	focus gfx.ID
}

type GeometrySource interface{ LayoutRects() []gfx.LayoutRect }

func NewUI(config app.Config, geometry GeometrySource, options Options) (*UI, error) {
	h := new(UI)
	h.page = geometry
	paint := config.Paint
	config.Paint = func(canvas *gfx.Canvas, size gfx.Size) {
		paint(canvas, size)
		if !h.focus.IsZero() {
			canvas.RequestFocus(h.focus)
		}
	}
	s, err := Open(config, nil, options)
	if err != nil {
		return nil, err
	}
	h.Session = s
	return h, nil
}

func (h *UI) Frame() error { return h.driver.Paint() }
func (h *UI) Rects() Rects { return Rects(h.page.LayoutRects()) }
func (h *UI) Hover(id gfx.ID) error {
	for _, hit := range h.Snapshot().Hits {
		if hit.ID == id {
			return h.Move(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2)
		}
	}
	return fmt.Errorf("headless: hover target %v is absent", id)
}
func (h *UI) Press(id gfx.ID) error {
	for _, hit := range h.Snapshot().Hits {
		if hit.ID == id {
			return h.driver.Press(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2, gfx.PointerButtonPrimary)
		}
	}
	return fmt.Errorf("headless: press target %v is absent", id)
}
func (h *UI) Focus(id gfx.ID) error { h.focus = id; err := h.Frame(); h.focus = gfx.ID{}; return err }
func (h *UI) Open(id gfx.ID) error {
	for _, hit := range h.Snapshot().Hits {
		if hit.ID == id {
			return h.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2)
		}
	}
	return fmt.Errorf("headless: open target %v is absent", id)
}
func (h *UI) Deliver(update func()) error { update(); return h.Frame() }

func AllInteractive(h *UI) []gfx.Hit {
	var result []gfx.Hit
	for _, hit := range h.Snapshot().Hits {
		if !hit.ID.IsZero() && !hit.Disabled && !hit.Block && !hit.Backdrop && !hit.Container && !hit.IsLabel {
			result = append(result, hit)
		}
	}
	return result
}

type Rects []gfx.LayoutRect
type RectDiff []string

func (d RectDiff) Empty() bool    { return len(d) == 0 }
func (d RectDiff) String() string { return strings.Join(d, "\n") }

type RectOption struct{ except gfx.ID }

func ExceptSubtree(id gfx.ID) RectOption { return RectOption{except: id} }

func (before Rects) Diff(after Rects, options ...RectOption) RectDiff {
	paths := make([]string, 0, len(options)*2)
	for _, o := range options {
		if o.except.IsZero() {
			continue
		}
		for _, snapshot := range []Rects{before, after} {
			for _, r := range snapshot {
				if r.ID == o.except {
					paths = append(paths, r.Path)
				}
			}
		}
	}
	excluded := func(r gfx.LayoutRect) bool {
		for _, p := range paths {
			if r.Path == p || strings.HasPrefix(r.Path, p+"/") {
				return true
			}
		}
		return false
	}
	key := func(r gfx.LayoutRect) string {
		if !r.ID.IsZero() {
			return fmt.Sprintf("id:%v", r.ID)
		}
		return r.Path
	}
	remaining := make(map[string]gfx.LayoutRect, len(after))
	for _, r := range after {
		if !excluded(r) {
			remaining[key(r)] = r
		}
	}
	var result RectDiff
	for _, r := range before {
		if excluded(r) {
			continue
		}
		k := key(r)
		next, ok := remaining[k]
		delete(remaining, k)
		if !ok {
			result = append(result, fmt.Sprintf("%s %q removed (%+v)", r.Path, r.Label, r.Bounds))
		} else if r.Bounds != next.Bounds {
			result = append(result, fmt.Sprintf("%s %q: %+v -> %+v", r.Path, r.Label, r.Bounds, next.Bounds))
		}
	}
	// 按声明顺序输出，避免 map 遍历使 CI 报告顺序漂移。
	for _, r := range after {
		if _, ok := remaining[key(r)]; ok {
			result = append(result, fmt.Sprintf("%s %q added (%+v)", r.Path, r.Label, r.Bounds))
			delete(remaining, key(r))
		}
	}
	return result
}

type TextViolation struct {
	Pattern, Text string
	Bounds        gfx.Rect
}

func (session *Session) CheckText(patterns ...*regexp.Regexp) []TextViolation {
	var result []TextViolation
	for _, text := range session.Snapshot().Texts {
		if text.Style.Color.Alpha <= 0 {
			continue
		}
		if text.HasClip {
			r := intersection(text.Bounds, text.ClipOf)
			if r.Width <= 0 || r.Height <= 0 {
				continue
			}
		}
		for _, pattern := range patterns {
			if pattern != nil && pattern.MatchString(text.Value) {
				result = append(result, TextViolation{pattern.String(), text.Value, text.Bounds})
			}
		}
	}
	return result
}
