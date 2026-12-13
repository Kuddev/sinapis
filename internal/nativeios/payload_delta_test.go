package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/klauspost/compress/zstd"
)

func deltaFixture(t *testing.T) (base, full, output string) {
	t.Helper()
	local, sender := t.TempDir(), t.TempDir()
	base, full, output = filepath.Join(local, "base.json"), filepath.Join(sender, "bulk.json"), filepath.Join(local, "new.json")
	p, err := readBulkManifest(local, "")
	if err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	add := func(dir, name string, data []byte) {
		compressed := z.EncodeAll(data, nil)
		write(t, filepath.Join(dir, name), compressed)
		p.Files = append(p.Files, iosbuild.GuestFile{Source: name, Target: "/mnt1/lib/" + name,
			SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Bytes: int64(len(data)), Mode: 0755, ZstdBytes: int64(len(compressed))})
	}
	add(local, "cache", bytes.Repeat([]byte("cache"), 50000))
	p.Directories = []GuestDirectory{{Path: "/mnt1/lib", ReplaceSymlinkTarget: "old"}}
	p.Aliases = []GuestAlias{{Path: "/mnt1/old", Target: "lib/cache"}}
	if err := writeJSON(base, p); err != nil {
		t.Fatal(err)
	}
	// The sender no longer has the expanded file referenced by its manifest.
	p.Files[0].Source, p.Files[0].ZstdBytes = "not-on-sender", 0
	add(sender, "extra", bytes.Repeat([]byte("extra"), 250000))
	p.Files[1].PreviousSHA256 = strings.Repeat("1", 64)
	p.Aliases = append(p.Aliases, GuestAlias{Path: "/mnt1/more", Target: "old"})
	p.Directories = append(p.Directories, GuestDirectory{Path: "/mnt1/lib/new"})
	if err := writeJSON(full, p); err != nil {
		t.Fatal(err)
	}
	return
}

func TestPayloadDeltaTransfer(t *testing.T) {
	base, full, output := deltaFixture(t)
	export, err := ExportPayloadDelta(t.Context(), base, full, filepath.Dir(full))
	if err != nil || export.Files != 1 || export.Reused != 1 || export.Bytes != 1250000 || export.Manifest != "" {
		t.Fatal(export, err)
	}
	entries, err := os.ReadDir(export.Directory)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	dir := filepath.Join(filepath.Dir(base), "received files")
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(export.Directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, entry.Name()), data)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := ApplyPayloadDelta(t.Context(), base, dir, export.SHA256, output)
			results <- err
		}()
	}
	if first, second := <-results, <-results; (first == nil) == (second == nil) {
		t.Fatal("expected exactly one publication", first, second)
	}
	p, err := readBulkManifest(filepath.Dir(base), output)
	if err != nil || len(p.Files) != 2 || p.Files[0].ZstdBytes == 0 || p.Files[1].Source != "received files/00000" || p.Files[1].ZstdBytes != 0 || p.Files[1].PreviousSHA256 != strings.Repeat("1", 64) {
		t.Fatal(p, err)
	}
	want, err := readBulkManifest(filepath.Dir(full), full)
	if err != nil || !slices.Equal(p.Directories, want.Directories) || !slices.Equal(p.Aliases, want.Aliases) {
		t.Fatal(p, err)
	}
	if err := checkPayloadSources(t.Context(), filepath.Dir(base), p, ""); err != nil {
		t.Fatal(err)
	}
}

