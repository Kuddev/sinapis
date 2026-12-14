//go:build linux

package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Exercise a daemon crash separately from an engine crash. The only child
// signalled by this test is the supervisor it started for a temporary bundle.
func TestNativeRunGuardAcrossDaemonTermination(t *testing.T) {
	if root := os.Getenv("SINAPIS_TEST_SUPERVISOR_ROOT"); root != "" {
		m := NewManager(root)
		if _, err := m.Start(os.Getenv("SINAPIS_TEST_SUPERVISOR_ID")); err != nil {
			t.Fatal(err)
		}
		_, _ = os.Stdout.Write([]byte{1})
		time.Sleep(15 * time.Second)
		return
	}
	first, spec := warmDesktop(t)
	second := NewManager(t.TempDir())
	other, err := second.Create(spec)
	if err != nil {
		t.Fatal(err)
	}
	program := engine.NativeExecutable(spec.Runtime)
	// Bound the orphan's lifetime even if the test runner itself exits.
	body := `#!/bin/sh
for i in $(seq 1 200); do
    test -e release && exit 0
    sleep 0.05
done
exit 1
`
	if err := os.WriteFile(program, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(program, 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestNativeRunGuardAcrossDaemonTermination$")
	cmd.Env = append(os.Environ(), "SINAPIS_TEST_SUPERVISOR_ROOT="+first.library.Root, "SINAPIS_TEST_SUPERVISOR_ID="+spec.ID)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var ready [1]byte
	_, readErr := io.ReadFull(out, ready[:])
	killErr := cmd.Process.Kill()
	if err := cmd.Wait(); err == nil || readErr != nil || ready[0] != 1 || killErr != nil {
		t.Fatal("supervisor did not start and terminate as expected", readErr, killErr, err)
	}
	if _, err := second.StartWithOptions(other.ID, true); !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("orphaned engine lost the shared bundle lock", err)
	}
	if err := os.WriteFile(filepath.Join(spec.Directory, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for {
		lock, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
		if err == nil {
			defer lock.Close()
			break
		}
		if !errors.Is(err, filelock.ErrBusy) || ctx.Err() != nil {
			t.Fatal("engine did not release ownership", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending, err := vm.CheckInterruptedRun(ctx, other); !pending || err != nil {
		t.Fatal("new registration lost the interrupted run", pending, err)
	}
}

func TestNativeRunGuardAcrossEngineTermination(t *testing.T) {
	m, spec := warmDesktop(t)
	dir := spec.Directory
	writeQuickBootQCOW2(t, filepath.Join(dir, "Disk.qcow2"), "sinapis-warm-1", 1700000500, 128<<20)
	writeQuickBootQCOW2(t, filepath.Join(dir, vm.ARM64EFIVars), "sinapis-warm-1", 1700000500, 0)
	if _, slot := resolveQuickBootTag(spec); slot != "1" {
		t.Fatal("fixture must have a usable automatic warm slot")
	}
	// Only this disposable engine fixture signals itself. The daemon must
	// have durably marked the bundle before the very first instruction.
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	program := engine.NativeExecutable(dir)
	write(program, `test -s .sinapis-run.json || exit 51
case " $* " in *" -loadvm sinapis-warm-1 "*) kill -KILL $$;; *) exit 53;; esac`)
	await := func(manager *Manager, want string) {
		t.Helper()
		manager.mu.Lock()
		p := manager.active[spec.ID]
		manager.mu.Unlock()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			t.Fatal("fixture did not exit")
		}
		if p.record.State != want {
			t.Fatal(p.record.State, p.record.Detail)
		}
	}
	if _, err := m.Start(spec.ID); err != nil {
		t.Fatal(err)
	}
	await(m, "failed")
	if !strings.Contains(m.active[spec.ID].record.Detail, "killed") {
		t.Fatal("engine did not see marker before spawn", m.active[spec.ID].record.Detail)
	}
	fresh := NewManager(m.library.Root)
	tool := filepath.Join(dir, "qemu-img")
	write(tool, `exit 2`)
	if _, err := fresh.StartWithOptions(spec.ID, true); err == nil || !strings.Contains(err.Error(), "Disk.qcow2") {
		t.Fatal("force bypassed interrupted-run check", err)
	}
	write(tool, `test "$1 $2 $3 $4" = "check -q -f qcow2" || exit 1
echo "$5" >> checks`)
	if _, err := fresh.StartWarm(t.Context(), spec.ID, "1"); err == nil {
		t.Fatal("explicit warm rollback after crash")
	}
	write(program, `case " $* " in *" -loadvm "*) exit 52;; esac
exit 0`)
	if _, err := fresh.Start(spec.ID); err != nil {
		t.Fatal(err)
	}
	await(fresh, "stopped")
	if checks, err := os.ReadFile(filepath.Join(dir, "checks")); err != nil || !strings.Contains(string(checks), "Disk.qcow2\n"+vm.ARM64EFIVars+"\n") {
		t.Fatal("missing checks", string(checks), err)
	}
	if pending, err := vm.CheckInterruptedRun(t.Context(), spec); pending || err != nil {
		t.Fatal("clean exit left stale marker", pending, err)
	}
	if _, slot := resolveQuickBootTag(spec); slot != "" {
		t.Fatal("second automatic start would undo recovered data", slot)
	}
	if slots, err := vm.FindWarmSlots(dir, vm.MacOSARM64); err != nil || len(slots) != 1 {
		t.Fatal("recovery destroyed the user's warm snapshot", slots, err)
	}
	// A second automatic boot must use the current disk without running
	// the check again. The test engine rejects every -loadvm argument.
	write(tool, `exit 2`)
	again := NewManager(m.library.Root)
	if _, err := again.Start(spec.ID); err != nil {
		t.Fatal(err)
	}
	await(again, "stopped")
	writeQuickBootQCOW2(t, filepath.Join(dir, "Disk.qcow2"), "sinapis-warm-1", 1700000501, 128<<20)
	writeQuickBootQCOW2(t, filepath.Join(dir, vm.ARM64EFIVars), "sinapis-warm-1", 1700000501, 0)
	if _, slot := resolveQuickBootTag(spec); slot != "1" {
		t.Fatal("a replacement warm snapshot should be eligible", slot)
	}
}
