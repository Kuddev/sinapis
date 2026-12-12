package runtimeui

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/service"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/recipes"
)

type preparationDriverFunc func(context.Context, provision.Record, string, func(uiapi.Step)) error

func (f preparationDriverFunc) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	return f(ctx, r, step, emit)
}

func activePreparations(b *Backend) map[string]*preparationRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.preparations)
}

// 终态写入磁盘时任务锁仍可能被持有。runPreparation 在释放锁后才移除任务并关闭 done。
func waitForPreparations(t *testing.T, runs map[string]*preparationRun) {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for key, run := range runs {
		select {
		case <-run.done:
		case <-timeout:
			t.Fatalf("preparation did not exit: %s", key)
		}
	}
}

func stopPreparations(t *testing.T, b *Backend) {
	t.Helper()
	runs := activePreparations(b)
	for _, run := range runs {
		run.cancel()
	}
	waitForPreparations(t, runs)
}

func TestCancelRunningPreparationWaitsForCleanup(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "wait for cleanup", true: "cancel caller disconnects"}[disconnect], func(t *testing.T) {
			b := testBackend(t)
			// 清理顺序由通道断言；Windows 上多次持久化落盘不应消耗掉整个测试期限。
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			var callers sync.WaitGroup
			defer callers.Wait()
			defer stopPreparations(t, b)
			started, stopping, release := make(chan string, 1), make(chan struct{}), make(chan struct{})
			releaseCleanup := sync.OnceFunc(func() { close(release) })
			defer releaseCleanup()
			b.Provisioner = preparationDriverFunc(func(ctx context.Context, r provision.Record, step string, _ func(uiapi.Step)) error {
				if step == "engine" {
					return nil
				}
				started <- r.Task.ID
				<-ctx.Done()
				close(stopping)
				<-release
				return ctx.Err()
			})
			directory := filepath.Join(t.TempDir(), "VM")
			accepted, err := b.Run(ctx, uiapi.Request{Action: "provision", System: "ios", Name: "iPhone", Version: "26.6.2", Directory: directory, Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}}, nil)
			if err != nil || accepted.Task == nil || accepted.Task.State == "completed" {
				t.Fatalf("provision did not return an accepted task: %+v %v", accepted, err)
			}
			id := accepted.Task.ID
			select {
			case got := <-started:
				if got != id {
					t.Fatalf("worker started task %s, accepted %s", got, id)
				}
			case <-ctx.Done():
				t.Fatal("preparation did not start")
			}
			if _, err := b.Run(ctx, uiapi.Request{Action: "task.retry", ID: id}, nil); !errors.Is(err, filelock.ErrBusy) {
				t.Fatalf("concurrent retry = %v", err)
			}
			cancelCtx, disconnectCaller := context.WithCancel(ctx)
			defer disconnectCaller()
			cancelDone := make(chan error, 1)
			callers.Go(func() {
				event, err := b.Run(cancelCtx, uiapi.Request{Action: "task.cancel", ID: id}, nil)
				if err == nil && (event.Task == nil || event.Task.State != "cancelled") {
					err = errors.New("cancel did not return a cancelled task")
				}
				cancelDone <- err
			})
			select {
			case <-stopping:
			case err := <-cancelDone:
				t.Fatalf("cancel returned before stopping worker: %v", err)
			case <-ctx.Done():
				t.Fatal("cancel did not reach worker")
			}
			select {
			case err := <-cancelDone:
				t.Fatalf("cancel returned before cleanup: %v", err)
			default:
			}
			if _, err := b.Run(ctx, uiapi.Request{Action: "task.retry", ID: id}, nil); !errors.Is(err, filelock.ErrBusy) {
				t.Fatalf("retry during cleanup = %v", err)
			}
			if disconnect {
				disconnectCaller()
				if err := <-cancelDone; !errors.Is(err, context.Canceled) {
					t.Fatalf("disconnected cancel = %v", err)
				}
			}
			releaseCleanup()
			if !disconnect {
				if err := <-cancelDone; err != nil {
					t.Fatal(err)
				}
			}
			waitForPreparations(t, activePreparations(b))
			saved, err := b.taskStore().Read(id)
			if err != nil || saved.Task.State != "cancelled" || saved.Task.Steps[0].State != "completed" || saved.Task.Steps[1].State != "waiting" {
				t.Fatalf("saved = %+v, %v", saved.Task, err)
			}
			var resumed []string
			b.Provisioner = preparationDriverFunc(func(_ context.Context, _ provision.Record, step string, _ func(uiapi.Step)) error {
				resumed = append(resumed, step)
				return nil
			})
			event, err := b.Run(ctx, uiapi.Request{Action: "task.resume", ID: id}, nil)
			if err != nil || event.Task == nil || event.Task.State == "failed" {
				t.Fatalf("resume was not accepted: %+v, %v", event.Task, err)
			}
			waitForPreparations(t, activePreparations(b))
			saved, err = b.taskStore().Read(id)
			if err != nil || saved.Task.State != "completed" || len(resumed) != 8 || resumed[0] != "firmware" {
				t.Fatalf("resume = %+v, %v, steps %v", saved.Task, err, resumed)
			}
		})
	}
}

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

