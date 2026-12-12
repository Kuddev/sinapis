package ipa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestExecutableRejectsEncryptedAndMalformedArchives(t *testing.T) {
	for _, tc := range []struct {
		name       string
		data       []byte
		err        error
		codeSigned bool
	}{
		{"plain signed", testfixture.MachO(false), nil, true},
		{"unsigned arm64", testfixture.UnsignedMachO(), nil, false},
		{"encrypted", testfixture.MachO(true), ErrEncrypted, false},
		{"simulator platform", testfixture.SimulatorMachO(), ErrSimulatorBinary, false},
		{"x86_64 arch", testfixture.X86MachO(), ErrUnsupportedArch, false},
		{"non executable", []byte("synthetic invalid executable"), errors.New("invalid"), false},
		{"truncated commands", testfixture.MachO(false)[:40], errors.New("invalid"), false},
		{"corrupt superblob", func() []byte {
			b := append([]byte(nil), testfixture.MachO(false)...)
			copy(b[len(b)-64:len(b)-60], []byte{0, 0, 0, 0})
			return b
		}(), errors.New("invalid"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := testfixture.Archive(t,
				testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
				testfixture.Entry{Name: "Payload/Example.app/Example", Data: tc.data})
			info, err := Read(bytes.NewReader(archive), int64(len(archive)))
			if (err == nil) != (tc.err == nil) {
				t.Fatalf("got %v, want %v", err, tc.err)
			}
			for _, sentinel := range []error{ErrEncrypted, ErrSimulatorBinary, ErrUnsupportedArch} {
				if tc.err == sentinel && !errors.Is(err, sentinel) {
					t.Fatalf("got %v, want %v", err, sentinel)
				}
			}
			if err == nil && (info.CodeSigned != tc.codeSigned || info.Arch != "arm64") {
				t.Fatalf("got meta arch=%q signed=%v, want arm64 signed=%v", info.Arch, info.CodeSigned, tc.codeSigned)
			}
		})
	}
}

func TestMachOChecksEveryFatArchitectureAndBounds(t *testing.T) {
	for _, wide := range []bool{false, true} {
		for _, encrypted := range []bool{false, true} {
			first, second := testfixture.MachO(false), testfixture.MachO(encrypted)
			entrySize, magic := 20, uint32(0xcafebabe)
			if wide {
				entrySize, magic = 32, 0xcafebabf
			}
			firstOffset := 8 + 2*entrySize
			data := make([]byte, firstOffset+len(first)+len(second))
			binary.BigEndian.PutUint32(data, magic)
			binary.BigEndian.PutUint32(data[4:], 2)
			for i, offset := range []int{firstOffset, firstOffset + len(first)} {
				entry := data[8+i*entrySize:]
				binary.BigEndian.PutUint32(entry, cpuTypeARM64)
				if wide {
					binary.BigEndian.PutUint64(entry[8:], uint64(offset))
					binary.BigEndian.PutUint64(entry[16:], uint64(len(first)))
				} else {
					binary.BigEndian.PutUint32(entry[8:], uint32(offset))
					binary.BigEndian.PutUint32(entry[12:], uint32(len(first)))
				}
			}
			copy(data[firstOffset:], first)
			copy(data[firstOffset+len(first):], second)
			meta, err := inspectMachO(bytes.NewReader(data), uint64(len(data)))
			if encrypted && !errors.Is(err, ErrEncrypted) || !encrypted && (err != nil || !meta.codeSigned || meta.arch != "arm64") {
				t.Fatalf("wide=%v encrypted=%v: meta=%+v err=%v", wide, encrypted, meta, err)
			}
			if wide {
				binary.BigEndian.PutUint64(data[8+entrySize+8:], uint64(firstOffset+100))
			} else {
				binary.BigEndian.PutUint32(data[8+entrySize+8:], uint32(firstOffset+100))
			}
			if _, err := inspectMachO(bytes.NewReader(data), uint64(len(data))); err == nil {
				t.Fatal("overlapping architecture accepted")
			}
		}
	}
}

func TestMixedFatSelectsDeviceAndChecksTable(t *testing.T) {
	device := testfixture.MachO(false)
	binary.LittleEndian.PutUint32(device[8:], 0x80000002)
	for _, other := range [][]byte{testfixture.X86MachO(), testfixture.SimulatorMachO()} {
		data := make([]byte, 48)
		binary.LittleEndian.PutUint32(data, 0xcafebabe)
		binary.LittleEndian.PutUint32(data[4:], 2)
		for i, thin := range [][]byte{other, device} {
			entry := data[8+20*i:]
			copy(entry, thin[4:12])
			binary.LittleEndian.PutUint32(entry[8:], uint32(len(data)))
			binary.LittleEndian.PutUint32(entry[12:], uint32(len(thin)))
			data = append(data, thin...)
		}
		got, err := inspectMachO(bytes.NewReader(data), uint64(len(data)))
		if err != nil || got.arch != "arm64e" || !got.codeSigned || len(got.slices) != 2 {
			t.Fatal(got, err)
		}
		data[32] ^= 1
		if _, err := inspectMachO(bytes.NewReader(data), uint64(len(data))); err == nil {
			t.Fatal("accepted forged subtype")
		}
	}
}
