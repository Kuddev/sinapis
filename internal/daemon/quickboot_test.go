package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/vm"
)

func writeQuickBootQCOW2(t *testing.T, path, snapName string, dateSec uint32, vmStateBytes uint64) {
	t.Helper()
	be := binary.BigEndian
	var buf bytes.Buffer
	var hdr [104]byte
	copy(hdr[0:4], "QFI\xfb")
	be.PutUint32(hdr[4:8], 3)
	be.PutUint32(hdr[20:24], 16)
	be.PutUint64(hdr[24:32], vm.ARM64EFIFlashBytes)
	be.PutUint32(hdr[60:64], 1)
	be.PutUint64(hdr[64:72], 128)
	be.PutUint32(hdr[96:100], 4)
	be.PutUint32(hdr[100:104], 104)
	buf.Write(hdr[:])
	buf.Write(make([]byte, 128-len(hdr)))

	var entry [40]byte
	be.PutUint16(entry[12:14], 1) // id "1"
	be.PutUint16(entry[14:16], uint16(len(snapName)))
	be.PutUint32(entry[16:20], dateSec)
	be.PutUint32(entry[36:40], 16)
	buf.Write(entry[:])
	extra := make([]byte, 16)
	be.PutUint64(extra[0:8], vmStateBytes)
	buf.Write(extra)
	buf.WriteString("1")
	buf.WriteString(snapName)
	entryLen := 40 + 16 + 1 + len(snapName)
	if rem := entryLen % 8; rem != 0 {
		buf.Write(make([]byte, 8-rem))
	}
	const minSize = 3 << 16
	if buf.Len() < minSize {
		buf.Write(make([]byte, minSize-buf.Len()))
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestQuickBootResolutionAndColdBypass(t *testing.T) {
	m, created := warmDesktop(t)
	spec, err := m.library.Read(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Without a warm snapshot, Quick Boot resolves empty (cold boot).
	if tag, slot := resolveQuickBootTag(spec); tag != "" || slot != "" {
		t.Fatalf("without warm snapshot = (%q, %q), want empty", tag, slot)
	}

	// Populate matching Disk.qcow2 + UEFI_VARS.fd warm-1 snapshot.
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, "Disk.qcow2"), "sinapis-warm-1", 1700000500, 128<<20)
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, vm.ARM64EFIVars), "sinapis-warm-1", 1700000500, 0)

	tag, slot := resolveQuickBootTag(spec)
	if tag != "sinapis-warm-1" || slot != "1" {
		t.Fatalf("resolveQuickBootTag = (%q, %q), want (sinapis-warm-1, 1)", tag, slot)
	}

	dir, err := m.library.Directory(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Default Start automatically selects Quick Boot slot 1.
	prepAuto := preparedStart{}
	s1 := spec
	if err := prepAuto.prepare(t.Context(), m.library, &s1, dir, "", false, false, false); err != nil {
		t.Fatal(err)
	}
	prepAuto.channels.Close()
	prepAuto.owner.Close()
	prepAuto.packageLock.Close()
	if prepAuto.warmTag != "sinapis-warm-1" || prepAuto.quickBootSlot != "1" {
		t.Fatalf("auto quickboot = (%q, %q), want (sinapis-warm-1, 1)", prepAuto.warmTag, prepAuto.quickBootSlot)
	}

	// Explicit cold=true bypasses Quick Boot.
	prepCold := preparedStart{}
	s2 := spec
	if err := prepCold.prepare(t.Context(), m.library, &s2, dir, "", false, false, true); err != nil {
		t.Fatal(err)
	}
	prepCold.channels.Close()
	prepCold.owner.Close()
	prepCold.packageLock.Close()
	if prepCold.warmTag != "" || prepCold.quickBootSlot != "" {
		t.Fatalf("cold start unexpectedly chose warmTag=%q slot=%q", prepCold.warmTag, prepCold.quickBootSlot)
	}
	if slices.Contains(prepCold.command.Args, "-loadvm") {
		t.Fatalf("cold start command unexpectedly had -loadvm: %v", prepCold.command.Args)
	}

	// Force start (low host memory override) must NOT implicitly load a RAM snapshot.
	prepForce := preparedStart{}
	s3 := spec
	if err := prepForce.prepare(t.Context(), m.library, &s3, dir, "", false, true, false); err != nil {
		t.Fatal(err)
	}
	prepForce.channels.Close()
	prepForce.owner.Close()
	prepForce.packageLock.Close()
	if prepForce.warmTag != "" || prepForce.quickBootSlot != "" {
		t.Fatalf("force start unexpectedly chose warmTag=%q slot=%q", prepForce.warmTag, prepForce.quickBootSlot)
	}

	// Disabling memory_snapshot in manifest disables Quick Boot cleanly.
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true,"memory_snapshot":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if tag, slot := resolveQuickBootTag(spec); tag != "" || slot != "" {
		t.Fatalf("disabled manifest still chose (%q, %q)", tag, slot)
	}
}

