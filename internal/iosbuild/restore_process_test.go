package iosbuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Re-execute this test binary as a native helper on every supported host.
func TestMain(m *testing.M) {
	if mode := os.Getenv("SINAPIS_APFS_TEST_MODE"); mode != "" {
		apfsTestProcess(mode)
		os.Exit(0)
	}
	if mode := os.Getenv("SINAPIS_RESTORE_TEST_MODE"); mode != "" {
		restoreTestProcess(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func restoreTestProcess(mode string) {
	switch mode {
	case "split":
		fmt.Fprint(os.Stdout, "SINAPIS_PROGRESS 2 ")
		fmt.Fprintln(os.Stderr, "independent diagnostic")
		fmt.Fprint(os.Stdout, "0.5\r\nfinal diagnostic")
	case "malformed":
		fmt.Fprintln(os.Stdout, os.Getenv("SINAPIS_RESTORE_TEST_PROGRESS"))
		time.Sleep(30 * time.Second)
	case "long":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 128<<10))
		time.Sleep(30 * time.Second)
	case "hold":
		time.Sleep(30 * time.Second)
	case "inherited-exit", "inherited-cancel":
		self, err := os.Executable()
		if err != nil {
			os.Exit(90)
		}
		child := exec.Command(self)
		child.Env = append(os.Environ(), "SINAPIS_RESTORE_TEST_MODE=hold")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(91)
		}
		for i, arg := range os.Args {
			if arg == "--cache-dir" && i+1 < len(os.Args) {
				if err := os.WriteFile(filepath.Join(os.Args[i+1], "descendant.pid"), []byte(strconv.Itoa(child.Process.Pid)), 0600); err != nil {
					_ = child.Process.Kill()
					os.Exit(92)
				}
			}
		}
		if mode == "inherited-cancel" {
			time.Sleep(30 * time.Second)
		}
	default:
		os.Exit(93)
	}
}

func restoreProcessOptions(t *testing.T) RestoreOptions {
	t.Helper()
	root := t.TempDir()
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "BuildManifest.plist"), []byte("authored test manifest"), 0600); err != nil {
		t.Fatal(err)
	}
	return RestoreOptions{Helper: helper, RestoreDir: root, CacheDir: filepath.Join(root, "cache"), ECID: 1, VUSB: "127.0.0.1:1", USBMux: "127.0.0.1:2"}
}

func TestRestoreKeepsOutputStreamsSeparate(t *testing.T) {
	t.Setenv("SINAPIS_RESTORE_TEST_MODE", "split")
	var events []RestoreProgress
	if err := RunRestore(context.Background(), restoreProcessOptions(t), func(p RestoreProgress) { events = append(events, p) }); err != nil {
		t.Fatal(err)
	}
	want := map[RestoreProgress]bool{
		{Step: 2, Fraction: .5}:         true,
		{Log: "independent diagnostic"}: true,
		{Log: "final diagnostic"}:       true,
	}
	for _, event := range events {
		if !want[event] {
			t.Fatalf("unexpected or duplicate event: %+v", event)
		}
		delete(want, event)
	}
	if len(want) != 0 {
		t.Fatalf("missing events: %+v", want)
	}
}

func TestRestoreRejectsInvalidOutputAndReapsHelper(t *testing.T) {
	for _, test := range []struct{ name, mode, line, want string }{
		{"fields", "malformed", "SINAPIS_PROGRESS 1", "malformed restore progress"},
		{"negative step", "malformed", "SINAPIS_PROGRESS -1 0.5", "invalid restore progress"},
		{"nan", "malformed", "SINAPIS_PROGRESS 1 NaN", "invalid restore progress"},
		{"infinity", "malformed", "SINAPIS_PROGRESS 1 +Inf", "invalid restore progress"},
		{"fraction", "malformed", "SINAPIS_PROGRESS 1 1.1", "invalid restore progress"},
		{"long line", "long", "", "exceeds 64 KiB"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("SINAPIS_RESTORE_TEST_MODE", test.mode)
			t.Setenv("SINAPIS_RESTORE_TEST_PROGRESS", test.line)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := RunRestore(ctx, restoreProcessOptions(t), nil)
			if err == nil || !strings.Contains(err.Error(), test.want) || ctx.Err() != nil {
				t.Fatalf("output error = %v, context = %v", err, ctx.Err())
			}
		})
	}
}

func TestRestoreBoundsInheritedPipeShutdown(t *testing.T) {
	for _, mode := range []string{"inherited-exit", "inherited-cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SINAPIS_RESTORE_TEST_MODE", mode)
			o := restoreProcessOptions(t)
			pidPath := filepath.Join(o.CacheDir, "descendant.pid")
			t.Cleanup(func() {
				if data, err := os.ReadFile(pidPath); err == nil {
					if pid, err := strconv.Atoi(string(data)); err == nil {
						if p, err := os.FindProcess(pid); err == nil {
							_ = p.Kill()
							_ = p.Release()
						}
					}
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- RunRestore(ctx, o, nil) }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(pidPath); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("helper failed to start its descendant")
				}
				time.Sleep(10 * time.Millisecond)
			}
			want := exec.ErrWaitDelay
			if mode == "inherited-cancel" {
				cancel()
				want = context.Canceled
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("restore error = %v, want %v", err, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("restore remained blocked by an inherited output pipe")
			}
		})
	}
}
