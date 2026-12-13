package provision

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type inputBinderFunc func(context.Context, Record, string) error

func (f inputBinderFunc) BindInputs(ctx context.Context, r Record, path string) error {
	return f(ctx, r, path)
}

func TestInputBindingSerializesTaskAndPersistsAfterCommit(t *testing.T) {
	s, r := testTask(t)
	r, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(_ context.Context, _ Record, step string, _ func(uiapi.Step)) error {
		if step == "install" {
			return errors.New("missing inputs")
		}
		return nil
	}), nil)
	if err == nil {
		t.Fatal("missing failed checkpoint")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inputPath := filepath.Join(t.TempDir(), "inputs.json")
	bound, err := s.BindInputs(ctx, r.Task.ID, inputPath, inputBinderFunc(func(_ context.Context, got Record, path string) error {
		if path != inputPath || got.Task.ID != r.Task.ID {
			t.Fatal("binding received wrong task")
		}
		if _, err := s.Run(context.Background(), r.Task.ID, nil, nil); !errors.Is(err, filelock.ErrBusy) {
			t.Fatal("run bypassed binding lock", err)
		}
		if _, err := s.Cancel(context.Background(), r.Task.ID); !errors.Is(err, filelock.ErrBusy) {
			t.Fatal("cancel bypassed binding lock", err)
		}
		cancel()
		return nil
	}))
	if err != nil || bound.Task.State != "waiting" || bound.Task.Error != "" || !bound.Task.CanResume {
		t.Fatal(bound.Task, err)
	}
	saved, err := s.Read(r.Task.ID)
	if err != nil || !reflect.DeepEqual(saved.Task.Steps[:6], r.Task.Steps[:6]) || saved.Task.Steps[6].State != "waiting" {
		t.Fatal(saved.Task, err)
	}
}

func TestInputBindingPreservesFailedAndCompletedTasks(t *testing.T) {
	s, r := testTask(t)
	path := filepath.Join(t.TempDir(), "input.json")
	failure := errors.New("invalid input")
	if _, err := s.BindInputs(context.Background(), r.Task.ID, path, inputBinderFunc(func(context.Context, Record, string) error { return failure })); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	saved, err := s.Read(r.Task.ID)
	if err != nil || !reflect.DeepEqual(saved, r) {
		t.Fatal("failed binding changed task", err)
	}
	lock, err := s.lock(r.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	never := inputBinderFunc(func(context.Context, Record, string) error { t.Error("blocked binder ran"); return nil })
	_, err = s.BindInputs(context.Background(), r.Task.ID, path, never)
	lock.Close()
	if !errors.Is(err, filelock.ErrBusy) {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(context.Context, Record, string, func(uiapi.Step)) error { return nil }), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindInputs(context.Background(), r.Task.ID, path, never); err == nil {
		t.Fatal("completed task accepted inputs")
	}
}
