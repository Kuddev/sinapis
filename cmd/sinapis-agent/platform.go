package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/guestagent"
)

type commandOutput struct{ bytes.Buffer }

func (b *commandOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-b.Len() {
		return 0, errors.New("system command output too large")
	}
	return b.Buffer.Write(p)
}

func command(ctx context.Context, bin string, args ...string) (string, error) {
	if !filepath.IsAbs(bin) || filepath.Clean(bin) != bin {
		return "", errors.New("invalid system executable")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 250 * time.Millisecond
	var out commandOutput
	// Limit stdout without exposing bytes.Buffer.ReadFrom to io.Copy.
	cmd.Stdout = struct{ io.Writer }{&out}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New(filepath.Base(bin) + " failed")
	}
	return strings.TrimSpace(out.String()), nil
}

// A system LaunchDaemon has no Aqua session. Resolve the active console
// user for each request. LaunchServices must run as that user, never root.
func desktopCommand(ctx context.Context, bin string, args ...string) (string, error) {
	if os.Geteuid() != 0 {
		return command(ctx, bin, args...)
	}
	uid, err := command(ctx, "/usr/bin/stat", "-f", "%u", "/dev/console")
	n, e := strconv.ParseUint(uid, 10, 32)
	if err != nil || e != nil || n < 500 || n >= 1<<31 {
		return "", errors.New("no active desktop")
	}
	prefix := []string{"asuser", uid}
	// screencapture writes only into the daemon's private temporary directory.
	if bin != "/usr/sbin/screencapture" {
		prefix = append(prefix, "/usr/bin/sudo", "-n", "-H", "-u", "#"+uid, "--")
	}
	return command(ctx, "/bin/launchctl", append(append(prefix, bin), args...)...)
}

func platform(shutdown bool) (guestagent.Server, error) {
	var s guestagent.Server
	switch runtime.GOOS {
	case "linux":
		s.OS = "linux"
		s.Hooks.Version = func(ctx context.Context) (guest.SystemVersion, error) {
			v, err := command(ctx, "/usr/bin/uname", "-r")
			return guest.SystemVersion{Version: v}, err
		}
	case "darwin":
		s.OS = "macos"
		s.Hooks.Version = func(ctx context.Context) (guest.SystemVersion, error) {
			v, err := command(ctx, "/usr/bin/sw_vers", "-productVersion")
			if err != nil {
				return guest.SystemVersion{}, err
			}
			b, err := command(ctx, "/usr/bin/sw_vers", "-buildVersion")
			return guest.SystemVersion{Version: v, Build: b}, err
		}
		s.Hooks.Resolution = resolution
		s.Hooks.Screenshot = capture
		s.Hooks.Launch = launch
	default:
		return s, errors.New("supported guest systems are macOS and Linux")
	}
	if shutdown {
		s.Hooks.Shutdown = func(ctx context.Context) error { _, err := command(ctx, "/sbin/shutdown", "-h", "now"); return err }
	}
	return s, nil
}

func resolution(ctx context.Context) (guest.Resolution, error) {
	const script = `ObjC.import('AppKit'); const screen=$.NSScreen.screens.firstObject; const p=screen.convertRectToBacking(screen.frame).size; JSON.stringify({width:p.width,height:p.height,pixels_per_point:screen.backingScaleFactor})`
	data, err := desktopCommand(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script)
	if err != nil {
		return guest.Resolution{}, err
	}
	var r guest.Resolution
	if json.Unmarshal([]byte(data), &r) != nil || r.Width <= 0 || r.Height <= 0 {
		return r, errors.New("no active desktop")
	}
	return r, nil
}

func launch(ctx context.Context, id string) (int64, error) {
	if !guestagent.ValidAppID(id) {
		return 0, errors.New("invalid bundle identifier")
	}
	if _, err := desktopCommand(ctx, "/usr/bin/open", "-b", id); err != nil {
		return 0, err
	}
	// The identifier is an argv element. Only the fixed script is evaluated.
	const script = `ObjC.import('AppKit'); function run(argv){ const apps=$.NSRunningApplication.runningApplicationsWithBundleIdentifier(argv[0]); return apps.count ? apps.firstObject.processIdentifier : 0 }`
	for range 8 {
		value, err := desktopCommand(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, id)
		if err != nil {
			return 0, err
		}
		if pid, err := strconv.ParseInt(value, 10, 64); err == nil && pid > 0 {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return 0, errors.New("LaunchServices did not report a process")
}

func capture(ctx context.Context, limit int) (guest.Screenshot, error) {
	var shot guest.Screenshot
	if limit < 1 || limit > 4096 {
		return shot, errors.New("invalid capture size")
	}
	dir, err := os.MkdirTemp("", "sinapis-capture-")
	if err != nil {
		return shot, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "main.jpg")
	if _, err := desktopCommand(ctx, "/usr/sbin/screencapture", "-x", "-D", "1", "-t", "jpg", file); err != nil {
		return shot, err
	}
	if _, err := command(ctx, "/usr/bin/sips", "-Z", strconv.Itoa(limit), file); err != nil {
		return shot, err
	}
	return readCapture(file, limit)
}

func readCapture(file string, limit int) (guest.Screenshot, error) {
	var shot guest.Screenshot
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 32<<20 {
		return shot, errors.New("capture unavailable")
	}
	f, err := os.Open(file)
	if err != nil {
		return shot, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return shot, errors.New("capture changed")
	}
	b, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil || int64(len(b)) != st.Size() {
		return shot, errors.New("incomplete capture")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || max(cfg.Width, cfg.Height) > limit {
		return shot, errors.New("invalid captured image")
	}
	return guest.Screenshot{Width: cfg.Width, Height: cfg.Height, Bytes: len(b), Data: b, MIMEType: "image/jpeg"}, nil
}
