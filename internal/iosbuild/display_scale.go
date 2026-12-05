package iosbuild

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// ConfigureDisplayScaleNVRAM sets LLB's /chosen/display-scale for iOS 26.
// The caller must publish the result while holding the stopped VM's owner lock.
// The instruction sequence follows vphone-linux's pinned tools/display-scale.py.
func ConfigureDisplayScaleNVRAM(source []byte, scale int) ([]byte, bool, error) {
	if scale < 1 || scale > 3 {
		return nil, false, fmt.Errorf("display scale must be 1, 2 or 3: %d", scale)
	}
	if len(source) < 12 || len(source) > 64<<20 {
		return nil, false, fmt.Errorf("invalid NVRAM storage size: %d", len(source))
	}
	offset, register, original := -1, uint32(0), uint32(0)
	for at := 0; at+12 <= len(source); at += 4 {
		first := binary.LittleEndian.Uint32(source[at:])
		if first&0xfffffc00 != 0x53105c00 { // ubfx wD, wS, #16, #8
			continue
		}
		rd := first & 31
		add := uint32(0x11000400) | rd<<5 | rd // add wD, wD, #1
		second := binary.LittleEndian.Uint32(source[at+4:])
		third := binary.LittleEndian.Uint32(source[at+8:])
		mov := second&0xffe0001f == 0x52800000|rd
		store := third&0xffc0001f == 0xb9000000|rd || third&0xffe00c1f == 0xb8000000|rd
		if !store || second != add && !mov {
			continue
		}
		if offset >= 0 {
			return nil, false, fmt.Errorf("multiple LLB display-scale computations at %#x and %#x", offset, at+4)
		}
		offset, register, original = at+4, rd, add
	}
	if offset < 0 {
		return nil, false, fmt.Errorf("LLB display-scale computation not found")
	}
	word := original // The boot video scale is 3x.
	if scale != 3 {
		word = 0x52800000 | uint32(scale)<<5 | register // mov wD, #scale
	}
	out := bytes.Clone(source)
	changed := binary.LittleEndian.Uint32(out[offset:]) != word
	binary.LittleEndian.PutUint32(out[offset:], word)
	return out, changed, nil
}
