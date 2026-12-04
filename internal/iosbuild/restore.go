package iosbuild

import (
	"bufio"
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
	return exec.CommandContext(ctx, o.Helper, args...), nil
}

// RunRestore captures both streams without a shell. Progress is accepted only
// from the helper's explicit protocol; success requires an exit status of zero.
func RunRestore(ctx context.Context, o RestoreOptions, emit func(RestoreProgress)) error {
	cmd, err := RestoreCommand(ctx, o)
	if err != nil {
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return err
	}
	defer read.Close()
	defer write.Close()
	cmd.Stdout, cmd.Stderr = write, write
	if err = cmd.Start(); err != nil {
		return err
	}
	write.Close()
	scanner := bufio.NewScanner(read)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "SINAPIS_PROGRESS ") {
			fields := strings.Fields(line)
			if len(fields) != 3 {
				cmd.Process.Kill()
				cmd.Wait()
				return errors.New("malformed restore progress")
			}
			step, e1 := strconv.Atoi(fields[1])
			fraction, e2 := strconv.ParseFloat(fields[2], 64)
			if e1 != nil || e2 != nil || step < 0 || math.IsNaN(fraction) || math.IsInf(fraction, 0) || fraction < 0 || fraction > 1 {
				cmd.Process.Kill()
				cmd.Wait()
				return errors.New("invalid restore progress")
			}
			if emit != nil {
				emit(RestoreProgress{Step: step, Fraction: fraction})
			}
		} else if emit != nil {
			emit(RestoreProgress{Log: line})
		}
	}
	if err = scanner.Err(); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return fmt.Errorf("restore output: %w", err)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
