// Package testfixture supplies synthetic application archives for tests only.
package testfixture

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"howett.net/plist"
)

type Entry struct {
	Name string
	Data []byte
}

func Archive(t testing.TB, entries ...Entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, entry := range entries {
		w, err := z.Create(entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(entry.Data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func Metadata() map[string]any {
	return map[string]any{"CFBundleIdentifier": "dev.sinapis.example", "CFBundleExecutable": "Example", "CFBundleName": "Example", "CFBundleDisplayName": "Example App", "CFBundleVersion": "7", "CFBundleShortVersionString": "1.2", "MinimumOSVersion": "17.0", "CFBundleSupportedPlatforms": []string{"iPhoneOS"}}
}

func Plist(t testing.TB, metadata map[string]any, format int) []byte {
	t.Helper()
	data, err := plist.Marshal(metadata, format)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func IPA(t testing.TB, format int) []byte {
	t.Helper()
	return Archive(t, Entry{"Payload/Example.app/Info.plist", Plist(t, Metadata(), format)}, Entry{"Payload/Example.app/Example", MachO(false)})
}

// MachO is a synthetic arm64 iOS Mach-O with encryption info and ad-hoc code
// signature load commands, with no guest code.
func MachO(encrypted bool) []byte {
	return buildMachO(0x100000c, 2, encrypted, true)
}

// UnsignedMachO omits LC_CODE_SIGNATURE to model an unsigned archive.
func UnsignedMachO() []byte {
	return buildMachO(0x100000c, 2, false, false)
}

// SimulatorMachO marks LC_BUILD_VERSION with PLATFORM_IOSSIMULATOR (7).
func SimulatorMachO() []byte {
	return buildMachO(0x100000c, 7, false, true)
}

// X86MachO uses CPU_TYPE_X86_64 to test non-arm64 rejection.
func X86MachO() []byte {
	return buildMachO(0x01000007, 2, false, true)
}

func buildMachO(cpuType, platform uint32, encrypted, signed bool) []byte {
	ncmds := uint32(2)
	sizeofcmds := uint32(24 + 24)
	if signed {
		ncmds = 3
		sizeofcmds += 16
	}
	headerEnd := uint32(32) + sizeofcmds
	payloadLen := uint32(128 * 1024)
	sigLen := uint32(0)
	if signed {
		sigLen = 64
	}
	data := make([]byte, headerEnd+payloadLen+sigLen)
	for i, value := range []uint32{0xfeedfacf, cpuType, 0, 2, ncmds, sizeofcmds, 0, 0} {
		binary.LittleEndian.PutUint32(data[i*4:], value)
	}
	off := 32
	// LC_ENCRYPTION_INFO_64 (24 bytes)
	cryptID := uint32(0)
	if encrypted {
		cryptID = 1
	}
	for i, value := range []uint32{0x2c, 24, headerEnd, payloadLen, cryptID, 0} {
		binary.LittleEndian.PutUint32(data[off+i*4:], value)
	}
	off += 24
	// LC_BUILD_VERSION (24 bytes)
	for i, value := range []uint32{0x32, 24, platform, 17 << 16, 17 << 16, 0} {
		binary.LittleEndian.PutUint32(data[off+i*4:], value)
	}
	off += 24
	if signed {
		// LC_CODE_SIGNATURE (16 bytes) + minimal CS_SuperBlob header at signature offset.
		sigStart := headerEnd + payloadLen
		for i, value := range []uint32{0x1d, 16, sigStart, sigLen} {
			binary.LittleEndian.PutUint32(data[off+i*4:], value)
		}
		binary.BigEndian.PutUint32(data[sigStart:], 0xfade0cc0)
		binary.BigEndian.PutUint32(data[sigStart+4:], sigLen)
		binary.BigEndian.PutUint32(data[sigStart+8:], 0)
	}
	copy(data[headerEnd:], bytes.Repeat([]byte("synthetic-test-only"), 1024))
	return data
}

// WithLoads appends dyld commands to a MachO fixture before the signature.
// Commands are "load NAME", "weak NAME", or "path RUN_PATH".
func WithLoads(image []byte, commands ...string) []byte {
	le := binary.LittleEndian
	for _, spec := range commands {
		kind, name, _ := strings.Cut(spec, " ")
		op, base := uint32(0xc), 24
		switch kind {
		case "load":
		case "weak":
			op = 0x80000018
		case "path":
			op, base = 0x8000001c, 12
		default:
			panic("unsupported fixture command: " + kind)
		}
		size := le.Uint32(image[20:])
		cmd := image[32+size:]
		length := (base + len(name) + 8) &^ 7
		clear(cmd[:length])
		le.PutUint32(cmd, op)
		le.PutUint32(cmd[4:], uint32(length))
		le.PutUint32(cmd[8:], uint32(base))
		copy(cmd[base:], name)
		le.PutUint32(image[16:], le.Uint32(image[16:])+1)
		le.PutUint32(image[20:], size+uint32(length))
	}
	return image
}

func File(t testing.TB, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "example.ipa")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

// FatARM64 pairs two arm64 test images and marks the second as arm64e.
func FatARM64(first, second []byte) []byte {
	second = bytes.Clone(second)
	binary.LittleEndian.PutUint32(second[8:], 2)
	data := make([]byte, 48)
	be := binary.BigEndian
	be.PutUint32(data, 0xcafebabe)
	be.PutUint32(data[4:], 2)
	for i, part := range [][]byte{first, second} {
		e := data[8+i*20:]
		be.PutUint32(e, 0x0100000c)
		be.PutUint32(e[4:], uint32(i*2))
		be.PutUint32(e[8:], uint32(len(data)))
		be.PutUint32(e[12:], uint32(len(part)))
		data = append(data, part...)
	}
	return data
}
