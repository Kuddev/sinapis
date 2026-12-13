package framebus

import (
	"encoding/binary"
	"path/filepath"
	"testing"
)

func BenchmarkFrameAcquire(b *testing.B) {
	buf, err := Create(filepath.Join(b.TempDir(), "frames"), 1179, 2556)
	if err != nil {
		b.Fatal(err)
	}
	defer buf.Close()
	binary.LittleEndian.PutUint64(buf.data[16:], 3)
	binary.LittleEndian.PutUint64(buf.data[136:], 3)
	for _, tc := range []struct {
		name  string
		after uint64
		count uint32
	}{{"Static", 3, 1}, {"Dirty", 2, 1}, {"Dirty8", 2, 8}, {"Gap8", 1, 8}} {
		b.Run(tc.name, func(b *testing.B) {
			binary.LittleEndian.PutUint32(buf.data[152:], tc.count)
			for i := range tc.count {
				p := buf.data[160+16*i:]
				binary.LittleEndian.PutUint32(p[4:], 80*i)
				binary.LittleEndian.PutUint32(p[8:], 1179)
				binary.LittleEndian.PutUint32(p[12:], 32)
			}
			b.ReportAllocs()
			for b.Loop() {
				f, err := buf.Acquire(tc.after)
				if tc.after == 3 {
					if err != ErrNoFrame {
						b.Fatal("acquired static frame", err)
					}
					continue
				}
				if err != nil {
					b.Fatal(err)
				}
				f.Release()
			}
		})
	}
}

// Measure lease acquisition separately from bytes actually read by the consumer.
func BenchmarkFrameRead(b *testing.B) {
	buf, err := Create(filepath.Join(b.TempDir(), "frames"), 1179, 2556)
	if err != nil {
		b.Fatal(err)
	}
	defer buf.Close()
	binary.LittleEndian.PutUint64(buf.data[16:], 1)
	binary.LittleEndian.PutUint64(buf.data[136:], 1)
	binary.LittleEndian.PutUint32(buf.data[152:], 1)
	binary.LittleEndian.PutUint32(buf.data[168:], 1179)
	binary.LittleEndian.PutUint32(buf.data[172:], 2556)
	for _, read := range []bool{false, true} {
		name := "Lease"
		if read {
			name = "Scan"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			if read {
				b.SetBytes(int64(buf.slotBytes))
			}
			for b.Loop() {
				f, err := buf.AcquireSequence(1)
				if err != nil {
					b.Fatal(err)
				}
				if read {
					var sum uint64
					for _, v := range f.Pixels {
						sum += uint64(v)
					}
					if sum != 0 {
						b.Fatal("unexpected pixel")
					}
				}
				f.Release()
			}
		})
	}
}
