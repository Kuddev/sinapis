//go:build linux || darwin

package framebus

import (
	"bufio"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestNativeProducerAndZeroCopyReaderAcrossProcesses(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("native C compiler unavailable")
	}
	binary := filepath.Join(t.TempDir(), "producer")
	build := exec.Command(cc, "-std=c11", "-Wall", "-Wextra", "-Werror", "-I../../engine/include", "../../engine/framebus/probe.c", "-o", binary)
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("C frame ABI build: %v\n%s", err, data)
	}
	for _, mode := range []string{"default", "two-textures"} {
		t.Run(mode, func(t *testing.T) {
			path, b := mapping(t)
			cmd := exec.Command(binary, path)
			if mode == "two-textures" {
				cmd.Args = append(cmd.Args, "--two-textures")
			}
			runProducer(t, cmd, b, mode == "two-textures")
		})
	}
}
func runProducer(t *testing.T, cmd *exec.Cmd, b *Buffer, lowMemory bool) {
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Process.Kill(); cmd.Wait() })
	scan := bufio.NewScanner(out)
	produce := func(value uint64) uint64 {
		t.Helper()
		fmt.Fprintln(in, value)
		if !scan.Scan() {
			t.Fatal("producer exited", scan.Err())
		}
		seq, err := strconv.ParseUint(scan.Text(), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	if seq := produce(17); seq != 0 {
		t.Fatal("producer worked without a subscriber")
	}
	b.SetSubscribers(1)
	if seq := produce(21); seq != 1 {
		t.Fatal(seq)
	}
	first, err := b.Acquire(0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Pixels[0] != 21 || first.Sequence != 1 || first.TimestampNS != 21000 || len(first.Dirty) != 1 {
		t.Fatal("frame ABI mismatch", first)
	}
	if seq := produce(22); seq != 2 {
		t.Fatal(seq)
	}
	second, err := b.Acquire(first.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	if seq := produce(23); seq != 3 {
		t.Fatal(seq)
	}
	third, err := b.Acquire(second.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	if lowMemory && (first.slot >= 2 || second.slot >= 2 || third.slot != 2) {
		t.Fatal("unexpected CPU spill order", first.slot, second.slot, third.slot)
	}
	if seq := produce(24); seq != 3 {
		t.Fatal("overwrote pinned frame")
	}
	if first.Pixels[0] != 21 || second.Pixels[0] != 22 || third.Pixels[0] != 23 {
		t.Fatal("reader lease was torn")
	}
	// A remote descriptor can name seq 1 even after seq 3 was published.
	// Its client pin must remain valid after the server returns its own pin.
	client, err := b.AcquireSequence(first.Sequence)
	if err != nil {
		t.Fatal(err)
	}
	if client.Sequence != 1 || &client.Pixels[0] != &first.Pixels[0] {
		t.Fatal("descriptor reader substituted or copied a newer frame")
	}
	if err = b.Close(); !errors.Is(err, ErrBusy) {
		t.Fatal("unmapped pinned frames", err)
	}
	first.Release()
	if seq := produce(24); seq != 3 || client.Pixels[0] != 21 {
		t.Fatal("producer overwrote the client's retained sequence")
	}
	client.Release()
	if seq := produce(25); seq != 4 {
		t.Fatal("released slot not reusable", seq)
	}
	if frame, err := b.AcquireSequence(1); !errors.Is(err, ErrNoFrame) || frame != nil {
		t.Fatal("missing sequence substituted the newest slot", err)
	}
	second.Release()
	third.Release()
	if lowMemory {
		for i := uint64(5); i <= 36; i++ {
			if seq := produce(i); seq != i {
				t.Fatal(seq, i)
			}
			frame, err := b.Acquire(i - 1)
			if err != nil || frame.slot >= 2 || frame.Pixels[0] != byte(i) {
				t.Fatal("did not return to two-texture rotation", frame, err)
			}
			frame.Release()
		}
	}
	b.SetSubscribers(0)
	if seq := produce(26); (!lowMemory && seq != 4) || (lowMemory && seq != 36) {
		t.Fatal("unsubscribed producer advanced")
	}
	in.Close()
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
