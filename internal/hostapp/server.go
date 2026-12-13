// Package hostapp assembles daemon services; clients depend only on apiv1.
package hostapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/daemon"
	"github.com/Kuddev/sinapis/internal/eventbus"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/runtimeui"
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/service"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func Serve(ctx context.Context, root string) error {
	var err error
	if root == "" {
		root, err = vm.DefaultRoot()
		if err != nil {
			return err
		}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	owner, err := filelock.Acquire(filepath.Join(root, "daemon.lock"))
	if err != nil {
		return err
	}
	defer owner.Close()
	if err = (vm.Library{Root: root}).Migrate(); err != nil {
		return err
	}
	bus, err := eventbus.Open(filepath.Join(root, "events"))
	if err != nil {
		return err
	}
	defer bus.Close()
	writer, err := audit.Open(filepath.Join(root, "audit"))
	if err != nil {
		return err
	}
	defer writer.Close()
	backend := service.New(root)
	backend.DefaultDataDir = root
	// Preserve a previous UI's implicit data/ library when no root library exists.
	if _, err := os.Stat(filepath.Join(root, "vms")); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(filepath.Join(root, "data", "vms")); err == nil {
			backend.DefaultDataDir = filepath.Join(root, "data")
		}
		if _, err := os.Stat(filepath.Join(root, "data", "machines")); err == nil {
			backend.DefaultDataDir = filepath.Join(root, "data")
		}
	}
	runtime := runtimeui.New(control.Options{DataDir: root}, filepath.Join(root, "store"), "")
	runtime.EnableNativeProvisioning()
	runtime.OnTask = func(task uiapi.Task) {
		payload, err := apiv1.MarshalTaskProgress(task)
		if err != nil {
			return
		}
		_, _ = bus.Publish(eventbus.Event{Type: "task.progress", VMID: task.DeviceID, TaskID: task.ID, Payload: payload})
	}
	admission := &scheduler.Admission{}
	var managersMu sync.Mutex
	managers := make(map[string]*daemon.Manager)
	runtime.ControllerFor = func(options control.Options) runtimeui.Controller {
		if options.WSLDistro != "" {
			return options
		}
		managersMu.Lock()
		defer managersMu.Unlock()
		manager := managers[options.DataDir]
		if manager == nil {
			manager = daemon.NewManager(options.DataDir)
			manager.Admission = admission
			manager.OnState = func(record vm.Record) { bus.Publish(eventbus.Event{Type: "engine.state", VMID: record.ID}) }
			managers[options.DataDir] = manager
		}
		manager.SetTranslationThreads(options.TranslationThreads)
		return controller{manager}
	}
	backend.Runtime = runtime
	listener, err := apiv1.Listen(root)
	if err != nil {
		return err
	}
	defer listener.Close()
	return apiv1.Serve(ctx, listener, &apiv1.Server{Backend: backend, Tokens: &apiv1.Tokens{}, Bus: bus, Audit: writer})
}

type controller struct{ manager *daemon.Manager }

func (c controller) StartWarm(ctx context.Context, id, slot string) (vm.Record, error) {
	return c.manager.StartWarm(ctx, id, slot)
}

func (c controller) StartCold(ctx context.Context, id string, force bool) (vm.Record, error) {
	return c.manager.StartCold(ctx, id, force)
}

func (c controller) GuestControl(ctx context.Context, request uiapi.Request) (uiapi.Event, error) {
	return c.manager.GuestControl(ctx, request)
}

func (c controller) ConfigureVM(ctx context.Context, request uiapi.Request) (vm.Record, error) {
	return c.manager.ConfigureVM(ctx, request)
}

func (c controller) Snapshot(ctx context.Context, request uiapi.Request) (any, error) {
	return c.manager.Snapshot(ctx, request)
}

func (c controller) FirstBoot(ctx context.Context, id string, start bool) (daemon.BootWatch, error) {
	return c.manager.FirstBoot(ctx, id, start)
}

func (c controller) WaitReady(ctx context.Context, id string) (vm.Record, error) {
	return c.manager.WaitReady(ctx, id)
}

func (c controller) ActiveDisplayTarget(id string) (uiapi.DisplayBackend, *uiapi.Device) {
	return c.manager.ActiveDisplayTarget(id)
}

func (c controller) OpenDisplay(ctx context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	return c.manager.OpenDisplay(ctx, r)
}

func (c controller) List(ctx context.Context) ([]vm.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.manager.List()
}
func (c controller) Create(ctx context.Context, s vm.Spec) (vm.Spec, error) {
	if err := ctx.Err(); err != nil {
		return vm.Spec{}, err
	}
	return c.manager.Create(s)
}
func (c controller) CreatePrepared(ctx context.Context, s vm.Spec, publish vm.PublishBundle) (vm.Spec, error) {
	return c.manager.CreatePrepared(s, func() (func() error, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return publish()
	})
}
func (c controller) Action(ctx context.Context, action, id string) (vm.Record, error) {
	if err := ctx.Err(); err != nil {
		return vm.Record{}, err
	}
	switch action {
	case "start":
		return c.manager.Start(id)
	case "stop":
		return c.manager.Stop(ctx, id)
	case "pause", "resume":
		return c.manager.SetPaused(ctx, id, action == "pause")
	}
	return vm.Record{}, errors.New("unknown VM action")
}
func (c controller) Log(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := c.manager.Log(id)
	return string(data), err
}

func (c controller) ForceStart(ctx context.Context, id string) (vm.Record, error) {
	if err := ctx.Err(); err != nil {
		return vm.Record{}, err
	}
	return c.manager.StartWithOptions(id, true)
}
