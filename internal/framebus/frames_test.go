package framebus

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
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
