package nativeios

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestTemplateRecipeCannotBypassFullInstall(t *testing.T) {
	d, store, full, _ := fixture(t)
	d.Controller = &bootControllerFixture{ready: true}
	if err := d.RunStep(t.Context(), full, "template.clone", nil); err == nil {
		t.Fatal("full recovery accepted a template step")
	}
	req := full.Request
	req.Action = "provision.template"
	if _, err := store.Create(t.Context(), req); err == nil {
		t.Fatal("accepted missing runtime")
	}
	req.Runtime = t.TempDir()
	thin, err := store.Create(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	thin, err = store.Read(thin.Task.ID)
	if err != nil || thin.Recipe == nil || thin.Recipe.ID != provision.TemplateRecipe {
		t.Fatal("template recipe was not pinned", err)
	}
	if len(thin.Task.Steps) != 3 || thin.Task.Steps[0].ID != "template.clone" {
		t.Fatal(thin.Task.Steps)
	}
	for _, step := range []string{"engine", "install", "restore", "boot"} {
		if err := d.RunStep(t.Context(), thin, step, nil); err == nil {
			t.Fatal("accepted unexpected step or unbound boot:", step)
		}
	}
}

func TestQEMUTemplateProvisionResumesAtGuestReadiness(t *testing.T) {
	img := os.Getenv("SINAPIS_TEST_QEMU_IMG")
	if img == "" {
		t.Skip("requires qemu-img")
	}
	t.Setenv("PATH", filepath.Dir(img)+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := t.Context()
	d, store, original, inputs := fixture(t)
	dir := original.Request.Directory
	if err := d.RunStep(ctx, original, "engine", nil); err != nil {
		t.Fatal(err)
	}
	opts := vm.SnapshotOptions{QEMUImg: img}
	if _, err := vm.CreateSnapshot(ctx, dir, "ready", opts); err != nil {
		t.Fatal(err)
	}
	req := original.Request
	req.Action, req.Runtime, req.GuestCID = "provision.template", inputs.Runtime, 42
	req.Path = filepath.Join(d.Root, "packed")
	req.Directory = filepath.Join(d.Root, "clones", "guest")
	if _, err := vm.PackSnapshot(ctx, dir, "ready", req.Path, "", opts); err != nil {
		t.Fatal(err)
	}
	d.CheckSpace = func(string, uint64) error {
		t.Fatal("thin clone used recovery disk minimums")
		return nil
	}
	controller := &bootControllerFixture{}
	d.Controller = controller
	task, err := store.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Run(ctx, task.Task.ID, d, nil)
	if err == nil || first.Task.State != "failed" || first.Task.Steps[0].State != "completed" ||
		first.Task.Steps[1].State != "failed" || controller.starts != 1 || controller.record.CID != 42 {
		t.Fatal(first.Task, controller.record, err)
	}
	if err := os.RemoveAll(req.Path); err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(ctx, first, "template.clone", nil); err != nil {
		t.Fatal("published clone was not reusable", err)
	}
	other, err := store.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RunStep(ctx, other, "template.clone", nil); err == nil {
		t.Fatal("different task took ownership of an existing clone")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPut {
			json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"path": req.URL.Query().Get("path"), "size": req.ContentLength}})
			return
		}
		var call struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Error(err)
			return
		}
		var result any
		switch call.Method {
		case "setup.status":
			result = map[string]bool{"data_migration_done": true, "setup_done": true}
		case "display.auto_lock":
			result = autoLockState(2147483647)
		case "screen.unlock":
			result = map[string]bool{"locked": false}
		case "script.eval":
			result = map[string]bool{"ok": true, "result": true}
		default:
			t.Error(call.Method)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": result})
	}))
	defer srv.Close()
	controller.ready, controller.record.Endpoint = true, srv.URL
	final, err := store.Run(ctx, task.Task.ID, d, nil)
	if err != nil || final.Task.State != "completed" || controller.starts != 1 {
		t.Fatal(final.Task, controller.starts, err)
	}
	work := filepath.Join(d.Root, "preparation", task.Task.ID)
	var boot bootReceipt
	if err := readJSON(filepath.Join(work, "boot.json"), &boot); err != nil || !boot.GuestReady || !boot.Unlocked {
		t.Fatal(boot, err)
	}
	for _, name := range []string{"restore.json", "install.json"} {
		if _, err := os.Stat(filepath.Join(work, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("template must not produce recovery receipts", name, err)
		}
	}
}
