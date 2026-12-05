package iosbuild

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/adler32"
)

// ConfigureBootNVRAM updates verified Apple NVRAM banks. The caller publishes
// the result atomically while holding the stopped VM's ownership lock.
// The format follows vphone-linux's pinned tools/nvram-autoboot.py.
func ConfigureBootNVRAM(source []byte, autoBoot bool) ([]byte, int, error) {
	if len(source) < 8192 || len(source) > 64<<20 {
		return nil, 0, errors.New("invalid NVRAM storage size")
	}
	type bank struct{ base, size int }
	var banks []bank
	for base := 0; base+32 <= len(source); base += 16 {
		header := source[base : base+32]
		if header[0] != 0x5a || nvramName(header[4:16]) != "nvram" || chrpChecksum(header[:16]) != header[1] {
			continue
		}
		if len(banks) > 0 && base < banks[len(banks)-1].base+banks[len(banks)-1].size {
			continue
		}
		for _, size := range []int{0x80000, 0x100000, 0x40000, 0x10000, 0x2000} {
			if base+size <= len(source) && adler32.Checksum(source[base+20:base+size]) == binary.LittleEndian.Uint32(header[16:]) {
				banks = append(banks, bank{base, size})
				break
			}
		}
	}
	if len(banks) == 0 {
		return nil, 0, errors.New("no NVRAM bank with valid checksums")
	}
	out := bytes.Clone(source)
	changed := 0
	for _, b := range banks {
		start, end := 0, 0
		for offset := 32; offset+16 <= b.size; {
			header := source[b.base+offset : b.base+offset+16]
			if header[0] == 0 || header[0] == 0x7f {
				break
			}
			size := int(binary.BigEndian.Uint16(header[2:4])) * 16
			if size < 16 {
				return nil, 0, errors.New("invalid NVRAM partition length")
			}
			if nvramName(header[4:16]) == "common" {
				start = b.base + offset + 16
				end = min(b.base+offset+size, b.base+b.size)
				break
			}
			if offset+size > b.size {
				return nil, 0, errors.New("NVRAM partition exceeds its bank")
			}
			offset += size
		}
		if start == 0 || end <= start {
			return nil, 0, errors.New("verified NVRAM bank has no common partition")
		}
		region := source[start:end]
		var entries [][]byte
		foundAuto := false
		for len(region) > 0 && region[0] != 0 {
			n := bytes.IndexByte(region, 0)
			if n < 0 {
				return nil, 0, errors.New("unterminated NVRAM environment entry")
			}
			entry := region[:n]
			name, _, ok := bytes.Cut(entry, []byte("="))
			if !ok || len(name) == 0 || bytes.ContainsAny(name, " \r\n") || name[0] == '-' {
				return nil, 0, errors.New("malformed NVRAM environment entry")
			}
			switch string(name) {
			case "auto-boot":
				if !foundAuto {
					entries = append(entries, []byte(fmt.Sprintf("auto-boot=%t", autoBoot)))
					foundAuto = true
				}
			case "boot-args":
				// Restore ramdisk arguments must not survive into normal boot.
			case "one-time-boot-command", "device-recovery-boot-reason":
				if !autoBoot {
					entries = append(entries, entry)
				}
			default:
				entries = append(entries, entry)
			}
			region = region[n+1:]
		}
		if !foundAuto {
			entries = append(entries, []byte(fmt.Sprintf("auto-boot=%t", autoBoot)))
		}
		serialized := append(bytes.Join(entries, []byte{0}), 0, 0)
		capacity := min(4096, end-start)
		if len(serialized) > capacity {
			return nil, 0, errors.New("NVRAM environment does not fit")
		}
		replacement := make([]byte, capacity)
		copy(replacement, serialized)
		if !bytes.Equal(out[start:start+capacity], replacement) {
			copy(out[start:start+capacity], replacement)
			binary.LittleEndian.PutUint32(out[b.base+16:], adler32.Checksum(out[b.base+20:b.base+b.size]))
			changed++
		}
	}
	return out, changed, nil
}

func nvramName(data []byte) string {
	if n := bytes.IndexByte(data, 0); n >= 0 {
		data = data[:n]
	}
	return string(data)
}

func chrpChecksum(header []byte) byte {
	sum := uint16(header[0])
	for _, b := range header[2:16] {
		sum += uint16(b)
		sum = (sum + (sum >> 8)) & 255
	}
	return byte(sum)
}
