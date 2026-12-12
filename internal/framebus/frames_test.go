package framebus

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

func mapping(t *testing.T) (string, *Buffer) {
	t.Helper()
	_, size, err := Layout(7, 5)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, size)
	if err = Initialize(data, 7, 5); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frame.shm")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return path, b
}
func TestEmptyMappingAndHeaderValidation(t *testing.T) {
	_, b := mapping(t)
	if _, err := b.Acquire(0); !errors.Is(err, ErrNoFrame) {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Acquire(0); err == nil {
		t.Fatal("closed mapping acquired")
	}
	_, size, _ := Layout(1, 1)
	data := make([]byte, size)
	Initialize(data, 1, 1)
	binary.LittleEndian.PutUint64(data[48:], ^uint64(0))
	if _, err := attach(data, nil); err == nil {
		t.Fatal("invalid slot size accepted")
	}
	for _, dims := range [][2]int{{0, 1}, {1, 0}, {8193, 1}, {1, 8193}} {
		if _, _, err := Layout(dims[0], dims[1]); err == nil {
			t.Fatal("invalid dimensions", dims)
		}
	}
}

func TestDamageRequiresPreviousPublication(t *testing.T) {
	_, b := mapping(t)
	binary.LittleEndian.PutUint64(b.data[16:], 4)
	binary.LittleEndian.PutUint64(b.data[136:], 4)
	binary.LittleEndian.PutUint32(b.data[152:], 2)
	delta := []Rect{{1, 2, 3, 1}, {5, 3, 2, 2}}
	for i, r := range delta {
		p := b.data[160+16*i:]
		binary.LittleEndian.PutUint32(p, r.X)
		binary.LittleEndian.PutUint32(p[4:], r.Y)
		binary.LittleEndian.PutUint32(p[8:], r.Width)
		binary.LittleEndian.PutUint32(p[12:], r.Height)
	}
	full := []Rect{{Width: 7, Height: 5}}
	for _, tc := range []struct {
		after uint64
		want  []Rect
	}{{0, full}, {2, full}, {3, delta}} {
		f, err := b.Acquire(tc.after)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.Dirty, tc.want) || &f.Pixels[0] != &b.data[HeaderBytes] || f.Stride != 64 {
			t.Errorf("after %d: damage %v, stride %d, want mapped frame %v", tc.after, f.Dirty, f.Stride, tc.want)
		}
		f.Release()
	}
	f, err := b.AcquireSequence(4)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.Dirty, delta) {
		t.Errorf("exact lease lost producer damage: %v", f.Dirty)
	}
	f.Release()
	if _, err := b.Acquire(4); !errors.Is(err, ErrNoFrame) {
		t.Fatalf("reacquired static frame: %v", err)
	}
	binary.LittleEndian.PutUint32(b.data[176:], ^uint32(0))
	if _, err := b.Acquire(1); err == nil {
		t.Fatal("invalid second rectangle accepted on a gap")
	}
	if b.leases.Load() != 0 || atomic.LoadUint32(b.u32(128)) != 0 {
		t.Fatal("leaked frame pin")
	}
}

func TestSubscriptionDemandIsBoundedAndStopsAtZero(t *testing.T) {
	var last []Demand
	s := NewSubscriptions(func(d []Demand) { last = d })
	full, err := s.Add(Subscription{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	thumb, err := s.Add(Subscription{FPS: 1, Scale: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(last) != 2 || last[0].FPS != 120 || last[1].FPS != 1 {
		t.Fatal(last)
	}
	if _, err = s.Add(Subscription{FPS: 241, Scale: 1}); err == nil {
		t.Fatal("invalid FPS accepted")
	}
	s.Remove(full)
	s.Remove(thumb)
	if len(last) != 0 {
		t.Fatal("work retained after last subscriber")
	}
}
