package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

func requireDesktopDevices(t *testing.T, ctx context.Context, qemu string) {
	t.Helper()
	help, err := exec.CommandContext(ctx, qemu, "-device", "help").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(help))
	}
	for _, device := range []string{"virtio-blk-pci", "virtio-gpu-pci", "virtio-keyboard-pci", "virtio-tablet-pci"} {
		if !bytes.Contains(help, []byte(`"`+device+`"`)) {
			t.Skipf("QEMU lacks %s", device)
		}
	}
}

// The synthetic CODE bank must never execute. Query the realized devices at -S.
func TestQEMUMacOSPrelaunch(t *testing.T) {
	qemu := os.Getenv("SINAPIS_TEST_QEMU")
	if qemu == "" {
		t.Skip("requires an aarch64 QEMU")
	}
	t.Setenv("SINAPIS_PIPELINE_CACHE_DIR", "off")
	spec := macOSFixture(t)
	spec.MemoryGiB, spec.CPUs = 1, 1
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("pflash", func(t *testing.T) {
		// The minimal iOS build also has virt flash, but lacks PCI VirtIO devices.
		profile, err := NativeGuestProfile(spec)
		if err != nil {
			t.Fatal(err)
		}
		boot, err := profile.boot(spec, 1, 60, true)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"-M", profile.Board + boot.machineOptions, "-display", "none", "-nic", "none"}
		args = append(args, boot.firmwareArgs...)
		args = append(args, boot.beforeRoot...)
		// Stock QEMU can realize the firmware descriptor independently of
		// the Sinapis-specific vsock PCI transport.
		args = append(args, boot.vsockArgs...)
		cmd := exec.CommandContext(ctx, qemu, args...)
		cmd.Env = boot.engineEnv
		checkMacOSPrelaunch(t, cmd, spec.Directory)
	})

	t.Run("virtio", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("requires Linux inherited RAM")
		}
		requireDesktopDevices(t, ctx, qemu)
		if err := os.Truncate(filepath.Join(spec.Directory, "Disk.img"), 4<<20); err != nil {
			t.Fatal(err)
		}
		ram, err := os.CreateTemp(spec.Directory, "ram-*")
		if err != nil {
			t.Fatal(err)
		}
		defer ram.Close()
		if err := ram.Truncate(1 << 30); err != nil {
			t.Fatal(err)
		}
		native, err := NativeCommand(spec, NativeOptions{SharedMemory: "/proc/self/fd/3", TBSizeMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		// Reserve stdio for QMP.
		native.Args[slices.Index(native.Args, "-serial")+1] = "null"
		cmd := exec.CommandContext(ctx, qemu, native.Args[1:]...)
		cmd.Env, cmd.ExtraFiles = native.Env, []*os.File{ram}
		checkMacOSPrelaunch(t, cmd, spec.Directory)
	})
}

func checkMacOSPrelaunch(t *testing.T, cmd *exec.Cmd, dir string) {
	t.Helper()
	cmd.Dir = dir
	cmd.Args = append(cmd.Args, "-S", "-qmp", "stdio")
	cmd.Stdin = strings.NewReader(`{"execute":"qmp_capabilities"}
{"execute":"query-status","id":1}
{"execute":"query-block","id":2}
{"execute":"quit"}
`)
	var log bytes.Buffer
	cmd.Stderr = &log
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err, log.String())
	}
	var state MonitorState
	var drives []struct {
		Device   string
		Inserted struct {
			File string
			RO   bool
		}
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var reply struct {
			ID     int
			Result json.RawMessage `json:"return"`
		}
		if err := dec.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		switch reply.ID {
		case 1:
			if err := json.Unmarshal(reply.Result, &state); err != nil {
				t.Fatal(err)
			}
		case 2:
			if err := json.Unmarshal(reply.Result, &drives); err != nil {
				t.Fatal(err)
			}
		}
	}
	if state.Running || state.Status != "prelaunch" {
		t.Fatalf("unexpected run state %+v", state)
	}
	for id, name := range map[string]string{"pflash0": vm.ARM64EFIFirmware, "pflash1": vm.ARM64EFIVars} {
		found := false
		for _, d := range drives {
			if d.Device == id && d.Inserted.File == filepath.Join(dir, name) && d.Inserted.RO == (id == "pflash0") {
				found = true
			}
		}
		if !found {
			t.Fatalf("incorrect %s in %+v", id, drives)
		}
	}
}