func TestPayloadDeltaPreparesGuest(t *testing.T) {
	o, _, _ := guestPreparationFixture(t)
	dir := filepath.Dir(o.BaseManifest)
	p, err := readBulkManifest(dir, o.BaseManifest)
	if err != nil {
		t.Fatal(err)
	}
	p.Files = p.Files[:1]
	p.Aliases = nil
	base := filepath.Join(dir, "partial.json")
	if err := writeJSON(base, p); err != nil {
		t.Fatal(err)
	}
	d, err := ExportPayloadDelta(t.Context(), base, o.BaseManifest, dir)
	if err != nil {
		t.Fatal(err)
	}
	o.BaseManifest = filepath.Join(dir, "combined.json")
	if _, err := ApplyPayloadDelta(t.Context(), base, d.Directory, d.SHA256, o.BaseManifest); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareGuest(t.Context(), o, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPayloadDeltaRejectsInvalidExport(t *testing.T) {
	for _, change := range []string{"hash", "size", "mode", "previous", "directory", "missing", "unknown", "invalid", "limit", "stream", "corrupt", "cancel"} {
		t.Run(change, func(t *testing.T) {
			base, full, _ := deltaFixture(t)
			p, err := readBulkManifest(filepath.Dir(full), full)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch change {
			case "hash":
				p.Files[0].SHA256 = strings.Repeat("0", 64)
			case "size":
				p.Files[0].Bytes++
			case "mode":
				p.Files[0].Mode = 0644
			case "previous":
				p.Files[0].PreviousSHA256 = strings.Repeat("2", 64)
			case "directory":
				p.Directories[0].ReplaceSymlinkTarget = "other"
			case "missing":
				p.Files = p.Files[1:]
				p.Aliases = nil
			case "unknown":
				p.Build = "other"
			case "invalid":
				p.Files[1].Source = "../extra"
			case "limit":
				p.Files[1].Bytes = (256 << 20) + 1
			case "stream":
				p.Files[1].APFSPath = "/extra"
			case "corrupt":
				write(t, filepath.Join(filepath.Dir(full), "extra"), []byte("broken"))
			case "cancel":
				cancel()
			}
			if err := writeJSON(full, p); err != nil {
				t.Fatal(err)
			}
			stage := t.TempDir()
			if _, err := ExportPayloadDelta(ctx, base, full, stage); err == nil {
				t.Fatal("accepted bad input")
			}
			if entries, err := os.ReadDir(stage); err != nil || len(entries) != 0 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestPayloadDeltaRejectsInvalidImport(t *testing.T) {
	for _, change := range []string{"digest", "base", "cache", "file", "traversal", "duplicate", "alias", "stream", "outside", "occupied", "cancel"} {
		t.Run(change, func(t *testing.T) {
			base, full, output := deltaFixture(t)
			root := filepath.Dir(base)
			result, err := ExportPayloadDelta(t.Context(), base, full, root)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir, sum := result.Directory, result.SHA256
			switch change {
			case "digest":
				sum = strings.Repeat("0", 64)
			case "base":
				data, err := os.ReadFile(base)
				if err != nil {
					t.Fatal(err)
				}
				write(t, base, append(data, ' '))
			case "cache":
				write(t, filepath.Join(root, "cache"), []byte("bad"))
			case "file":
				write(t, filepath.Join(dir, "00000"), make([]byte, result.Bytes))
			case "outside":
				output = filepath.Join(t.TempDir(), "new.json")
			case "occupied":
				write(t, output, []byte("existing"))
			case "cancel":
				cancel()
			default:
				name := filepath.Join(dir, "delta.json")
				var d payloadDelta
				if err := readJSON(name, &d); err != nil {
					t.Fatal(err)
				}
				switch change {
				case "traversal":
					d.Files[0].Source = "../cache"
				case "duplicate":
					d.Files[0].Target = "/mnt1/lib/cache"
				case "alias":
					d.Aliases[0].Target = "missing"
				case "stream":
					d.Files[0].APFSPath = "/bad"
				}
				if err := writeJSON(name, d); err != nil {
					t.Fatal(err)
				}
				_, sum, err = digestFile(ctx, name)
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ApplyPayloadDelta(ctx, base, dir, sum, output); err == nil {
				t.Fatal("accepted invalid delta")
			}
			if data, err := os.ReadFile(output); change == "occupied" {
				if err != nil || string(data) != "existing" {
					t.Fatal("clobbered output", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published invalid delta", err)
			}
		})
	}
}
