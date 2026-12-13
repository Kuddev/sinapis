package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

func TestTreeDigestMatchesSerialCheckpoint(t *testing.T) {
	root := t.TempDir()
	// The separator sorts differently on Unix and Windows.
	names := []string{"OS.dmg", "a/firmware", "a0", "empty", "a/b/image"}
	data := make(map[string][]byte)
	var total int64
	for i, name := range names {
		body := bytes.Repeat([]byte(name), []int{70000, 32, 65, 0, 40000}[i])
		names[i] = filepath.FromSlash(name)
		data[names[i]] = body
		write(t, filepath.Join(root, names[i]), body)
		total += int64(len(body))
	}
	sort.Strings(names)
	want := sha256.New()
	for _, name := range names {
		fmt.Fprintf(want, "%s\x00%d\x00%x\n", filepath.ToSlash(name), len(data[name]), sha256.Sum256(data[name]))
	}
	n, hash, err := treeDigest(t.Context(), root)
	if err != nil || n != total || hash != fmt.Sprintf("%x", want.Sum(nil)) {
		t.Fatalf("tree digest = %d, %s, %v; want %d, %x", n, hash, err, total, want.Sum(nil))
	}
}

func TestHashTreeFilesStopsOnError(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "image")
	write(t, good, make([]byte, 512<<10))
	missing := filepath.Join(root, "missing")
	files := []iosbuild.RemoteExtractedFile{{Path: good}, {Path: missing}, {Path: good}}
	if err := hashTreeFiles(t.Context(), files); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lost the failing file error: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := hashTreeFiles(ctx, files); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled verification: %v", err)
	}
}
