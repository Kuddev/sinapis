package iosbuild

import (
	"context"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestSFTPCopyDriverTreeWithoutHostMount(t *testing.T) {
	content := []byte("synthetic driver")
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpAttrs, id, put32(put32(nil, 4), 0040755))
		_, id, _ = readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("dir")))
		_, id, _ = readSFTP(t, c)
		entry := putString(putString(put32(nil, 1), []byte("driver")), nil)
		entry = put32(put64(put32(entry, 1|4), uint64(len(content))), 0100755)
		sendSFTP(t, c, sftpName, id, entry)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
		_, id, _ = readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("file")))
		_, id, _ = readSFTP(t, c)
		sendSFTP(t, c, sftpData, id, putString(nil, content))
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
	})
	destination := filepath.Join(t.TempDir(), "driver.bundle")
	copied, err := s.CopyTree(context.Background(), "/mnt1/driver.bundle", destination, 1<<20, nil)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Bytes != int64(len(content)) || len(copied.Files) != 1 {
		t.Fatalf("receipt=%+v", copied)
	}
	if _, err := hex.DecodeString(copied.Files[0].ObservedSHA256); err != nil {
		t.Fatal("missing observed digest")
	}
	if data, err := os.ReadFile(filepath.Join(destination, "driver")); err != nil || string(data) != string(content) {
		t.Fatalf("copied=%s %v", data, err)
	}
}

func TestSFTPCopyRejectsSymlinkAndCleansDestination(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {
		_, id, _ := readSFTP(t, c)
		sendSFTP(t, c, sftpAttrs, id, put32(put32(nil, 4), 0040755))
		_, id, _ = readSFTP(t, c)
		sendSFTP(t, c, sftpHandle, id, putString(nil, []byte("dir")))
		_, id, _ = readSFTP(t, c)
		entry := putString(putString(put32(nil, 1), []byte("escape")), nil)
		entry = put32(put32(entry, 4), 0120777)
		sendSFTP(t, c, sftpName, id, entry)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpEOF)
		_, id, _ = readSFTP(t, c)
		sendStatus(t, c, id, sftpOK)
	})
	destination := filepath.Join(t.TempDir(), "driver.bundle")
	if _, err := s.CopyTree(context.Background(), "/mnt1/driver.bundle", destination, 1<<20, nil); err == nil {
		t.Fatal("symlink copied")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("failed copy retained directory")
	}
}

func TestSFTPAtomicRenameRequiresAdvertisedCapability(t *testing.T) {
	s := sftpFixture(t, func(c net.Conn) {})
	if err := s.Rename(context.Background(), "/mnt1/new", "/mnt1/live", true); err == nil {
		t.Fatal("unavailable atomic replace accepted")
	}
}
