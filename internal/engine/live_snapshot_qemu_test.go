package engine

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

// Run against the packaged QEMU with SINAPIS_TEST_QEMU and SINAPIS_TEST_QEMU_IMG.
func TestQEMULiveSnapshotRoundTrip(t *testing.T) {
	qemu, img := os.Getenv("SINAPIS_TEST_QEMU"), os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if qemu == "" || img == "" {
		t.Skip("requires an aarch64 QEMU and qemu-img")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := t.TempDir()
	disk := filepath.Join(dir, "root.qcow2")
	if out, err := exec.CommandContext(ctx, img, "create", "-f", "qcow2", disk, "4M").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	kernel := filepath.Join(dir, "snapshot-guest.elf")
	fixtures := filepath.Join("..", "..", "scripts", "ios-engine", "tests")
	cc := exec.CommandContext(ctx, "clang", "--target=aarch64-none-elf", "-fuse-ld=lld", "-nostdlib", "-O2", "-ffreestanding", "-Wl,-T,"+filepath.Join(fixtures, "guest.ld"), filepath.Join(fixtures, "guest.S"), filepath.Join(fixtures, "snapshot-guest.c"), "-o", kernel)
	if out, err := cc.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	display, err := net.Listen("tcp4", "127.0.0.1:0")
	l.Close()
	if err != nil {
		t.Fatal(err)
	}
	displayEndpoint := "tcp://" + display.Addr().String()
	display.Close()
	t.Setenv("SINAPIS_TCG_TB_SIZE", "")
	tcg, err := ARM64Generic.TCG(ARM64TCGOptions{MemoryGiB: 1, CPUs: 1})
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-machine", "virt", "-cpu", "cortex-a57", "-accel", tcg.Accel,
		"-m", "64M", "-display", "none", "-serial", "stdio", "-monitor", "none", "-nic", "none",
		"-kernel", kernel, "-drive", nativeRootDrive(disk, "qcow2", runtime.GOOS, 1),
		"-qmp", "tcp:" + addr + ",server=on,wait=off"}
	cmd := exec.CommandContext(ctx, qemu, args...)
	if err := ConfigureDisplayMonitor(cmd, displayEndpoint); err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if cmd.Process != nil && cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
		if t.Failed() {
			t.Log(log.String())
		}
	}()
	reader := bufio.NewReader(out)
	guest := func(command, want byte) {
		t.Helper()
		if _, err := in.Write([]byte{command}); err != nil {
			t.Fatal(err)
		}
		if got, err := reader.ReadByte(); err != nil || got != want {
			t.Fatalf("guest(%q) = %q, want %q (%v)", command, got, want, err)
		}
	}
	endpoint := "tcp://" + addr
	guest('A', 'A')
	// Hold a real display QMP connection throughout the lifecycle operations.
	// Stock QEMU has no F7 commands, but the chardev ownership is identical.
	subscribe := func() *qmpStream {
		t.Helper()
		s, err := openQMPStream(ctx, displayEndpoint)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.close)
		return s
	}
	screen := subscribe()
	run := func(op string) any {
		t.Helper()
		started := time.Now()
		rec, err := LiveSnapshot(ctx, endpoint, "snapshot."+op, "live-1")
		if err != nil {
			t.Fatal(op, err)
		}
		t.Logf("%s %.3f ms", op, float64(time.Since(started))/float64(time.Millisecond))
		return rec
	}
	rec := run("create").(vm.SnapshotRecord)
	if !rec.Live || rec.VMStateBytes <= 0 {
		t.Fatal(rec)
	}
	t.Logf("VM state %d bytes", rec.VMStateBytes)
	if _, err := LiveSnapshot(ctx, endpoint, "snapshot.create", "live-1"); err == nil {
		t.Fatal("duplicate accepted")
	}
	guest('B', 'B')
	guest('?', 'B')
	list := run("list").([]vm.SnapshotRecord)
	if len(list) != 1 || list[0] != rec {
		t.Fatal(list)
	}
	run("restore")
	if _, err := screen.call(ctx, "query-status", nil); err != nil {
		t.Fatal("lost display QMP after loadvm", err)
	}
	guest('?', 'A')
	run("delete")
	if list := run("list").([]vm.SnapshotRecord); len(list) != 0 {
		t.Fatal(list)
	}
	state, err := QueryState(ctx, endpoint)
	if err != nil || !state.Running {
		t.Fatal(state, err)
	}
	one, _ := vm.WarmTag("1")
	two, _ := vm.WarmTag("2")
	for _, slot := range []struct {
		tag   string
		value byte
	}{{one, 'C'}, {two, 'D'}} {
		guest(slot.value, slot.value)
		if _, err := LiveSnapshot(ctx, endpoint, "snapshot.create", slot.tag); err != nil {
			t.Fatal(err)
		}
	}
	guest('E', 'E')
	// Some QEMU versions tear down the monitor before sending the quit reply.
	// Require a clean exit and a verified disk-backed restart in either case.
	quitErr := Quit(ctx, endpoint)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("QEMU exit: %v (quit: %v)", err, quitErr)
	}
	if quitErr != nil {
		t.Logf("QEMU exited 0; monitor closed during quit: %v", quitErr)
	}
	checkDisk := func() {
		t.Helper()
		if out, err := exec.CommandContext(ctx, img, "check", disk).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	checkDisk()
	start := time.Now()
	cmd = exec.CommandContext(ctx, qemu, append(args, "-loadvm", one)...)
	if err := ConfigureDisplayMonitor(cmd, displayEndpoint); err != nil {
		t.Fatal(err)
	}
	if in, err = cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if out, err = cmd.StdoutPipe(); err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = &log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader.Reset(out)
	guest('?', 'C')
	t.Logf("warm process start to guest response %.3f ms", float64(time.Since(start))/float64(time.Millisecond))
	screen = subscribe()
	start = time.Now()
	if _, err := LiveSnapshot(ctx, endpoint, "snapshot.restore", two); err != nil {
		t.Fatal(err)
	}
	guest('?', 'D')
	t.Logf("warm slot switch to guest response %.3f ms", float64(time.Since(start))/float64(time.Millisecond))
	if _, err := screen.call(ctx, "query-status", nil); err != nil {
		t.Fatal("lost warm display QMP", err)
	}
	quitErr = Quit(ctx, endpoint)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("warm QEMU exit: %v (quit: %v)", err, quitErr)
	}
	checkDisk()
}
