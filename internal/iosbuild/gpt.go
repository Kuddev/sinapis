package iosbuild

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"unicode/utf16"
)

// AppleAPFSPartitionTypeGUID is the canonical GPT partition type GUID for an
// Apple APFS container: 7C3457EF-0000-11AA-AA11-00306543ECAC (mixed-endian on disk).
var AppleAPFSPartitionTypeGUID = [16]byte{
	0xef, 0x57, 0x34, 0x7c,
	0x00, 0x00,
	0xaa, 0x11,
	0xaa, 0x11,
	0x00, 0x30, 0x65, 0x43, 0xec, 0xac,
}

type GPTPartition struct {
	Index      uint32 // 1-based GPT partition number
	SectorSize uint64
	TypeGUID   [16]byte
	UniqueGUID [16]byte
	FirstLBA   uint64
	LastLBA    uint64
	Attributes uint64
	Name       string
}

// ByteRange returns the validated byte offset and byte size of the partition.
func (p GPTPartition) ByteRange() (offset uint64, size uint64, ok bool) {
	if p.SectorSize == 0 || p.LastLBA < p.FirstLBA {
		return 0, 0, false
	}
	sectors := p.LastLBA - p.FirstLBA + 1
	if sectors == 0 || p.FirstLBA > ^uint64(0)/p.SectorSize || sectors > ^uint64(0)/p.SectorSize {
		return 0, 0, false
	}
	offset = p.FirstLBA * p.SectorSize
	size = sectors * p.SectorSize
	if offset > ^uint64(0)-size {
		return 0, 0, false
	}
	return offset, size, true
}

type GPTTable struct {
	SectorSize uint64
	Partitions []GPTPartition
}

// ParseGPT reads a GUID Partition Table from r, probing both 4096-byte (iOS
// Disk.img) and 512-byte logical sector layouts, verifying header and entry CRCs.
func ParseGPT(r io.ReaderAt, imageSize int64) (GPTTable, error) {
	if imageSize < 1024 {
		return GPTTable{}, errors.New("image too small to contain GPT")
	}
	var lastErr error
	for _, sector := range []uint64{4096, 512} {
		if int64(sector*2) > imageSize {
			continue
		}
		table, err := parseGPTAtSector(r, imageSize, sector)
		if err == nil {
			return table, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return GPTTable{}, errors.New("no valid GPT header found")
	}
	return GPTTable{}, lastErr
}

func parseGPTAtSector(r io.ReaderAt, imageSize int64, sector uint64) (GPTTable, error) {
	var hdr [92]byte
	if _, err := r.ReadAt(hdr[:], int64(sector)); err != nil {
		return GPTTable{}, err
	}
	if !bytes.Equal(hdr[0:8], []byte("EFI PART")) {
		return GPTTable{}, fmt.Errorf("missing EFI PART signature at sector %d", sector)
	}
	headerSize := binary.LittleEndian.Uint32(hdr[12:16])
	if headerSize < 92 || uint64(headerSize) > sector {
		return GPTTable{}, fmt.Errorf("invalid GPT header size %d", headerSize)
	}
	fullHdr := make([]byte, headerSize)
	if _, err := r.ReadAt(fullHdr, int64(sector)); err != nil {
		return GPTTable{}, err
	}
	expectedHdrCRC := binary.LittleEndian.Uint32(fullHdr[16:20])
	copy(fullHdr[16:20], []byte{0, 0, 0, 0})
	if crc32.ChecksumIEEE(fullHdr) != expectedHdrCRC {
		return GPTTable{}, fmt.Errorf("GPT header CRC mismatch at sector %d", sector)
	}
	partLBA := binary.LittleEndian.Uint64(hdr[72:80])
	numEntries := binary.LittleEndian.Uint32(hdr[80:84])
	entrySize := binary.LittleEndian.Uint32(hdr[84:88])
	expectedArrayCRC := binary.LittleEndian.Uint32(hdr[88:92])
	if numEntries == 0 || numEntries > 4096 || entrySize < 128 || entrySize > 4096 {
		return GPTTable{}, fmt.Errorf("invalid GPT entry geometry count=%d size=%d", numEntries, entrySize)
	}
	maxLBA := uint64(imageSize) / sector
	if partLBA > maxLBA {
		return GPTTable{}, errors.New("GPT partition array LBA exceeds image bounds")
	}
	arrayOffset := partLBA * sector
	arrayLen := uint64(numEntries) * uint64(entrySize)
	if arrayOffset > uint64(imageSize) || arrayLen > uint64(imageSize)-arrayOffset {
		return GPTTable{}, errors.New("GPT partition array exceeds image bounds")
	}
	arrayBuf := make([]byte, arrayLen)
	if _, err := r.ReadAt(arrayBuf, int64(arrayOffset)); err != nil {
		return GPTTable{}, err
	}
	if crc32.ChecksumIEEE(arrayBuf) != expectedArrayCRC {
		return GPTTable{}, errors.New("GPT partition entry array CRC mismatch")
	}
	var parts []GPTPartition
	var zeroGUID [16]byte
	for i := uint32(0); i < numEntries; i++ {
		raw := arrayBuf[uint64(i)*uint64(entrySize) : uint64(i+1)*uint64(entrySize)]
		var typeGUID, uniqueGUID [16]byte
		copy(typeGUID[:], raw[0:16])
		if typeGUID == zeroGUID {
			continue
		}
		copy(uniqueGUID[:], raw[16:32])
		first := binary.LittleEndian.Uint64(raw[32:40])
		last := binary.LittleEndian.Uint64(raw[40:48])
		if first > last || last >= maxLBA {
			return GPTTable{}, fmt.Errorf("GPT partition %d LBA range [%d, %d] out of bounds", i+1, first, last)
		}
		attrs := binary.LittleEndian.Uint64(raw[48:56])
		name := decodeUTF16LE(raw[56:128])
		parts = append(parts, GPTPartition{
			Index:      i + 1,
			SectorSize: sector,
			TypeGUID:   typeGUID,
			UniqueGUID: uniqueGUID,
			FirstLBA:   first,
			LastLBA:    last,
			Attributes: attrs,
			Name:       name,
		})
	}
	return GPTTable{SectorSize: sector, Partitions: parts}, nil
}

func decodeUTF16LE(raw []byte) string {
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		v := binary.LittleEndian.Uint16(raw[i : i+2])
		if v == 0 {
			break
		}
		units = append(units, v)
	}
	return strings.TrimSpace(string(utf16.Decode(units)))
}

// FindAPFSPartition returns the 1-based GPT partition index of the first Apple
// APFS container partition in path.
func FindAPFSPartition(path string) (GPTPartition, error) {
	f, err := os.Open(path)
	if err != nil {
		return GPTPartition{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return GPTPartition{}, err
	}
	table, err := ParseGPT(f, info.Size())
	if err != nil {
		return GPTPartition{}, err
	}
	for _, p := range table.Partitions {
		if p.TypeGUID == AppleAPFSPartitionTypeGUID {
			return p, nil
		}
	}
	return GPTPartition{}, errors.New("no Apple APFS partition found in GPT")
}
