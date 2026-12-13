package hostapp

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestDaemonInspectorRoundTrip(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-inspect-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	bundle := t.TempDir()
	firmware := make([]byte, 128)
	for index, word := range []uint32{0x53105d49, 0x11000529, 0xb9000d69} {
		binary.LittleEndian.PutUint32(firmware[64+4*index:], word)
	}
	for name, contents := range map[string][]byte{"Disk.img": []byte("base"), "Disk.qcow2": []byte("overlay"), "nvram.bin": firmware} {
		if err := os.WriteFile(filepath.Join(bundle, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	library := vm.Library{Root: root}
	spec, err := library.Create(vm.Spec{Name: "Inspector", Engine: uiapi.NativeIOSEngine, Directory: bundle, Runtime: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for path, contents := range map[string]string{
		engine.NativeExecutable(spec.Runtime):        "fixture",
		filepath.Join(spec.Runtime, "manifest.json"): `{"capabilities":{"graphics":true}}`,
		filepath.Join(bundle, "ecid"):                "0x1234",
		filepath.Join(bundle, "OpenAVB.bin"):         "fixture",
		filepath.Join(bundle, "OpenSEP.bin"):         "fixture",
	} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := apiv1.NewClient(root)
	client.NoStart = true
	defer client.Close()
	for {
		if _, err := client.Load(ctx); err == nil {
			break
		} else if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	run := func(request uiapi.Request) uiapi.Device {
		t.Helper()
		request.ID, request.Directory = spec.ID, "untrusted-path"
		event, err := client.Run(ctx, request, nil)
		if err != nil || event.Snapshot == nil || len(event.Snapshot.Devices) != 1 {
			t.Fatal(request.Action, event.Stage, err)
		}
		return event.Snapshot.Devices[0]
	}
	device := run(uiapi.Request{Action: "vm.display-scale", DisplayScale: 2, DisplayHz: 30})
	if device.DisplayScale != 2 || device.DisplayHz != 30 || device.Display != "786×1704 @ 30 Hz" {
		t.Fatal(device)
	}
	for _, hz := range []int{60, 120, 30} {
		device = run(uiapi.Request{Action: "vm.configure", DisplayHz: hz, Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 6}})
		stored, err := library.Read(spec.ID)
		if err != nil || stored.MemoryMB != 6144 || stored.CPUs != 4 || stored.DisplayHz != hz || device.DisplayHz != hz {
			t.Fatal(stored, device, err)
		}
		cmd, err := engine.NativeCommand(stored, engine.NativeOptions{SharedMemory: "/proc/self/fd/3"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(cmd.Args, "\n"), "gfx-modes=786x1704@"+strconv.Itoa(hz)) ||
			!strings.Contains(strings.Join(cmd.Env, "\n"), "REIMS_VGPU_WINDOW_REFRESH="+strconv.Itoa(hz)) {
			t.Fatalf("%d Hz did not reach both display backends", hz)
		}
	}
	if _, err := client.Run(ctx, uiapi.Request{Action: "vm.configure", ID: spec.ID, DisplayHz: 90}, nil); err == nil {
		t.Fatal("unsupported refresh accepted")
	}
	if _, err := client.Run(ctx, uiapi.Request{Action: "start.warm", ID: spec.ID, Name: "2"}, nil); err == nil || !strings.Contains(err.Error(), engine.ErrLiveSnapshotUnsupported.Error()) {
		t.Fatal("unverified native warm start did not fail closed", err)
	}
	if _, err := client.Run(ctx, uiapi.Request{Action: "snapshot.create", ID: spec.ID, Name: "before", SnapshotLive: true}, nil); err == nil {
		t.Fatal("stopped live snapshot")
	}
	device = run(uiapi.Request{Action: "snapshot.create", Name: "before", SnapshotCold: true})
	if len(device.Snapshots) != 1 || device.Snapshots[0].Name != "before" || device.Snapshots[0].SizeBytes != 7 || device.Snapshots[0].CreatedAt.IsZero() || len(device.Snapshots[0].SHA256) != 64 {
		t.Fatal(device.Snapshots)
	}
	overlay := filepath.Join(bundle, "Disk.qcow2")
	if err := os.WriteFile(overlay, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	run(uiapi.Request{Action: "vm.display-scale", DisplayScale: 1})
	device = run(uiapi.Request{Action: "snapshot.restore", Name: "before", SnapshotCold: true})
	if device.DisplayScale != 2 {
		t.Fatal("display scale not restored", device.DisplayScale)
	}
	if data, err := os.ReadFile(overlay); err != nil || string(data) != "overlay" {
		t.Fatal(string(data), err)
	}
	if result := run(uiapi.Request{Action: "snapshot.delete", Name: "before"}); len(result.Snapshots) != 0 {
		t.Fatal(result.Snapshots)
	}
	if _, err := client.Run(ctx, uiapi.Request{Action: "ai.ui_snapshot", ID: spec.ID}, nil); err == nil || !strings.Contains(err.Error(), "客体代理") {
		t.Fatal(err)
	}
}

func TestDaemonKeepsExplicitExistingDataRoot(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-existing-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	bundle, runtime := filepath.Join(root, "bundle"), filepath.Join(root, "runtime")
	os.MkdirAll(bundle, 0700)
	os.MkdirAll(runtime, 0700)
	created, err := (vm.Library{Root: root}).Create(vm.Spec{Name: "Existing", Engine: "vphone-linux", Directory: bundle, Runtime: runtime, CID: 3})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := apiv1.NewClient(root)
	client.NoStart = true
	defer client.Close()
	limit := time.Now().Add(5 * time.Second)
	for {
		snapshot, err := client.Load(ctx)
		if err == nil {
			if len(snapshot.Devices) != 1 || snapshot.Devices[0].ID != created.ID {
				t.Fatal("existing root library disappeared", snapshot.Devices)
			}
			break
		}
		if time.Now().After(limit) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	report, err := client.Run(ctx, uiapi.Request{Action: "doctor", Engine: uiapi.NativeIOSEngine, Name: uiapi.DoctorEnvironmentOnly}, nil)
	if err != nil || report.Snapshot == nil || report.Snapshot.Settings.DataDir != root || !report.Snapshot.Environment.Checked ||
		len(report.Snapshot.Environment.Checks) == 0 || len(report.Snapshot.Devices) != 0 {
		t.Fatal("startup doctor did not return an isolated report for this library", report, err)
	}
	event, err := client.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
	if err != nil || len(event.Snapshot.Devices) != 1 {
		t.Fatal(event, err)
	}
	inputs := filepath.Join(root, "native-inputs.json")
	event, err = client.Run(ctx, uiapi.Request{
		Action: "provision", Engine: uiapi.NativeIOSEngine, System: "ios",
		Name: "Native preparation", Model: "iPhone17,3", Version: "26.6.2",
		Directory: filepath.Join(root, "new-bundle"), Path: inputs,
		Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 16},
	}, nil)
	if err != nil || event.Task == nil || event.Task.ID == "" || event.Task.State == "failed" {
		t.Fatalf("daemon did not invoke the native driver with the RPC inputs: %+v, %v", event.Task, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	store := provision.Store{Root: filepath.Join(root, "tasks")}
	for time.Now().Before(deadline) {
		record, readErr := store.Read(event.Task.ID)
		if readErr == nil && (record.Task.State == "failed" || record.Task.State == "waiting") {
			if !strings.Contains(record.Task.Error, inputs) {
				t.Fatalf("native driver failure did not retain the supplied input path: %+v", record.Task)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background native preparation did not publish a final task state")
}
