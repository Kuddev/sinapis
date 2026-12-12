package engine

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	l.Close()
	cmd := exec.CommandContext(ctx, qemu, "-machine", "virt", "-cpu", "cortex-a57", "-accel", "tcg",
		"-m", "64M", "-display", "none", "-serial", "stdio", "-monitor", "none", "-nic", "none",
		"-kernel", kernel, "-drive", "if=none,id=root,format=qcow2,file="+disk,
		"-qmp", "tcp:"+addr+",server=on,wait=off")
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
		cmd.Process.Kill()
		cmd.Wait()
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
	guest('?', 'A')
	run("delete")
	if list := run("list").([]vm.SnapshotRecord); len(list) != 0 {
		t.Fatal(list)
	}
	state, err := QueryState(ctx, endpoint)
	if err != nil || !state.Running {
		t.Fatal(state, err)
	}
}
