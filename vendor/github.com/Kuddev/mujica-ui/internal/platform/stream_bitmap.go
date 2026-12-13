package platform

import (
	"encoding/binary"
	"image"
	"math/bits"
)

// StreamBitmap owns the device pixels for a CPU-rendered bitmap stream.
// Only the current source is read during Update. Frames can rotate through
// shared memory without the scaler retaining a lease on the preceding frame.
type StreamBitmap struct {
	version       StreamVersion
	width, height int
	pixels        []byte
	columns, rows []areaSpan
	line, sum     []float32
}

// Update returns the complete picture and the part changed since the last
// update. The picture belongs to the scaler until the next call.
func (b *StreamBitmap) Update(label *TextLabel, width, height int) ([]byte, image.Rectangle, bool) {
	w, h := label.BitmapWidth, label.BitmapHeight
	if width <= 0 || height <= 0 || width > w || height > h {
		return nil, image.Rectangle{}, false
	}
	resized := width != b.width || height != b.height || w != b.version.width || h != b.version.height
	base := b.version
	if resized {
		base = StreamVersion{}
	}
	upload, ok := label.StreamUpload(base)
	if !ok {
		return nil, image.Rectangle{}, false
	}
	if resized {
		*b = StreamBitmap{width: width, height: height, pixels: make([]byte, width*height*4)}
	}
	// Round outward to include every destination cell touched by a source pixel.
	src := upload.Rect
	d := image.Rect(src.Min.X*width/w, src.Min.Y*height/h,
		(src.Max.X*width+w-1)/w, (src.Max.Y*height+h-1)/h)
	switch {
	case width == w && height == h:
		for y := d.Min.Y; y < d.Max.Y; y++ {
			out := (y*w + d.Min.X) * 4
			in := y*label.BitmapStride + d.Min.X*4
			copy(b.pixels[out:out+d.Dx()*4], label.Bitmap[in:in+d.Dx()*4])
		}
	case width*2 == w && height*2 == h:
		b.box(label, d, 2)
	case width*4 == w && height*4 == h:
		b.box(label, d, 4)
	default:
		b.area(label, d)
	}
	b.version = label.StreamVersion()
	return b.pixels, d, true
}

// Sum four channels independently in 16-bit lanes. Sixteen pixels plus
// the half-unit rounding bias still fit in each lane.
const bgraLaneMask uint64 = 0x00ff00ff00ff00ff

// Separate B and R in the low half, G and A in the high half.
func widenBGRA(src []byte) uint64 {
	p := uint64(binary.LittleEndian.Uint32(src))
	return (p | p<<24) & bgraLaneMask
}

func (b *StreamBitmap) box(label *TextLabel, d image.Rectangle, step int) {
	shift := bits.TrailingZeros(uint(step * step))
	bias := uint64(step*step/2) * 0x0001000100010001
	for y := d.Min.Y; y < d.Max.Y; y++ {
		for x := d.Min.X; x < d.Max.X; x++ {
			sum := bias
			for i := 0; i < step; i++ {
				row := label.Bitmap[(y*step+i)*label.BitmapStride+x*step*4:]
				sum += widenBGRA(row) + widenBGRA(row[4:])
				if step == 4 {
					sum += widenBGRA(row[8:]) + widenBGRA(row[12:])
				}
			}
			p := (sum >> shift) & bgraLaneMask
			binary.LittleEndian.PutUint32(b.pixels[(y*b.width+x)*4:], uint32(p|p>>24))
		}
	}
}

// Use the same separable area filter as ResampleBGRA. Only the last
// horizontal row can overlap the next output row when shrinking.
func (b *StreamBitmap) area(label *TextLabel, d image.Rectangle) {
	if b.columns == nil {
		b.columns = areaWeights(label.BitmapWidth, b.width)
		b.rows = areaWeights(label.BitmapHeight, b.height)
		b.line = make([]float32, b.width*4)
		b.sum = make([]float32, b.width*4)
	}
	columns := b.columns[d.Min.X:d.Max.X]
	line, sum := b.line[:d.Dx()*4], b.sum[:d.Dx()*4]
	last := -1
	for y := d.Min.Y; y < d.Max.Y; y++ {
		clear(sum)
		span := b.rows[y]
		for sy := span.first; sy <= span.last; sy++ {
			if sy != last {
				sampleBGRARow(line, label.Bitmap[sy*label.BitmapStride:], columns)
				last = sy
			}
			weight := span.weight(sy)
			for i, v := range line {
				sum[i] += v * weight
			}
		}
		out := b.pixels[(y*b.width+d.Min.X)*4:]
		for i, v := range sum {
			out[i] = byte(min(max(v+0.5, 0), 255))
		}
	}
}

// Each span contains two partial edge pixels and zero or more whole
// pixels between them. Keep the four sums in registers across each span.
func sampleBGRARow(dst []float32, pixels []byte, columns []areaSpan) {
	for x, span := range columns {
		p := pixels[span.first*4 : (span.last+1)*4]
		w := span.head * span.scale
		b, g, r, a := float32(p[0])*w, float32(p[1])*w, float32(p[2])*w, float32(p[3])*w
		for i := 4; i < len(p); i += 4 {
			w = span.scale
			if i == len(p)-4 {
				w *= span.tail
			}
			q := p[i : i+4]
			b += float32(q[0]) * w
			g += float32(q[1]) * w
			r += float32(q[2]) * w
			a += float32(q[3]) * w
		}
		out := dst[x*4 : x*4+4]
		out[0], out[1], out[2], out[3] = b, g, r, a
	}
}
