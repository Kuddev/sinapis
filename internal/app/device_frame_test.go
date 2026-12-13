package app

import (
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/mujica-ui/gfx"
	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func frameCanvas(m *Model) *ui.DrawContext {
	v := &m.deviceView
	v.stream = &displayStream{id: m.selected, cancel: func() {}}
	v.screenID = gfx.Item(1)
	v.area = gfx.Rect{Width: 1280, Height: 800}
	v.geometry = fitDevice(v.area, 1179, 2556, 1, false)
	return &ui.DrawContext{Canvas: &gfx.Canvas{}}
}

func TestDeviceFrameMappedLeaseAndBitmap(t *testing.T) {
	const w, h = 7, 5
	stride, size, err := framebus.Layout(w, h)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, size)
	if err := framebus.Initialize(data, w, h); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		slot := data[128+320*i:]
		binary.LittleEndian.PutUint64(slot[8:], uint64(i+1))
		binary.LittleEndian.PutUint32(slot[24:], 1)
		binary.LittleEndian.PutUint32(slot[36:], 1)
		binary.LittleEndian.PutUint32(slot[40:], w)
		binary.LittleEndian.PutUint32(slot[44:], 1)
		data[framebus.HeaderBytes+stride*h*i+stride] = byte(i + 1)
	}
	path := filepath.Join(t.TempDir(), "pixels")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	buf, err := framebus.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer buf.Close()
	m, _ := displayModel()
	defer m.Close()
	d := frameCanvas(m)
	v := &m.deviceView
	deliver := func(seq uint64) *framebus.Frame {
		t.Helper()
		f, err := buf.AcquireSequence(seq)
		if err != nil {
			t.Fatal(err)
		}
		v.stream.publish(uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
			Frame: &uiapi.Frame{Revision: seq, Width: w, Height: h, Stride: stride, BGRA: f.Pixels},
			Descriptor: &uiapi.FrameDescriptor{Path: path, Generation: 1, Sequence: seq, Revision: seq,
				Width: w, Height: h, Stride: uint32(stride), ABIVersion: uiapi.FrameABIVersion, Format: uiapi.FrameBGRA8},
			Dirty: f.Dirty, Release: f.Release,
		}}, func() {})
		m.drainDisplay()
		return f
	}
	paint := func(f *framebus.Frame) gfx.Bitmap {
		t.Helper()
		d.Canvas.Reset()
		v.paint(d)
		v.releaseRetired()
		if len(d.Canvas.Images()) != 1 {
			t.Fatalf("expected one bitmap, got %d", len(d.Canvas.Images()))
		}
		bm := d.Canvas.Images()[0].Bitmap
		if !bm.Stream || bm.ID == 0 || bm.Width != w || bm.Height != h || bm.Stride != stride ||
			&bm.Pix[0] != &f.Pixels[0] || bm.Pix[stride] != byte(f.Sequence) {
			t.Fatal("bitmap did not retain the padded mapping")
		}
		return bm
	}
	first := deliver(1)
	if r, base := v.frameDamage(); !r.Empty() || base != 0 {
		t.Fatal("first frame requested a delta")
	}
	bm := paint(first)
	if duplicate := deliver(1); duplicate.Pixels != nil {
		t.Fatal("duplicate lease retained")
	}
	if again := paint(first); again.ID != bm.ID || again.Version != bm.Version {
		t.Fatal("static repaint changed bitmap identity")
	}
	second := deliver(2)
	if r, base := v.frameDamage(); r != image.Rect(0, 1, w, 2) || base != bm.Version {
		t.Fatalf("consecutive damage: %v, base %d", r, base)
	}
	third := deliver(3)
	if first.Pixels == nil || second.Pixels != nil {
		t.Fatal("must keep only the displayed and latest leases")
	}
	if r, base := v.frameDamage(); !r.Empty() || base != 0 {
		t.Fatal("delta applied to a skipped paint")
	}
	if latest := paint(third); latest.ID != bm.ID || latest.Version == bm.Version || first.Pixels != nil || !latest.Dirty.Empty() || latest.BaseVersion != 0 {
		t.Fatal("bitmap not replaced or old lease retained")
	}
	done := buf.Retire()
	v.retireFrame()
	select {
	case <-done:
		t.Fatal("unmapped pixels still on canvas")
	default:
	}
	d.Canvas.Reset()
	v.releaseRetired()
	select {
	case <-done:
		if err := buf.RetireError(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("last lease not released")
	}
}

