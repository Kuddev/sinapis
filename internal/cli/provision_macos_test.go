package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/nativemacos"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestMacProvisionDaemon(t *testing.T) {
	rt := t.TempDir()
	dir := filepath.Join(t.TempDir(), "mac")
	archive := filepath.Join(t.TempDir(), "mac.ipsw")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("BuildManifest.plist")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(w, `<plist><dict><key>ProductVersion</key><string>26.6.2</string>
	<key>ProductBuildVersion</key><string>25G83</string>
	<key>SupportedProductTypes</key><array><string>VirtualMac2,1</string></array>
	<key>BuildIdentities</key><array><dict><key>Info</key><dict>
	<key>DeviceClass</key><string>vma2macosap</string></dict></dict></array></dict></plist>`)
	if err := errors.Join(err, z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if err := sparse.Create(filepath.Join(rt, vm.ARM64EFIFirmware), vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		filepath.Join(rt, "manifest.json"): `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg"}}`,
		engine.NativeExecutable(rt):        "fixture",
	} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	root, _ := startDiskDaemon(t, t.TempDir(), t.TempDir())
	tasks := provision.Store{Root: filepath.Join(root, "tasks")}
	run := func(extra ...string) []byte {
		t.Helper()
		args := []string{"vm", "provision", "--system", "macos-arm64", "--no-start", "--data-dir", root, "--runtime", rt, "--ipsw", archive, "--directory", dir, "--version", "26.6.2", "--cid", "61"}
		var out bytes.Buffer
		if err := Run(t.Context(), append(args, extra...), &out, io.Discard); err != nil {
			t.Fatal(err, out.String())
		}
		return out.Bytes()
	}
	var p nativemacos.Plan
	if err := json.Unmarshal(run("--dry-run"), &p); err != nil || p.CPU != engine.ARM64Generic || p.Installed || p.Spec.Build != "25G83" || p.Spec.Model != "VirtualMac2,1" {
		t.Fatal(p, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if list, err := tasks.List(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	var ack struct {
		Task preparationResult `json:"task"`
	}
	if err := json.Unmarshal(run("--wait", "30s"), &ack); err != nil {
		t.Fatal(err)
	}
	r, err := tasks.Read(ack.Task.ID)
	if err != nil || r.Task.State != "completed" || r.Task.DeviceID != ack.Task.DeviceID || !vm.ValidID(r.Task.DeviceID) || len(r.Task.Steps) != 2 {
		t.Fatal(r, ack, err)
	}
	spec, err := (vm.Library{Root: root}).Read(r.Task.DeviceID)
	if err != nil || spec.NativeGuestID() != vm.MacOSARM64 || spec.Build != "25G83" || spec.CID != 61 || spec.Model != "VirtualMac2,1" {
		t.Fatal(spec, err)
	}
	if err := engine.Validate(spec); err != nil {
		t.Fatal(err)
	}
}

func TestMacRecipeOnly(t *testing.T) {
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"vm", "provision", "--system", "macos-arm64", "--dry-run"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var d provision.Definition
	if err := json.Unmarshal(out.Bytes(), &d); err != nil || d.ID != "builtin-macos-arm64" {
		t.Fatal(d, err)
	}
	for _, flags := range [][]string{{"--dry-run"}, {"--system", "macos-arm64", "--template", "ios"}, {"--system", "macos-arm64", "--dry-run", "--wait", "10s"}, {"--system", "macos"}} {
		if err := Run(t.Context(), append([]string{"vm", "provision"}, flags...), io.Discard, io.Discard); err == nil {
			t.Fatal(flags)
		}
	}
}

func TestMacOfflineDaemon(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	rt := t.TempDir()
	dir := filepath.Join(t.TempDir(), "mac")
	path := filepath.Join(t.TempDir(), "inputs.json")
	in := nativemacos.BundleInputs{Schema: 1, Build: "25G83", IPSW: filepath.Join(t.TempDir(), "local.ipsw"), CacheDir: t.TempDir(), SharedBaseDir: t.TempDir()}
	data, _ := json.Marshal(in)
	for file, body := range map[string]string{path: string(data), engine.NativeExecutable(rt): "fixture", filepath.Join(rt, "manifest.json"): `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg","graphics":true,"frames_shm":true}}`} {
		if err := os.WriteFile(file, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	base := filepath.Join(in.SharedBaseDir, "Disk.img")
	if err := sparse.Create(base, 64<<30); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0400); err != nil {
		t.Fatal(err)
	}
	if err := sparse.Create(filepath.Join(rt, vm.ARM64EFIFirmware), vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(in.IPSW)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	manifest := `<plist><dict><key>ProductVersion</key><string>26.6.2</string><key>ProductBuildVersion</key><string>25G83</string>
 <key>SupportedProductTypes</key><array><string>VirtualMac2,1</string></array><key>BuildIdentities</key><array><dict><key>Info</key><dict>
 <key>DeviceClass</key><string>vma2macosap</string><key>RestoreBehavior</key><string>Erase</string></dict><key>Manifest</key><dict>`
	for _, name := range []string{"OS", "DeviceTree", "KernelCache", "BaseSystem", "RestoreRamDisk"} {
		manifest += "<key>" + name + "</key><dict><key>Info</key><dict><key>Path</key><string>" + name + ".dmg</string></dict></dict>"
		w, e := z.Create(name + ".dmg")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = io.WriteString(w, name); e != nil {
			t.Fatal(e)
		}
	}
	w, err := z.Create("BuildManifest.plist")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(w, manifest+"</dict></dict></array></dict></plist>")
	if err = errors.Join(err, z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	root, _ := startDiskDaemon(t, t.TempDir(), t.TempDir())
	run := func(extra ...string) []byte {
		t.Helper()
		flags := []string{"vm", "provision", "--system", "macos-arm64", "--no-start", "--data-dir", root, "--runtime", rt, "--inputs", path, "--directory", dir, "--version", "26.6.2", "--cid", "62", "--memory-gib", "2"}
		var out bytes.Buffer
		if err := Run(t.Context(), append(flags, extra...), &out, io.Discard); err != nil {
			t.Fatal(err, out.String())
		}
		return out.Bytes()
	}
	var plan nativemacos.Plan
	if err = json.Unmarshal(run("--dry-run"), &plan); err != nil || plan.Offline == nil || plan.Offline.PrivateDiskBytes != 256<<10 || plan.Installed {
		t.Fatal(plan, err)
	}
	var result struct {
		Task preparationResult `json:"task"`
	}
	if err = json.Unmarshal(run("--wait", "30s"), &result); err != nil {
		t.Fatal(err)
	}
	s, err := (vm.Library{Root: root}).Read(result.Task.DeviceID)
	if err != nil || s.CID != 62 || s.NativeGuestID() != vm.MacOSARM64 {
		t.Fatal(s, err)
	}
	for _, name := range []string{"sinapis-boot.json", vm.ARM64EFIVars, "Disk.qcow2"} {
		if err = vm.CheckPrivateDisk(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if qemu := os.Getenv("SINAPIS_TEST_QEMU"); qemu != "" {
		// Exercise actual storage and pflash realization without executing synthetic CODE.
		native, err := engine.NativeCommand(s, engine.NativeOptions{Headless: true, TBSizeMB: 128})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, qemu, append(native.Args[1:], "-S", "-qmp", "stdio")...)
		cmd.Dir, cmd.Env = dir, native.Env
		cmd.Stdin = strings.NewReader(`{"execute":"qmp_capabilities"}
{"execute":"query-status"}
{"execute":"query-block"}
{"execute":"quit"}
`)
		out, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("prelaunch")) || !bytes.Contains(out, []byte("Disk.qcow2")) || !bytes.Contains(out, []byte(vm.ARM64EFIVars)) {
			t.Fatal(err, string(out))
		}
		t.Log("QMP prelaunch, private VARS and qcow2 confirmed")
	}
}
