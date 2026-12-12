package provision

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type macSteps struct {
	Driver
	calls  int
	cancel bool
}

func (d *macSteps) PrepareMac(_ context.Context, _ Record, emit func(uiapi.Step)) ([]byte, error) {
	d.calls++
	emit(uiapi.Step{Detail: "cache complete"})
	return []byte(`{"build":"25G83"}`), nil
}
func (d *macSteps) Register(_ context.Context, r Record) (string, error) {
	if string(r.MacReceipt) != `{"build":"25G83"}` {
		return "", errors.New("lost receipt")
	}
	if d.cancel {
		return "", context.Canceled
	}
	return "registered", nil
}
func TestMacOfflineRegistrationResume(t *testing.T) {
	root := t.TempDir()
	req := uiapi.Request{Action: "provision", Name: "Mac", Engine: uiapi.NativeIOSEngine, System: MacOSARM64, Model: "VirtualMac2,1", Version: "26.6.2", GuestCID: 5, Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 64}, Runtime: root, Directory: filepath.Join(root, "mac"), Path: filepath.Join(root, "inputs.json")}
	s := Store{Root: filepath.Join(root, "tasks")}
	r, err := s.Create(t.Context(), req)
	if err != nil || r.Recipe.ID != MacBundleRecipe().ID {
		t.Fatal(r, err)
	}
	d := &macSteps{cancel: true}
	if _, err = s.Run(t.Context(), r.Task.ID, d, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	d.cancel = false
	done, err := s.Run(t.Context(), r.Task.ID, d, nil)
	if err != nil || done.Task.DeviceID != "registered" || d.calls != 1 {
		t.Fatal(done, err)
	}
}
