package iosbuild

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func buildTestGPTImage(t *testing.T, sector uint64, parts []struct {
	guid       [16]byte
	first, last uint64
	name       string
}) []byte {
	t.Helper()
	totalSectors := uint64(128)
	img := make([]byte, totalSectors*sector)
	numEntries := uint32(128)
	entrySize := uint32(128)
	array := make([]byte, uint64(numEntries)*uint64(entrySize))
	for i, p := range parts {
		raw := array[i*int(entrySize) : (i+1)*int(entrySize)]
		copy(raw[0:16], p.guid[:])
		raw[16] = byte(i + 1)
		binary.LittleEndian.PutUint64(raw[32:40], p.first)
		binary.LittleEndian.PutUint64(raw[40:48], p.last)
		encoded := utf16.Encode([]rune(p.name))
		for j, u := range encoded {
			if 56+j*2+2 > 128 {
				break
			}
			binary.LittleEndian.PutUint16(raw[56+j*2:], u)
		}
	}
	partLBA := uint64(2)
	copy(img[partLBA*sector:], array)
	hdr := img[sector : sector+92]
	copy(hdr[0:8], []byte("EFI PART"))
	binary.LittleEndian.PutUint32(hdr[8:12], 0x00010000)
	binary.LittleEndian.PutUint32(hdr[12:16], 92)
	binary.LittleEndian.PutUint64(hdr[24:32], 1)
	binary.LittleEndian.PutUint64(hdr[32:40], totalSectors-1)
	binary.LittleEndian.PutUint64(hdr[40:48], 34)
	binary.LittleEndian.PutUint64(hdr[48:56], totalSectors-34)
	binary.LittleEndian.PutUint64(hdr[72:80], partLBA)
	binary.LittleEndian.PutUint32(hdr[80:84], numEntries)
	binary.LittleEndian.PutUint32(hdr[84:88], entrySize)
	binary.LittleEndian.PutUint32(hdr[88:92], crc32.ChecksumIEEE(array))
	binary.LittleEndian.PutUint32(hdr[16:20], crc32.ChecksumIEEE(hdr))
	return img
}

func TestParseGPT512And4096Sectors(t *testing.T) {
	otherGUID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	for _, sector := range []uint64{512, 4096} {
		img := buildTestGPTImage(t, sector, []struct {
			guid        [16]byte
			first, last uint64
			name        string
		}{
			{otherGUID, 40, 50, "iBoot"},
			{AppleAPFSPartitionTypeGUID, 51, 90, "Container"},
		})
		path := filepath.Join(t.TempDir(), "Disk.img")
		if err := os.WriteFile(path, img, 0o600); err != nil {
			t.Fatal(err)
		}
		table, err := ParseGPT(bytes.NewReader(img), int64(len(img)))
		if err != nil {
			t.Fatalf("sector=%d: %v", sector, err)
		}
		if table.SectorSize != sector || len(table.Partitions) != 2 {
			t.Fatalf("sector=%d: got %+v", sector, table)
		}
		apfs, err := FindAPFSPartition(path)
		if err != nil {
			t.Fatalf("sector=%d FindAPFSPartition: %v", sector, err)
		}
		if apfs.Index != 2 || apfs.Name != "Container" || apfs.FirstLBA != 51 || apfs.LastLBA != 90 {
			t.Fatalf("unexpected APFS partition: %+v", apfs)
		}
	}
}

func TestParseGPTRejectsCorruptCRC(t *testing.T) {
	img := buildTestGPTImage(t, 4096, []struct {
		guid        [16]byte
		first, last uint64
		name        string
	}{{AppleAPFSPartitionTypeGUID, 40, 80, "Container"}})
	img[4096+80] ^= 0xff
	if _, err := ParseGPT(bytes.NewReader(img), int64(len(img))); err == nil {
		t.Fatal("accepted corrupted GPT header CRC")
	}
}

func TestParseGPTRejectsOverflowPartLBA(t *testing.T) {
	img := buildTestGPTImage(t, 4096, []struct {
		guid        [16]byte
		first, last uint64
		name        string
	}{{AppleAPFSPartitionTypeGUID, 40, 80, "Container"}})
	hdr := img[4096 : 4096+92]
	// 1<<52 * 4096 overflows uint64 to 0; must be rejected before multiplying.
	binary.LittleEndian.PutUint64(hdr[72:80], 1<<52)
	copy(hdr[16:20], []byte{0, 0, 0, 0})
	binary.LittleEndian.PutUint32(hdr[16:20], crc32.ChecksumIEEE(hdr))
	if _, err := ParseGPT(bytes.NewReader(img), int64(len(img))); err == nil {
		t.Fatal("accepted overflowing partLBA")
	}
}

func TestGPTPartitionByteRangeRejectsWraparound(t *testing.T) {
	p := GPTPartition{SectorSize: 512, FirstLBA: 0, LastLBA: ^uint64(0)}
	if _, _, ok := p.ByteRange(); ok {
		t.Fatal("accepted uint64 sector count wraparound")
	}
	p2 := GPTPartition{SectorSize: 512, FirstLBA: ^uint64(0) / 512, LastLBA: ^uint64(0)/512 + 1}
	if _, _, ok := p2.ByteRange(); ok {
		t.Fatal("accepted uint64 offset+size wraparound")
	}
}

