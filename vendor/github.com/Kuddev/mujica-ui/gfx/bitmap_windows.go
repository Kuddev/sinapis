package gfx

// D3D11Source lends a BGRA8 shader resource view for exactly one draw on
// the supplied ID3D11Device. Return zero without waiting if unavailable.
// The caller releases each successful borrow, never the COM pointer itself.
type D3D11Source = interface {
	AcquireD3D11(device uintptr, sequence uint64) uintptr
	ReleaseD3D11()
}

// NativeBitmap is the optional Windows companion of a complete stream bitmap.
type NativeBitmap struct {
	Source   D3D11Source
	Sequence uint64
}

// SetD3D11Texture attaches a source that stays valid for the lifetime of Pix.
// The renderer can always fall back to Pix, including on device replacement.
func (b *Bitmap) SetD3D11Texture(source D3D11Source, sequence uint64) {
	b.Native = NativeBitmap{Source: source, Sequence: sequence}
}
