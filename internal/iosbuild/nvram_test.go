package iosbuild

import (
	"bytes"
	"encoding/binary"
	"hash/adler32"
	"testing"
)

func nvramFixture() []byte {
	data := make([]byte, 16384+2*8192)
	for _, base := range []int{16384, 16384 + 8192} {
		bank := data[base : base+8192]
		bank[0] = 0x5a
		binary.BigEndian.PutUint16(bank[2:], 8192/16)
		copy(bank[4:], "nvram")
		bank[1] = chrpChecksum(bank[:16])
		part := bank[32:]
		part[0] = 0x70
		binary.BigEndian.PutUint16(part[2:], (8192-32)/16)
		copy(part[4:], "common")
		part[1] = chrpChecksum(part[:16])
		copy(part[16:], []byte("other=preserved\x00auto-boot=false\x00boot-args=rd=md0 nand-enable-reformat=1\x00one-time-boot-command=device-recovery\x00\x00"))
		binary.LittleEndian.PutUint32(bank[16:], adler32.Checksum(bank[20:]))
	}
	return data
}

func TestBootNVRAMPreservesBanksAndClearsRestoreState(t *testing.T) {
	source := nvramFixture()
	result, n, err := ConfigureBootNVRAM(source, true)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if !bytes.Contains(result, []byte("auto-boot=true")) || bytes.Contains(result, []byte("boot-args=")) || bytes.Contains(result, []byte("one-time-boot-command=")) || !bytes.Contains(result, []byte("other=preserved")) {
		t.Fatal("incorrect boot environment")
	}
	if !bytes.Contains(source, []byte("auto-boot=false")) {
		t.Fatal("input modified")
	}
	again, n, err := ConfigureBootNVRAM(result, true)
	if err != nil || n != 0 || !bytes.Equal(again, result) {
		t.Fatal("not idempotent", n, err)
	}
	off, n, err := ConfigureBootNVRAM(result, false)
	if err != nil || n != 2 || !bytes.Contains(off, []byte("auto-boot=false")) {
		t.Fatal(n, err)
	}
}

func TestBootNVRAMRejectsCorruptBanksWithoutOutput(t *testing.T) {
	source := nvramFixture()
	source[16384+100] ^= 1
	source[16384+8192+100] ^= 1
	if out, _, err := ConfigureBootNVRAM(source, true); err == nil || out != nil {
		t.Fatal("corrupt banks accepted", err)
	}
}