func TestRefreshKeepsActivePreparationProgress(t *testing.T) {
	b := testBackend(t)
	defer stopPreparations(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	progress := make(chan struct{})
	b.Provisioner = preparationDriverFunc(func(ctx context.Context, _ provision.Record, step string, emit func(uiapi.Step)) error {
		if step == "engine" {
			return nil
		}
		emit(uiapi.Step{ID: step, Bytes: 64, Total: 100, Rate: 20})
		close(progress)
		<-ctx.Done()
		return ctx.Err()
	})
	accepted, err := b.Run(ctx, uiapi.Request{Action: "provision", System: "ios", Name: "iPhone", Version: "26.6.2", Directory: filepath.Join(t.TempDir(), "VM"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 32}}, nil)
	if err != nil || accepted.Task == nil {
		t.Fatalf("provision was not accepted: %+v, %v", accepted, err)
	}
	select {
	case <-progress:
	case <-ctx.Done():
		t.Fatal("preparation did not report progress")
	}
	snapshot, err := b.Load(ctx)
	if err != nil || len(snapshot.Tasks) != 1 {
		t.Fatal(snapshot, err)
	}
	task := snapshot.Tasks[0]
	if task.Steps[1].Bytes != 64 || task.Steps[1].Rate != 20 || task.Progress <= 1.0/9 {
		t.Fatal("activation refresh replaced live progress with a persisted checkpoint", task)
	}
}

func TestConcurrentTaskControlsAndDoctorDoNotCrossCancel(t *testing.T) {
	root := filepath.Join(t.TempDir(), "library")
	b := New(control.Options{DataDir: filepath.Join(root, "data")}, filepath.Join(root, "data", "store"), "")
	defer stopPreparations(t, b)
	b.Catalog = func() ([]recipes.Recipe, error) { return nil, nil }
	b.Controller = &fakeController{}
	started := make(chan string, 2)
	var activeMu sync.Mutex
	active := make(map[string]bool)
	b.Provisioner = preparationDriverFunc(func(ctx context.Context, record provision.Record, step string, _ func(uiapi.Step)) error {
		if step == "engine" {
			return nil
		}
		activeMu.Lock()
		complete := active[record.Task.ID]
		activeMu.Unlock()
		if complete {
			return nil
		}
		started <- record.Task.ID
		<-ctx.Done()
		return ctx.Err()
	})
	create := func(name string) string {
		t.Helper()
		event, err := b.Run(context.Background(), uiapi.Request{Action: "provision", System: "ios", Name: name, Version: "26.6.2", Directory: filepath.Join(t.TempDir(), name), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 16}}, nil)
		if err != nil || event.Task == nil {
			t.Fatalf("create %s: %+v %v", name, event, err)
		}
		return event.Task.ID
	}
	first, second := create("first"), create("second")
	seen := make(map[string]bool)
	timeout := time.After(15 * time.Second)
	for range 2 {
		select {
		case id := <-started:
			seen[id] = true
		case <-timeout:
			t.Fatalf("preparations did not start: %v", seen)
		}
	}
	if !seen[first] || !seen[second] {
		t.Fatalf("workers started for unexpected tasks: %v", seen)
	}
	serviceBackend := service.New(root)
	serviceBackend.DefaultDataDir = filepath.Join(root, "data")
	serviceBackend.Runtime = b
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	results := make(chan error, 4)
	for _, operation := range []struct {
		name string
		run  func() error
	}{
		{"doctor", func() error { _, err := serviceBackend.Run(ctx, uiapi.Request{Action: "doctor"}, nil); return err }},
		{"vm.list", func() error { _, err := serviceBackend.Run(ctx, uiapi.Request{Action: "refresh"}, nil); return err }},
		{"pause", func() error {
			event, err := b.Run(ctx, uiapi.Request{Action: "task.pause", ID: first}, nil)
			if err == nil && event.Task.State != "paused" {
				return errors.New("pause did not persist paused state")
			}
			return err
		}},
		{"cancel", func() error {
			event, err := b.Run(ctx, uiapi.Request{Action: "task.cancel", ID: second}, nil)
			if err == nil && event.Task.State != "cancelled" {
				return errors.New("cancel did not persist cancelled state")
			}
			return err
		}},
	} {
		wg.Add(1)
		go func(operation func() error) { defer wg.Done(); results <- operation() }(operation.run)
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	firstRecord, err := b.taskStore().Read(first)
	if err != nil || firstRecord.Task.State != "paused" || !firstRecord.Task.CanResume {
		t.Fatalf("paused task = %+v, %v", firstRecord.Task, err)
	}
	secondRecord, err := b.taskStore().Read(second)
	if err != nil || secondRecord.Task.State != "cancelled" {
		t.Fatalf("cancelled task = %+v, %v", secondRecord.Task, err)
	}
	activeMu.Lock()
	active[first] = true
	activeMu.Unlock()
	resumed, err := b.Run(ctx, uiapi.Request{Action: "task.resume", ID: first}, nil)
	if err != nil || resumed.Task == nil || resumed.Task.ID != first {
		t.Fatalf("resume acceptance = %+v, %v", resumed, err)
	}
	waitForPreparations(t, activePreparations(b))
	firstRecord, err = b.taskStore().Read(first)
	if err != nil || firstRecord.Task.State != "completed" {
		t.Fatalf("resumed task did not finish: %+v, %v", firstRecord.Task, err)
	}
}
