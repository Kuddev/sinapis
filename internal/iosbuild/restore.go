package iosbuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type RestoreOptions struct {
	Helper, RestoreDir, CacheDir, Ticket string
	ECID                                 uint64
	VUSB, USBMux                         string
	SHSHOnly                             bool
	BootRamdisk                          bool
}
type RestoreProgress struct {
	Step     int
	Fraction float64
	Log      string
}

func localRestoreEndpoint(value string) bool {
	host, port, err := net.SplitHostPort(value)
	if err != nil || host != "127.0.0.1" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}
func RestoreCommand(ctx context.Context, o RestoreOptions) (*exec.Cmd, error) {
	if o.SHSHOnly && o.BootRamdisk {
		return nil, errors.New("ticket fetching and ramdisk boot are separate operations")
	}
	if o.ECID == 0 || !localRestoreEndpoint(o.VUSB) || !localRestoreEndpoint(o.USBMux) {
		return nil, errors.New("restore requires explicit local transports and ECID")
	}
	for _, path := range []string{o.Helper, o.RestoreDir, o.CacheDir} {
		if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
			return nil, errors.New("restore paths must be absolute")
		}
	}
	helper, err := os.Stat(o.Helper)
	if err != nil || !helper.Mode().IsRegular() {
		return nil, errors.New("native restore helper unavailable")
	}
	manifest, err := os.Stat(filepath.Join(o.RestoreDir, "BuildManifest.plist"))
	if err != nil || !manifest.Mode().IsRegular() {
		return nil, errors.New("prepared BuildManifest.plist unavailable")
	}
	if err = os.MkdirAll(o.CacheDir, 0700); err != nil {
		return nil, err
	}
	args := []string{"--restore-dir", o.RestoreDir, "--cache-dir", o.CacheDir, "--ecid", strconv.FormatUint(o.ECID, 16), "--vusb", o.VUSB, "--usbmux", o.USBMux}
	if o.Ticket != "" {
		if !filepath.IsAbs(o.Ticket) || strings.ContainsAny(o.Ticket, "\x00\r\n") {
			return nil, errors.New("restore ticket path must be absolute")
		}
		args = append(args, "--ticket", o.Ticket)
	}
	if o.SHSHOnly {
		args = append(args, "--shsh-only")
	}
	if o.BootRamdisk {
		args = append(args, "--boot-ramdisk")
	}
	cmd := exec.CommandContext(ctx, o.Helper, args...)
	hideProcessWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// RunRestore captures both streams without a shell. Progress is accepted only
// from the helper's explicit protocol; success requires an exit status of zero.
func RunRestore(ctx context.Context, o RestoreOptions, emit func(RestoreProgress)) error {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := RestoreCommand(child, o)
	if err != nil {
		return err
	}
	var emitMu sync.Mutex
	serialEmit := func(p RestoreProgress) {
		if emit != nil {
			emitMu.Lock()
			defer emitMu.Unlock()
			emit(p)
		}
	}
	stdout := &restoreOutput{emit: serialEmit, cancel: cancel}
	stderr := &restoreOutput{emit: serialEmit, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run()
	stdout.flush()
	stderr.flush()
	if outputErr := errors.Join(stdout.err, stderr.err); outputErr != nil {
		return fmt.Errorf("restore output: %w", outputErr)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Each stream retains its own partial line. exec owns the pipes so WaitDelay
// can close them when a helper descendant retains an inherited descriptor.
type restoreOutput struct {
	line   []byte
	err    error
	emit   func(RestoreProgress)
	cancel context.CancelFunc
}

func (w *restoreOutput) Write(p []byte) (int, error) {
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
			w.fail(errors.New("restore output line exceeds 64 KiB"))
			return written, w.err
		}
		w.line = append(w.line, p[:n]...)
		written += n
		p = p[n:]
		if newline {
			w.flush()
			if w.err != nil {
				return written, w.err
			}
			p = p[1:]
			written++
		}
	}
	return written, nil
}

func (w *restoreOutput) fail(err error) {
	w.err = err
	w.cancel()
}

func (w *restoreOutput) flush() {
	if w.err != nil || len(w.line) == 0 {
		return
	}
	line := strings.TrimSuffix(string(w.line), "\r")
	w.line = w.line[:0]
	if strings.HasPrefix(line, "SINAPIS_PROGRESS ") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			w.fail(errors.New("malformed restore progress"))
			return
		}
		step, e1 := strconv.Atoi(fields[1])
		fraction, e2 := strconv.ParseFloat(fields[2], 64)
		if e1 != nil || e2 != nil || step < 0 || math.IsNaN(fraction) || math.IsInf(fraction, 0) || fraction < 0 || fraction > 1 {
			w.fail(errors.New("invalid restore progress"))
			return
		}
		w.emit(RestoreProgress{Step: step, Fraction: fraction})
		return
	}
	w.emit(RestoreProgress{Log: line})
}
