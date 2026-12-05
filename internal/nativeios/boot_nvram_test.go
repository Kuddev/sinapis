package nativeios

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/adler32"
	"os"
	"path/filepath"
	"testing"
)

func bootNVRAMFixture() []byte {
	data := make([]byte, 16384+8192)
	for i, word := range []uint32{0x53105d49, 0x11000529, 0xb9000d69} {
		binary.LittleEndian.PutUint32(data[64+4*i:], word)
	}
	bank := data[16384:]
	bank[0] = 0x5a
	binary.BigEndian.PutUint16(bank[2:], 8192/16)
	copy(bank[4:], "nvram")
	checksum := uint16(bank[0])
	for _, b := range bank[2:16] {
		checksum += uint16(b)
		checksum = (checksum + (checksum >> 8)) & 255
	}
	bank[1] = byte(checksum)
	part := bank[32:]
	part[0] = 0x70
	binary.BigEndian.PutUint16(part[2:], (8192-32)/16)
	copy(part[4:], "common")
	copy(part[16:], []byte("auto-boot=false\x00boot-args=rd=md0\x00\x00"))
	binary.LittleEndian.PutUint32(bank[16:], adler32.Checksum(bank[20:]))
	return data
}

func TestNormalBootNVRAMAppliesScaleBeforePublishing(t *testing.T) {
	directory := t.TempDir()
	name := filepath.Join(directory, "nvram.bin")
	source := bootNVRAMFixture()
	if err := os.WriteFile(name, source, 0600); err != nil {
		t.Fatal(err)
	}
	if err := setBootNVRAM(context.Background(), directory, false, 0); err != nil {
		t.Fatal(err)
	}
	recovery, _ := os.ReadFile(name)
	if binary.LittleEndian.Uint32(recovery[68:]) != 0x11000529 {
		t.Fatal("recovery changed the display instruction")
	}
	if err := setBootNVRAM(context.Background(), directory, true, 1); err != nil {
		t.Fatal(err)
	}
	ready, _ := os.ReadFile(name)
	if binary.LittleEndian.Uint32(ready[68:]) != 0x52800029 || !bytes.Contains(ready, []byte("auto-boot=true\x00")) || bytes.Contains(ready, []byte("boot-args=")) {
		t.Fatal("normal boot did not prepare the selected scale and boot environment")
	}
	if err := setBootNVRAM(context.Background(), directory, true, 0); err == nil {
		t.Fatal("invalid scale accepted")
	}
	unchanged, _ := os.ReadFile(name)
	if !bytes.Equal(unchanged, ready) {
		t.Fatal("failed scale validation replaced NVRAM")
	}
}
