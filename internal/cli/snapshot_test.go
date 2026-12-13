package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestCompactRequiresOneOfflineTarget(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{nil, {"--directory", dir, "vm-id"}, {"--directory", dir, "--compression", "zstd,unsafe"}} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"vm", "compact"}, args...), &out, new(bytes.Buffer)); err == nil || out.Len() != 0 {
			t.Fatal(args, err, out.String())
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestSnapshotPackRequiresExplicitOfflineTarget(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"pack", "--name", "base", "--target", "clone"}, "用法"},
		{[]string{"pack", "--name", "base", "--directory", "source", "--target", "clone", "--live"}, "用法"},
		{[]string{"clone", "--cid", "4294967295"}, "CID"},
		{[]string{"pack", "--cid", "0"}, "CID"},
		{[]string{"create", "--cid", "42"}, "CID"},
		{[]string{"clone", "--compression", "zstd"}, "仅用于 pack"},
		{[]string{"pack", "--name", "base", "--directory", "source", "--target", "clone", "--compression", "zstd,extra"}, "仅支持 zstd 或 zlib"},
	} {
		err := Run(t.Context(), append([]string{"vm", "snapshot"}, tc.args...), new(bytes.Buffer), new(bytes.Buffer))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v: %v", tc.args, err)
		}
	}
}

func TestCLIVMSnapshotCommands(t *testing.T) {
	vmDir := t.TempDir()
	cleanOverlay := []byte("clean-qcow2-state")
	if err := os.WriteFile(filepath.Join(vmDir, "Disk.img"), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "Disk.qcow2"), cleanOverlay, 0600); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"vm", "snapshot", "create", "--directory", vmDir, "--name", "baseline"}, &out, &errOut); err != nil {
		t.Fatalf("cli snapshot create failed: %v (stderr=%s)", err, errOut.String())
	}
	var created vm.SnapshotRecord
	if err := json.Unmarshal(out.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create output: %v", err)
	}
	if created.Name != "baseline" {
		t.Fatalf("unexpected created name: %q", created.Name)
	}

	// Mutate live overlay.
	if err := os.WriteFile(filepath.Join(vmDir, "Disk.qcow2"), []byte("mutated-state"), 0600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := Run(context.Background(), []string{"vm", "snapshot", "list", "--directory", vmDir}, &out, &errOut); err != nil {
		t.Fatalf("cli snapshot list failed: %v", err)
	}
	var listed []vm.SnapshotRecord
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("unexpected list output: %s err=%v", out.String(), err)
	}

	out.Reset()
	if err := Run(context.Background(), []string{"vm", "snapshot", "restore", "--directory", vmDir, "--name", "baseline"}, &out, &errOut); err != nil {
		t.Fatalf("cli snapshot restore failed: %v", err)
	}
	restoredBytes, _ := os.ReadFile(filepath.Join(vmDir, "Disk.qcow2"))
	if !bytes.Equal(restoredBytes, cleanOverlay) {
		t.Fatalf("Disk.qcow2 mismatch after cli restore: %q", restoredBytes)
	}

	out.Reset()
	if err := Run(context.Background(), []string{"vm", "snapshot", "delete", "--directory", vmDir, "--name", "baseline"}, &out, &errOut); err != nil {
		t.Fatalf("cli snapshot delete failed: %v", err)
	}
}
