package nativemacos

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/sparse"
	"github.com/Kuddev/sinapis/internal/vm"
)

func localBoot(t *testing.T) *IPSW {
	t.Helper()
	file := filepath.Join(t.TempDir(), "mac.ipsw")
	if err := os.WriteFile(file, bootFixture(t, true, ""), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := OpenLocalIPSW(t.Context(), file, macProduct, "Erase")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestOfflineIncrementalSpace(t *testing.T) {
	spec, _ := bundleFixture(t)
	r := localBoot(t)
	o := OfflineOptions{CacheDir: t.TempDir(), Components: []Component{DeviceTree, RestoreDeviceTree, KernelCache}, InitialWriteBytes: 4096}
	p, err := r.PlanOffline(t.Context(), spec, o)
	if err != nil || !p.SameVolume || p.PrivateDiskBytes != 4096 || p.FirmwareBytes != 128<<20 || p.CacheGrowthBytes != 16 || p.CachePeakBytes != 16 || len(p.Payloads) != 2 {
		t.Fatal(p, err)
	}
	if _, err := r.ExtractResumable(t.Context(), DeviceTree, filepath.Join(o.CacheDir, p.Payloads[0].CacheName()), ""); err != nil {
		t.Fatal(err)
	}
	x, _ := r.extraction(KernelCache, filepath.Join(o.CacheDir, p.Payloads[1].CacheName()), "")
	if err := os.WriteFile(x.part, []byte("firm"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err = r.PlanOffline(t.Context(), spec, o)
	if err != nil || p.CacheGrowthBytes != 4 || p.CachePeakBytes != 4 {
		t.Fatal(p, err)
	}
	o.InitialWriteBytes = 65 << 30
	if _, err := r.PlanOffline(t.Context(), spec, o); err == nil {
		t.Fatal("overcommitted beyond capacity")
	}
	o.InitialWriteBytes = 0
	spec.Model = "Mac14,2"
	if _, err := r.PlanOffline(t.Context(), spec, o); err == nil {
		t.Fatal("another product accepted")
	}
}

func TestOfflineQEMUSharedBundle(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	qio := os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	spec, code := bundleFixture(t)
	r := localBoot(t)
	opts := OfflineOptions{CacheDir: t.TempDir(), SharedBaseDir: t.TempDir(), InitialWriteBytes: 1 << 20}
	base := filepath.Join(opts.SharedBaseDir, "Disk.img")
	if err := sparse.Create(base, 64<<30); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(base, 0400); err != nil {
		t.Fatal(err)
	}
	plan, err := r.PrepareOffline(t.Context(), spec, code, opts)
	if err != nil {
		t.Fatal(err)
	}
	if plan.CacheGrowthBytes != 300048 || plan.PrivateDiskBytes >= 2<<20 || plan.RootFS.Bytes != 400000 {
		t.Fatal(plan)
	}
	layer := filepath.Join(spec.Directory, "Disk.qcow2")
	for _, args := range [][]string{{"-f", "qcow2", "-c", "write -P 0xaa 0 4096", layer}, {"-r", "-f", "raw", "-c", "read -P 0 0 4096", base}} {
		if out, err := exec.CommandContext(t.Context(), qio, args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	if out, err := exec.CommandContext(t.Context(), img, "check", "-q", "-f", "qcow2", layer).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if err := vm.ValidateARM64UEFI(spec.Directory); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PrepareOffline(t.Context(), spec, code, opts); !errors.Is(err, os.ErrExist) {
		t.Fatal("accepted existing device", err)
	}
	first := spec.Directory
	spec.Directory = filepath.Join(filepath.Dir(first), "another")
	next, err := r.PrepareOffline(t.Context(), spec, code, opts)
	if err != nil || next.CacheGrowthBytes != 0 || next.CachePeakBytes != 0 {
		t.Fatal(next, err)
	}
	for _, name := range []string{"Disk.img", "Disk.qcow2", vm.ARM64EFIVars, vm.ARM64EFIFirmware} {
		a, err := os.Stat(filepath.Join(first, name))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.Stat(filepath.Join(spec.Directory, name))
		if err != nil || os.SameFile(a, b) != (name == "Disk.img") {
			t.Fatal(name, err)
		}
	}
	if out, err := exec.CommandContext(t.Context(), qio, "-r", "-f", "qcow2", "-c", "read -P 0 0 4096", filepath.Join(spec.Directory, "Disk.qcow2")).CombinedOutput(); err != nil || !bytes.Contains(out, []byte("4096")) {
		t.Fatal(err, string(out))
	}
	t.Logf("first=%d cached=%d private budget=%d", plan.CacheGrowthBytes, next.CacheGrowthBytes, next.PrivateDiskBytes)
}
