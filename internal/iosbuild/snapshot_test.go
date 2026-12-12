package iosbuild

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func snapshotFixtureBlock() []byte {
	data := make([]byte, snapshotBlockSize)
	for _, offset := range []int{100, 600} {
		copy(data[offset:], originalSnapshotPrefix+strings.Repeat("a", 64))
	}
	binary.LittleEndian.PutUint64(data, apfsChecksum(data))
	return data
}

func TestQEMUOverlayRootSnapshotReplay(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := t.TempDir()
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(args, err, string(out))
		}
	}
	disk := filepath.Join(dir, "Disk.img")
	layer, journal := filepath.Join(dir, "Disk.qcow2"), filepath.Join(dir, "journal.json")
	block := snapshotFixtureBlock()
	raw := make([]byte, 8<<20)
	copy(raw, block)
	copy(raw[65536:], block)
	if err := os.WriteFile(disk, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "page"), block, 0600); err != nil {
		t.Fatal(err)
	}
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	run(qio, "-f", "qcow2", "-c", "write -z 64k 64k", "-c", "write -s page 4M 4k", "Disk.qcow2")
	if _, err := FlipRootSnapshots(t.Context(), disk, journal); err == nil {
		t.Fatal("backing disk accepted")
	}
	flip := func() (SnapshotFlip, error) {
		return FlipRootSnapshotsWithRuntime(t.Context(), layer, journal, filepath.Dir(img))
	}
	for range 2 {
		got, err := flip()
		if err != nil || got.Blocks != 2 || got.Records != 4 {
			t.Fatal(got, err)
		}
		run(img, "check", "-f", "qcow2", "Disk.qcow2")
		run(img, "convert", "-O", "raw", "Disk.qcow2", "view")
		view, err := os.ReadFile(filepath.Join(dir, "view"))
		want, _, _ := rewriteSnapshotBlock(block)
		if err != nil || !bytes.Equal(view[:4096], want) || !bytes.Equal(view[4<<20:(4<<20)+4096], want) ||
			!bytes.Equal(view[65536:65536+4096], make([]byte, 4096)) {
			t.Fatal("merged view or zero override changed", err)
		}
		run(qio, "-f", "qcow2", "-c", "write -s page 4M 4k", "Disk.qcow2")
	}
	run(qio, "-f", "qcow2", "-c", "write -P 0x11 0 4k", "Disk.qcow2")
	if _, err := flip(); err == nil {
		t.Fatal("changed metadata accepted on replay")
	}
	if got, err := os.ReadFile(disk); err != nil || !bytes.Equal(got, raw) {
		t.Fatal("base changed", err)
	}
}

func TestSnapshotFlipReplaysInterruptedJournalAndRejectsOtherChanges(t *testing.T) {
	root := t.TempDir()
	disk, journal := filepath.Join(root, "Disk.img"), filepath.Join(root, "flip.json")
	if err := CreateSparseStorage(context.Background(), disk, 128<<20); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(disk, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	block := snapshotFixtureBlock()
	for _, offset := range []int64{0, 64 << 20} {
		if _, err := f.WriteAt(block, offset); err != nil {
			t.Fatal(err)
		}
	}
	// File bytes resembling snapshot names but without a metadata checksum stay untouched.
	noise := bytes.Clone(block)
	noise[9] ^= 1
	if _, err := f.WriteAt(noise, 4096); err != nil {
		t.Fatal(err)
	}
	result, err := FlipRootSnapshots(context.Background(), disk, journal)
	if err != nil || result.Records != 4 || result.Blocks != 2 {
		t.Fatal(result, err)
	}
	got := make([]byte, 4096)
	f.ReadAt(got, 4096)
	if !bytes.Equal(got, noise) {
		t.Fatal("file data changed")
	}
	// Simulate a power interruption between two journaled block writes.
	f.WriteAt(block, 64<<20)
	if _, err := FlipRootSnapshots(context.Background(), disk, journal); err != nil {
		t.Fatal(err)
	}
	f.ReadAt(got, 64<<20)
	if bytes.Contains(got, []byte(originalSnapshotPrefix)) || binary.LittleEndian.Uint64(got) != apfsChecksum(got) {
		t.Fatal("journal replay failed")
	}
	f.WriteAt([]byte{55}, 64<<20+8)
	if _, err := FlipRootSnapshots(context.Background(), disk, journal); err == nil {
		t.Fatal("unrelated metadata accepted")
	}
}

func TestSnapshotJournalCannotWriteArbitraryDiskBytes(t *testing.T) {
	root := t.TempDir()
	disk := filepath.Join(root, "Disk.img")
	journal := filepath.Join(root, "flip.json")
	block := snapshotFixtureBlock()
	os.WriteFile(disk, block, 0600)
	after, _, _ := rewriteSnapshotBlock(block)
	after[42] = 33
	data, _ := json.Marshal(snapshotJournal{Disk: disk, Size: 4096, Records: 2, Patches: []snapshotPatch{{Offset: 0, Before: block, After: after}}})
	os.WriteFile(journal, data, 0600)
	if _, err := FlipRootSnapshots(context.Background(), disk, journal); err == nil {
		t.Fatal("arbitrary journal accepted")
	}
	got, _ := os.ReadFile(disk)
	if !bytes.Equal(got, block) {
		t.Fatal("disk modified by invalid journal")
	}
}
