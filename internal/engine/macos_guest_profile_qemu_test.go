package engine

import (
	"bytes"
	"context"
	"encoding/json"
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
		help, err := exec.CommandContext(ctx, qemu, "-device", "help").CombinedOutput()
		if err != nil {
			t.Fatal(err, string(help))
		}
		for _, device := range []string{"virtio-blk-pci", "virtio-gpu-pci", "virtio-keyboard-pci", "virtio-tablet-pci"} {
			if !bytes.Contains(help, []byte(`"`+device+`"`)) {
				t.Skipf("QEMU lacks %s", device)
			}
		}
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
