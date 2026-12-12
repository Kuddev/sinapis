package iosbuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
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

func TestGuestZstdInstallAndRetry(t *testing.T) {
	dir := t.TempDir()
	original := bytes.Repeat([]byte("cache-data"), 500000)
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(2<<20))
	if err != nil {
		t.Fatal(err)
	}
	packed := enc.EncodeAll(original, nil)
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	file := GuestFile{Source: "cache", Target: "/mnt1/cache", Bytes: int64(len(original)), ZstdBytes: int64(len(packed)), SHA256: payloadHash(original), Mode: 0755}
	write := func(data []byte) {
		if err := os.WriteFile(filepath.Join(dir, file.Source), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(packed)
	sources, err := OpenGuestSources(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer sources.Close()
	if err := sources.readZstdSource(t.Context(), bytes.NewReader(packed), file.Bytes, func(r io.Reader) error {
		_, err := io.CopyN(io.Discard, r, file.Bytes-1)
		return err
	}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("short consumer", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := sources.readZstdSource(ctx, bytes.NewReader(packed), file.Bytes, func(r io.Reader) error {
		cancel()
		_, err := io.Copy(io.Discard, r)
		return err
	}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation", err)
	}
	fs := &payloadFS{data: map[string][]byte{}, mode: map[string]uint32{"/mnt1": 0040755}}
	for range 2 {
		if err := InstallGuestFiles(t.Context(), dir, []GuestFile{file}, fs, fs, nil); err != nil {
			t.Fatal(err)
		}
	}
	if fs.writes != 1 || !bytes.Equal(fs.data[file.Target], original) || fs.mode[file.Target] != 0100755 {
		t.Fatal("compressed install or retry failed", fs.writes)
	}
	for _, tc := range []string{"short", "long", "checksum", "cut", "trailing", "wrong-size", "negative", "mixed", "hash"} {
		t.Run(tc, func(t *testing.T) {
			data := bytes.Clone(packed)
			f := file
			switch tc {
			case "short":
				f.Bytes--
			case "long":
				f.Bytes++
			case "checksum":
				data[len(data)-1] ^= 1
			case "cut":
				data = data[:len(data)-1]
				f.ZstdBytes--
			case "trailing":
				data = append(data, packed...)
				f.ZstdBytes *= 2
			case "wrong-size":
				f.ZstdBytes++
			case "negative":
				f.ZstdBytes = -1
			case "mixed":
				f.APFSPath = "/cache"
			case "hash":
				f.SHA256 = payloadHash(nil)
			}
			write(data)
			if err := sources.Check(t.Context(), []GuestFile{f}); err == nil {
				t.Fatal("invalid compressed file accepted")
			}
		})
	}
	write(packed)
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- sources.Check(t.Context(), []GuestFile{file}) }()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if err := sources.Close(); err != nil || sources.idleDecoder.Load() != nil {
		t.Fatal("closing session", err)
	}
}

func TestGuestMixedImageAndLocalSources(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	s, err := OpenGuestSources(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := os.WriteFile(filepath.Join(dir, "local"), []byte("signed"), 0600); err != nil {
		t.Fatal(err)
	}
	makeFile := func(source, member, target string, data []byte) GuestFile {
		h := sha256.Sum256(data)
		return GuestFile{Source: source, APFSPath: member, Target: target, Bytes: int64(len(data)), Mode: 0644, SHA256: hex.EncodeToString(h[:])}
	}
	cache := bytes.Repeat([]byte("cache"), 120000)
	files := []GuestFile{
		makeFile("image.apfs", "/empty", "/mnt1/empty", nil),
		makeFile("local", "", "/mnt1/local", []byte("signed")),
		makeFile("image.apfs", "/large", "/mnt1/large", cache),
	}
	fs := &payloadFS{data: map[string][]byte{}, mode: map[string]uint32{"/mnt1": 0040755}}
	if err := s.Install(ctx, files, fs, fs, nil); err == nil || fs.writes != 0 {
		t.Fatal("unbound image accepted", err)
	}
	s.Images["image.apfs"] = openAPFSTest(t, "volume")
	for range 2 {
		if err := s.Install(ctx, files, fs, fs, nil); err != nil {
			t.Fatal(err)
		}
	}
	if fs.writes != 3 || !bytes.Equal(fs.data["/mnt1/large"], cache) || string(fs.data["/mnt1/local"]) != "signed" {
		t.Fatal("image streaming or replay failed", fs.writes)
	}
	files[2].SHA256 = files[1].SHA256
	if err := s.Check(ctx, files); err == nil {
		t.Fatal("wrong member hash accepted")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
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
	writes := f.writes
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.data[file.Target], source) || f.writes != writes {
		t.Fatal("verified staging file was not reused after the interrupted rename")
	}
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err != nil || f.writes != writes {
		t.Fatal("verified file uploaded again", err)
	}
	f.data[file.Target] = []byte("another installation")
	if err := InstallGuestFiles(ctx, root, []GuestFile{file}, f, f, nil); err == nil {
		t.Fatal("unrelated guest change overwritten")
	}
}

func TestGuestPayloadRetryReplacesOnlyInvalidStagingContent(t *testing.T) {
	source := []byte("complete prepared guest payload")
	for _, tc := range []struct {
		name string
		data []byte
		mode uint32
	}{
		{"short upload", source[:3], 0100600},
		{"corrupt upload", bytes.Repeat([]byte{'x'}, len(source)), 0100600},
		{"oversized upload", append(bytes.Clone(source), '!'), 0100600},
		{"occupied staging", source, 0120777},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "file"), source, 0600); err != nil {
				t.Fatal(err)
			}
			original := []byte("restored file")
			file := GuestFile{Source: "file", Target: "/mnt1/file", SHA256: payloadHash(source), PreviousSHA256: payloadHash(original), Bytes: int64(len(source)), Mode: 0755}
			temp := file.Target + ".sinapis-" + file.SHA256[:16] + ".partial"
			f := &payloadFS{data: map[string][]byte{file.Target: original, temp: tc.data},
				mode: map[string]uint32{"/mnt1": 0040755, file.Target: 0100644, temp: tc.mode}}
			var events []string
			err := InstallGuestFiles(context.Background(), root, []GuestFile{file}, f, f, func(line string) { events = append(events, line) })
			if tc.mode == 0120777 {
				if err == nil || f.writes != 0 || !bytes.Equal(f.data[file.Target], original) || f.mode[temp] != tc.mode {
					t.Fatal("occupied staging path was overwritten", err)
				}
				return
			}
			if err != nil || f.writes != 1 || !bytes.Equal(f.data[file.Target], source) {
				t.Fatal("invalid staging content was reused", err)
			}
			log := strings.Join(events, "\n")
			for _, want := range []string{"上传文件 1/1", "读回校验 1/1", fmt.Sprintf("%d/%d bytes", len(source), len(source)), "已验证并安装"} {
				if !strings.Contains(log, want) {
					t.Fatalf("missing progress %q: %s", want, log)
				}
			}
		})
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