// Run only the device model and QMP. A small RAM bank keeps this test
// independent of guest firmware and the desktop shared-RAM allocation.
func TestQEMUMacOSSnapshotDrives(t *testing.T) {
	qemu, img := os.Getenv("SINAPIS_TEST_QEMU"), os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if qemu == "" || img == "" {
		t.Skip("requires QEMU and qemu-img")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	requireDesktopDevices(t, ctx, qemu)
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	spec := macOSFixture(t)
	spec.CPUs, spec.MemoryGiB = 1, 1
	dir := spec.Directory
	if err := os.Truncate(filepath.Join(dir, "Disk.img"), 32<<20); err != nil {
		t.Fatal(err)
	}
	create := exec.CommandContext(ctx, img, "create", "-q", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	create.Dir = dir
	if data, err := create.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	if err := vm.PrepareARM64UEFI(dir); err != nil {
		t.Fatal(err)
	}
	if err := PrepareDesktopStorage(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if format, err := vm.ARM64VarsFormat(dir); err != nil || format != "raw" {
		t.Fatal("unexpected conversion without snapshot capability", format, err)
	}
	manifest := strings.Replace(virtManifest, `"graphics":true`, `"graphics":true,"memory_snapshot":true`, 1)
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if err := PrepareDesktopStorage(cancelled, spec); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	if err := PrepareDesktopStorage(ctx, spec); err != nil {
		t.Fatal(err)
	}
	native, err := NativeCommand(spec, NativeOptions{Headless: true, TBSizeMB: 32})
	if err != nil {
		t.Fatal(err)
	}
	args := native.Args[1:]
	args[slices.Index(args, "-m")+1] = "64M"
	args = append(args, "-S", "-qmp", "stdio", "-device", "virtio-gpu-pci", "-device", "virtio-keyboard-pci", "-device", "virtio-tablet-pci")
	cmd := exec.CommandContext(ctx, qemu, args...)
	cmd.Dir, cmd.Env = dir, native.Env
	cmd.Stdin = strings.NewReader(`{"execute":"qmp_capabilities"}
{"execute":"human-monitor-command","arguments":{"command-line":"savevm wave6"},"id":1}
{"execute":"query-block","id":2}
{"execute":"human-monitor-command","arguments":{"command-line":"loadvm wave6"},"id":3}
{"execute":"human-monitor-command","arguments":{"command-line":"delvm wave6"},"id":4}
{"execute":"quit"}
`)
	var log bytes.Buffer
	cmd.Stderr = &log
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err, log.String())
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var seen int
	for dec.More() {
		var r struct {
			ID     int
			Result json.RawMessage `json:"return"`
			Error  json.RawMessage
		}
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		if r.Error != nil {
			t.Fatalf("QMP %d: %s", r.ID, r.Error)
		}
		switch r.ID {
		case 1, 3, 4:
			if string(r.Result) != `""` {
				t.Fatalf("HMP %d: %s %s", r.ID, r.Result, log.String())
			}
		case 2:
			recs, err := snapshotInventory(r.Result, vm.MacOSARM64)
			if err != nil || len(recs) != 1 || recs[0].VMStateBytes <= 0 || recs[0].Name != "wave6" {
				t.Fatalf("inventory %v: %s", err, r.Result)
			}
			var drives []struct {
				Device   string
				Inserted *struct {
					RO    bool
					Image struct {
						Snapshots []struct {
							Size int64 `json:"vm-state-size"`
						}
					}
				}
			}
			if err := json.Unmarshal(r.Result, &drives); err != nil {
				t.Fatal(err)
			}
			writable := 0
			for _, d := range drives {
				if d.Inserted != nil && !d.Inserted.RO {
					writable++
					items := d.Inserted.Image.Snapshots
					if len(items) != 1 || (items[0].Size > 0) != (d.Device == "root-pci") {
						t.Fatalf("state on unexpected drive: %+v", drives)
					}
				}
			}
			if writable != 2 {
				t.Fatal(drives)
			}
			t.Logf("paired VARS/root snapshot, VM state %d bytes", recs[0].VMStateBytes)
		default:
			continue
		}
		seen |= 1 << r.ID
	}
	if seen != 30 {
		t.Fatal("incomplete QMP exchange", seen)
	}
	for _, name := range []string{"Disk.qcow2", vm.ARM64EFIVars} {
		if log, err := exec.CommandContext(ctx, img, "check", "-q", "-f", "qcow2", filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Fatal(err, string(log))
		}
	}
}
