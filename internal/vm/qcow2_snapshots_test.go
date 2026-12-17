package vm

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type syntheticQCOW2Snapshot struct {
	id         string
	name       string
	dateSec    uint32
	dateNsec   uint32
	vmState32  uint32
	vmState64  uint64
	extraBytes int
}

func buildSyntheticQCOW2(version uint32, snaps []syntheticQCOW2Snapshot) []byte {
	be := binary.BigEndian
	var buf bytes.Buffer
	var hdr [104]byte
	copy(hdr[0:4], "QFI\xfb")
	be.PutUint32(hdr[4:8], version)
	be.PutUint32(hdr[20:24], 16) // cluster_bits = 16 (64 KiB)
	be.PutUint64(hdr[24:32], ARM64EFIFlashBytes)
	be.PutUint32(hdr[60:64], uint32(len(snaps)))
	if len(snaps) > 0 {
		be.PutUint64(hdr[64:72], 128)
	}
	be.PutUint32(hdr[96:100], 4)
	be.PutUint32(hdr[100:104], 104)
	buf.Write(hdr[:])
	buf.Write(make([]byte, 128-len(hdr)))

	for _, s := range snaps {
		var entry [40]byte
		be.PutUint16(entry[12:14], uint16(len(s.id)))
		be.PutUint16(entry[14:16], uint16(len(s.name)))
		be.PutUint32(entry[16:20], s.dateSec)
		be.PutUint32(entry[20:24], s.dateNsec)
		be.PutUint32(entry[32:36], s.vmState32)
		be.PutUint32(entry[36:40], uint32(s.extraBytes))
		buf.Write(entry[:])
		if s.extraBytes > 0 {
			extra := make([]byte, s.extraBytes)
			if s.extraBytes >= 8 {
				be.PutUint64(extra[0:8], s.vmState64)
			}
			buf.Write(extra)
		}
		buf.WriteString(s.id)
		buf.WriteString(s.name)
		entryLen := 40 + s.extraBytes + len(s.id) + len(s.name)
		if rem := entryLen % 8; rem != 0 {
			buf.Write(make([]byte, 8-rem))
		}
	}
	const minSize = 3 << 16
	if buf.Len() < minSize {
		buf.Write(make([]byte, minSize-buf.Len()))
	}
	return buf.Bytes()
}

func TestListQCOW2SnapshotsLarge64BitVMState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Disk.qcow2")
	const hugeState = uint64(5) << 30 // 5 GiB > uint32 max
	data := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-3", dateSec: 1700000100, dateNsec: 123, vmState32: 0, vmState64: hugeState, extraBytes: 24},
		{id: "2", name: "custom-tag", dateSec: 1700000200, dateNsec: 456, vmState32: 4096, extraBytes: 0},
		{id: "3", name: "sinapis-warm-1", dateSec: 1700000300, dateNsec: 789, vmState32: 8192, vmState64: 1 << 30, extraBytes: 16},
	})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	got, err := ListQCOW2Snapshots(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("snapshots = %d, want 3", len(got))
	}
	if got[0].Name != "sinapis-warm-3" || got[0].WarmSlot != 3 || got[0].VMStateBytes != int64(hugeState) {
		t.Fatalf("unexpected 64-bit snapshot: %+v", got[0])
	}
	if got[1].Name != "custom-tag" || got[1].WarmSlot != 0 || got[1].VMStateBytes != 4096 {
		t.Fatalf("unexpected 32-bit snapshot: %+v", got[1])
	}
	if got[2].Name != "sinapis-warm-1" || got[2].WarmSlot != 1 || got[2].VMStateBytes != 1<<30 || !got[2].CreatedAt.Equal(time.Unix(1700000300, 789).UTC()) {
		t.Fatalf("unexpected warm-1 snapshot: %+v", got[2])
	}
}

