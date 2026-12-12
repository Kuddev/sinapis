package app

import (
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type textureTarget struct {
	source d3d11Source
	key    uint64
}

func (b *textureTarget) SetD3D11Texture(s d3d11Source, key uint64) {
	b.source, b.key = s, key
}

type testTexture struct {
	ready, released uint64
	closed          int
	failRelease     bool
	abandoned       bool
}

func (t *testTexture) tryAcquire(key uint64) (uintptr, bool) {
	if t.abandoned || key != t.ready {
		return 0, !t.abandoned
	}
	return 42, true
}

func (t *testTexture) release(key uint64) bool {
	t.released = key
	return !t.failRelease
}

func (t *testTexture) close() { t.closed++ }

func textureTestFrame() *uiapi.DisplayFrame {
	return &uiapi.DisplayFrame{
		Frame: &uiapi.Frame{Width: 7, Height: 2, Stride: 64, Revision: 9, BGRA: make([]byte, 128)},
		Descriptor: &uiapi.FrameDescriptor{Path: "pixels", Generation: 5, Sequence: 1, Revision: 9,
			Width: 7, Height: 2, Stride: 64, Format: uiapi.FrameBGRA8, ABIVersion: uiapi.FrameABIVersion},
	}
}

func TestDeviceTextureExactKeyReuseAndRetirement(t *testing.T) {
	var pool texturePool
	var target textureTarget
	var resources []*testTexture
	open := func(device uintptr, name string, w, h uint32) importedTexture {
		if name != "slot2" || w != 7 || h != 2 {
			t.Fatalf("unexpected import %q %dx%d", name, w, h)
		}
		s := &testTexture{ready: target.key}
		resources = append(resources, s)
		return s
	}
	frame := textureTestFrame()
	pool.attach(&target, frame, 2, "slot2", open)
	src := target.source
	if src == nil || target.key != 1 || src.AcquireD3D11(0, 1) != 0 || src.AcquireD3D11(7, 9) != 0 || len(resources) != 0 {
		t.Fatal("imported before receiving the renderer device and exact sequence")
	}
	for range 2 {
		if src.AcquireD3D11(7, 1) != 42 || src.AcquireD3D11(7, 1) != 0 {
			t.Fatal("draw must borrow the view exclusively")
		}
		src.ReleaseD3D11()
	}
	if len(resources) != 1 || resources[0].released != 1 {
		t.Fatal("static redraw must reuse the view and restore the same key")
	}
	frame.Descriptor.Sequence = 1<<33 + 7
	pool.attach(&target, frame, 2, "slot2", open)
	if src.AcquireD3D11(7, 1) != 0 || src.AcquireD3D11(7, target.key) != 0 {
		t.Fatal("late draw or unready producer used a stale texture")
	}
	resources[0].ready = target.key
	if src.AcquireD3D11(7, target.key) != 42 || len(resources) != 1 {
		t.Fatal("missed slot reuse after sequence gap")
	}
	src.ReleaseD3D11()
	if resources[0].released != target.key || src.AcquireD3D11(8, target.key) != 42 || resources[0].closed != 1 {
		t.Fatal("truncated key or reused texture across D3D11 devices")
	}
	src.ReleaseD3D11()
	frame.Descriptor.Generation++
	frame.Descriptor.Sequence = 1
	pool.attach(&target, frame, 2, "slot2", open)
	if resources[1].closed != 1 || src.AcquireD3D11(8, 1) != 0 || target.source.AcquireD3D11(8, 1) != 42 {
		t.Fatal("stale command crossed mapping generation")
	}
	pool.close()
	pool.close()
	if resources[2].released != 1 || resources[2].closed != 1 || target.source.AcquireD3D11(8, 1) != 0 {
		t.Fatal("retired mapping retained an active view")
	}
}

func TestDeviceTextureFallback(t *testing.T) {
	var pool texturePool
	defer pool.close()
	var target textureTarget
	opens := 0
	broken := &testTexture{ready: 1, failRelease: true}
	abandoned := &testTexture{ready: 1, abandoned: true}
	open := func(device uintptr, _ string, _, _ uint32) importedTexture {
		opens++
		if device == 1 {
			return nil
		}
		if device == 3 {
			return abandoned
		}
		return broken
	}
	f := textureTestFrame()
	pool.attach(&target, f, 3, "slot", open)
	pool.attach(&target, f, 0, "", open)
	f.Descriptor.Width++
	pool.attach(&target, f, 0, "slot", open)
	if target.source != nil {
		t.Fatal("attached invalid slot or mismatched frame")
	}
	f.Descriptor.Width--
	pool.attach(&target, f, 0, "slot", open)
	for range 2 {
		if target.source.AcquireD3D11(1, 1) != 0 {
			t.Fatal("missing texture did not fall back")
		}
	}
	if opens != 1 || target.source.AcquireD3D11(2, 1) != 42 {
		t.Fatal("missing texture probed repeatedly or recovery failed")
	}
	target.source.ReleaseD3D11()
	if target.source.AcquireD3D11(2, 1) != 0 || opens != 2 || broken.closed != 1 {
		t.Fatal("failed mutex release did not retire the texture")
	}
	if target.source.AcquireD3D11(3, 1) != 0 || abandoned.closed != 1 || abandoned.released != 0 {
		t.Fatal("abandoned mutex was retained or released without ownership")
	}
}
