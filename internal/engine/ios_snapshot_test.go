package engine

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func writeStandaloneQCow2Fixture(t *testing.T, path string, virtualBytes uint64) {
	t.Helper()
	b := make([]byte, 3<<12)
	copy(b, "QFI\xfb")
	be := binary.BigEndian
	be.PutUint32(b[4:], 3)
	be.PutUint32(b[20:], 12)
	be.PutUint64(b[24:], virtualBytes)
	be.PutUint32(b[96:], 4)
	be.PutUint32(b[100:], 104)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeCommandIOSSnapshotDrives(t *testing.T) {
	spec := nativeFixture(t)
	dir := spec.Directory
	const auxPayload = 65536
	const sepPayload = 32768

	if err := os.WriteFile(filepath.Join(dir, "nvram.bin"), make([]byte, vm.IOSNVRAMHeaderBytes+auxPayload), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SEPStorage"), make([]byte, sepPayload), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "Disk.qcow2")
	if err := os.WriteFile(root, []byte{0}, 0600); err != nil {
		t.Fatal(err)
	}
	writeStandaloneQCow2Fixture(t, filepath.Join(dir, vm.IOSAuxImage), auxPayload)
	writeStandaloneQCow2Fixture(t, filepath.Join(dir, vm.IOSSEPImage), sepPayload)

	collectDrives := func(cmd *exec.Cmd) []string {
		var drives []string
		for i, arg := range cmd.Args {
			if arg == "-drive" && i+1 < len(cmd.Args) {
				drives = append(drives, cmd.Args[i+1])
			}
		}
		return drives
	}

	// 1. Manifest declares memory_snapshot:true -> omits both pflash drives and places
	// root-pci first so Disk.qcow2 owns VMState RAM.
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"board":"vresearch101","cpu":"apple-gxf","accelerator":"tcg","graphics":true,"memory_snapshot":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SINAPIS_IOS_SNAPSHOT_DRIVES", "")
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	drives := collectDrives(cmd)
	want := []string{
		nativeRootDrive(root, "qcow2", runtime.GOOS, spec.MemoryGiB),
		"file=" + filepath.Join(dir, vm.IOSAuxImage) + ",if=none,id=aux-pci,format=qcow2,file.locking=off",
		"file=" + filepath.Join(dir, vm.IOSSEPImage) + ",if=none,id=sep-storage,format=qcow2,file.locking=off",
	}
	if !slices.Equal(drives, want) {
		t.Fatalf("snapshot drives = %q\nwant = %q", drives, want)
	}
	for _, d := range drives {
		if strings.Contains(d, "if=pflash") || strings.Contains(d, "nvram.bin") {
			t.Fatalf("snapshot mode leaked legacy pflash/raw drive: %q", d)
		}
	}

	// 2. Explicit SINAPIS_IOS_SNAPSHOT_DRIVES=0 forces legacy pflash even with manifest capability.
	t.Setenv("SINAPIS_IOS_SNAPSHOT_DRIVES", "0")
	legacyCmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(collectDrives(legacyCmd), "\n"), "if=pflash") {
		t.Fatalf("SINAPIS_IOS_SNAPSHOT_DRIVES=0 did not fall back to pflash: %q", collectDrives(legacyCmd))
	}

	// 3. Explicit SINAPIS_IOS_SNAPSHOT_DRIVES=1 enables snapshot drives even without manifest flag.
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"graphics":true,"memory_snapshot":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SINAPIS_IOS_SNAPSHOT_DRIVES", "1")
	optInCmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(collectDrives(optInCmd), want) {
		t.Fatalf("SINAPIS_IOS_SNAPSHOT_DRIVES=1 drives = %q, want %q", collectDrives(optInCmd), want)
	}

	// 4. Corrupt companion must error explicitly rather than silently falling back.
	if err := os.WriteFile(filepath.Join(dir, vm.IOSAuxImage), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NativeCommand(spec, NativeOptions{Headless: true}); err == nil {
		t.Fatal("accepted corrupt aux-pci.qcow2")
	}
}

func TestPrepareIOSStorageRealQEMUImg(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires SINAPIS_TEST_QEMU_IMG")
	}
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	spec := nativeFixture(t)
	dir := spec.Directory
	if err := os.Truncate(filepath.Join(dir, "Disk.img"), 1<<20); err != nil {
		t.Fatal(err)
	}
	create := exec.CommandContext(t.Context(), img, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	create.Dir = dir
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(dir, "nvram.bin"), make([]byte, vm.IOSNVRAMHeaderBytes+65536), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SEPStorage"), make([]byte, 32768), 0600); err != nil {
		t.Fatal(err)
	}

	// Without capability, PrepareIOSStorage is a no-op.
	t.Setenv("SINAPIS_IOS_SNAPSHOT_DRIVES", "")
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"graphics":true,"memory_snapshot":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareIOSStorage(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, vm.IOSAuxImage)); !errorsIsNotExist(err) {
		t.Fatalf("unexpected conversion without memory_snapshot: %v", err)
	}

	// With memory_snapshot:true, PrepareIOSStorage converts both companions and NativeCommand switches to 3-qcow2 layout.
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"),
		[]byte(`{"schema":1,"capabilities":{"graphics":true,"memory_snapshot":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareIOSStorage(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	cmd, err := NativeCommand(spec, NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	if strings.Contains(joined, "if=pflash") || !strings.Contains(joined, "id=aux-pci,format=qcow2") || !strings.Contains(joined, "id=sep-storage,format=qcow2") {
		t.Fatalf("PrepareIOSStorage did not activate 3-qcow2 drives: %s", joined)
	}
}

func errorsIsNotExist(err error) bool { return os.IsNotExist(err) }