func damageView() *deviceView {
	frame := func(seq uint64) *uiapi.DisplayFrame {
		return &uiapi.DisplayFrame{
			Frame: &uiapi.Frame{Revision: seq, Width: 100, Height: 80, Stride: 448},
			Descriptor: &uiapi.FrameDescriptor{Path: "pixels", Generation: 3, Sequence: seq + 9, Revision: seq,
				Width: 100, Height: 80, Stride: 448},
			Dirty: []framebus.Rect{{X: 12, Y: 8, Width: 8, Height: 3}, {X: 4, Y: 9, Width: 6, Height: 6}},
		}
	}
	stream := &displayStream{}
	return &deviceView{
		stream: stream, bitmapStream: stream, screenID: gfx.Item(1), version: 27,
		bitmap:  gfx.Bitmap{ID: gfx.Item(1).Bits(), Version: 26, Width: 100, Height: 80, Stride: 448},
		retired: []*uiapi.DisplayFrame{frame(10)}, frame: frame(11),
	}
}

func TestDeviceFrameDrawUsesPrecedingBitmap(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	d := frameCanvas(m)
	v := &m.deviceView
	pair := damageView()
	for _, f := range []*uiapi.DisplayFrame{pair.retired[0], pair.frame} {
		f.Frame.BGRA = make([]byte, f.Frame.Stride*f.Frame.Height)
		v.stream.publish(uiapi.DisplayUpdate{Frame: f}, func() {})
		m.drainDisplay()
		d.Canvas.Reset()
		v.paint(d)
		v.releaseRetired()
	}
	images := d.Canvas.Images()
	if len(images) != 1 {
		t.Fatal("expected one streaming image", len(images))
	}
	bm := images[0].Bitmap
	if !bm.Stream || bm.Dirty != image.Rect(4, 8, 20, 15) || bm.BaseVersion != 1 || bm.Version != 2 || &bm.Pix[0] != &pair.frame.Frame.BGRA[0] {
		t.Fatal("mapped delta was not passed to the renderer", bm.Dirty, bm.BaseVersion, bm.Version)
	}
}

func TestDeviceFrameDamage(t *testing.T) {
	v := damageView()
	if r, base := v.frameDamage(); r != image.Rect(4, 8, 20, 15) || base != 26 {
		t.Fatalf("union: %v, base %d", r, base)
	}
	v.frame.Dirty = []framebus.Rect{{Width: 100, Height: 40}}
	if r, base := v.frameDamage(); r != image.Rect(0, 0, 100, 40) || base != 26 {
		t.Fatalf("half-frame: %v, base %d", r, base)
	}
	for name, change := range map[string]func(*deviceView){
		"reconnect":  func(v *deviceView) { v.stream = &displayStream{} },
		"screen":     func(v *deviceView) { v.screenID = gfx.Item(2) },
		"version":    func(v *deviceView) { v.version++ },
		"wrap":       func(v *deviceView) { v.version, v.bitmap.Version = 0, ^uint32(0) },
		"descriptor": func(v *deviceView) { v.frame.Descriptor = nil },
		"path":       func(v *deviceView) { v.frame.Descriptor.Path = "other" },
		"generation": func(v *deviceView) { v.frame.Descriptor.Generation++ },
		"sequence":   func(v *deviceView) { v.frame.Descriptor.Sequence++ },
		"revision":   func(v *deviceView) { v.frame.Frame.Revision++ },
		"resize":     func(v *deviceView) { v.frame.Frame.Width++ },
		"stride":     func(v *deviceView) { v.frame.Frame.Stride += 64 },
		"absent":     func(v *deviceView) { v.frame.Dirty = nil },
		"empty":      func(v *deviceView) { v.frame.Dirty[1].Width = 0 },
		"overflow":   func(v *deviceView) { v.frame.Dirty[1].X = ^uint32(0) },
		"outside":    func(v *deviceView) { v.frame.Dirty[1].Height = 80 },
		"large":      func(v *deviceView) { v.frame.Dirty = []framebus.Rect{{Width: 100, Height: 41}} },
		"sparse":     func(v *deviceView) { v.frame.Dirty[1] = framebus.Rect{X: 99, Y: 79, Width: 1, Height: 1} },
		"count": func(v *deviceView) {
			for len(v.frame.Dirty) < 9 {
				v.frame.Dirty = append(v.frame.Dirty, v.frame.Dirty[0])
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			v := damageView()
			change(v)
			if r, base := v.frameDamage(); !r.Empty() || base != 0 {
				t.Fatalf("expected full upload, got %v, base %d", r, base)
			}
		})
	}
}

