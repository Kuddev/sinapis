package iosbuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type payloadFS struct {
	data           map[string][]byte
	mode           map[string]uint32
	failRename     bool
	corrupt        bool
	writes         int
	attributes     int
	failAttributes bool
	commands       []string
}

func (f *payloadFS) SetAttributes(_ context.Context, name string, uid, gid, mode uint32) error {
	f.attributes++
	if f.failAttributes {
		return errors.New("permission update failed")
	}
	if uid != 0 || gid != 0 {
		return errors.New("CFW owner must be root")
	}
	f.mode[name] = 0100000 | mode
	return nil
}

func (f *payloadFS) Stat(_ context.Context, p string) (RemoteFile, error) {
	mode, ok := f.mode[p]
	if !ok {
		return RemoteFile{}, &SFTPError{Code: 2}
	}
	return RemoteFile{Mode: mode, Size: uint64(len(f.data[p]))}, nil
}
func (f *payloadFS) ReadFile(_ context.Context, p string, w io.Writer, limit int64) (int64, error) {
	n, e := w.Write(f.data[p])
	return int64(n), e
}
func (f *payloadFS) WriteFile(_ context.Context, p string, r io.Reader, n int64, mode uint32) error {
	if _, ok := f.mode[p]; ok {
		return errors.New("exclusive create failed")
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if int64(len(data)) != n {
		return io.ErrUnexpectedEOF
	}
	if f.corrupt {
		data = append(data, '!')
	}
	f.data[p] = data
	f.mode[p] = 0100000 | mode
	f.writes++
	return nil
}
func (f *payloadFS) Mkdir(_ context.Context, p string, mode uint32) error {
	f.mode[p] = 0040000 | mode
	return nil
}
func (f *payloadFS) Rename(_ context.Context, a, b string, replace bool) error {
	if f.failRename {
		return errors.New("interrupted rename")
	}
	f.data[b], f.mode[b] = f.data[a], f.mode[a]
	delete(f.data, a)
	delete(f.mode, a)
	return nil
}
func (f *payloadFS) Remove(_ context.Context, p string) error {
	delete(f.data, p)
	delete(f.mode, p)
	return nil
}
func (f *payloadFS) Run(_ context.Context, p string, args ...string) ([]byte, error) {
	f.commands = append(f.commands, p)
	if p != "/usr/sbin/chown" && p != "/bin/chmod" && p != "/bin/sync" {
		return nil, errors.New("unexpected guest command")
	}
	return nil, nil
}

func TestGuestPermissionsUseSFTPAndFailBeforeReplacingOriginal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	data, original := []byte("prepared file"), []byte("original file")
	if err := os.WriteFile(filepath.Join(root, "file"), data, 0600); err != nil {
		t.Fatal(err)
	}
	file := GuestFile{Source: "file", Target: "/mnt1/file", SHA256: payloadHash(data), PreviousSHA256: payloadHash(original), Bytes: int64(len(data)), Mode: 0755}
	f := &payloadFS{data: map[string][]byte{file.Target: original}, mode: map[string]uint32{"/mnt1": 0040755, file.Target: 0100644}, failAttributes: true}
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil {
		t.Fatal("permission failure published file")
	}
	if !bytes.Equal(f.data[file.Target], original) || f.attributes != 1 {
		t.Fatal("original or metadata operation changed")
	}
	f.failAttributes = false
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data[file.Target], data) || f.mode[file.Target] != 0100755 || f.attributes != 2 {
		t.Fatal("incorrect installed metadata")
	}
	writes := f.writes
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil || f.writes != writes || f.attributes != 3 {
		t.Fatal("resume did not recheck metadata", err)
	}
	for _, cmd := range f.commands {
		if cmd != "/bin/sync" {
			t.Fatal("per-file guest process was started", cmd)
		}
	}
}
func payloadHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestGuestPayloadReadbackAndResumePreserveOriginal(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := []byte("prepared signed guest code")
	old := []byte("restored guest code")
	if err := os.WriteFile(filepath.Join(root, "agent"), source, 0600); err != nil {
		t.Fatal(err)
	}
	file := GuestFile{Source: "agent", Target: "/mnt1/usr/bin/vphoned", SHA256: payloadHash(source), PreviousSHA256: payloadHash(old), Bytes: int64(len(source)), Mode: 0755}
	f := &payloadFS{data: map[string][]byte{file.Target: old}, mode: map[string]uint32{"/mnt1": 0040755, file.Target: 0100755}, failRename: true}
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil {
		t.Fatal("interrupted rename succeeded")
	}
	if !bytes.Equal(f.data[file.Target], old) {
		t.Fatal("partial upload replaced original")
	}
	f.failRename = false
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data[file.Target], source) {
		t.Fatal("file not installed")
	}
	writes := f.writes
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil || f.writes != writes {
		t.Fatal("verified file uploaded again", err)
	}
	f.data[file.Target] = []byte("another installation")
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil {
		t.Fatal("unrelated guest change overwritten")
	}
}

func TestGuestPayloadRejectsCorruptionAndSymlinkParents(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := []byte("prepared payload")
	os.WriteFile(filepath.Join(root, "file"), source, 0600)
	file := GuestFile{Source: "file", Target: "/mnt1/usr/bin/vphoned", SHA256: payloadHash(source), Bytes: int64(len(source)), Mode: 0755}
	f := &payloadFS{data: map[string][]byte{}, mode: map[string]uint32{"/mnt1": 0040755, "/mnt1/usr": 0120777}}
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil {
		t.Fatal("guest symlink parent followed")
	}
	f.mode["/mnt1/usr"] = 0040755
	f.corrupt = true
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil || !strings.Contains(err.Error(), "readback") {
		t.Fatal(err)
	}
	if _, ok := f.data[file.Target]; ok {
		t.Fatal("corrupt upload published")
	}
	file.Target = "/etc/host-file"
	if err := CheckGuestFiles(ctx, root, []GuestFile{file}); err == nil {
		t.Fatal("path outside mounted volumes accepted")
	}
}
