package nativeios

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/nativecomponents"
	"github.com/Kuddev/sinapis/internal/store"
)

func TestComponentInstallationPinsPathsAndPreservesPlanOnRetry(t *testing.T) {
	d, _, r, inputs := fixture(t)
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	failed := true
	d.InstallComponents = func(context.Context, func(store.Progress)) (nativecomponents.WindowsBase, error) {
		if failed {
			return nativecomponents.WindowsBase{}, errors.New("connection interrupted")
		}
		return nativecomponents.WindowsBase{Runtime: inputs.Runtime, RestoreHelper: filepath.Join(inputs.Runtime, "restore.exe"), OpenAVB: inputs.OpenAVB, OpenSEP: inputs.OpenSEP}, nil
	}
	if _, err := d.installWindowsComponents(context.Background(), work, inputs, func(string, int64, int64) {}); err == nil {
		t.Fatal("failed install accepted")
	}
	plan, err := os.ReadFile(filepath.Join(work, "host-components.json"))
	if err != nil {
		t.Fatal(err)
	}
	failed = false
	installed, err := d.installWindowsComponents(context.Background(), work, inputs, func(string, int64, int64) {})
	if err != nil {
		t.Fatal(err)
	}
	var saved Inputs
	if err = readJSON(filepath.Join(work, "inputs.json"), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Runtime != installed.Runtime || saved.RestoreHelper != installed.RestoreHelper || saved.OpenAVB != inputs.OpenAVB || saved.OpenSEP != inputs.OpenSEP {
		t.Fatal("installed component paths were not retained")
	}
	again, err := os.ReadFile(filepath.Join(work, "host-components.json"))
	if err != nil || string(plan) != string(again) {
		t.Fatal("retry changed the pinned component plan", err)
	}
}
