package framebus

import (
	"encoding/binary"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestSharedTextureSlotReuse(t *testing.T) {
	t.Setenv("SINAPIS_D3D11_SHARED", "")
	_, b := mapping(t)
	supported := runtime.GOOS == "windows" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
	// A skipped upload clears reserved2 even if this slot had a texture before.
	for i, tag := range []string{"D3D1", "\x00\x00\x00\x00", "D3D2", "D3D1"} {
		seq := uint64(i + 1)
		copy(b.data[128+28:], tag)
		b.data[HeaderBytes] = byte(seq)
		binary.LittleEndian.PutUint64(b.data[128+8:], seq)
		atomic.StoreUint64(b.u64(16), seq)
		f, err := b.Acquire(seq - 1)
		if err != nil {
			t.Fatal(err)
		}
		marked := tag == "D3D1"
		exposed := f.SharedTexture() != (SharedTexture{})
		if f.hasTexture != marked || exposed != (supported && marked) {
			t.Errorf("sequence %d tag %q: marked=%t texture=%+v", seq, tag, f.hasTexture, f.SharedTexture())
		}
		if f.Pixels[0] != byte(seq) || &f.Pixels[0] != &b.data[HeaderBytes] {
			t.Errorf("sequence %d lost its mapped BGRA fallback", seq)
		}
		f.Release()
	}
}
