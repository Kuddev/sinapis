package vm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreFailurePreservesLiveBundle(t *testing.T) {
	for _, cause := range []string{"missing-sep", "missing-display", "occupied-display", "same-size-corruption", "cancelled", "wrong-base-size"} {
		t.Run(cause, func(t *testing.T) {
			dir := cloneSource(t)
			write := func(root, name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(dir, "Disk.qcow2", "clean")
			rec, err := CreateSnapshot(t.Context(), dir, "before", SnapshotOptions{})
			if err != nil {
				t.Fatal(err)
			}
			names := []string{"Disk.qcow2", "nvram.bin", "SEPStorage", "gfx-res"}
			for _, name := range names {
				write(dir, name, "live-"+name)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch cause {
			case "missing-sep":
				err = os.Remove(filepath.Join(rec.Directory, "SEPStorage"))
			case "missing-display":
				err = os.Remove(filepath.Join(rec.Directory, "gfx-res"))
			case "occupied-display":
				if err = os.Remove(filepath.Join(dir, "gfx-res")); err == nil {
					err = os.Mkdir(filepath.Join(dir, "gfx-res"), 0700)
				}
				names = names[:3]
			case "same-size-corruption":
				write(rec.Directory, "Disk.qcow2", "wrong")
			case "cancelled":
				cancel()
			case "wrong-base-size":
				err = os.Truncate(filepath.Join(dir, "Disk.img"), 32<<20)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = RestoreSnapshot(ctx, dir, "before")
			if err == nil || (cause == "cancelled" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("expected restore failure, got %v", err)
			}
			for _, name := range names {
				if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "live-"+name {
					t.Errorf("restore changed %s: %q err=%v", name, data, err)
				}
			}
			if matches, err := filepath.Glob(filepath.Join(dir, ".sinapis-restore*")); err != nil || len(matches) != 0 {
				t.Fatal("restore left staging files", matches, err)
			}
		})
	}
}

func TestColdRestoreKeepsGuardUntilCompanionsRetired(t *testing.T) {
	dir := cloneSource(t)
	ctx := t.Context()
	if err := os.WriteFile(filepath.Join(dir, overlayName), []byte("baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateSnapshot(ctx, dir, "clean", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := MarkNativeRun(Spec{Engine: "sinapis-ios", Directory: dir}, false); err != nil {
		t.Fatal(err)
	}
	// Force companion removal to fail after publishing the saved root.
	blocked := filepath.Join(dir, IOSAuxImage)
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "keep"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSnapshot(ctx, dir, "clean"); err == nil {
		t.Fatal("ignored failed companion retirement")
	}
	if _, err := FindDiskBase(dir); err == nil || requireCleanExit(dir) == nil {
		t.Fatal("boot enabled before companion retirement")
	}
	if err := DeleteSnapshot(dir, "clean"); err == nil {
		t.Fatal("lost restore source while recovery was pending")
	}
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSnapshot(ctx, dir, "clean"); err != nil {
		t.Fatal(err)
	}
	if _, err := FindDiskBase(dir); err != nil || requireCleanExit(dir) != nil {
		t.Fatal("guard remained after successful retry", err)
	}
}

func TestResumeInterruptedColdRestore(t *testing.T) {
	ctx := t.Context()
	dir := cloneSource(t)
	write := func(root, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dir, "Disk.qcow2", "clean")
	rec, err := CreateSnapshot(ctx, dir, "base", SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"nvram.bin", "SEPStorage", "gfx-res", "Disk.qcow2"}
	for _, name := range files {
		write(dir, name, "live-"+name)
	}
	if _, err := CreateSnapshot(ctx, dir, "second", SnapshotOptions{}); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(filepath.Join(rec.Directory, snapshotMetaFile))
	if err != nil {
		t.Fatal(err)
	}
	identity := fmt.Appendf(nil, "%s\n%x", rec.Name, sha256.Sum256(meta))
	if err := stageColdFiles(ctx, dir, rec, files, identity); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, pendingRestore)
	// Force the second rename to fail after the first has already succeeded.
	block := filepath.Join(dir, "SEPStorage")
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	if err := publishColdFiles(dir, pending, files); err == nil {
		t.Fatal("published despite occupied path")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "nvram.bin")); err != nil || string(data) != "nvram.bin" {
		t.Fatal("first rename did not run", err)
	}
	if _, err := FindDiskBase(dir); err == nil {
		t.Fatal("allowed boot during incomplete restore")
	}
	if err := DeleteSnapshot(dir, "base"); err == nil {
		t.Fatal("allowed deletion during incomplete restore")
	}
	if _, err := RestoreSnapshot(ctx, dir, "second"); err == nil {
		t.Fatal("allowed switching to another snapshot")
	}
	for _, pair := range [][2]string{{dir, "nvram.bin"}, {pending, "Disk.qcow2"}} {
		root, name := pair[0], pair[1]
		write(root, name, "bad")
		if _, err := RestoreSnapshot(ctx, dir, rec.Name); err == nil {
			t.Fatalf("ignored changed %s", name)
		}
		original, err := os.ReadFile(filepath.Join(rec.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		write(root, name, string(original))
	}
	if _, err := RestoreSnapshot(ctx, dir, "base"); err != nil {
		t.Fatal(err)
	}
	if _, err := FindDiskBase(dir); err != nil {
		t.Fatal("boot still blocked", err)
	}
	for _, name := range files {
		want, err := os.ReadFile(filepath.Join(rec.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, want) {
			t.Fatal(name, err)
		}
	}
}

func BenchmarkRestoreColdOverlay(b *testing.B) {
	dir := b.TempDir()
	data := bytes.Repeat([]byte{0x5a}, 1<<20)
	for name, mib := range map[string]int{"Disk.img": 1, "Disk.qcow2": 64, "nvram.bin": 1} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			b.Fatal(err)
		}
		for range mib {
			if _, err := f.Write(data); err != nil {
				b.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
	}
	rec, err := CreateSnapshot(b.Context(), dir, "base", SnapshotOptions{})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(rec.OverlayBytes)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := RestoreSnapshot(b.Context(), dir, "base"); err != nil {
			b.Fatal(err)
		}
	}
}