func BenchmarkDeviceFrameDamage(b *testing.B) {
	v := damageView()
	b.ReportAllocs()
	for b.Loop() {
		if r, base := v.frameDamage(); r != image.Rect(4, 8, 20, 15) || base != 26 {
			b.Fatal(r, base)
		}
	}
}

// Measure window-thread consumption and retained draw commands, excluding
// producer writes, transport allocation and platform-specific GPU uploads.
func BenchmarkDeviceFrame(b *testing.B) {
	const w, h = 1179, 2556
	stride, _, err := framebus.Layout(w, h)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		frames int
	}{{"StaticRepaint", 0}, {"New", 1}, {"Burst", 2}} {
		b.Run(tc.name, func(b *testing.B) {
			m, _ := displayModel()
			defer m.Close()
			d := frameCanvas(m)
			v := &m.deviceView
			var slots [3]uiapi.DisplayUpdate
			for i := range slots {
				f := &uiapi.Frame{Width: w, Height: h, Stride: stride, BGRA: make([]byte, stride*h)}
				slots[i].Frame = &uiapi.DisplayFrame{Frame: f, Release: func() {}}
			}
			next := func() {
				update := &slots[v.sequence%3]
				update.Frame.Frame.Revision = v.sequence + 1
				v.stream.publish(*update, func() {})
				m.drainDisplay()
			}
			paint := func() {
				d.Canvas.Reset()
				v.paint(d)
				v.releaseRetired()
			}
			for range 8 {
				next()
				paint()
			}
			b.ReportAllocs()
			for b.Loop() {
				for range tc.frames {
					next()
				}
				paint()
			}
		})
	}
}

func TestDeviceFrameRotateRetiresAfterPaint(t *testing.T) {
	m, _ := displayModel()
	defer m.Close()
	d := frameCanvas(m)
	v := &m.deviceView
	var releases [4]int
	show := func(gen, rev uint64, w, h int) {
		v.stream.publish(uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
			Frame:      &uiapi.Frame{Width: w, Height: h, Stride: 4 * w, BGRA: make([]byte, w*h*4), Revision: rev},
			Descriptor: &uiapi.FrameDescriptor{Path: "display", Generation: gen, Sequence: 1, Revision: rev},
			Dirty:      []framebus.Rect{{Width: 1, Height: 1}}, Release: func() { releases[rev]++ },
		}}, func() {})
		m.drainDisplay()
	}
	show(1, 1, 393, 852)
	v.paint(d)
	v.input.send = nil
	v.input.touch = true
	show(2, 2, 852, 393)
	if v.input.touch || v.input.sequence != 1 || releases[1] != 0 || len(v.frame.Dirty) != 0 {
		t.Fatal(releases, v.input.touch)
	}
	show(1, 3, 393, 852)
	if releases[3] != 1 || v.frame.Descriptor.Generation != 2 {
		t.Fatal("stale lease admitted")
	}
	d.Canvas.Reset()
	v.paint(d)
	v.releaseRetired()
	if v.bitmap.BaseVersion != 0 || v.bitmap.Width != 852 || releases[1] != 1 || releases[2] != 0 {
		t.Fatal(releases, v.bitmap.Width)
	}
}
