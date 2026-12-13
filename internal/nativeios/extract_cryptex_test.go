package nativeios

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/iosbuild"
)

type cryptexFixtureReader struct {
	*memAPFSVolume
	tree map[string][]iosbuild.RemoteFile
}

func (m cryptexFixtureReader) ReadDir(ctx context.Context, name string) ([]iosbuild.RemoteFile, error) {
	return m.tree[name], ctx.Err()
}

func TestCryptexVolumePreservesGuestNamesModesAndAliases(t *testing.T) {
	for _, test := range []string{"ok", "short", "missing", "bad-link", "special", "duplicate", "cancel"} {
		t.Run(test, func(t *testing.T) {
			img := cryptexFixtureReader{newMemAPFSVolume(), map[string][]iosbuild.RemoteFile{
				"/":    {{Name: "usr", Mode: 0040755}, {Name: "alias", Mode: 0120777}},
				"/usr": {{Name: "CON", Mode: 0100755, Size: 3}, {Name: "con", Mode: 0100644}},
			}}
			img.files["/usr/CON"] = []byte("abc")
			img.files["/usr/con"] = nil
			img.symlinks["/alias"] = "usr/CON"
			v := cryptexVolume{target: "/mnt1/System/Cryptexes/App", contentBytes: 3, files: 2}
			var p InstallPayload
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch test {
			case "short":
				img.files["/usr/CON"] = []byte("ab")
			case "missing":
				img.tree["/usr"] = img.tree["/usr"][:1]
			case "bad-link":
				img.symlinks["/alias"] = "/missing"
			case "special":
				img.tree["/"][1].Mode = 0010600
			case "duplicate":
				p.Directories = []GuestDirectory{{Path: v.target}}
			case "cancel":
				cancel()
			}
			stage := t.TempDir()
			modes, err := v.extract(ctx, img, stage, &p, CryptexExtractionOptions{ReplaceLink: "old-target"})
			if test != "ok" {
				if err == nil || test == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal("invalid result", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := iosbuild.CheckGuestFiles(ctx, filepath.Dir(stage), p.Files); err != nil {
				t.Fatal(err)
			}
			if p.Files[0].Target != v.target+"/usr/CON" || p.Files[0].Mode != 0755 || p.Files[1].Bytes != 0 ||
				p.Files[1].Target != v.target+"/usr/con" || modes[v.target+"/usr"] != 0755 ||
				p.Directories[0].ReplaceSymlinkTarget != "old-target" || p.Aliases[0].Target != "usr/CON" {
				t.Fatal(p, modes)
			}
			entries, err := os.ReadDir(stage)
			if err != nil || len(entries) != 2 || entries[0].Name() != "00000" || entries[1].Name() != "00001" {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestCryptexSystemDyldAliases(t *testing.T) {
	img := cryptexFixtureReader{newMemAPFSVolume(), map[string][]iosbuild.RemoteFile{}}
	for _, dir := range []string{"/System", "/System/Library", "/System/Library/Caches",
		"/System/Library/Caches/com.apple.dyld", "/System/DriverKit", "/System/DriverKit/System",
		"/System/DriverKit/System/Library", "/System/DriverKit/System/Library/dyld"} {
		img.tree[path.Dir(dir)] = append(img.tree[path.Dir(dir)], iosbuild.RemoteFile{Name: path.Base(dir), Mode: 0040755})
	}
	for _, dir := range []string{"/System/Library/Caches/com.apple.dyld", "/System/DriverKit/System/Library/dyld"} {
		img.tree[dir] = []iosbuild.RemoteFile{{Name: "cache", Mode: 0100644, Size: 1}}
	}
	v := cryptexVolume{target: systemOSRoot, files: 2, contentBytes: 2}
	p := InstallPayload{Directories: []GuestDirectory{{Path: "/mnt1/System/Library/Caches", ReplaceSymlinkTarget: "old"}}}
	if _, err := v.plan(t.Context(), img, "system", &p, ""); err != nil {
		t.Fatal(err)
	}
	if err := addSystemDyldAliases(&p); err != nil || len(p.Aliases) != 2 || len(p.Directories) != 11 || p.Directories[0].ReplaceSymlinkTarget != "old" {
		t.Fatal(p.Aliases, p.Directories, err)
	}
	for _, a := range p.Aliases {
		if path.Join(path.Dir(a.Path), a.Target) != systemOSRoot+strings.TrimPrefix(a.Path, "/mnt1") ||
			!slices.ContainsFunc(p.Directories, func(d GuestDirectory) bool { return d.Path == path.Dir(a.Path) }) {
			t.Fatal(a)
		}
	}
	p.Aliases[0].Target = "other"
	if err := addSystemDyldAliases(&p); err == nil {
		t.Fatal("overrode conflicting alias")
	}
}

func TestCryptexZstdMembers(t *testing.T) {
	img := cryptexFixtureReader{newMemAPFSVolume(), map[string][]iosbuild.RemoteFile{}}
	data := [][]byte{bytes.Repeat([]byte("cache"), 700000), nil, []byte("plain"), bytes.Repeat([]byte("b"), 64<<10)}
	v := cryptexVolume{target: "/mnt1/System/Cryptexes/App", files: len(data)}
	for i, name := range []string{"cache", "empty", "tiny", "other"} {
		img.tree["/"] = append(img.tree["/"], iosbuild.RemoteFile{Name: name, Mode: 0100755, Size: uint64(len(data[i]))})
		img.files["/"+name] = data[i]
		v.contentBytes += int64(len(data[i]))
	}
	stage := t.TempDir()
	var p InstallPayload
	if _, err := v.extract(t.Context(), img, stage, &p, CryptexExtractionOptions{Zstd: true}); err != nil {
		t.Fatal(err)
	}
	if err := checkPayloadSources(t.Context(), filepath.Dir(stage), p, ""); err != nil {
		t.Fatal(err)
	}
	for i, f := range p.Files {
		h := sha256.Sum256(data[i])
		if f.SHA256 != hex.EncodeToString(h[:]) || f.APFSPath != "" || f.Bytes != int64(len(data[i])) || (f.ZstdBytes > 0) != (i == 0 || i == 3) || f.ZstdBytes > f.Bytes {
			t.Fatal(f)
		}
	}
}

func TestCryptexExtractionRejectsInvalidSources(t *testing.T) {
	root := t.TempDir()
	o := CryptexExtractionOptions{Kind: "app", Helper: filepath.Join(root, "missing"), Image: filepath.Join(root, "app.dmg"), Output: filepath.Join(root, "app.json")}
	if err := os.WriteFile(o.Image, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractCryptex(t.Context(), o); err == nil || !strings.Contains(err.Error(), "APFS") {
		t.Fatal(err)
	}
	if err := os.Truncate(o.Image, cryptex23G90().AppOS.Bytes); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractCryptex(t.Context(), o); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal(err)
	}
	o.Kind = "system"
	if v, err := o.volume(); err != nil || v.digest != systemOS23G90SHA256 {
		t.Fatal(v, err)
	}
	for _, h := range []string{"bad", strings.Repeat("a", 64), cryptex23G90().SystemOS.SHA256} {
		o.SHA256 = h
		if _, err := o.volume(); err == nil {
			t.Fatal("accepted invalid raw hash", h)
		}
	}
	if _, err := os.Lstat(o.Output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestCryptexSystemOSLayout(t *testing.T) {
	helper, image := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_SYSTEMOS")
	if helper == "" || image == "" {
		t.Skip("requires SINAPIS_TEST_APFS_HELPER and unpacked SINAPIS_TEST_SYSTEMOS")
	}
	ctx := t.Context()
	v, err := (CryptexExtractionOptions{Kind: "system"}).volume()
	if err != nil {
		t.Fatal(err)
	}
	if err := v.verify(ctx, image); err != nil {
		t.Fatal(err)
	}
	img, err := iosbuild.OpenAPFSImage(ctx, helper, image, false)
	if err != nil {
		t.Fatal(err)
	}
	var p InstallPayload
	modes, planErr := v.plan(ctx, img, "system", &p, "")
	if err := errors.Join(planErr, img.Close()); err != nil {
		t.Fatal(err)
	}
	if len(modes) != 846 || len(p.Aliases) != 4 || len(p.Files) != 2100 {
		t.Fatal(len(modes), len(p.Aliases), len(p.Files))
	}
}

// The layout walk alone never decodes the large compressed dyld cache shards.
// Set TMPDIR to a scratch directory on the volume containing SINAPIS_TEST_SYSTEMOS.
func TestCryptexSystemOSStream(t *testing.T) {
	helper, image := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_SYSTEMOS")
	if helper == "" || image == "" {
		t.Skip("requires SINAPIS_TEST_APFS_HELPER and unpacked SINAPIS_TEST_SYSTEMOS")
	}
	dir := t.TempDir()
	result, err := ExtractCryptex(t.Context(), CryptexExtractionOptions{
		Kind: "system", Image: image, Helper: helper, Output: filepath.Join(dir, "system.json"), Stream: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var p InstallPayload
	if err := readJSONLimit(result.Manifest, &p, 32<<20); err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 2100 || result.Bytes != 6372213920 || result.Volume == "" {
		t.Fatal(result)
	}
	if err := checkPayloadSources(t.Context(), dir, p, helper); err != nil {
		t.Fatal(err)
	}
}

func TestStreamVolumesRejectInvalidManifest(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "helper")
	pins := cryptex23G90()
	const root = "/mnt1/System/Cryptexes/App"
	for _, test := range []string{"helper", "build", "prefix", "suffix", "traversal", "source", "target", "member", "size", "missing"} {
		t.Run(test, func(t *testing.T) {
			h := helper
			p := InstallPayload{Schema: 1, Model: pins.Model, Version: pins.Version, Build: pins.Build,
				Files: []iosbuild.GuestFile{
					{Source: "cryptex-app-123/volume.apfs", APFSPath: "/a", Target: root + "/a"},
					{Source: "cryptex-app-123/volume.apfs", APFSPath: "/b", Target: root + "/b"},
				}}
			f := &p.Files[1]
			switch test {
			case "helper":
				h = ""
			case "build":
				p.Build = "other"
			case "prefix":
				f.Source = "app-123/volume.apfs"
			case "suffix":
				f.Source = "cryptex-app-123x/volume.apfs"
			case "traversal":
				f.Source = "cryptex-app-123/../volume.apfs"
			case "source":
				f.Source = "cryptex-app-456/volume.apfs"
			case "target":
				f.Target = "/mnt1/b"
			case "member":
				f.APFSPath = "/../b"
				f.Target = root + f.APFSPath
			case "size":
				f.Bytes = 1 << 40
			}
			_, err := payloadVolumes(p, h)
			if err == nil || strings.Contains(err.Error(), "不完整") != (test == "missing") {
				t.Fatal("unexpected volume validation", err)
			}
		})
	}
}

func TestCryptexAppOSMergePublishesOnce(t *testing.T) {
	helper, image := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_APPOS")
	if helper == "" || image == "" {
		t.Skip("requires SINAPIS_TEST_APFS_HELPER and SINAPIS_TEST_APPOS")
	}
	dir := t.TempDir()
	o := CryptexExtractionOptions{Kind: "app", Helper: helper, Image: image,
		Output: filepath.Join(dir, "merged.json"), BaseManifest: filepath.Join(dir, "base.json"), ReplaceLink: "../captured"}
	content := []byte("fixture")
	hash := sha256.Sum256(content)
	f := iosbuild.GuestFile{Source: "original", Target: "/mnt1/usr/fixture", SHA256: hex.EncodeToString(hash[:]), Bytes: int64(len(content)), Mode: 0644}
	if err := os.WriteFile(filepath.Join(dir, f.Source), content, 0600); err != nil {
		t.Fatal(err)
	}
	base := InstallPayload{Schema: 1, Model: "iPhone17,3", Version: "26.6.2", Build: "23G90", Files: []iosbuild.GuestFile{f}}
	if err := writeJSON(o.BaseManifest, base); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := ExtractCryptex(ctx, o)
			done <- err
		}()
	}
	if a, b := <-done, <-done; (a == nil) == (b == nil) {
		t.Fatal("expected exactly one publisher", a, b)
	}
	var got InstallPayload
	if err := readJSONLimit(o.Output, &got, 32<<20); err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1098 || got.Files[0] != f || len(got.Directories) != 148 || got.Directories[0].ReplaceSymlinkTarget != o.ReplaceLink {
		t.Fatal("invalid merged payload")
	}
	if err := iosbuild.CheckGuestFiles(ctx, dir, got.Files); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 4 {
		t.Fatal("leaked staging files", entries, err)
	}
}

// Optional integration with a private 23G90 AppOS and a disposable blank APFS copy.
func TestCryptexAppOSOfflineRoundTrip(t *testing.T) {
	t.Run("expanded", func(t *testing.T) { cryptexRoundTrip(t, false, false) })
	t.Run("stream", func(t *testing.T) { cryptexRoundTrip(t, true, false) })
	t.Run("zstd", func(t *testing.T) { cryptexRoundTrip(t, false, true) })
}

func cryptexRoundTrip(t *testing.T, stream, compress bool) {
	helper, image, fixture := os.Getenv("SINAPIS_TEST_APFS_HELPER"), os.Getenv("SINAPIS_TEST_APPOS"), os.Getenv("SINAPIS_TEST_APFS_IMAGE")
	if helper == "" || image == "" || fixture == "" {
		t.Skip("requires SINAPIS_TEST_APFS_HELPER, SINAPIS_TEST_APPOS and a blank SINAPIS_TEST_APFS_IMAGE")
	}
	ctx, dir := t.Context(), t.TempDir()
	if stream {
		data, err := os.ReadFile(image)
		if err != nil {
			t.Fatal(err)
		}
		image = filepath.Join(dir, "original.dmg")
		if err := os.WriteFile(image, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := CryptexExtractionOptions{Kind: "app", Helper: helper, Image: image, Output: filepath.Join(dir, "app.json"), Stream: stream, Zstd: compress}
	start := time.Now()
	got, err := ExtractCryptex(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if got.Files != 1097 || got.Directories != 148 || got.Bytes != 12175619 || got.Aliases != 0 {
		t.Fatal(got)
	}
	if compress && (got.StoredBytes <= 0 || got.StoredBytes >= got.Bytes || got.Volume != "") {
		t.Fatal(got)
	}
	t.Log("extract + verify", time.Since(start), "stored bytes", got.StoredBytes)
	var p InstallPayload
	if err := readJSONLimit(got.Manifest, &p, 32<<20); err != nil {
		t.Fatal(err)
	}
	if err := checkInstallComponents(p); err == nil {
		t.Fatal("partial payload accepted as complete")
	}
	if stream {
		original, err := os.Stat(image)
		if err != nil {
			t.Fatal(err)
		}
		linked, err := os.Stat(got.Volume)
		if err != nil || !os.SameFile(original, linked) {
			t.Fatal("volume copied", err)
		}
		entries, err := os.ReadDir(filepath.Dir(got.Volume))
		if err != nil || len(entries) != 2 {
			t.Fatal("materialized extra files", len(entries), err)
		}
		if err := os.Remove(image); err != nil {
			t.Fatal(err)
		}
		if err := checkPayloadSources(ctx, dir, p, helper); err != nil {
			t.Fatal(err)
		}
	}
	disk := filepath.Join(dir, "scratch.apfs")
	src, err := os.Open(fixture)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	out, err := os.OpenFile(disk, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(out, src)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		t.Fatal(err)
	}
	open := func(ctx context.Context, file string, writable bool, _ iosbuild.GPTPartition, _ uint32) (OfflineAPFSVolume, error) {
		return iosbuild.OpenAPFSImage(ctx, helper, file, writable)
	}
	start = time.Now()
	n, err := InstallPayloadOffline(ctx, disk, dir, helper, p, OfflineVolumeMap{Volumes: map[string]uint32{"/mnt1": 0}}, open, nil)
	if err != nil || n != got.Bytes {
		t.Fatal(n, err)
	}
	t.Log("offline write + verify + close", time.Since(start))
	start = time.Now()
	check, err := iosbuild.OpenAPFSImage(ctx, helper, disk, false)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Abort()
	for _, f := range p.Files {
		_, rel, _ := splitMountPrefix(f.Target)
		info, err := check.Stat(ctx, rel)
		if err != nil || info.Mode&07777 != f.Mode || info.Size != uint64(f.Bytes) {
			t.Fatal(rel, info, err)
		}
		if match, err := checkOfflineExistingFile(ctx, check, rel, f); err != nil || !match {
			t.Fatal(rel, err)
		}
	}
	if err := check.Close(); err != nil {
		t.Fatal(err)
	}
	t.Log("read-only reopen + verify", time.Since(start))
	if stream {
		if err := os.Truncate(got.Volume, 1); err != nil {
			t.Fatal(err)
		}
		if err := checkPayloadSources(ctx, dir, p, helper); err == nil {
			t.Fatal("changed volume accepted")
		}
	}
}
