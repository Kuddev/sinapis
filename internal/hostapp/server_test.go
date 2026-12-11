package hostapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func TestDaemonKeepsExplicitExistingDataRoot(t *testing.T) {
	root, err := os.MkdirTemp("", "sp-existing-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	bundle, runtime := filepath.Join(root, "bundle"), filepath.Join(root, "runtime")
	os.MkdirAll(bundle, 0700)
	os.MkdirAll(runtime, 0700)
	created, err := (vm.Library{Root: root}).Create(vm.Spec{Name: "Existing", Engine: "vphone-linux", Directory: bundle, Runtime: runtime, CID: 3})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, root) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := apiv1.NewClient(root)
	client.NoStart = true
	defer client.Close()
	limit := time.Now().Add(5 * time.Second)
	for {
		snapshot, err := client.Load(ctx)
		if err == nil {
			if len(snapshot.Devices) != 1 || snapshot.Devices[0].ID != created.ID {
				t.Fatal("existing root library disappeared", snapshot.Devices)
			}
			break
		}
		if time.Now().After(limit) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	event, err := client.Run(ctx, uiapi.Request{Action: "refresh"}, nil)
	if err != nil || len(event.Snapshot.Devices) != 1 {
		t.Fatal(event, err)
	}
	inputs := filepath.Join(root, "native-inputs.json")
	event, err = client.Run(ctx, uiapi.Request{
		Action: "provision", Engine: uiapi.NativeIOSEngine, System: "ios",
		Name: "Native preparation", Model: "iPhone17,3", Version: "26.6.2",
		Directory: filepath.Join(root, "new-bundle"), Path: inputs,
		Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 16},
	}, nil)
	if err != nil || event.Task == nil || event.Task.ID == "" || event.Task.State == "failed" {
		t.Fatalf("daemon did not invoke the native driver with the RPC inputs: %+v, %v", event.Task, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	store := provision.Store{Root: filepath.Join(root, "tasks")}
	for time.Now().Before(deadline) {
		record, readErr := store.Read(event.Task.ID)
		if readErr == nil && (record.Task.State == "failed" || record.Task.State == "waiting") {
			if !strings.Contains(record.Task.Error, inputs) {
				t.Fatalf("native driver failure did not retain the supplied input path: %+v", record.Task)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background native preparation did not publish a final task state")
}
