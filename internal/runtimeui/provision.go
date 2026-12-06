package runtimeui

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type preparationRun struct {
	mu                  sync.Mutex
	cancel              context.CancelFunc
	done                chan struct{}
	requested, finished bool
	record              provision.Record
	latest              uiapi.Task
	cancelErr           error
}

func (b *Backend) runPreparation(ctx context.Context, store provision.Store, id string, emit func(uiapi.Task)) (provision.Record, error) {
	key := filepath.Join(store.Root, id)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &preparationRun{cancel: cancel, done: make(chan struct{})}
	b.mu.Lock()
	if b.preparations[key] != nil {
		b.mu.Unlock()
		return provision.Record{}, filelock.ErrBusy
	}
	if b.preparations == nil {
		b.preparations = make(map[string]*preparationRun)
	}
	b.preparations[key] = run
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.preparations, key)
		b.mu.Unlock()
		close(run.done)
	}()

	record, err := store.Run(ctx, id, b.Provisioner, func(task uiapi.Task) {
		// 刷新资料库读取同一份实时进度，避免窗口激活时回到磁盘上的阶段起点。
		run.mu.Lock()
		run.latest = task.Clone()
		run.mu.Unlock()
		if emit != nil {
			emit(task)
		}
	})
	run.mu.Lock()
	// The worker has released its task and VM locks. Persist cancellation here
	// even if the requesting client disconnected while engine cleanup ran.
	if run.requested {
		var cancelled provision.Record
		cancelled, run.cancelErr = store.Cancel(context.WithoutCancel(ctx), id)
		if run.cancelErr == nil {
			record = cancelled
		} else {
			err = errors.Join(err, run.cancelErr)
		}
	}
	run.record, run.finished = record, true
	run.mu.Unlock()
	return record, err
}

func (b *Backend) cancelPreparation(ctx context.Context, store provision.Store, id string) (provision.Record, error) {
	b.mu.Lock()
	run := b.preparations[filepath.Join(store.Root, id)]
	b.mu.Unlock()
	if run == nil {
		return store.Cancel(ctx, id)
	}
	run.mu.Lock()
	if run.finished && !run.requested {
		run.mu.Unlock()
		return store.Cancel(ctx, id)
	}
	run.requested = true
	run.cancel()
	run.mu.Unlock()
	select {
	case <-ctx.Done():
		return provision.Record{}, ctx.Err()
	case <-run.done:
		return run.record, run.cancelErr
	}
}

func (b *Backend) taskStore() provision.Store {
	_, cache, _, _ := b.config()
	return provision.Store{Root: filepath.Join(filepath.Dir(cache), "tasks")}
}

func (b *Backend) prepare(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	store := b.taskStore()
	var record provision.Record
	var err error
	if request.Action == "provision" {
		record, err = store.Create(ctx, request)
	} else if request.Action == "task.attach-install" {
		binder, ok := b.Provisioner.(provision.InputBinder)
		if !ok {
			return uiapi.Event{}, errors.New("当前准备驱动不支持绑定安装输入")
		}
		record, err = store.BindInputs(ctx, request.ID, request.Path, binder)
	} else if request.Action == "task.cancel" {
		record, err = b.cancelPreparation(ctx, store, request.ID)
	} else {
		record, err = store.Read(request.ID)
	}
	if err != nil {
		return uiapi.Event{}, err
	}
	if request.Action != "task.cancel" && request.Action != "task.attach-install" {
		record, err = b.runPreparation(ctx, store, record.Task.ID, func(task uiapi.Task) {
			if emit != nil {
				emit(uiapi.Event{Task: &task, Stage: "正在准备设备"})
			}
		})
	}
	task := record.Task.Clone()
	stage := "设备准备进度已保存"
	if request.Action == "task.attach-install" {
		stage = "安装输入已绑定，可恢复任务"
	}
	if task.State == "completed" {
		stage = "设备已准备完成"
	}
	// Waiting is a persisted, actionable task state, not a completed recipe.
	if errors.Is(err, provision.ErrWaiting) {
		err = nil
		stage = "设备准备暂停，需要补齐组件"
	}
	event := uiapi.Event{Task: &task, Stage: stage, Detail: task.Error}
	if ctx.Err() == nil {
		snapshot, loadErr := b.Load(ctx)
		if loadErr == nil {
			event.Snapshot = &snapshot
		} else {
			err = errors.Join(err, loadErr)
		}
	}
	return event, err
}
