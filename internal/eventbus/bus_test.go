package eventbus

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestReconnectCursorIsExclusiveAndPayloadImmutable(t *testing.T) {
	b := New()
	defer b.Close()
	p := []byte("one")
	b.Publish(Event{Type: "vm.state", Payload: p})
	p[0] = 'X'
	b.Publish(Event{Type: "task.step", TaskID: "a"})
	b.Publish(Event{Type: "task.progress", TaskID: "a"})
	stop := errors.New("done")
	var got []uint64
	err := b.Subscribe(context.Background(), 1, Filter{TaskIDs: []string{"a"}}, func(e Event) error {
		got = append(got, e.Seq)
		if len(got) == 2 {
			return stop
		}
		return nil
	})
	if err != stop || len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("events %v: %v", got, err)
	}
	b.Subscribe(context.Background(), 0, Filter{}, func(e Event) error {
		if string(e.Payload) != "one" {
			t.Fatal("publisher mutated event")
		}
		return stop
	})
}

func TestSlowCursorFailsExplicitly(t *testing.T) {
	b := New()
	defer b.Close()
	for i := 0; i < Capacity+2; i++ {
		if _, err := b.Publish(Event{Type: "metrics.sample"}); err != nil {
			t.Fatal(err)
		}
	}
	err := b.Subscribe(context.Background(), 1, Filter{}, func(Event) error { t.Fatal("expired cursor delivered data"); return nil })
	if !errors.Is(err, ErrCursorExpired) {
		t.Fatal(err)
	}
}

func TestTaskEventsSurviveRestartAndCancellationUnblocks(t *testing.T) {
	root := filepath.Join(t.TempDir(), "events")
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	b.Publish(Event{Type: "task.step", TaskID: "one"})
	b.Close()
	b, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	stop := errors.New("replayed")
	err = b.Subscribe(context.Background(), 0, Filter{}, func(e Event) error {
		if e.Seq != 1 || e.TaskID != "one" {
			t.Fatalf("bad replay %+v", e)
		}
		return stop
	})
	if err != stop {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.Subscribe(ctx, b.Last(), Filter{}, func(Event) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRestartNeverReusesVolatileSequencesOrHidesGaps(t *testing.T) {
	root := filepath.Join(t.TempDir(), "events")
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := b.Publish(Event{Type: "task.step"})
	dropped, _ := b.Publish(Event{Type: "vm.state"})
	b.Publish(Event{Type: "task.step"})
	tail, _ := b.Publish(Event{Type: "engine.state"})
	if err = b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	next, err := b.Publish(Event{Type: "vm.state"})
	if err != nil || next.Seq <= tail.Seq {
		t.Fatal("reused sequence", next, err)
	}
	for _, cursor := range []uint64{a.Seq, dropped.Seq, tail.Seq} {
		err = b.Subscribe(context.Background(), cursor, Filter{}, func(Event) error { return nil })
		if !errors.Is(err, ErrCursorExpired) {
			t.Fatalf("cursor %d hid missing events: %v", cursor, err)
		}
	}
	stop := errors.New("done")
	err = b.Subscribe(context.Background(), a.Seq, Filter{Types: []string{"task.step"}}, func(e Event) error {
		if e.Seq != 3 {
			t.Fatal(e)
		}
		return stop
	})
	if err != stop {
		t.Fatal(err)
	}
}

func TestDurableBusHasOneWriter(t *testing.T) {
	root := filepath.Join(t.TempDir(), "events")
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if second, err := Open(root); err == nil {
		second.Close()
		t.Fatal("two durable writers accepted")
	}
}

func TestOpenCompactsOversizedJournalAndPreservesMonotonicSequence(t *testing.T) {
	root := filepath.Join(t.TempDir(), "events")
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 512<<10)
	for i := range payload {
		payload[i] = byte('a' + (i % 26))
	}
	var last Event
	for i := 0; i < 36; i++ {
		last, err = b.Publish(Event{Type: "task.progress", TaskID: "big", Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	next, err := reopened.Publish(Event{Type: "task.step", TaskID: "big"})
	if err != nil {
		t.Fatal(err)
	}
	if next.Seq <= last.Seq {
		t.Fatalf("sequence regressed: next=%d last=%d", next.Seq, last.Seq)
	}
	if reopened.payloadBytes > MaxRingPayloadBytes {
		t.Fatalf("ring payload bytes exceeded limit: %d > %d", reopened.payloadBytes, MaxRingPayloadBytes)
	}
}
