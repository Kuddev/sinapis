package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestVMStatusRetainsDisplayAndGuestState(t *testing.T) {
	root, id := startDiskDaemon(t, t.TempDir(), t.TempDir())
	client := apiv1.NewClient(root)
	defer client.Close()
	client.NoStart = true
	for i, hz := range []int{30, 60, 120} {
		req := uiapi.Request{Action: "vm.configure", ID: id, DisplayHz: hz, Resources: uiapi.Resources{MemoryGiB: i + 2, CPUs: 4}}
		if _, err := client.Run(t.Context(), req, nil); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Run(t.Context(), []string{"vm", "status", "--data-dir", root, "--no-start", id}, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		var r vm.Record
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.DisplayHz != hz || r.MemoryGiB != i+2 || r.GuestReady {
			t.Fatal(r, err)
		}
	}
	d := uiapi.Device{System: "macos", State: "running", Accelerator: "ARM64 · TCG", Capabilities: map[string]uiapi.Capability{"guest.ready": {Available: true}}}
	if got := vmRecord(d); !got.GuestReady || got.Accelerator != d.Accelerator {
		t.Fatal("confirmed agent or accelerator state lost", got)
	}
}

func TestDisplayScaleRejectsOtherGuests(t *testing.T) {
	root, _ := startDiskDaemon(t, t.TempDir(), t.TempDir())
	mac, err := (vm.Library{Root: root}).Create(vm.Spec{Name: "mac", Engine: uiapi.NativeIOSEngine, System: "macos", Directory: t.TempDir(), Runtime: t.TempDir(), CID: 42})
	if err != nil {
		t.Fatal(err)
	}
	client := apiv1.NewClient(root)
	defer client.Close()
	client.NoStart = true
	_, err = client.Run(t.Context(), uiapi.Request{Action: "vm.display-scale", ID: mac.ID, DisplayHz: 30, DisplayScale: 1}, nil)
	if err == nil || !strings.Contains(err.Error(), "iOS") {
		t.Fatal("daemon attempted to apply a phone preset", err)
	}
	err = Run(t.Context(), []string{"vm", "display-scale", "--data-dir", root, "--no-start", "--stop", mac.ID}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "iOS") {
		t.Fatal("CLI attempted to apply a phone preset", err)
	}
}
