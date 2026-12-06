package runtimeui

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type preparationDriverFunc func(context.Context, provision.Record, string, func(uiapi.Step)) error

func (f preparationDriverFunc) RunStep(ctx context.Context, r provision.Record, step string, emit func(uiapi.Step)) error {
	return f(ctx, r, step, emit)
}

func TestCancelRunningPreparationWaitsForCleanup(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "wait for cleanup", true: "cancel caller disconnects"}[disconnect], func(t *testing.T) {
			b := testBackend(t)
			// 清理顺序由通道断言；Windows 上多次持久化落盘不应消耗掉整个测试期限。
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			started, stopping, release := make(chan string, 1), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			releaseCleanup := func() { releaseOnce.Do(func() { close(release) }) }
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
			runDone := make(chan error, 1)
			joined := false
			t.Cleanup(func() {
				stop()
				releaseCleanup()
				if !joined {
					<-runDone
				}
			})
			directory := filepath.Join(t.TempDir(), "VM")
			go func() {
				_, err := b.Run(ctx, uiapi.Request{Action: "provision", System: "ios", Name: "iPhone", Version: "26.6.2", Directory: directory, Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}}, nil)
				runDone <- err
			}()
			var id string
			select {
			case id = <-started:
			case <-ctx.Done():
				t.Fatal("preparation did not start")
			}
			if _, err := b.Run(ctx, uiapi.Request{Action: "task.retry", ID: id}, nil); !errors.Is(err, filelock.ErrBusy) {
				t.Fatalf("concurrent retry = %v", err)
			}
			cancelCtx, disconnectCaller := context.WithCancel(ctx)
			defer disconnectCaller()
			cancelDone := make(chan error, 1)
			go func() {
				event, err := b.Run(cancelCtx, uiapi.Request{Action: "task.cancel", ID: id}, nil)
				if err == nil && (event.Task == nil || event.Task.State != "cancelled") {
					err = errors.New("cancel did not return a cancelled task")
				}
				cancelDone <- err
			}()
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
			runErr := <-runDone
			joined = true
			if !errors.Is(runErr, context.Canceled) {
				t.Fatalf("worker = %v", runErr)
			}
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
			if err != nil || event.Task.State != "completed" || len(resumed) != 8 || resumed[0] != "firmware" {
				t.Fatalf("resume = %+v, %v, steps %v", event.Task, err, resumed)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	progress := make(chan struct{})
	done := make(chan error, 1)
	b.Provisioner = preparationDriverFunc(func(ctx context.Context, _ provision.Record, step string, emit func(uiapi.Step)) error {
		if step == "engine" {
			return nil
		}
		emit(uiapi.Step{ID: step, Bytes: 64, Total: 100, Rate: 20})
		close(progress)
		<-ctx.Done()
		return ctx.Err()
	})
	go func() {
		_, err := b.Run(ctx, uiapi.Request{Action: "provision", System: "ios", Name: "iPhone", Version: "26.6.2", Directory: filepath.Join(t.TempDir(), "VM"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 32}}, nil)
		done <- err
	}()
	defer func() { cancel(); <-done }()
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
