package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

// Exercise the interval after process creation but before job binding. Closing
// both supervisor handles must leave the running child as the sole owner.
func TestEngineOwnsBundleBeforeJobBinding(t *testing.T) {
	if os.Getenv("SINAPIS_TEST_OWNED_CHILD") == "1" {
		if _, err := os.Stdout.Write([]byte{1}); err != nil {
			os.Exit(11)
		}
		if _, err := io.ReadFull(os.Stdin, make([]byte, 1)); err != nil {
			os.Exit(12)
		}
		return
	}
	root := t.TempDir()
	paths := []string{filepath.Join(root, ".sinapis-owner.lock"), filepath.Join(root, ".lock")}
	var locks []*filelock.Lock
	for _, path := range paths {
		lock, err := filelock.AcquireForEngine(path)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		locks = append(locks, lock)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestEngineOwnsBundleBeforeJobBinding$")
	cmd.Env = append(os.Environ(), "SINAPIS_TEST_OWNED_CHILD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	release, err := restrictEngine(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := startOwned(cmd, locks...); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	for _, lock := range locks {
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var ready [1]byte
	if _, err := io.ReadFull(out, ready[:]); err != nil || ready[0] != 1 {
		t.Fatal("child startup failed", err)
	}
	for _, path := range paths {
		for _, acquire := range []func(string) (*filelock.Lock, error){filelock.Acquire, filelock.AcquireForEngine} {
			other, err := acquire(path)
			other.Close()
			if !errors.Is(err, filelock.ErrBusy) {
				t.Fatal("second owner not excluded", path, err)
			}
		}
	}
	if _, err := in.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		lock, err := filelock.Acquire(path)
		if err != nil {
			t.Fatal("ownership leaked after engine exit", err)
		}
		lock.Close()
	}
}
