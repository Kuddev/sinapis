package ui

import (
	"github.com/Kuddev/mujica-ui/gfx"
	"strconv"
)

type LayoutRect = gfx.LayoutRect

// LayoutRects captures geometry after layout. It allocates only when requested by tooling.
func (p *Page) LayoutRects() []LayoutRect {
	f := p.view.frame
	if f == nil {
		return nil
	}
	result := make([]LayoutRect, len(f.nodes))
	for i := range f.nodes {
		n := &f.nodes[i]
		path, parent := "root", ""
		if n.parent >= 0 {
			parent = result[n.parent].Path
			ordinal := 0
			for j := f.nodes[n.parent].first; j >= 0 && j != int32(i); j = f.nodes[j].next {
				ordinal++
			}
			path = parent + "/" + strconv.Itoa(ordinal)
		} else if i > 0 {
			if n.anchorRef > 0 && int(n.anchorRef-1) < i {
				// 浮层脱离布局流，但验收时仍属于触发它的控件子树。
				parent = result[n.anchorRef-1].Path
				path = parent + "/popup"
			} else {
				path = "popup/" + strconv.Itoa(i)
			}
		}
		label := n.label
		if label == "" {
			label = n.text
		}
		result[i] = LayoutRect{ID: n.id, Path: path, ParentPath: parent, Label: label, Bounds: n.rect}
	}
	return result
}
