package framebus

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCreatedMappingRetiresAfterFinalLease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frames")
	b, err := Create(path, 7, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Create(path, 1, 1); err == nil {
		t.Fatal("overwrote active mapping")
	}
	b.data[HeaderBytes] = 123
	binary.LittleEndian.PutUint64(b.data[128+8:], 1)
	atomic.StoreUint64(b.u64(16), 1)
	frame, err := b.Acquire(0)
	if err != nil {
		t.Fatal(err)
	}
	done := b.Retire()
	if again := b.Retire(); again != done {
		t.Fatal("retirement not idempotent")
	}
	select {
	case <-done:
		t.Fatal("retired pinned pixels")
	default:
	}
	if _, err := b.Acquire(0); err == nil {
		t.Fatal("accepted reader after retirement")
	}
	if frame.Pixels[0] != 123 {
		t.Fatal("lease changed")
	}
	frame.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("mapping not released")
	}
	if err := b.RetireError(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestCreatedMappingRetiresWithoutReaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frames")
	b, err := Create(path, 1170, 2532)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.Retire():
	case <-time.After(time.Second):
		t.Fatal("idle mapping not released")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}
