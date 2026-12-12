package nativeios

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type graphicsFixtureVolume struct {
	*memAPFSVolume
	closeErr error
}

func (v graphicsFixtureVolume) Close() error {
	return errors.Join(v.memAPFSVolume.Close(), v.closeErr)
}

func TestStageGraphics(t *testing.T) {
	for _, tc := range []string{"ok", "bad image", "bad zip", "missing plugin", "duplicate", "bad plugin", "symlink", "missing file", "short file", "bad content", "close", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			dir := t.TempDir()
			o := GraphicsOptions{Image: filepath.Join(dir, "cloud.apfs"), Resources: filepath.Join(dir, "resources.zip"), Helper: filepath.Join(dir, "apfs"), Directory: t.TempDir()}
			s := graphics23E5207q()
			pin := func(f *guestMember, data []byte) {
				hash := sha256.Sum256(data)
				f.size, f.sum = int64(len(data)), hex.EncodeToString(hash[:])
			}
			pin(&s.image, []byte("APFS"))
			write(t, o.Image, []byte("APFS"))
			if tc == "bad image" {
				write(t, o.Image, []byte("FAKE"))
			}
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			pin(&s.plugin, []byte("plugin"))
			add := func(name, data string, mode os.FileMode) {
				h := &zip.FileHeader{Name: name}
				h.SetMode(mode)
				w, err := z.CreateHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
			}
			add("unused", "not part of bundle", 0644)
			switch tc {
			case "missing plugin":
			case "symlink":
				add(graphicsPluginMember, "plugin", os.ModeSymlink|0777)
			case "bad plugin":
				add(graphicsPluginMember, "broken", 0755)
			case "duplicate":
				add(graphicsPluginMember, "plugin", 0755)
				fallthrough
			default:
				add(graphicsPluginMember, "plugin", 0755)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			pin(&s.resources, buf.Bytes())
			if tc == "bad zip" {
				buf.Bytes()[0] ^= 1
			}
			write(t, o.Resources, buf.Bytes())
			vol := graphicsFixtureVolume{memAPFSVolume: newMemAPFSVolume()}
			for i, f := range s.files {
				data := []byte(f.name)
				pin(&s.files[i], data)
				vol.files[graphicsRoot+f.name] = data
			}
			switch tc {
			case "missing file":
				delete(vol.files, graphicsRoot+graphicsDriver)
			case "short file":
				vol.files[graphicsRoot+graphicsDriver] = []byte("small")
			case "bad content":
				vol.files[graphicsRoot+graphicsDriver][0] ^= 1
			case "close":
				vol.closeErr = errors.New("unmount failed")
			case "cancel":
				vol.onClose = cancel
			}
			opened := false
			got, err := s.stage(ctx, o, func() (OfflineAPFSVolume, error) { opened = true; return vol, nil })
			if opened != vol.closed {
				t.Fatal("volume leak")
			}
			if tc != "ok" {
				if err == nil || got.Bundle != "" {
					t.Fatal(got, err)
				}
				if tc == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if entries, err := os.ReadDir(o.Directory); err != nil || len(entries) != 0 {
					t.Fatal(entries, err)
				}
				return
			}
			if err != nil || len(got.Hashes) != 4 || !opened {
				t.Fatal(got, err)
			}
			var meta GraphicsStage
			if err := readJSON(filepath.Join(filepath.Dir(got.Bundle), "graphics.json"), &meta); err != nil {
				t.Fatal(err)
			}
			var total int64
			for _, file := range append(s.files, s.plugin) {
				if err := file.verify(ctx, filepath.Join(got.Bundle, filepath.FromSlash(file.name))); err != nil || meta.Hashes[file.name] != file.sum {
					t.Fatal(file.name, err)
				}
				total += file.size
			}
			if total != got.Bytes || meta.Bytes != got.Bytes {
				t.Fatal(got, meta)
			}
		})
	}
}

func TestStageGraphicsRealVolume(t *testing.T) {
	o := GraphicsOptions{Image: os.Getenv("SINAPIS_TEST_CLOUDOS_APFS"), Resources: os.Getenv("SINAPIS_TEST_VPHONE_ZIP"), Helper: os.Getenv("SINAPIS_TEST_APFS_HELPER"), Directory: t.TempDir()}
	if o.Image == "" || o.Resources == "" || o.Helper == "" {
		t.Skip("requires local cloudOS APFS, VPhone resources and APFS helper")
	}
	result, err := StageGraphics(t.Context(), o)
	if err != nil || result.Bytes != 612940 || len(result.Hashes) != 4 {
		t.Fatal(result, err)
	}
	if signer := os.Getenv("SINAPIS_TEST_RCODESIGN"); signer != "" {
		o.Signer = signer
		signed, err := StageGraphics(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		p, err := readBulkManifest(o.Directory, signed.Manifest)
		if err != nil || len(p.Files) != 4 || len(p.Directories) != 2 || signed.SignedBundle == signed.Bundle {
			t.Fatal(signed, err)
		}
		if err := checkPayloadSources(t.Context(), o.Directory, p, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGraphicsPayloadVerifiesFinalFilesAndPreservesBase(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	bundle := filepath.Join(dir, "graphics-fixture", "signed", graphicsDriver+".bundle")
	files := signedGraphicsFiles()
	for i, f := range files {
		data := []byte("signed " + f.name)
		hash := sha256.Sum256(data)
		files[i].sum, files[i].size = hex.EncodeToString(hash[:]), int64(len(data))
		write(t, filepath.Join(bundle, filepath.FromSlash(f.name)), data)
	}
	base, err := readBulkManifest(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := addGraphics(ctx, &base, dir, bundle, "", files); err != nil {
		t.Fatal(err)
	}
	if len(base.Files) != 4 || base.Files[1].Mode != 0755 || base.Files[3].Mode != 0755 || base.Files[2].Mode != 0644 {
		t.Fatal(base)
	}
	stage := filepath.Dir(bundle)
	out := filepath.Join(dir, "graphics.json")
	if err := publishBulkManifest(ctx, stage, out, base); err != nil {
		t.Fatal(err)
	}
	if err := publishBulkManifest(ctx, stage, out, InstallPayload{}); err == nil {
		t.Fatal("overwrote published payload")
	}
	again, err := readBulkManifest(dir, out)
	if err != nil || len(again.Files) != 4 {
		t.Fatal(again, err)
	}
	if err := addGraphics(ctx, &again, dir, bundle, "", files); err == nil {
		t.Fatal("duplicate graphics paths accepted")
	}
	if _, err := readBulkManifest(stage, out); err == nil {
		t.Fatal("unrelated payload directory accepted")
	}
	write(t, filepath.Join(bundle, graphicsPlugin), []byte("broken "+graphicsPlugin))
	var invalid InstallPayload
	if err := addGraphics(ctx, &invalid, dir, bundle, "", files); err == nil {
		t.Fatal("changed plugin accepted")
	}
}
