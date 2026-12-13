package platform

import (
	"image"
	"math"
)

// StreamVersion identifies pixels actually resident in one texture. Never keep
// a borrowed frame buffer here: its producer may have reused it by the next draw.
type StreamVersion struct {
	id            uint64
	version       uint32
	width, height int
	origin        image.Point
}

func (l *TextLabel) StreamVersion() StreamVersion {
	if !l.BitmapStream {
		return StreamVersion{}
	}
	return StreamVersion{l.BitmapID, l.BitmapVersion, l.BitmapWidth, l.BitmapHeight, l.BitmapOrigin}
}

// PixelUpload borrows the current frame for one synchronous upload. Pixels
// starts at Rect.Min and may omit the last row's trailing padding.
type PixelUpload struct {
	Pixels []byte
	Stride int
	Rect   image.Rectangle
}

// StreamUpload falls back to the complete frame unless the texture holds
// exactly the predecessor from which this damage was computed.
func (l *TextLabel) StreamUpload(uploaded StreamVersion) (PixelUpload, bool) {
	w, h, stride := l.BitmapWidth, l.BitmapHeight, l.BitmapStride
	if !l.BitmapStream || w <= 0 || h <= 0 || w > 16384 || h > 16384 || w*h > 16*1024*1024 ||
		stride < w*4 || uint64(stride) > math.MaxUint32 || len(l.Bitmap) < w*4 || h-1 > (len(l.Bitmap)-w*4)/stride {
		return PixelUpload{}, false
	}
	rect := image.Rect(0, 0, w, h)
	base := l.StreamVersion()
	base.version = l.BitmapBaseVersion
	if base.id != 0 && base == uploaded && base.version+1 == l.BitmapVersion &&
		!l.BitmapDirty.Empty() && l.BitmapDirty.In(rect) {
		rect = l.BitmapDirty
	}
	start := rect.Min.Y*stride + rect.Min.X*4
	end := (rect.Max.Y-1)*stride + rect.Max.X*4
	return PixelUpload{l.Bitmap[start:end], stride, rect}, true
}

// CopyTo writes directly into a tightly packed native staging allocation.
func (u PixelUpload) CopyTo(dst []byte) {
	rowBytes := u.Rect.Dx() * 4
	if rowBytes == u.Stride {
		copy(dst, u.Pixels)
		return
	}
	for row := range u.Rect.Dy() {
		start := row * u.Stride
		copy(dst[row*rowBytes:], u.Pixels[start:start+rowBytes])
	}
}
