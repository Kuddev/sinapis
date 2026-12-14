package provision

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type driverFunc func(context.Context, Record, string, func(uiapi.Step)) error

func (f driverFunc) RunStep(c context.Context, r Record, id string, p func(uiapi.Step)) error {
	return f(c, r, id, p)
}

func testTask(t *testing.T) (Store, Record) {
	t.Helper()
	s := Store{Root: filepath.Join(t.TempDir(), "tasks")}
	r, err := s.Create(context.Background(), uiapi.Request{System: "ios", Name: "iPhone 17 Pro", Version: "26.6.2", Model: "iPhone17,3", Directory: filepath.Join(t.TempDir(), "device"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 4, DiskGiB: 64}})
	if err != nil {
		t.Fatal(err)
	}
	return s, r
}

func TestCheckpointReplacementDuringRead(t *testing.T) {
	s, record := testTask(t)
	id := record.Task.ID
	path, err := s.path(id)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := openCheckpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	time.AfterFunc(10*time.Millisecond, func() { closed <- reader.Close() })
	defer func() {
		if err := <-closed; err != nil {
			t.Error(err)
		}
	}()
	if _, err := s.Cancel(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if next, err := s.Read(id); err != nil || next.Task.State != "cancelled" {
		t.Fatal("new reader missed replacement", next.Task.State, err)
	}
}

func TestResumeRetainsCompletedCheckpointsAfterRestart(t *testing.T) {
	s, r := testTask(t)
	count := 0
	_, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(ctx context.Context, r Record, id string, p func(uiapi.Step)) error {
		count++
		if id == "components" {
			return context.Canceled
		}
		return nil
	}), nil)
	if !errors.Is(err, context.Canceled) || count != 3 {
		t.Fatalf("interruption %d %v", count, err)
	}
	s = Store{Root: s.Root}
	loaded, err := s.Read(r.Task.ID)
	if err != nil || loaded.Task.State != "paused" || loaded.Task.Steps[0].State != "completed" {
		t.Fatalf("checkpoint %+v %v", loaded, err)
	}
	var resumed []string
	finished, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(ctx context.Context, r Record, id string, p func(uiapi.Step)) error {
		resumed = append(resumed, id)
		return nil
	}), nil)
	if err != nil || finished.Task.State != "completed" || len(resumed) != 7 || resumed[0] != "components" {
		t.Fatalf("resumed %v %+v %v", resumed, finished.Task, err)
	}
}

func TestWaitingAndConcurrentOwnership(t *testing.T) {
	s, r := testTask(t)
	waiting, err := s.Run(context.Background(), r.Task.ID, nil, nil)
	if !errors.Is(err, ErrWaiting) || waiting.Task.State != "waiting" || waiting.Task.Steps[0].State != "waiting" {
		t.Fatalf("waiting %+v %v", waiting, err)
	}
	lock, err := s.lock(r.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Run(context.Background(), r.Task.ID, nil, nil)
	if !errors.Is(err, filelock.ErrBusy) {
		t.Fatalf("second owner %v", err)
	}
	lock.Close()
	if _, err := s.Read("../../outside"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestCreateChecksDiskCapacityAndPersistsCustomCapacity(t *testing.T) {
	s, initial := testTask(t)
	for _, size := range []int{-1, 0, 1, 8, 16, 32, 63, 64, 96, 2048, 2049} {
		r := initial.Request
		r.Resources.DiskGiB, r.Directory = size, ""
		created, err := s.Create(context.Background(), r)
		valid := size > 0 && size <= 2048
		if !valid {
			if err == nil || !strings.Contains(err.Error(), "磁盘容量") {
				t.Fatal(size, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(size, err)
		}
		saved, err := s.Read(created.Task.ID)
		if err != nil || saved.Request.Resources.DiskGiB != size || saved.Request.Directory != filepath.Join(filepath.Dir(s.Root), "vms", created.Task.ID) {
			t.Fatal(saved, err)
		}
	}
}

func TestCreateRejectsInvalidDisplayScale(t *testing.T) {
	s, initial := testTask(t)
	for _, scale := range []int{-1, 4} {
		r := initial.Request
		r.Resources.DisplayScale = scale
		if _, err := s.Create(context.Background(), r); err == nil {
			t.Fatalf("invalid iOS display scale %d accepted", scale)
		}
	}
	r := initial.Request
	r.System = "macos"
	r.Resources.DisplayScale = 1
	if _, err := s.Create(context.Background(), r); err == nil {
		t.Fatal("iOS display scale accepted for macOS")
	}
}

func TestObserverCannotMutatePersistedTask(t *testing.T) {
	s, r := testTask(t)
	_, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(context.Context, Record, string, func(uiapi.Step)) error { return nil }), func(task uiapi.Task) { task.Steps[0].State = "poison" })
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Read(r.Task.ID)
	if err != nil || got.Task.Steps[0].State != "completed" {
		t.Fatalf("mutated checkpoint %+v %v", got, err)
	}
}

func TestFailedPreparationRetainsBoundedDiagnosticTail(t *testing.T) {
	s, r := testTask(t)
	want := errors.New("authored firmware failure")
	_, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(ctx context.Context, r Record, id string, emit func(uiapi.Step)) error {
		for i := 0; i < 700; i++ {
			update := uiapi.Step{ID: id, Detail: fmt.Sprintf("firmware diagnostic %d", i)}
			emit(update)
			emit(update)
		}
		return want
	}), nil)
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
	saved, err := s.Read(r.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	logs := saved.Task.Logs
	if saved.Task.State != "failed" || len(logs) != 500 || logs[0].Text != "firmware diagnostic 200" || logs[499].Text != "firmware diagnostic 699" || logs[499].Sequence != 700 || logs[499].At.IsZero() {
		t.Fatalf("diagnostic tail was lost: %+v", saved.Task)
	}
}

func TestVerboseRecoveryFailureRemainsResumable(t *testing.T) {
	s, r := testTask(t)
	want := errors.New("restore interrupted")
	_, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(ctx context.Context, r Record, id string, emit func(uiapi.Step)) error {
		for i := 0; i < 600; i++ {
			emit(uiapi.Step{ID: id, Detail: fmt.Sprintf("%d 恢复：", i) + strings.Repeat("\x00", 2048)})
		}
		return want
	}), nil)
	if !errors.Is(err, want) {
		t.Fatal(err)
	}
	saved, err := s.Read(r.Task.ID)
	if err != nil {
		t.Fatal("verbose recovery output made the checkpoint unreadable", err)
	}
	if saved.Task.State != "failed" || len(saved.Task.Logs) != 500 || !saved.Task.CanRetry {
		t.Fatal(saved.Task.State)
	}
	for _, log := range saved.Task.Logs {
		if !utf8.ValidString(log.Text) {
			t.Fatal("truncated UTF-8 in saved task")
		}
	}
	result, err := s.Run(context.Background(), r.Task.ID, driverFunc(func(context.Context, Record, string, func(uiapi.Step)) error { return nil }), nil)
	if err != nil || result.Task.State != "completed" {
		t.Fatal("saved recovery could not resume", err)
	}
}
