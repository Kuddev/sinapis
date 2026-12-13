package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the native consumer of the desktop option with generated QAPI
// headers. No VM or installed runtime is needed, and the build is read-only.
func TestVirtioScanoutProbe(t *testing.T) {
	src, headers := os.Getenv("SINAPIS_TEST_QEMU_SOURCE"), os.Getenv("SINAPIS_TEST_QEMU_HEADERS")
	if src == "" || headers == "" || runtime.GOOS != "linux" {
		t.Skip("requires configured QEMU source and generated headers")
	}
	arch := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
	flags, err := exec.CommandContext(t.Context(), "pkg-config", "--cflags", "--libs", "glib-2.0", "pixman-1").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "display-probe")
	// prepare.py normally installs this header in the QEMU source tree.
	header, err := os.ReadFile("../../engine/include/sinapis_frames.h")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ui", "sinapis_frames.h"), header, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-o", out, "-std=gnu11", "-D_GNU_SOURCE", "-DCONFIG_SOFTMMU", "-Wall", "-Werror", "-O1", "-I" + dir, "-I../../engine/qemu/include", "-I" + headers, "-I" + src, "-I" + src + "/include", "-I" + src + "/host/include/" + arch, "-I" + src + "/host/include/generic", "../../engine/framebus/display_probe.c", "../../engine/qemu/ui/sinapis-display.c"}
	if log, err := exec.CommandContext(t.Context(), "cc", append(args, strings.Fields(string(flags))...)...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %s", err, log)
	}
	cmd := exec.CommandContext(t.Context(), out)
	cmd.Env = append(os.Environ(), "SINAPIS_VIRTIO_SCANOUT=0")
	log, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(log), "VirtIO console scanout:") {
		t.Fatalf("requires pixman-enabled publisher: %v %s", err, log)
	}
	t.Log(string(log))
}
