package nativemacos

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/vm"
)

func bundleFixture(t *testing.T) (vm.Spec, string) {
	t.Helper()
	spec := vm.Spec{
		Name: "测试 Mac", System: "macos", Engine: "sinapis-ios", CID: 42, CPUs: 4,
		Model: "VirtualMac2,1", Version: "26.6.2", Build: "25G83",
		DiskGiB: 64, Directory: filepath.Join(t.TempDir(), "Mac"), Runtime: t.TempDir(),
	}
	code := filepath.Join(spec.Runtime, vm.ARM64EFIFirmware)
	if err := sparse.Create(code, vm.ARM64EFIFlashBytes); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(code, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte("CODE"), vm.ARM64EFIFlashBytes-4)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	return spec, code
}

func TestPrepareRequiresMatchingIPSW(t *testing.T) {
	spec, code := bundleFixture(t)
	ipsw := fixtureIPSW(t, universal, manifestName)
	for _, id := range [][3]string{
		{"Mac14,3", spec.Version, spec.Build},
		{spec.Model, "26.6", spec.Build},
		{spec.Model, spec.Version, "25G84"},
		{"", spec.Version, spec.Build},
	} {
		bad := spec
		bad.Model, bad.Version, bad.Build = id[0], id[1], id[2]
		if err := Prepare(t.Context(), bad, ipsw, code); err == nil {
			t.Fatalf("接受了与清单不匹配的配置 %v", id)
		}
	}
	if files, err := os.ReadDir(filepath.Dir(spec.Directory)); err != nil || len(files) != 0 {
		t.Fatalf("清单核对失败后残留文件 %v %v", files, err)
	}
}

func TestPrepareNativeCommand(t *testing.T) {
	spec, code := bundleFixture(t)
	ipsw := fixtureIPSW(t, universal, manifestName)
	original, err := os.ReadFile(ipsw)
	if err != nil {
		t.Fatal(err)
	}
	const runtimeManifest = `{"schema":1,"capabilities":{"board":"virt","cpu":"generic-arm64","accelerator":"tcg"}}`
	if err := os.WriteFile(filepath.Join(spec.Runtime, "manifest.json"), []byte(runtimeManifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(engine.NativeExecutable(spec.Runtime), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(code)
	if err != nil {
		t.Fatal(err)
	}
	if err := Prepare(t.Context(), spec, ipsw, code); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(ipsw); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("IPSW 内容发生变化 %v", err)
	}
	usage := vm.MeasureDiskUsage(spec.Directory)
	if n := usage.PrivateLayerBytes; n == nil || *n >= 1<<20 {
		t.Fatalf("新建磁盘未稀疏分配 %+v", usage)
	}
	if base, err := vm.FindDiskBase(spec.Directory); err != nil || base.VirtualBytes != 64<<30 {
		t.Fatalf("磁盘容量错误 %+v %v", base, err)
	}
	for path, want := range map[string]string{
		code: "CODE", filepath.Join(spec.Directory, vm.ARM64EFIFirmware): "CODE",
		filepath.Join(spec.Directory, vm.ARM64EFIVars): "\x00\x00\x00\x00",
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil || info.Size() != vm.ARM64EFIFlashBytes || os.SameFile(before, info) != (path == code) {
			t.Fatalf("非独立的固件文件 %s %v", path, err)
		}
		var b [4]byte
		_, err = f.ReadAt(b[:], info.Size()-4)
		if err := errors.Join(err, f.Close()); err != nil || string(b[:]) != want {
			t.Fatalf("%s %x %v", path, b, err)
		}
	}
	cmd, err := engine.NativeCommand(spec, engine.NativeOptions{Headless: true})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, "\n")
	for _, want := range []string{
		vm.ARM64EFIFirmware + ",if=pflash,unit=0,format=raw,readonly=on",
		vm.ARM64EFIVars + ",if=pflash,unit=1,format=raw,readonly=off",
		"Disk.img,if=none,id=root-pci,format=raw",
	} {
		if !strings.Contains(args, filepath.Join(spec.Directory, want)) {
			t.Errorf("缺少 %s", want)
		}
	}
	if err := Prepare(t.Context(), spec, ipsw, code); !errors.Is(err, os.ErrExist) {
		t.Fatalf("重复创建 %v", err)
	}
}

func TestBundleRejectsExistingDestination(t *testing.T) {
	spec, code := bundleFixture(t)
	if err := os.Mkdir(spec.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	before, err := os.Stat(spec.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if CreateBundle(t.Context(), spec, code) == nil || publishBundle(stage, spec.Directory) == nil {
		t.Fatal("覆盖已有空目录")
	}
	if after, err := os.Stat(spec.Directory); err != nil || !os.SameFile(before, after) {
		t.Fatal("目的目录发生变化")
	}
}

type cancelOnCopy struct {
	context.Context
	parent string
	cancel context.CancelFunc
}

func (c cancelOnCopy) Err() error {
	if files, _ := filepath.Glob(filepath.Join(c.parent, ".sinapis-macos-*", vm.ARM64EFIFirmware)); len(files) > 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestBundleFailureCleanup(t *testing.T) {
	spec, code := bundleFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	parent := filepath.Dir(spec.Directory)
	if err := CreateBundle(cancelOnCopy{ctx, parent, cancel}, spec, code); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消失败 %v", err)
	}
	if err := os.Truncate(code, vm.ARM64EFIFlashBytes-1); err != nil {
		t.Fatal(err)
	}
	if err := CreateBundle(t.Context(), spec, code); err == nil {
		t.Fatal("接受了截断的 CODE")
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatalf("残留文件 %v %v", files, err)
	}
}
