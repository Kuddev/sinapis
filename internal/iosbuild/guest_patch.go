package iosbuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// GuestPatchOptions selects one of the pinned helper's post-restore operations.
type GuestPatchOptions struct {
	Helper, Component, Version, Input, Output, Donor string
}

func GuestPatchCommand(ctx context.Context, o GuestPatchOptions) (*exec.Cmd, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.Version != "26.6.2" {
		return nil, errors.New("native guest preparation requires iOS 26.6.2")
	}
	var args []string
	switch o.Component {
	case "preboot":
		args = []string{"patch-preboot", "--donor", o.Donor}
	case "seputil", "launchd-cache-loader", "mobileactivationd":
		if o.Donor != "" {
			return nil, errors.New("guest executable preparation does not accept a donor")
		}
		args = []string{"patch-guest-executable", "--component", o.Component}
	default:
		return nil, fmt.Errorf("unsupported native guest component %q", o.Component)
	}
	inputs := []string{o.Helper, o.Input}
	if o.Component == "preboot" {
		inputs = append(inputs, o.Donor)
	}
	for _, name := range append(inputs, o.Output) {
		if !filepath.IsAbs(name) || strings.ContainsAny(name, "\x00\r\n") {
			return nil, errors.New("guest preparation paths must be absolute")
		}
	}
	for _, name := range inputs {
		if info, err := os.Stat(name); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("native guest preparation input unavailable: %s", name)
		}
	}
	if _, err := os.Lstat(o.Output); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("guest preparation output must be a new file")
	}
	if info, err := os.Stat(filepath.Dir(o.Output)); err != nil || !info.IsDir() {
		return nil, errors.New("guest preparation output directory unavailable")
	}
	args = append(args, "--target-os", o.Version, "--input", o.Input, "--output", o.Output)
	cmd := exec.CommandContext(ctx, o.Helper, args...)
	hideProcessWindow(cmd)
	cmd.Dir = filepath.Dir(o.Output)
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

func RunGuestPatch(ctx context.Context, o GuestPatchOptions, emit func(FirmwareProgress)) error {
	return runFirmwareProcess(ctx, func(ctx context.Context) (*exec.Cmd, error) { return GuestPatchCommand(ctx, o) }, emit)
}