func TestFindWarmSlotsMultiDriveConsistency(t *testing.T) {
	dir := t.TempDir()
	rootData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-2", dateSec: 1000, dateNsec: 50, vmState64: 64 << 20, extraBytes: 16},
		{id: "2", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 64 << 20, extraBytes: 16},
		{id: "3", name: "sinapis-warm-4", dateSec: 3000, dateNsec: 10, vmState64: 0, extraBytes: 16}, // disk-only, no VM state
	})
	if err := os.WriteFile(filepath.Join(dir, overlayName), rootData, 0600); err != nil {
		t.Fatal(err)
	}
	// Companion macOS UEFI VARS has matching warm-2, mismatched timestamp for warm-1.
	varsData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-2", dateSec: 1000, dateNsec: 50, vmState64: 0, extraBytes: 16},
		{id: "2", name: "sinapis-warm-1", dateSec: 2001, dateNsec: 90, vmState64: 0, extraBytes: 16},
	})
	if err := os.WriteFile(filepath.Join(dir, ARM64EFIVars), varsData, 0600); err != nil {
		t.Fatal(err)
	}

	slots, err := FindWarmSlots(dir, MacOSARM64)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 1 || slots[0].WarmSlot != 2 || slots[0].Name != "sinapis-warm-2" {
		t.Fatalf("macOS warm slots = %+v, want only slot 2", slots)
	}
	if slot, ok := DefaultWarmSlot(dir, MacOSARM64); !ok || slot != "2" {
		t.Fatalf("DefaultWarmSlot = (%q, %v), want (\"2\", true)", slot, ok)
	}

	// Unknown or empty profile must fail closed.
	if slots, err := FindWarmSlots(dir, ""); err != nil || len(slots) != 0 {
		t.Fatalf("empty profile slots = %+v, %v, want empty", slots, err)
	}
	if slots, err := FindWarmSlots(dir, GuestProfileID("unknown")); err != nil || len(slots) != 0 {
		t.Fatalf("unknown profile slots = %+v, %v, want empty", slots, err)
	}
}

func TestFindWarmSlotsIOSCompanionQCOW2Drives(t *testing.T) {
	iosDir := t.TempDir()
	// Raw nvram.bin and SEPStorage stay untouched; companion qcow2 drives hold snapshots.
	if err := os.WriteFile(filepath.Join(iosDir, "nvram.bin"), make([]byte, 32768), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(iosDir, "SEPStorage"), make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	rootData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 0, extraBytes: 16},
		{id: "2", name: "sinapis-warm-2", dateSec: 3000, dateNsec: 10, vmState64: 128 << 20, extraBytes: 16},
	})
	if err := os.WriteFile(filepath.Join(iosDir, overlayName), rootData, 0600); err != nil {
		t.Fatal(err)
	}

	// Missing aux-pci.qcow2 -> not warm-bootable.
	if slot, ok := DefaultWarmSlot(iosDir, IOSARM64); ok || slot != "" {
		t.Fatalf("without aux-pci.qcow2 DefaultWarmSlot = (%q, %v), want empty", slot, ok)
	}

	// aux-pci.qcow2 present (holds VM state for warm-1) but SEPStorage exists without sep-storage.qcow2 -> still not warm-bootable.
	auxData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 64 << 20, extraBytes: 16},
		{id: "2", name: "sinapis-warm-2", dateSec: 3000, dateNsec: 10, vmState64: 0, extraBytes: 16},
	})
	if err := os.WriteFile(filepath.Join(iosDir, iosAuxSnapshotImage), auxData, 0600); err != nil {
		t.Fatal(err)
	}
	if slot, ok := DefaultWarmSlot(iosDir, IOSARM64); ok || slot != "" {
		t.Fatalf("missing sep-storage.qcow2 DefaultWarmSlot = (%q, %v), want empty", slot, ok)
	}

	// Adding matching sep-storage.qcow2 unlocks both slots (regardless of which drive holds VMState).
	sepData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 0, extraBytes: 16},
		{id: "2", name: "sinapis-warm-2", dateSec: 3000, dateNsec: 10, vmState64: 0, extraBytes: 16},
	})
	if err := os.WriteFile(filepath.Join(iosDir, iosSEPSnapshotImage), sepData, 0600); err != nil {
		t.Fatal(err)
	}
	slots, err := FindWarmSlots(iosDir, IOSARM64)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 || slots[0].WarmSlot != 1 || slots[0].VMStateBytes != 64<<20 || slots[1].WarmSlot != 2 || slots[1].VMStateBytes != 128<<20 {
		t.Fatalf("iOS three-drive warm slots = %+v, want slots 1 and 2", slots)
	}
	if slot, ok := DefaultWarmSlot(iosDir, IOSARM64); !ok || slot != "1" {
		t.Fatalf("DefaultWarmSlot = (%q, %v), want (\"1\", true)", slot, ok)
	}

	// Bundle without SEPStorage succeeds with just Disk.qcow2 + aux-pci.qcow2.
	noSEP := t.TempDir()
	if err := os.WriteFile(filepath.Join(noSEP, overlayName), rootData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noSEP, iosAuxSnapshotImage), auxData, 0600); err != nil {
		t.Fatal(err)
	}
	if slot, ok := DefaultWarmSlot(noSEP, IOSARM64); !ok || slot != "1" {
		t.Fatalf("iOS two-drive DefaultWarmSlot = (%q, %v), want (\"1\", true)", slot, ok)
	}
}

