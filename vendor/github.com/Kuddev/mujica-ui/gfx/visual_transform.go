package gfx

import "math"

// VisualTransform changes only painted placement, keeping layout and hit regions
// stable. Zero Scale means one. Opacity is applied when Fade is true; the zero
// transform is the identity. Bitmap placement changes, but bitmap alpha and
// native views are not part of the vector/text compositing surface.
type VisualTransform struct {
	Scale     float32
	Translate Point
	Opacity   float32
	Fade      bool
}

func visualScale(s float32) float32 {
	if s <= 0 || math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
		return 1
	}
	return s
}
func visualOpacity(t VisualTransform) float32 {
	if !t.Fade {
		return 1
	}
	if math.IsNaN(float64(t.Opacity)) {
		return 1
	}
	return max(0, min(t.Opacity, 1))
}

// Mix interpolates transforms as paint values, without changing layout metrics.
func (t VisualTransform) Mix(other VisualTransform, progress float32) VisualTransform {
	return VisualTransform{
		Scale:     Lerp(visualScale(t.Scale), visualScale(other.Scale), progress),
		Translate: Point{X: Lerp(t.Translate.X, other.Translate.X, progress), Y: Lerp(t.Translate.Y, other.Translate.Y, progress)},
		Opacity:   Lerp(visualOpacity(t), visualOpacity(other), progress), Fade: t.Fade || other.Fade,
	}
}

// Identity reports whether the transform leaves the picture unchanged.
func (t VisualTransform) Identity() bool {
	return visualScale(t.Scale) == 1 && t.Translate == (Point{}) && visualOpacity(t) == 1
}

// VisualGroup is a frame-local mark returned by BeginVisualGroup. End groups in
// reverse order when nested. The handle owns no heap storage or frame timer.
type VisualGroup struct {
	mark      Mark
	transform presenceTransform
	fade      bool
	valid     bool
}

// BeginVisualGroup marks the next primitives for a paint-only transform about
// pivot. EndVisualGroup applies it once after painting the group's contents.
func (c *Canvas) BeginVisualGroup(t VisualTransform, pivot Point) VisualGroup {
	return VisualGroup{mark: c.Mark(), transform: presenceTransform{pivot: pivot, offset: t.Translate, scale: visualScale(t.Scale), alpha: visualOpacity(t)}, fade: t.Fade, valid: true}
}

// EndVisualGroup transforms the primitives painted since g began. Text keeps its
// original rasterization box and style; only its picture quad and tint change.
// An inherited clip stays fixed. Logical hits stay fixed so a small hover lift
// cannot move the target out from under the pointer. Native text overlays can
// obtain the visual placement through HitPresenceRect.
//
// A stale mark or a group containing a native view returns false without changes.
func (c *Canvas) EndVisualGroup(g VisualGroup) bool {
	m := g.mark
	if !g.valid || m.epoch != c.previous.epoch || int(m.rectangles) > len(c.rectangles) || int(m.triangles) > len(c.triangles) ||
		int(m.shadows) > len(c.shadows) || int(m.images) > len(c.images) || int(m.texts) > len(c.texts) ||
		int(m.runs) > len(c.runs) || int(m.hits) > len(c.hits) || int(m.nativeViews) != len(c.nativeViews) {
		return false
	}
	if g.transform.scale == 1 && g.transform.offset == (Point{}) && g.transform.alpha == 1 {
		return true
	}
	open := presenceOpen{rectangles: int(m.rectangles), triangles: int(m.triangles), shadows: int(m.shadows), images: int(m.images), texts: int(m.texts), runs: int(m.runs), hits: int(m.hits)}
	g.transform.apply(c, open, g.fade, true)
	if m.clipped {
		c.boundVisualClip(open, m.clip, g.transform.rect(m.clip))
	}
	c.motion.recordHitMotions(c, open, g.transform.hitMotion())
	return true
}

func (t presenceTransform) placeText(text *Text, fade bool) {
	if !text.HasQuad {
		r := text.Bounds
		text.Quad = [4]Point{{X: r.X, Y: r.Y}, {X: r.X + r.Width, Y: r.Y}, {X: r.X, Y: r.Y + r.Height}, {X: r.X + r.Width, Y: r.Y + r.Height}}
		white := Color{Red: 1, Green: 1, Blue: 1, Alpha: 1}
		text.Tint = [4]Color{white, white, white, white}
		text.HasQuad = true
	}
	for i := range text.Quad {
		text.Quad[i] = t.point(text.Quad[i])
		if fade {
			text.Tint[i] = t.color(text.Tint[i])
		}
	}
	if text.HasClip {
		text.ClipOf = t.rect(text.ClipOf)
	}
}

func (c *Canvas) boundVisualClip(open presenceOpen, clip, movedParent Rect) {
	clamp := func(current *Rect, has *bool) {
		if *has && *current != movedParent {
			*current = intersectCanvasRect(*current, clip)
		} else {
			*current = clip
			*has = true
		}
	}
	for i := open.rectangles; i < len(c.rectangles); i++ {
		clamp(&c.rectangles[i].ClipOf, &c.rectangles[i].HasClip)
	}
	for i := open.shadows; i < len(c.shadows); i++ {
		clamp(&c.shadows[i].ClipOf, &c.shadows[i].HasClip)
	}
	for i := open.triangles; i < len(c.triangles); i++ {
		clamp(&c.triangles[i].ClipOf, &c.triangles[i].HasClip)
	}
	for i := open.images; i < len(c.images); i++ {
		clamp(&c.images[i].ClipOf, &c.images[i].HasClip)
	}
	for i := open.texts; i < len(c.texts); i++ {
		clamp(&c.texts[i].ClipOf, &c.texts[i].HasClip)
	}
}
