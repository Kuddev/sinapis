package app

import "github.com/Kuddev/sinapis/internal/uiapi"

// The Windows renderer borrows an SRV on its own device for a single draw.
type d3d11Source = interface {
	AcquireD3D11(device uintptr, sequence uint64) uintptr
	ReleaseD3D11()
}

type d3d11Bitmap interface {
	SetD3D11Texture(source d3d11Source, sequence uint64)
}

type importedTexture interface {
	tryAcquire(sequence uint64) (view uintptr, usable bool)
	release(sequence uint64) bool
	close()
}

type importTexture func(device uintptr, name string, width, height uint32) importedTexture

type textureSlot struct {
	open          importTexture
	name          string
	width, height uint32
	device        uintptr
	texture       importedTexture
	sequence      uint64
	held          bool
}

func (s *textureSlot) drop() {
	if s.texture != nil {
		s.texture.close()
		s.texture = nil
	}
}

func (s *textureSlot) AcquireD3D11(device uintptr, sequence uint64) uintptr {
	if device == 0 || sequence == 0 || sequence != s.sequence || s.held {
		return 0
	}
	if device != s.device {
		s.drop()
		// A missing companion is normal on a CPU-only producer. Probe once
		// per slot and device, never on every repaint.
		s.device = device
		s.texture = s.open(device, s.name, s.width, s.height)
	}
	if s.texture == nil {
		return 0
	}
	view, usable := s.texture.tryAcquire(sequence)
	if !usable {
		s.drop()
		return 0
	}
	s.held = view != 0
	return view
}

func (s *textureSlot) ReleaseD3D11() {
	if s.held {
		s.held = false
		// Return the same key: the frame may be redrawn or skipped by any
		// number of readers before the writer reclaims this slot.
		if !s.texture.release(s.sequence) {
			s.drop()
		}
	}
}

type texturePool struct {
	path       string
	generation uint64
	slots      [3]*textureSlot
}

func (p *texturePool) close() {
	if p.path == "" {
		return
	}
	for _, s := range p.slots {
		if s == nil {
			continue
		}
		s.ReleaseD3D11()
		s.drop()
		// A retained draw command from this mapping must not sample a new
		// mapping that restarts the sequence at the same value.
		*s = textureSlot{}
	}
	*p = texturePool{}
}

func (p *texturePool) attach(target d3d11Bitmap, frame *uiapi.DisplayFrame, slot int, name string, open importTexture) {
	d, f := frame.Descriptor, frame.Frame
	if d == nil || f == nil || d.Sequence == 0 || d.Generation == 0 || d.Path == "" ||
		d.Revision != f.Revision || d.Width != uint32(f.Width) || d.Height != uint32(f.Height) ||
		d.Stride != uint32(f.Stride) || d.ABIVersion != uiapi.FrameABIVersion || d.Format != uiapi.FrameBGRA8 ||
		slot < 0 || slot >= len(p.slots) || name == "" {
		return
	}
	if p.path != d.Path || p.generation != d.Generation {
		p.close()
		p.path, p.generation = d.Path, d.Generation
	}
	s := p.slots[slot]
	if s == nil {
		s = &textureSlot{open: open, name: name, width: d.Width, height: d.Height}
		p.slots[slot] = s
	}
	if s.held || s.name != name || s.width != d.Width || s.height != d.Height || d.Sequence < s.sequence {
		return
	}
	s.sequence = d.Sequence
	target.SetD3D11Texture(s, d.Sequence)
}
