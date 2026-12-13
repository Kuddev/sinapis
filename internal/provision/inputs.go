package provision

import (
	"context"
	"errors"
	"path/filepath"
	"time"
)

// InputBinder validates and atomically extends a driver's saved inputs. The
// store holds the same task lock used by execution and cancellation throughout.
type InputBinder interface {
	BindInputs(context.Context, Record, string) error
}

func (s Store) BindInputs(ctx context.Context, id, path string, binder InputBinder) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if binder == nil || !filepath.IsAbs(path) {
		return Record{}, errors.New("task input binding requires a driver and an absolute input path")
	}
	lock, err := s.lock(id)
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	r, err := s.Read(id)
	if err != nil {
		return r, err
	}
	if r.Task.State == "completed" {
		return r, errors.New("completed task inputs cannot be changed")
	}
	if err := binder.BindInputs(ctx, r, path); err != nil {
		return r, err
	}
	// Inputs have committed. Persist a resumable state even if the client leaves
	// immediately afterwards; replaying the same binding must be idempotent.
	r.Task.State, r.Task.Error = "waiting", ""
	r.Task.CanResume, r.Task.CanRetry, r.Task.CanPause, r.Task.CanCancel = true, false, false, true
	r.Task.Updated = time.Now().UTC()
	for i := range r.Task.Steps {
		if r.Task.Steps[i].State != "completed" && r.Task.Steps[i].State != "skipped" {
			r.Task.Steps[i].State = "waiting"
			r.Task.Steps[i].Detail = "任务输入已绑定，等待继续"
			break
		}
	}
	return r, s.save(context.WithoutCancel(ctx), r)
}
