package gfx

import "github.com/Kuddev/mujica-ui/internal/uniprops"

// SetCJKWeights sets one deterministic mapping for measurement and paint.
func (canvas *Canvas) SetCJKWeights(weights CJKWeights) CJKWeights {
	old := canvas.cjkWeights
	canvas.cjkWeights = weights
	return old
}

// TextWeight maps the entire label, so Latin digits and CJK share one weight.
func (canvas *Canvas) TextWeight(value string, weight float32) float32 {
	if !canvas.cjkWeights.Enabled || weight != WeightMedium && weight != WeightSemibold {
		return weight
	}
	has, found := canvas.cjkText[value]
	if !found {
		for _, r := range value {
			// 使用已有 Unicode 宽字符表，排除同属宽字符的 emoji。
			if uniprops.Wide(r) && !uniprops.ExtendedPictographic(r) &&
				(r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7af || r >= 0xf900 && r <= 0xfaff || r >= 0x20000 && r <= 0x3ffff) {
				has = true
				break
			}
		}
		if canvas.cjkText == nil {
			canvas.cjkText = make(map[string]bool)
		}
		if len(canvas.cjkText) >= 4096 {
			clear(canvas.cjkText)
		}
		canvas.cjkText[value] = has
	}
	if !has {
		return weight
	}
	if weight == WeightMedium {
		return canvas.cjkWeights.Medium
	}
	return canvas.cjkWeights.Semibold
}
