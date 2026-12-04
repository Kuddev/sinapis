package runtimeui

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestCreateTaskSurvivesBackendRestart(t *testing.T) {
	b := testBackend(t)
	event, err := b.Run(context.Background(), uiapi.Request{Action: "provision", System: "ios", Name: "iPhone", Version: "26.6.2", Directory: filepath.Join(t.TempDir(), "VM"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}}, nil)
	if err != nil || event.Task == nil || len(event.Task.Steps) != 9 || event.Task.State != "waiting" {
		t.Fatalf("create %+v %v", event, err)
	}
	other := New(b.Options, b.CacheDir, b.Proxy)
	other.Catalog = b.Catalog
	snapshot, err := other.Load(context.Background())
	if err != nil || len(snapshot.Tasks) != 1 || len(snapshot.Devices) != 1 || snapshot.Devices[0].State != "preparing" {
		t.Fatalf("restart %+v %v", snapshot, err)
	}
	_, err = other.Run(context.Background(), uiapi.Request{Action: "task.cancel", ID: event.Task.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err = other.Load(context.Background())
	if err != nil || snapshot.Tasks[0].State != "cancelled" || len(snapshot.Devices) != 0 {
		t.Fatalf("cancel %+v %v", snapshot, err)
	}
}