func TestQuickBootDegradesToColdOnCorruptOrIncompleteSnapshots(t *testing.T) {
	m, created := warmDesktop(t)
	spec, err := m.library.Read(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := m.library.Directory(spec.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Companion VARS has mismatched timestamp -> degrades cleanly to cold boot.
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, "Disk.qcow2"), "sinapis-warm-1", 1700000500, 128<<20)
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, vm.ARM64EFIVars), "sinapis-warm-1", 1700000501, 0)
	prepMismatch := preparedStart{}
	s1 := spec
	if err := prepMismatch.prepare(t.Context(), m.library, &s1, dir, "", false, false, false); err != nil {
		t.Fatal(err)
	}
	prepMismatch.channels.Close()
	prepMismatch.owner.Close()
	prepMismatch.packageLock.Close()
	if prepMismatch.warmTag != "" {
		t.Fatalf("mismatched companion still chose warmTag=%q", prepMismatch.warmTag)
	}

	// 2. Truncated/corrupted Disk.qcow2 snapshot table -> degrades to cold boot rather than panicking or blocking resolveQuickBootTag.
	raw, err := os.ReadFile(filepath.Join(spec.Directory, "Disk.qcow2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spec.Directory, "Disk.qcow2"), raw[:140], 0600); err != nil {
		t.Fatal(err)
	}
	if tag, slot := resolveQuickBootTag(spec); tag != "" || slot != "" {
		t.Fatalf("corrupted qcow2 still chose (%q, %q)", tag, slot)
	}
}

func TestStartColdConcurrentCancellationReleasesLocks(t *testing.T) {
	m, created := warmDesktop(t)
	spec, err := m.library.Read(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, "Disk.qcow2"), "sinapis-warm-1", 1700000500, 128<<20)
	writeQuickBootQCOW2(t, filepath.Join(spec.Directory, vm.ARM64EFIVars), "sinapis-warm-1", 1700000500, 0)

	pkgLock, err := m.library.LockPath(spec.ID)
	if err != nil {
		t.Fatal(err)
	}
	ownerLock := filepath.Join(spec.Directory, ".sinapis-owner.lock")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	m.Admission = &scheduler.Admission{Available: func() (uint64, error) {
		close(entered)
		<-ctx.Done()
		return 0, ctx.Err()
	}}

	done := make(chan error, 1)
	go func() {
		_, err := m.StartCold(ctx, spec.ID, false)
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("admission never entered")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("StartCold after cancel = %v, want context.Canceled", err)
	}
	for _, p := range []string{pkgLock, ownerLock} {
		lock, err := filelock.Acquire(p)
		if err != nil {
			t.Fatalf("lock leaked after StartCold cancellation (%s): %v", p, err)
		}
		lock.Close()
	}
	if m.active[spec.ID] != nil {
		t.Fatalf("pending process survived cancelled StartCold: %+v", m.active[spec.ID])
	}
}
