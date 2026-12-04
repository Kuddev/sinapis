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
		name string
		data []byte
		err  error
	}{
		{"plain", testfixture.MachO(false), nil},
		{"encrypted", testfixture.MachO(true), ErrEncrypted},
		{"non executable", []byte("synthetic invalid executable"), errors.New("invalid")},
		{"truncated commands", testfixture.MachO(false)[:40], errors.New("invalid")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := testfixture.Archive(t,
				testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
				testfixture.Entry{Name: "Payload/Example.app/Example", Data: tc.data})
			_, err := Read(bytes.NewReader(archive), int64(len(archive)))
			if (err == nil) != (tc.err == nil) || tc.err == ErrEncrypted && !errors.Is(err, ErrEncrypted) {
				t.Fatalf("got %v, want %v", err, tc.err)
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
			err := inspectMachO(bytes.NewReader(data), uint64(len(data)))
			if encrypted && !errors.Is(err, ErrEncrypted) || !encrypted && err != nil {
				t.Fatalf("wide=%v encrypted=%v: %v", wide, encrypted, err)
			}
			if wide {
				binary.BigEndian.PutUint64(data[8+entrySize+8:], uint64(firstOffset+100))
			} else {
				binary.BigEndian.PutUint32(data[8+entrySize+8:], uint32(firstOffset+100))
			}
			if err := inspectMachO(bytes.NewReader(data), uint64(len(data))); err == nil {
				t.Fatal("overlapping architecture accepted")
			}
		}
	}
}
