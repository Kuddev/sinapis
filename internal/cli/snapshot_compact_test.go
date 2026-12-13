package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/hostapp"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/protobuf/encoding/protojson"
)

func startDiskDaemon(t *testing.T, dir, runtimeDir string) (string, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "sp-disk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	spec, err := (vm.Library{Root: root}).Create(vm.Spec{
		Name: "disk", Engine: uiapi.NativeIOSEngine, Directory: dir, Runtime: runtimeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- hostapp.Serve(ctx, root) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client := apiv1.NewClient(root)
	client.NoStart = true
	defer client.Close()
	ready, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	for {
		if _, err := client.Load(ready); err == nil {
			break
		} else if ready.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return root, spec.ID
}

func TestDiskUsageListAndStatus(t *testing.T) {
	dir := t.TempDir()
	root, id := startDiskDaemon(t, dir, t.TempDir())
	run := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), args, &out, new(bytes.Buffer)); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	list := func() vm.Record {
		t.Helper()
		var records []vm.Record
		if err := json.Unmarshal(run("vm", "list", "--data-dir", root, "--no-start"), &records); err != nil || len(records) != 1 {
			t.Fatal(records, err)
		}
		return records[0]
	}
	if r := list(); r.SharedBaseBytes != nil || r.PrivateLayerBytes != nil {
		t.Fatal("missing images reported as known")
	}
	for _, name := range []string{"Disk.img", "Disk.qcow2"} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, 1<<16), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := list()
	var status vm.Record
	if err := json.Unmarshal(run("vm", "status", "--data-dir", root, "--no-start", id), &status); err != nil {
		t.Fatal(err)
	}
	want := vm.MeasureDiskUsage(dir)
	for _, device := range []vm.Record{r, status} {
		if device.ID != id || device.SharedBaseBytes == nil || *device.SharedBaseBytes != *want.SharedBaseBytes ||
			device.PrivateLayerBytes == nil || *device.PrivateLayerBytes != *want.PrivateLayerBytes {
			t.Fatal(device)
		}
	}
	var msg pb.VM
	if err := protojson.Unmarshal(run("--json", "vm", "status", "--data-dir", root, "--no-start", id), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Id != id || msg.DiskUsedBytes != *want.SharedBaseBytes+*want.PrivateLayerBytes {
		t.Fatal(&msg)
	}
}

func TestQEMUCompactByIDAndDirectory(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := t.TempDir()
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(args, err, string(out))
		}
	}
	run(img, "create", "-f", "raw", "Disk.img", "64M")
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", "Disk.qcow2")
	run(qio, "-f", "qcow2", "-c", "write -P 0x42 4M 8M", "Disk.qcow2")
	before := vm.MeasureDiskUsage(dir)
	root, id := startDiskDaemon(t, dir, filepath.Dir(img))
	client := apiv1.NewClient(root)
	client.NoStart = true
	defer client.Close()
	checkUsage := func(want vm.DiskUsage) {
		t.Helper()
		snap, err := client.Load(t.Context())
		if err != nil || len(snap.Devices) != 1 || !snap.Devices[0].Capabilities["vm.compact"].Available {
			t.Fatal(snap.Devices, err)
		}
		shared, private := snap.Devices[0].DiskUsage()
		if shared == nil || private == nil || *shared != *want.SharedBaseBytes || *private != *want.PrivateLayerBytes {
			t.Fatal(shared, private)
		}
	}
	checkUsage(before)
	compact := func(args ...string) vm.CompactResult {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"vm", "compact"}, args...), &out, new(bytes.Buffer)); err != nil {
			t.Fatal(err)
		}
		var result vm.CompactResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	estimate := compact("--data-dir", root, "--no-start", "--estimate", id)
	if estimate.Replaced || estimate.SkipReason != "estimate_only" || estimate.EstimatedSavingsBytes == nil ||
		*estimate.EstimatedSavingsBytes < 7<<20 || estimate.AfterBytes != *before.PrivateLayerBytes {
		t.Fatal(estimate)
	}
	for _, skipped := range []vm.CompactResult{
		compact("--data-dir", root, "--no-start", "--min-savings-bytes", "9223372036854775807", id),
		compact("--directory", dir, "--runtime", filepath.Dir(img), "--min-savings-bytes", "9437184"),
	} {
		if skipped.Replaced || skipped.SkipReason != "estimated_below_minimum" ||
			skipped.EstimatedSavingsBytes == nil || *skipped.EstimatedSavingsBytes != *estimate.EstimatedSavingsBytes ||
			skipped.AfterBytes != *before.PrivateLayerBytes {
			t.Fatal(skipped)
		}
	}
	first := compact("--data-dir", root, "--no-start", "--compression", "zstd", "--min-savings-bytes", "7340032", id)
	after := vm.MeasureDiskUsage(dir)
	checkUsage(after)
	if !first.Replaced || first.AfterBytes >= first.BeforeBytes || first.BeforeBytes != *before.PrivateLayerBytes ||
		first.AfterBytes != *after.PrivateLayerBytes || *before.SharedBaseBytes != *after.SharedBaseBytes {
		t.Fatal(first)
	}
	t.Logf("daemon allocation: %d -> %d", first.BeforeBytes, first.AfterBytes)
	second := compact("--directory", dir, "--runtime", filepath.Dir(img), "--compression", "sparse")
	if second.Replaced || second.BeforeBytes != first.AfterBytes || second.AfterBytes != first.AfterBytes {
		t.Fatal(first, second)
	}
	run(qio, "-r", "-f", "qcow2", "-c", "read -P 0x42 4M 8M", "Disk.qcow2")
	run(qio, "-r", "-f", "raw", "-c", "read -P 0 4M 8M", "Disk.img")
}

func TestCompactRejectsInvalidPolicyAndResults(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--compression", "zstd/estimate/0"}, {"--min-savings-bytes", "-1"},
		{"--min-savings-bytes", "1.5"}, {"--min-savings-bytes", "9223372036854775808"},
	} {
		if err := runVMCompact(t.Context(), append(args, "--directory", dir), new(bytes.Buffer), new(bytes.Buffer)); err == nil {
			t.Fatal("accepted invalid arguments", args)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	r := vm.CompactResult{BeforeBytes: 100, AfterBytes: 100, SkipReason: "estimate_only"}
	if r.ValidFor(vm.CompactPolicy{EstimateOnly: true}) {
		t.Fatal("accepted missing estimate")
	}
	n := int64(90)
	r.EstimatedSavingsBytes, r.Replaced, r.AfterBytes, r.SkipReason = &n, true, 80, ""
	if r.ValidFor(vm.CompactPolicy{EstimateOnly: true}) || r.ValidFor(vm.CompactPolicy{MinSavingsBytes: 21}) {
		t.Fatal("accepted unexpected replacement")
	}
}
