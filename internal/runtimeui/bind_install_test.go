package runtimeui

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type bindingProvisioner struct {
	t     *testing.T
	path  string
	task  string
	calls int
}

func (p *bindingProvisioner) RunStep(context.Context, provision.Record, string, func(uiapi.Step)) error {
	p.t.Fatal("binding unexpectedly started preparation")
	return nil
}

func (p *bindingProvisioner) BindInputs(_ context.Context, r provision.Record, path string) error {
	p.task, p.path = r.Task.ID, path
	p.calls++
	return nil
}

func TestBindInstallUsesConfiguredTaskDirectoryWithoutStartingVM(t *testing.T) {
	b := testBackend(t)
	data := t.TempDir()
	b.Configure(uiapi.Settings{DataDir: data})
	b.Controller = &fakeController{}
	binder := &bindingProvisioner{t: t}
	b.Provisioner = binder
	r, err := b.taskStore().Create(context.Background(), uiapi.Request{System: "ios", Engine: uiapi.NativeIOSEngine, Name: "binding", Version: "26.6.2", Model: "iPhone17,3", Directory: filepath.Join(data, "VM"), Resources: uiapi.Resources{CPUs: 2, MemoryGiB: 4, DiskGiB: 32}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(data, "install.json")
	event, err := b.Run(context.Background(), uiapi.Request{Action: "task.attach-install", ID: r.Task.ID, Path: path}, nil)
	if err != nil || event.Task == nil || event.Task.ID != r.Task.ID || event.Task.State != "waiting" || binder.calls != 1 || binder.path != path || binder.task != r.Task.ID {
		t.Fatal(event, binder, err)
	}
	if event.Stage != "安装输入已绑定，可恢复任务" {
		t.Fatal(event.Stage)
	}
	if _, err := (provision.Store{Root: filepath.Join(data, "tasks")}).Read(r.Task.ID); err != nil {
		t.Fatal(err)
	}
}
