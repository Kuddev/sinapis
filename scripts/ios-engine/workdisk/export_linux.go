package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"golang.org/x/sys/unix"
)

func checkLayer(ctx context.Context, id sourceID, layer string) error {
	var info struct {
		Path     string `json:"backing-filename"`
		FullPath string `json:"full-backing-filename"`
		Format   string `json:"backing-filename-format"`
		Bytes    int64  `json:"virtual-size"`
		Dirty    bool   `json:"dirty-flag"`
	}
	data, err := exec.CommandContext(ctx, "qemu-img", "info", "-f", "qcow2", "--output=json", layer).Output()
	if err != nil {
		return fmt.Errorf("inspect work layer: %w", err)
	}
	if json.Unmarshal(data, &info) != nil || info.Path != id.Path || info.FullPath != id.Path ||
		info.Format != "raw" || info.Bytes != id.Bytes || info.Dirty {
		return errors.New("unexpected or dirty work layer")
	}
	return nil
}

func export(ctx context.Context, id sourceID, work string, owner *filelock.Lock, ready func(string) error) error {
	dir := filepath.Join(work, "vm")
	lockPath := filepath.Join(dir, ".sinapis-owner.lock")
	guard, err := filelock.Acquire(lockPath)
	if err != nil {
		return err
	}
	defer func() { guard.Close() }()
	layer := filepath.Join(work, "changes.qcow2")
	if err := checkLayer(ctx, id, layer); err != nil {
		return err
	}
	path := filepath.Join(dir, "Disk.img")
	// Never mount over an existing disk. Only remove our empty mountpoint
	// after the daemon has exited and the original inode is visible again.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	marker, err := f.Stat()
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	defer func() {
		if current, err := os.Lstat(path); err == nil && os.SameFile(marker, current) && current.Size() == 0 {
			os.Remove(path)
		}
	}()

	cmd := exec.Command("qemu-storage-daemon",
		"--blockdev", "driver=file,node-name=base,read-only=on,filename="+id.Path,
		"--blockdev", "driver=raw,node-name=raw,read-only=on,file=base",
		"--blockdev", "driver=file,node-name=leaf,filename="+layer,
		"--blockdev", "driver=qcow2,node-name=active,backing=raw,file=leaf",
		"--export", "type=fuse,id=disk,node-name=active,writable=on,growable=off,allow-other=off,mountpoint="+path)
	cmd.ExtraFiles = []*os.File{owner.File()}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	cmd.Stderr = os.Stderr
	// Linux delivers Pdeathsig when the thread that started the child exits.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		return err
	}
	var waitErr error
	done := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	// Hand ownership to the VM only after the raw view has been checked.
	result := awaitMount(ctx, done, path, marker, id.Bytes)
	if result == nil {
		result = guard.Close()
		if result == nil {
			result = ready(path)
		}
		if result == nil {
			select {
			case <-ctx.Done():
			case <-done:
				result = errors.New("storage daemon exited before shutdown was requested")
			}
		}
		guard, err = waitForOwner(lockPath, done)
		result = errors.Join(result, err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		result = errors.Join(result, err)
	}
	select {
	case <-done:
		result = errors.Join(result, waitErr)
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		<-done
		return errors.Join(result, errors.New("work disk did not shut down cleanly"), waitErr)
	}
	if current, err := os.Lstat(path); err != nil || !os.SameFile(marker, current) {
		return errors.Join(result, errors.New("work disk did not detach"))
	}
	return result
}

func waitForOwner(path string, done <-chan struct{}) (*filelock.Lock, error) {
	lock, err := filelock.Acquire(path)
	if !errors.Is(err, filelock.ErrBusy) {
		return lock, err
	}
	fmt.Fprintln(os.Stderr, "waiting for the working VM to stop before detaching its disk")
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return nil, errors.New("storage daemon exited while the working VM was running")
		case <-tick.C:
			lock, err := filelock.Acquire(path)
			if !errors.Is(err, filelock.ErrBusy) {
				return lock, err
			}
		}
	}
}

func awaitMount(ctx context.Context, done <-chan struct{}, path string, marker os.FileInfo, size int64) error {
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errors.New("storage daemon exited before mounting the work disk")
		case <-deadline.C:
			return errors.New("timed out mounting the work disk")
		case <-tick.C:
			var fs unix.Statfs_t
			if err := unix.Statfs(path, &fs); err != nil || fs.Type != unix.FUSE_SUPER_MAGIC {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil || os.SameFile(marker, info) {
				continue
			}
			if err := engine.CheckRawInstallStorage(filepath.Dir(path), size); err != nil {
				return err
			}
			return ctx.Err()
		}
	}
}
