package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/vm"
)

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
