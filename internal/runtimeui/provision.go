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
	request             string
	record              provision.Record
	latest              uiapi.Task
	cancelErr           error
}

func (b *Backend) runPreparation(ctx context.Context, store provision.Store, id string, run *preparationRun, emit func(uiapi.Task)) (provision.Record, error) {
	key := filepath.Join(store.Root, id)
	defer func() {
		b.mu.Lock()
		delete(b.preparations, key)
		b.mu.Unlock()
		close(run.done)
	}()

	progress := func(task uiapi.Task) {
		// 刷新资料库读取同一份实时进度，避免窗口激活时回到磁盘上的阶段起点。
		run.mu.Lock()
		run.latest = task.Clone()
		run.mu.Unlock()
		if emit != nil {
			emit(task)
		}
	}
	record, err := store.Run(ctx, id, b.Provisioner, progress)
	run.mu.Lock()
	// The worker has released its task and VM locks. Persist cancellation here
	// even if the requesting client disconnected while engine cleanup ran.
	if run.requested && run.request == "cancel" {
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
	run.request = "cancel"
	run.cancel()
	run.mu.Unlock()
	select {
	case <-ctx.Done():
		return provision.Record{}, ctx.Err()
	case <-run.done:
		return run.record, run.cancelErr
	}
}

func (b *Backend) pausePreparation(ctx context.Context, store provision.Store, id string) (provision.Record, error) {
	b.mu.Lock()
	run := b.preparations[filepath.Join(store.Root, id)]
	b.mu.Unlock()
	if run == nil {
		return store.Pause(ctx, id)
	}
	run.mu.Lock()
	if run.finished {
		record := run.record
		run.mu.Unlock()
		return record, nil
	}
	run.requested = true
	run.request = "pause"
	run.cancel()
	run.mu.Unlock()
	select {
	case <-ctx.Done():
		return provision.Record{}, ctx.Err()
	case <-run.done:
		return run.record, run.cancelErr
	}
}

func (b *Backend) startPreparation(store provision.Store, id string, emit func(uiapi.Event)) (provision.Record, error) {
	if b.Provisioner == nil {
		return store.Read(id)
	}
	key := filepath.Join(store.Root, id)
	b.mu.Lock()
	if b.preparations == nil {
		b.preparations = make(map[string]*preparationRun)
	}
	if b.preparations[key] != nil {
		b.mu.Unlock()
		return provision.Record{}, filelock.ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &preparationRun{cancel: cancel, done: make(chan struct{})}
	b.preparations[key] = run
	b.mu.Unlock()
	go func() {
		_, _ = b.runPreparation(ctx, store, id, run, func(task uiapi.Task) {
			b.mu.Lock()
			publish := b.OnTask
			b.mu.Unlock()
			if publish != nil {
				publish(task.Clone())
			}
		})
		cancel()
	}()
	record, err := store.Read(id)
	if err != nil {
		return record, err
	}
	if emit != nil {
		task := record.Task.Clone()
		emit(uiapi.Event{Task: &task, Stage: "设备准备已接受，后台继续执行"})
	}
	return record, nil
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
	} else if request.Action == "task.pause" {
		record, err = b.pausePreparation(ctx, store, request.ID)
	} else if request.Action == "task.cancel" {
		record, err = b.cancelPreparation(ctx, store, request.ID)
	} else {
		record, err = store.Read(request.ID)
	}
	if err != nil {
		return uiapi.Event{}, err
	}
	if request.Action == "provision" || request.Action == "task.resume" || request.Action == "task.retry" {
		record, err = b.startPreparation(store, record.Task.ID, emit)
	}
	task := record.Task.Clone()
	stage := "设备准备进度已保存"
	if request.Action == "task.attach-install" {
		stage = "安装输入已绑定，可恢复任务"
	} else if request.Action == "task.pause" {
		stage = "设备准备已暂停"
	} else if request.Action == "provision" || request.Action == "task.resume" || request.Action == "task.retry" {
		stage = "设备准备已接受，后台继续执行"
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
