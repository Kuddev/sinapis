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
	for attempt := 0; attempt < 8; attempt++ {
		for slot := 0; slot < 3; slot++ {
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
