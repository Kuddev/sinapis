package iosbuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FirmwareOptions selects a prepared VM tree for the pinned native patcher.
// Go prepares the IPSWs and hybrid manifest before invoking this operation.
type FirmwareOptions struct {
	Helper, VMDirectory, RecordsPath, Preset string
}

// FirmwareProgress carries the patcher's actual output. The patcher does not
// expose a percentage protocol, so callers must not infer one from log lines.
type FirmwareProgress struct{ Log string }

func FirmwareCommand(ctx context.Context, o FirmwareOptions) (*exec.Cmd, error) {
	for _, p := range []string{o.Helper, o.VMDirectory} {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n") {
			return nil, errors.New("firmware paths must be absolute")
		}
	}
	if info, err := os.Stat(o.Helper); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("native firmware helper unavailable")
	}
	entries, err := os.ReadDir(o.VMDirectory)
	if err != nil {
		return nil, fmt.Errorf("firmware VM directory: %w", err)
	}
	var restore string
	for _, entry := range entries {
		if !strings.Contains(entry.Name(), "Restore") {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, errors.New("firmware Restore directory must not be a symlink")
		}
		if !entry.IsDir() {
			continue
		}
		if restore != "" {
			return nil, errors.New("firmware requires exactly one prepared Restore directory")
		}
		restore = filepath.Join(o.VMDirectory, entry.Name())
	}
	if restore == "" {
		return nil, errors.New("prepared Restore directory unavailable")
	}
	if info, err := os.Lstat(filepath.Join(restore, "BuildManifest.plist")); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("prepared BuildManifest.plist unavailable")
	}
	if o.Preset != "" && o.Preset != "standard" {
		return nil, errors.New("native iOS firmware requires the standard preset")
	}
	args := []string{"patch-firmware", "--vm-directory", o.VMDirectory, "--preset", "standard"}
	if o.RecordsPath != "" {
		if !filepath.IsAbs(o.RecordsPath) || strings.ContainsAny(o.RecordsPath, "\x00\r\n") {
			return nil, errors.New("firmware records path must be absolute")
		}
		if _, err := os.Lstat(o.RecordsPath); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("firmware records path must be new")
		}
		if info, err := os.Stat(filepath.Dir(o.RecordsPath)); err != nil || !info.IsDir() {
			return nil, errors.New("firmware records parent unavailable")
		}
		args = append(args, "--records-out", o.RecordsPath)
	}
	cmd := exec.CommandContext(ctx, o.Helper, args...)
	hideProcessWindow(cmd)
	cmd.Dir = o.VMDirectory
	// Bound output-pipe shutdown if a helper descendant retains a descriptor.
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// RunFirmware drains stdout and stderr while the patcher runs. A successful
// return establishes patcher completion; restore and guest readiness are later
// operations owned by the VM lifecycle.
func RunFirmware(ctx context.Context, o FirmwareOptions, emit func(FirmwareProgress)) error {
	return runFirmwareProcess(ctx, func(ctx context.Context) (*exec.Cmd, error) { return FirmwareCommand(ctx, o) }, emit)
}

func runFirmwareProcess(ctx context.Context, command func(context.Context) (*exec.Cmd, error), emit func(FirmwareProgress)) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := command(child)
	if err != nil {
		return err
	}
	var emitMu sync.Mutex
	serialEmit := func(p FirmwareProgress) {
		if emit != nil {
			emitMu.Lock()
			defer emitMu.Unlock()
			emit(p)
		}
	}
	stdout := &firmwareOutput{emit: serialEmit, cancel: cancel}
	stderr := &firmwareOutput{emit: serialEmit, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	if stdout.err != nil || stderr.err != nil {
		return errors.Join(stdout.err, stderr.err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	stdout.flush()
	stderr.flush()
	if err != nil {
		return fmt.Errorf("native firmware patch: %w", err)
	}
	return nil
}

type firmwareOutput struct {
	mu     sync.Mutex
	line   []byte
	err    error
	emit   func(FirmwareProgress)
	cancel context.CancelFunc
}

func (w *firmwareOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	written := 0
	for len(p) > 0 {
		n := bytes.IndexByte(p, '\n')
		newline := n >= 0
		if !newline {
			n = len(p)
		}
		if len(w.line)+n > 64<<10 {
			w.err = errors.New("native firmware output line exceeds 64 KiB")
			w.cancel()
			return written, w.err
		}
		w.line = append(w.line, p[:n]...)
		written += n
		p = p[n:]
		if newline {
			w.flush()
			p = p[1:]
			written++
		}
	}
	return written, nil
}

func (w *firmwareOutput) flush() {
	if len(w.line) > 0 && w.emit != nil {
		w.emit(FirmwareProgress{Log: strings.TrimSuffix(string(w.line), "\r")})
	}
	w.line = w.line[:0]
}
