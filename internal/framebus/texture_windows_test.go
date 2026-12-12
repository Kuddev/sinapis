package framebus

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestSharedTextureFollowsExactSlot(t *testing.T) {
	t.Setenv("SINAPIS_D3D11_SHARED", "1")
	path := filepath.Join(t.TempDir(), "pixels")
	b, err := Create(path, 7, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Sequence 7 resides in slot 2 even though slot 0 is now published.
	binary.LittleEndian.PutUint64(b.data[128+320*2+8:], 7)
	copy(b.data[128+320*2+28:], "D3D1")
	binary.LittleEndian.PutUint64(b.data[128+8:], 8)
	atomic.StoreUint64(b.u64(16), 8)
	latest, err := b.Acquire(0)
	if err != nil {
		t.Fatal(err)
	}
	defer latest.Release()
	if got := latest.SharedTexture(); got.Name != "" {
		t.Fatal("unmarked BGRA-only slot exposed a texture", got)
	}
	for _, enabled := range []bool{true, false} {
		if !enabled {
			t.Setenv("SINAPIS_D3D11_SHARED", "")
		}
		client, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := client.AcquireSequence(7)
		if err != nil {
			client.Close()
			t.Fatal(err)
		}
		want := SharedTexture{}
		if enabled {
			want = SharedTexture{Name: fmt.Sprintf(`Local\Sinapis.F7.%x.2`, sha256.Sum256([]byte(path))), Slot: 2}
		}
		if got := frame.SharedTexture(); got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
		frame.Release()
		if frame.SharedTexture().Name != "" {
			t.Error("released frame still exposes a texture")
		}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
