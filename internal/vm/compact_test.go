package vm

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompactRequiresStoppedVM(t *testing.T) {
	dir := cloneSource(t)
	release, err := acquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := CompactDisk(t.Context(), dir, "", SnapshotOptions{}); err == nil || !strings.Contains(err.Error(), "磁盘锁") {
		t.Fatalf("expected ownership error, got %v", err)
	}
	if _, err := CompactDiskWithPolicy(t.Context(), dir, CompactPolicy{EstimateOnly: true}, SnapshotOptions{}); err == nil || !strings.Contains(err.Error(), "磁盘锁") {
		t.Fatal("estimated without exclusive ownership", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CompactDisk(ctx, dir, "", SnapshotOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestQEMUCompactPreservesBackingAndRefusesSnapshots(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := cloneSource(t)
	run := func(tool string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(args, err, string(out))
		}
	}
	const leaf = "Disk.qcow2"
	run(qio, "-f", "raw", "-c", "write -P 0x31 0 2M", "Disk.img")
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", leaf)
	run(qio, "-f", "qcow2", "-c", "write -z 0 1M", "-c", "write -P 0x55 2M 8M", leaf)
	opts := SnapshotOptions{QEMUImg: img}
	p := filepath.Join(dir, leaf)
	original, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, codec := range []string{"zstd", "zlib", "sparse"} {
		policy := CompactPolicy{Codec: codec, EstimateOnly: true}
		r, err := CompactDiskWithPolicy(t.Context(), dir, policy, opts)
		if err != nil || r.Replaced || r.SkipReason != "estimate_only" || r.BeforeBytes != r.AfterBytes || r.EstimatedSavingsBytes == nil {
			t.Fatal(r, err)
		}
		t.Logf("%s estimated savings %d B", codec, *r.EstimatedSavingsBytes)
		if (*r.EstimatedSavingsBytes >= 7<<20) != (codec != "sparse") {
			t.Fatal("wrong estimate", codec, *r.EstimatedSavingsBytes)
		}
	}
	policy := CompactPolicy{MinSavingsBytes: 9 << 20}
	r, err := CompactDiskWithPolicy(t.Context(), dir, policy, opts)
	if err != nil || r.Replaced || r.SkipReason != "estimated_below_minimum" || r.BeforeBytes != r.AfterBytes {
		t.Fatal(r, err)
	}
	if unchanged, err := os.Stat(p); err != nil || !os.SameFile(original, unchanged) || !unchanged.ModTime().Equal(original.ModTime()) {
		t.Fatal("estimate or threshold modified original", err)
	}
	policy.MinSavingsBytes = 7 << 20
	result, err := CompactDiskWithPolicy(t.Context(), dir, policy, opts)
	if err != nil || !result.Replaced || result.AfterBytes >= result.BeforeBytes {
		t.Fatal(result, err)
	}
	t.Logf("allocated bytes: %d -> %d", result.BeforeBytes, result.AfterBytes)
	run(qio, "-r", "-f", "qcow2", "-c", "read -P 0 0 1M", "-c", "read -P 0x31 1M 1M", "-c", "read -P 0x55 2M 8M", leaf)
	run(qio, "-r", "-f", "raw", "-c", "read -P 0x31 0 2M", "Disk.img")
	r, err = CompactDiskWithPolicy(t.Context(), dir, CompactPolicy{MinSavingsBytes: 1 << 20}, opts)
	if err != nil || r.SkipReason != "estimated_below_minimum" || r.EstimatedSavingsBytes == nil || *r.EstimatedSavingsBytes != 0 {
		t.Fatal("already compressed", r, err)
	}
	if err := os.Link(p, filepath.Join(dir, "shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := CompactDisk(t.Context(), dir, "", opts); err == nil {
		t.Fatal("shared leaf accepted")
	}
	if err := os.Remove(filepath.Join(dir, "shared")); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := CompactDisk(t.Context(), dir, "sparse", opts); err != nil || r.Replaced {
		t.Fatal("larger result must be discarded", r, err)
	}
	run(img, "snapshot", "-c", "keep", leaf)
	if _, err := CompactDiskWithPolicy(t.Context(), dir, CompactPolicy{MinSavingsBytes: 1 << 30}, opts); err == nil {
		t.Fatal("threshold bypassed internal snapshot check")
	}
	run(img, "snapshot", "-a", "keep", leaf)
	run(img, "snapshot", "-d", "keep", leaf)
	run(img, "bitmap", "--add", leaf, "dirty")
	if _, err := CompactDisk(t.Context(), dir, "", opts); err == nil {
		t.Fatal("persistent bitmap would be lost")
	}
	if after, err := os.Stat(p); err != nil || !os.SameFile(before, after) {
		t.Fatal("original replaced", err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, ".compact-*")); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestQEMUCompactChecksActualSavings(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := cloneSource(t)
	ctx := t.Context()
	cmd := func(tool string, args ...string) {
		t.Helper()
		if _, err := imageCommand(ctx, dir, tool, args...); err != nil {
			t.Fatal(err)
		}
	}
	cmd(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", overlayName)
	// The 32 midpoint samples hit compressible clusters. Half of the actual
	// clusters contain random data and cannot meet the 3 MiB threshold.
	pattern := make([]byte, 2*compactCluster)
	rand.Read(pattern[:compactCluster])
	for i := compactCluster; i < len(pattern); i++ {
		pattern[i] = 0x44
	}
	if err := os.WriteFile(filepath.Join(dir, "pattern"), pattern, 0600); err != nil {
		t.Fatal(err)
	}
	cmd(qio, "-f", "qcow2", "-c", "write -s pattern 0 4M", overlayName)
	path := filepath.Join(dir, overlayName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	policy := CompactPolicy{MinSavingsBytes: 3 << 20}
	r, err := CompactDiskWithPolicy(ctx, dir, policy, SnapshotOptions{QEMUImg: img})
	if err != nil || r.SkipReason != "actual_below_minimum" || r.Replaced || r.AfterBytes != r.BeforeBytes {
		t.Fatal(r, err)
	}
	if current, err := os.Stat(path); err != nil || !os.SameFile(before, current) {
		t.Fatal("below-threshold conversion replaced original", err)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, ".compact-*")); len(files) != 0 {
		t.Fatal(files)
	}
}

func TestCompactMapRejectsBadRanges(t *testing.T) {
	for _, input := range []string{
		`[]`, `[{"start":1,"length":1}]`, `[{"length":3}]`, `[{"length":2,"depth":3}]`,
		`[{"length":1},{"start":0,"length":1}]`, `[{"length":2}] {}`,
	} {
		dec := json.NewDecoder(strings.NewReader(input))
		if err := decodeOverlayMap(dec, 2, 2, func(imageExtent) error { return nil }); err == nil {
			t.Fatalf("accepted invalid map %s", input)
		}
	}
}

func TestQEMUCompactAfterStop(t *testing.T) {
	img, qio := os.Getenv("SINAPIS_TEST_QEMU_IMG"), os.Getenv("SINAPIS_TEST_QEMU_IO")
	if img == "" || qio == "" {
		t.Skip("requires qemu-img and qemu-io")
	}
	dir := cloneSource(t)
	run := func(tool string, args ...string) {
		t.Helper()
		if _, err := imageCommand(t.Context(), dir, tool, args...); err != nil {
			t.Fatal(args, err)
		}
	}
	if err := os.Truncate(filepath.Join(dir, "Disk.img"), 256<<20); err != nil {
		t.Fatal(err)
	}
	run(img, "create", "-f", "qcow2", "-F", "raw", "-b", "Disk.img", overlayName)
	reclaim := func() (CompactResult, error) {
		return CompactAfterStop(t.Context(), dir, SnapshotOptions{QEMUImg: img})
	}
	lock, err := acquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = reclaim()
	lock()
	if err == nil {
		t.Fatal("automatic reclaim ignored owner")
	}
	if r, err := reclaim(); err != nil || r.SkipReason != "small_layer" {
		t.Fatal(r, err)
	}
	run(qio, "-f", "qcow2", "-c", "write -P 0x37 0 136M", overlayName)
	run(img, "snapshot", "-c", "retain", overlayName)
	if _, err := reclaim(); err == nil {
		t.Fatal("converted internal snapshot")
	}
	run(img, "snapshot", "-d", "retain", overlayName)
	r, err := reclaim()
	if err != nil || !r.Replaced || r.BeforeBytes-r.AfterBytes < 128<<20 {
		t.Fatal(r, err)
	}
	t.Logf("private bytes %d -> %d", r.BeforeBytes, r.AfterBytes)
	run(qio, "-r", "-f", "qcow2", "-c", "read -P 0x37 135M 1M", overlayName)
	if r, err := reclaim(); err != nil || r.SkipReason != "small_layer" {
		t.Fatal(r, err)
	}
}
