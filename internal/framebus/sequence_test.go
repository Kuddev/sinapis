package framebus

import (
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireSequenceValidationAndLeaseCleanup(t *testing.T) {
	for _, invalid := range []string{"zero", "absent", "writing", "readers", "dirty_count", "dirty_bounds"} {
		t.Run(invalid, func(t *testing.T) {
			_, b := mapping(t)
			binary.LittleEndian.PutUint64(b.data[136:], 1)
			seq := uint64(1)
			state := uint32(0)
			switch invalid {
			case "zero":
				seq = 0
			case "absent":
				seq = 2
			case "writing":
				state = writing
			case "readers":
				state = 1 << 20
			case "dirty_count":
				binary.LittleEndian.PutUint32(b.data[152:], 17)
			case "dirty_bounds":
				binary.LittleEndian.PutUint32(b.data[152:], 1)
				binary.LittleEndian.PutUint32(b.data[160:], 8)
			}
			atomic.StoreUint32(b.u32(128), state)
			if frame, err := b.AcquireSequence(seq); err == nil || frame != nil {
				t.Fatalf("accepted invalid slot: frame=%v err=%v", frame, err)
			}
			if atomic.LoadUint32(b.u32(128)) != state || b.leases.Load() != 0 {
				t.Fatal("failed acquire leaked a slot pin")
			}
			if err := b.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := b.AcquireSequence(1); err == nil {
				t.Fatal("acquired a closed mapping")
			}
		})
	}
}

func TestAcquireSequenceConcurrentReaders(t *testing.T) {
	_, b := mapping(t)
	binary.LittleEndian.PutUint64(b.data[136:], 1)
	owner, err := b.AcquireSequence(1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for j := 0; j < 100; j++ {
				frame, err := b.AcquireSequence(1)
				if errors.Is(err, ErrNoFrame) { // Bounded retry under contention.
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				if &frame.Pixels[0] != &owner.Pixels[0] {
					t.Error("sequence reader copied pixels")
				}
				frame.Release()
			}
		})
	}
	wg.Wait()
	if b.leases.Load() != 1 || atomic.LoadUint32(b.u32(128)) != 1 {
		t.Fatal("concurrent reader pins leaked")
	}
	owner.Release()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireSequenceSurvivesContextRetirement(t *testing.T) {
	b, err := Create(filepath.Join(t.TempDir(), "frames"), 7, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	binary.LittleEndian.PutUint64(b.data[136:], 1)
	binary.LittleEndian.PutUint64(b.data[456:], 2)
	b.data[HeaderBytes] = 37
	atomic.StoreUint64(b.u64(16), 2)
	atomic.StoreUint32(b.u32(24), 1)
	first, err := b.AcquireSequence(1)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := b.AcquireSequence(1)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retiring := make(chan (<-chan struct{}), 1)
	go func() {
		<-ctx.Done()
		retiring <- b.Retire()
	}()
	cancel()
	var done <-chan struct{}
	select {
	case done = <-retiring:
	case <-time.After(time.Second):
		t.Fatal("context cancellation did not retire subscription")
	}
	if _, err := b.AcquireSequence(1); err == nil {
		t.Fatal("retired mapping accepted a new exact-sequence reader")
	}
	first.Release()
	select {
	case <-done:
		t.Fatal("retired while another exact-sequence reader retained pixels")
	default:
	}
	if second.Sequence != 1 || second.Pixels[0] != 37 {
		t.Fatal("context cancellation invalidated retained pixels")
	}
	second.Release()
	second.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("last exact-sequence release did not finish retirement")
	}
	if err := b.RetireError(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireSequenceTreatsPublishedSlotAsHint(t *testing.T) {
	_, b := mapping(t)
	binary.LittleEndian.PutUint64(b.data[136+320*2:], 17)
	for _, hint := range []uint32{0, 1, 2, ^uint32(0)} {
		for _, latest := range []uint64{16, 17, 18} {
			atomic.StoreUint32(b.u32(24), hint)
			atomic.StoreUint64(b.u64(16), latest)
			f, err := b.AcquireSequence(17)
			if err != nil || f.slot != 2 {
				t.Fatal("missed exact frame", hint, latest, err)
			}
			f.Release()
			for i := range 3 {
				if atomic.LoadUint32(b.u32(128+320*i)) != 0 {
					t.Fatal("leaked reader pin", i)
				}
			}
		}
	}
}
