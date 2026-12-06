package gfx

// LayoutRect is one declared node, including anonymous layout containers.
// It is an inspection value, not a retained paint primitive.
type LayoutRect struct {
	ID                      ID
	Path, ParentPath, Label string
	Bounds                  Rect
}
