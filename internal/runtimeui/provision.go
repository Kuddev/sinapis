package runtimeui

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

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
	} else if request.Action == "task.cancel" {
		record, err = store.Cancel(ctx, request.ID)
	} else {
		record, err = store.Read(request.ID)
	}
	if err != nil {
		return uiapi.Event{}, err
	}
	if request.Action != "task.cancel" {
		record, err = store.Run(ctx, record.Task.ID, b.Provisioner, func(task uiapi.Task) {
			if emit != nil {
				emit(uiapi.Event{Task: &task, Stage: "正在准备设备"})
			}
		})
	}
	task := record.Task.Clone()
	stage := "设备准备进度已保存"
	if task.State == "completed" {
		stage = "设备已准备完成"
	}
	// Waiting is a persisted, actionable task state, not a completed recipe.
	if errors.Is(err, provision.ErrWaiting) {
		err = nil
		stage = "设备准备任务已建立"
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
