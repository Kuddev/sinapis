package runtimeui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/recipes"
)

type stubListController struct {
	records []vm.Record
}

func (s stubListController) List(context.Context) ([]vm.Record, error)       { return s.records, nil }
func (s stubListController) Create(context.Context, vm.Spec) (vm.Spec, error) { return vm.Spec{}, nil }
func (s stubListController) Action(context.Context, string, string) (vm.Record, error) {
	return vm.Record{}, nil
}
func (s stubListController) Log(context.Context, string) (string, error) { return "", nil }

func TestLoadDeduplicatesRegisteredVMAndPreparingTaskForSameDirectory(t *testing.T) {
	root := t.TempDir()
	vmDir := filepath.Join(root, "bundles", "iPhone16")
	if err := os.MkdirAll(vmDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, "gfx-res"), []byte("393x852\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b := New(control.Options{DataDir: root}, filepath.Join(root, "store"), "")
	b.Catalog = func() ([]recipes.Recipe, error) { return nil, nil }
	b.ControllerFor = func(control.Options) Controller {
		return stubListController{records: []vm.Record{{
			Spec:  vm.Spec{ID: "vm-1", Name: "iPhone 16", Engine: "sinapis-ios", System: "ios", Version: "26.6.2", Directory: vmDir, DisplayHz: 120},
			State: "stopped",
		}}}
	}
	if _, err := b.taskStore().Create(context.Background(), uiapi.Request{
		Action:    "provision",
		System:    "ios",
		Name:      "iPhone 16",
		Version:   "26.6.2",
		Model:     "iPhone17,3",
		Directory: vmDir,
		Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 32},
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(snapshot.Tasks))
	}
	if len(snapshot.Devices) != 1 {
		t.Fatalf("expected deduplicated 1 device, got %d: %+v", len(snapshot.Devices), snapshot.Devices)
	}
	if snapshot.Devices[0].ID != "vm-1" {
		t.Fatalf("expected registered VM vm-1, got %q", snapshot.Devices[0].ID)
	}
	if snapshot.Devices[0].Display != "393×852 @ 120 Hz" {
		t.Fatalf("unexpected display summary: %q", snapshot.Devices[0].Display)
	}
	if snapshot.Devices[0].Network == "" {
		t.Fatal("expected native network summary to be populated")
	}
}
