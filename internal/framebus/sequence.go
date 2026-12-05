package framebus

import (
	"encoding/binary"
	"errors"
	"sync/atomic"
)

// AcquireSequence pins the exact sequence promised by a remote owner's lease.
// Unlike Acquire it may select an older published slot. The remote owner must
// retain its lease until this reader releases; a newer latest slot is never
// substituted. Pixels remain shared memory and are not copied.
func (b *Buffer) AcquireSequence(sequence uint64) (*Frame, error) {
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
			count := int(binary.LittleEndian.Uint32(b.data[offset+24:]))
			if count > 16 {
				atomic.AddUint32(state, ^uint32(0))
				return nil, errors.New("too many dirty rectangles")
			}
			frame := &Frame{Sequence: sequence, TimestampNS: binary.LittleEndian.Uint64(b.data[offset+16:]), Width: b.width, Height: b.height, Stride: b.stride, buffer: b, slot: slot}
			for i := 0; i < count; i++ {
				p := b.data[offset+32+i*16:]
				r := Rect{binary.LittleEndian.Uint32(p), binary.LittleEndian.Uint32(p[4:]), binary.LittleEndian.Uint32(p[8:]), binary.LittleEndian.Uint32(p[12:])}
				if r.X > uint32(b.width) || r.Y > uint32(b.height) || r.Width > uint32(b.width)-r.X || r.Height > uint32(b.height)-r.Y {
					atomic.AddUint32(state, ^uint32(0))
					return nil, errors.New("dirty rectangle exceeds frame")
				}
				frame.Dirty = append(frame.Dirty, r)
			}
			begin := HeaderBytes + slot*b.slotBytes
			frame.Pixels = b.data[begin : begin+b.slotBytes : begin+b.slotBytes]
			b.leases.Add(1)
			return frame, nil
		}
	}
	return nil, ErrNoFrame
}