func TestInterruptedQuickBootCutoff(t *testing.T) {
	dir := t.TempDir()
	writeSlots := func(times ...uint32) {
		t.Helper()
		for _, name := range []string{overlayName, IOSAuxImage} {
			var entries []syntheticQCOW2Snapshot
			for i, ns := range times {
				slot := string(rune('1' + i))
				s := syntheticQCOW2Snapshot{id: slot, name: "sinapis-warm-" + slot, dateSec: 100, dateNsec: ns, extraBytes: 16}
				if name == overlayName {
					s.vmState64 = 64 << 20
				}
				entries = append(entries, s)
			}
			if err := os.WriteFile(filepath.Join(dir, name), buildSyntheticQCOW2(3, entries), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	wantSlot := func(want string) {
		t.Helper()
		if slot, ok := DefaultWarmSlot(dir, IOSARM64); slot != want || ok != (want != "") {
			t.Fatalf("automatic slot = %q, %v, want %q", slot, ok, want)
		}
	}
	writeSlots(20, 40, 10)
	wantSlot("1")
	if err := excludeInterruptedSlots(dir, IOSARM64); err != nil {
		t.Fatal(err)
	}
	wantSlot("")
	// Another interruption with the newest slot absent cannot lower the cutoff.
	writeSlots(20)
	if err := excludeInterruptedSlots(dir, IOSARM64); err != nil {
		t.Fatal(err)
	}
	writeSlots(20, 40, 41, 42)
	wantSlot("3")
	if err := os.WriteFile(filepath.Join(dir, quickBootCutoff), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	wantSlot("")
}

func TestFindWarmSlotsRejectsInvalidDuplicateAndSymlink(t *testing.T) {
	dir := t.TempDir()
	// Duplicate sinapis-warm-1 where one entry has invalid dateNsec >= 1e9 must poison the slot.
	rootData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 64 << 20, extraBytes: 16},
		{id: "2", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 1_000_000_000, vmState64: 0, extraBytes: 16},
	})
	auxData := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 2000, dateNsec: 90, vmState64: 0, extraBytes: 16},
	})
	if err := os.WriteFile(filepath.Join(dir, overlayName), rootData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, iosAuxSnapshotImage), auxData, 0600); err != nil {
		t.Fatal(err)
	}
	if slots, err := FindWarmSlots(dir, IOSARM64); err != nil || len(slots) != 0 {
		t.Fatalf("poisoned duplicate slot accepted: %+v, %v", slots, err)
	}

	// Symlink Disk.qcow2 must be rejected.
	linkDir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, overlayName), filepath.Join(linkDir, overlayName)); err != nil {
		t.Skip("symlink unavailable")
	}
	if _, err := ListQCOW2Snapshots(filepath.Join(linkDir, overlayName)); err == nil {
		t.Fatal("accepted symlink qcow2")
	}
}

func TestListQCOW2SnapshotsRejectsMalformedAndTruncated(t *testing.T) {
	dir := t.TempDir()
	notQCOW := filepath.Join(dir, "raw.img")
	if err := os.WriteFile(notQCOW, make([]byte, 128), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListQCOW2Snapshots(notQCOW); err == nil {
		t.Fatal("accepted non-qcow2 file")
	}

	truncated := buildSyntheticQCOW2(3, []syntheticQCOW2Snapshot{
		{id: "1", name: "sinapis-warm-1", dateSec: 100, vmState32: 42},
	})[:140]
	truncPath := filepath.Join(dir, "trunc.qcow2")
	if err := os.WriteFile(truncPath, truncated, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListQCOW2Snapshots(truncPath); err == nil {
		t.Fatal("accepted truncated snapshot table")
	}
}
