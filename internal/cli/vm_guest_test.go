package cli

import (
	"io"
	"strings"
	"testing"
)

func TestResumeUnlockOnlyTargetsRegisteredPausedVM(t *testing.T) {
	root, id := startDiskDaemon(t, t.TempDir(), t.TempDir())
	for _, args := range [][]string{
		{"vm", "resume", "--unlock", "--data-dir", root, "--no-start", id},
		{"--json", "vm", "resume", "--unlock", "--data-dir", root, "--no-start", id},
	} {
		err := Run(t.Context(), args, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "没有可暂停或继续的活动设备") {
			t.Fatalf("resume did not reach daemon: %v", err)
		}
	}
	for _, args := range []string{"start --unlock", "pause --unlock", "resume --unlock --endpoint http://127.0.0.1:9999", "resume --unlock --cid 4", "resume --unlock --force"} {
		if err := runVM(t.Context(), append(strings.Fields(args), "--no-start", id), io.Discard, io.Discard); err == nil || strings.Contains(err.Error(), "没有可暂停") {
			t.Fatalf("accepted invalid flags: %s: %v", args, err)
		}
	}
}

func TestVMGuestNativeRouting(t *testing.T) {
	root, id := startDiskDaemon(t, t.TempDir(), t.TempDir())
	for _, tc := range []struct{ cmd, extra, want string }{
		{"health", "", "native VM is not running"},
		{"version", "", "客体尚未就绪"},
		{"resolution", "", "客体尚未就绪"},
		{"launch", "org.test", "客体尚未就绪"},
		{"upload", "local guest", "客体尚未就绪"},
		{"download", "guest local", "客体尚未就绪"},
		{"screenshot", "local", "客体尚未就绪"},
		{"shutdown", "", "未发送信号"},
	} {
		args := append([]string{"vm", "guest", tc.cmd, "--data-dir", root, "--no-start", id}, strings.Fields(tc.extra)...)
		err := Run(t.Context(), args, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.cmd, err)
		}
	}
	for _, args := range []string{"launch vm", "upload vm file", "health --endpoint http://127.0.0.1:1339 vm", "download vm", "screenshot --max-dimension 4097 vm out", "version --timeout 0s vm"} {
		if err := runVMGuest(t.Context(), strings.Fields(args), io.Discard, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}
