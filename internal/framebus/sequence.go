package framebus

import (
	"encoding/binary"
	"errors"
	"sync/atomic"
)

// AcquireSequence pins the exact sequence promised by a remote owner's lease.
// Unlike Acquire it may select an older published slot. The remote owner must
// retain its lease until this reader releases; a newer latest slot is never
// substituted. Pixels remain shared memory and are not copied. Dirty is relative
// to sequence-1 in this mapping; consumers that skipped it must repaint in full.
func (b *Buffer) AcquireSequence(sequence uint64) (*Frame, error) {
	return b.AcquireSequenceAfter(sequence, sequence-1)
}

// AcquireSequenceAfter reads an exact lease with damage relative to the last
// delivered sequence. Pass zero on first use of a new mapping.
func (b *Buffer) AcquireSequenceAfter(sequence, after uint64) (*Frame, error) {
	b.life.RLock()
	defer b.life.RUnlock()
	if b.closed.Load() {
		return nil, errors.New("frame mapping closed")
	}
	if sequence == 0 {
		return nil, ErrNoFrame
	}
	// Try the published slot first to avoid writing unrelated reader counts.
	// A later publish, a skipped slot or a torn hint can only reorder the
	// search. Still pin and verify the exact sequence before reading pixels.
	first := atomic.LoadUint32(b.u32(24))
	if first >= 3 {
		first = 0
	} else if atomic.LoadUint64(b.u64(16)) > sequence {
		first = (first + 2) % 3
	}
	for attempt := 0; attempt < 8; attempt++ {
		for i := range 3 {
			slot := (int(first) + i) % 3
			offset := 128 + 320*slot
			state := b.u32(offset)
			readers := atomic.LoadUint32(state)
			if readers&writing != 0 || readers >= 1<<20 || !atomic.CompareAndSwapUint32(state, readers, readers+1) {
				continue
			}
			if binary.LittleEndian.Uint64(b.data[offset+8:]) != sequence {
				atomic.AddUint32(state, ^uint32(0))
				continue
			}
			return b.leaseSlot(slot, sequence, after != 0 && sequence == after+1)
		}
	}
	return nil, ErrNoFrame
}
