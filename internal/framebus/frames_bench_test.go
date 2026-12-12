package framebus

import (
	"encoding/binary"
	"path/filepath"
	"testing"
)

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
