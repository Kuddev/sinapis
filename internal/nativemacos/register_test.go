package nativemacos

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/vm"
)

type registration struct {
	mgr             *daemon.Manager
	fail, interrupt bool
}

func (reg *registration) List(context.Context) ([]vm.Record, error) { return reg.mgr.List() }
func (reg *registration) Create(_ context.Context, s vm.Spec) (vm.Spec, error) {
	return reg.mgr.Create(s)
}
func (reg *registration) CreatePrepared(_ context.Context, s vm.Spec, publish vm.PublishBundle) (vm.Spec, error) {
	if reg.fail {
		undo, err := publish()
		if err != nil {
			return s, err
		}
		return s, errors.Join(errors.New("registration failed"), undo())
	}
	saved, err := reg.mgr.CreatePrepared(s, publish)
	if reg.interrupt && err == nil {
		return saved, context.Canceled
	}
	return saved, err
}

func TestMacBundleRegister(t *testing.T) {
	store, r, in := macTask(t)
	reg := &registration{mgr: daemon.NewManager(t.TempDir()), fail: true}
	d := Driver{Registry: reg}
	run := func() (provision.Record, error) { return store.Run(t.Context(), r.Task.ID, d, nil) }
	failed, err := run()
	if err == nil || !strings.Contains(err.Error(), "registration failed") || failed.Task.Steps[0].State != "completed" {
		t.Fatal(failed.Task, err)
	}
	dir := r.Request.Directory
	if entries, e := os.ReadDir(filepath.Dir(dir)); e != nil || len(entries) != 0 {
		t.Fatal("rollback leaked", entries, e)
	}
	if err = os.Remove(in.IPSW); err != nil {
		t.Fatal(err)
	}
	reg.fail = false
	reg.interrupt = true
	paused, err := run()
	if !errors.Is(err, context.Canceled) || paused.Task.State != "paused" {
		t.Fatal(paused.Task, err)
	}
	list, err := reg.mgr.List()
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	layer := filepath.Join(dir, "Disk.qcow2")
	old, err := os.Stat(layer)
	if err != nil {
		t.Fatal(err)
	}
	bad := paused
	bad.MacReceipt = []byte("{}")
	if _, err = d.Register(t.Context(), bad); err == nil {
		t.Fatal("accepted mismatched receipt")
	}
	path := filepath.Join(dir, bootFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var boot bootManifest
	if err = json.Unmarshal(data, &boot); err != nil || boot.Agent.CID != r.Request.GuestCID || boot.Agent.Protocol != "sinapis.agent.v1" || boot.RootFS.Bytes != 400000 {
		t.Fatal(boot, err)
	}
	if err = os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = run(); err == nil {
		t.Fatal("accepted changed boot data")
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	reg.interrupt = false
	done, err := run()
	if err != nil || done.Task.State != "completed" || done.Task.DeviceID != list[0].ID {
		t.Fatal(done.Task, err)
	}
	if now, err := os.Stat(layer); err != nil || !os.SameFile(old, now) {
		t.Fatal("recreated disk", err)
	}
	for _, item := range boot.Files {
		cache, err := os.Stat(filepath.Join(in.CacheDir, item.File))
		if err != nil {
			t.Fatal(err)
		}
		local, err := os.Stat(filepath.Join(dir, item.File))
		if err != nil || !os.SameFile(local, cache) || local.Mode().Perm()&0222 != 0 {
			t.Fatal(item, err)
		}
	}
	if out, err := exec.CommandContext(t.Context(), os.Getenv("SINAPIS_TEST_QEMU_IMG"), "check", "-q", "-f", "qcow2", layer).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	cmd, err := engine.NativeCommand(list[0].Spec, engine.NativeOptions{Headless: true, GuestTransport: "127.0.0.1:5298"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, s := range []string{"virtio-blk-pci,drive=root-pci,bootindex=1", "Disk.qcow2", "sinapis-vsock-pci,guest-cid=42", vm.ARM64EFIVars, vm.ARM64EFIFirmware} {
		if !strings.Contains(args, s) {
			t.Fatal(args)
		}
	}
}

func TestMacBundleRegisterLiveVars(t *testing.T) {
	store, r, _ := macTask(t)
	manifest, err := engine.ReadManifest(r.Request.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Capabilities.MemorySnapshot = true
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Request.Runtime, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	reg := &registration{mgr: daemon.NewManager(t.TempDir())}
	done, err := store.Run(t.Context(), r.Task.ID, Driver{Registry: reg}, nil)
	if err != nil || done.Task.State != "completed" {
		t.Fatal(done.Task, err)
	}
	list, err := reg.mgr.List()
	if err != nil || len(list) != 1 || list[0].ID != done.Task.DeviceID {
		t.Fatal(list, err)
	}
	spec := list[0].Spec
	if format, err := vm.ARM64VarsFormat(spec.Directory); err != nil || format != "qcow2" {
		t.Fatal(format, err)
	}
	cmd, err := engine.NativeCommand(spec, engine.NativeOptions{SharedMemory: "/proc/self/fd/3", GuestTransport: "127.0.0.1:5298"})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"Disk.qcow2,if=none,id=root-pci,format=qcow2", "virtio-blk-pci,drive=root-pci,bootindex=1",
		vm.ARM64EFIFirmware + ",if=pflash,unit=0,format=raw,readonly=on", vm.ARM64EFIVars + ",if=pflash,unit=1,format=qcow2,readonly=off",
		"virtio-gpu-pci", "virtio-keyboard-pci", "virtio-tablet-pci", "sinapis-vsock-pci,guest-cid=42",
		`name=opt/org.sinapis/agent,string={"protocol":"sinapis.agent.v1",,"transport":"vsock",,"port":6201,,"cid":42}`,
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %s in %s", want, args)
		}
	}
	if !slices.Contains(cmd.Environ(), "SINAPIS_VIRTIO_SCANOUT=1") || strings.Index(args, "Disk.qcow2") > strings.Index(args, vm.ARM64EFIVars) {
		t.Fatal("display or state drive", args)
	}
}

func TestMacBundleRejectChangedCache(t *testing.T) {
	_, r, in := macTask(t)
	d := Driver{Registry: &registration{mgr: daemon.NewManager(t.TempDir())}}
	data, err := d.PrepareMac(t.Context(), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.MacReceipt = data
	var m macReceipt
	if err = json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	bad := m.Boot.Files[1]
	if err = os.WriteFile(filepath.Join(in.CacheDir, bad.File), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Register(t.Context(), r); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(filepath.Dir(r.Request.Directory)); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
