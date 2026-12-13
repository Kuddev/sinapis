package framebus

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestSharedTextureFollowsExactSlot(t *testing.T) {
	t.Setenv("SINAPIS_D3D11_SHARED", "")
	path := filepath.Join(t.TempDir(), "画面 pixels")
	b, err := Create(path, 7, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Sequence 7 resides in slot 2 even though slot 0 is now published.
	b.data[HeaderBytes+2*b.slotBytes] = 42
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
	for _, tc := range []struct {
		setting string
		enabled bool
	}{{"", true}, {"auto", true}, {"1", true}, {"0", false}, {"bad", false}} {
		t.Setenv("SINAPIS_D3D11_SHARED", tc.setting)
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
		if tc.enabled && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
			want = SharedTexture{Name: fmt.Sprintf(`Local\Sinapis.F7.%x.2`, sha256.Sum256([]byte(path))), Slot: 2}
		}
		if got := frame.SharedTexture(); got != want {
			t.Errorf("setting %q: got %+v, want %+v", tc.setting, got, want)
		}
		if frame.Pixels[0] != 42 {
			t.Errorf("setting %q: lost BGRA pixels", tc.setting)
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
