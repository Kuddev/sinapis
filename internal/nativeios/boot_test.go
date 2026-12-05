package nativeios

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/iosbuild"
	"github.com/Kuddev/sinapis/internal/vm"
)

type bootControllerFixture struct {
	record vm.Record
	starts int
	ready  bool
}

func (c *bootControllerFixture) List(context.Context) ([]vm.Record, error) {
	if c.record.ID == "" {
		return nil, nil
	}
	return []vm.Record{c.record}, nil
}
func (c *bootControllerFixture) Create(_ context.Context, s vm.Spec) (vm.Spec, error) {
	id, err := vm.NewID()
	s.ID = id
	c.record.Spec = s
	c.record.State = "stopped"
	return s, err
}
func (c *bootControllerFixture) Action(_ context.Context, action, id string) (vm.Record, error) {
	if action != "start" || c.record.ID != id {
		return vm.Record{}, errors.New("wrong lifecycle request")
	}
	c.starts++
	c.record.State = "starting"
	return c.record, nil
}
func (c *bootControllerFixture) WaitReady(context.Context, string) (vm.Record, error) {
	if !c.ready {
		return vm.Record{}, errors.New("guest has not responded")
	}
	c.record.GuestReady = true
	c.record.State = "running"
	return c.record, nil
}

func TestFirstBootWaitsForGuestAndCompletesSetupFromResponses(t *testing.T) {
	d, _, r, _ := fixture(t)
	if err := d.RunStep(context.Background(), r, "engine", nil); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(d.Root, "preparation", r.Task.ID)
	var bundle iosbuild.Bundle
	if err := readJSON(filepath.Join(r.Request.Directory, "sinapis-bundle.json"), &bundle); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(work, "install.json"), installReceipt{TaskID: r.Task.ID, ECID: bundle.ECID, GuestFilesVerified: true, BootPrepared: true}); err != nil {
		t.Fatal(err)
	}
	controller := &bootControllerFixture{}
	d.Controller = controller
	if err := d.RunStep(context.Background(), r, "boot", nil); err == nil {
		t.Fatal("accepted start counted as ready")
	}
	if controller.starts != 1 {
		t.Fatal(controller.starts)
	}
	controller.ready = true
	if err := d.RunStep(context.Background(), r, "boot", nil); err != nil {
		t.Fatal(err)
	}
	if controller.starts != 1 {
		t.Fatal("retry restarted an active VM")
	}
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var call struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(request.Body).Decode(&call)
		methods = append(methods, call.Method)
		result := map[string]any{}
		switch call.Method {
		case "setup.status":
			result["data_migration_done"] = true
		case "setup.skip":
			result["setup_done"] = true
		case "screen.unlock":
			result["locked"] = false
		default:
			t.Error(call.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": result})
	}))
	defer server.Close()
	controller.record.Endpoint = server.URL
	if err := d.RunStep(context.Background(), r, "setup", nil); err != nil {
		t.Fatal(err)
	}
	var boot bootReceipt
	if err := readJSON(filepath.Join(work, "boot.json"), &boot); err != nil || !boot.GuestReady || !boot.MigrationDone || !boot.Unlocked || boot.VMID != controller.record.ID {
		t.Fatal(boot, err)
	}
	if len(methods) != 3 {
		t.Fatal(methods)
	}
}
