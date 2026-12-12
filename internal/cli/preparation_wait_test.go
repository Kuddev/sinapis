package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type preparationStream struct {
	loaded   bool
	accepted uiapi.Task
	events   []uiapi.Event
}

func (s *preparationStream) Load(context.Context) (uiapi.Snapshot, error) {
	s.loaded = true
	return uiapi.Snapshot{}, nil
}

func (s *preparationStream) Run(context.Context, uiapi.Request, func(uiapi.Event)) (uiapi.Event, error) {
	if !s.loaded {
		return uiapi.Event{}, errors.New("submitted before obtaining a cursor")
	}
	return uiapi.Event{Task: &s.accepted}, nil
}

func (s *preparationStream) Watch(ctx context.Context, emit func(uiapi.Event)) error {
	for _, e := range s.events {
		emit(e)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestWaitPreparationTimesWorkerSteps(t *testing.T) {
	event := func(seconds int64, state string) uiapi.Event {
		return uiapi.Event{Task: &uiapi.Task{ID: "selected", State: state, Updated: time.Unix(seconds, 0),
			Steps: []uiapi.Step{{ID: "engine", State: "completed"}, {ID: "firmware", State: state, Bytes: seconds}}}}
	}
	s := &preparationStream{accepted: uiapi.Task{ID: "selected", State: "failed"}}
	s.events = []uiapi.Event{
		{Stage: "accepted", Task: &s.accepted},
		{Task: &uiapi.Task{ID: "different", State: "failed"}},
		event(2, "running"), event(4, "running"), event(5, "completed"),
	}
	var out bytes.Buffer
	err := waitPreparation(t.Context(), s, uiapi.Request{ID: "selected"}, time.Second, &out, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Task preparationResult }
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	steps := report.Task.Steps
	if report.Task.State != "completed" || len(steps) != 2 || steps[0].Seconds != nil ||
		steps[1].Seconds == nil || *steps[1].Seconds != 3 || steps[1].Bytes != 5 {
		t.Fatal(out.String())
	}
}

func TestWaitPreparationReloadAndTimeout(t *testing.T) {
	for _, state := range []string{"completed", "failed", "waiting", "paused", "cancelled"} {
		s := &preparationStream{accepted: uiapi.Task{ID: "new", State: "waiting"}}
		s.events = []uiapi.Event{{Snapshot: &uiapi.Snapshot{Tasks: []uiapi.Task{{ID: "new", State: state}}}}}
		var out bytes.Buffer
		err := waitPreparation(t.Context(), s, uiapi.Request{Action: "provision"}, time.Second, &out, io.Discard)
		if (err == nil) != (state == "completed") || !json.Valid(out.Bytes()) {
			t.Fatalf("%s: %v %s", state, err, out.String())
		}
	}
	s := &preparationStream{accepted: uiapi.Task{ID: "new", State: "running"}}
	if err := waitPreparation(t.Context(), s, uiapi.Request{}, time.Millisecond, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := waitPreparation(t.Context(), s, uiapi.Request{ID: "wrong"}, time.Second, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted a different task")
	}
}
