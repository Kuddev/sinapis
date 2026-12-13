package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type recoveringInputFixture struct {
	*displayFixture
	results chan error
	calls   int
}

func (b *recoveringInputFixture) OpenDisplay(context.Context, uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	return b, nil
}

func (b *recoveringInputFixture) Send(ctx context.Context, _ uiapi.DisplayInput) error {
	b.calls++
	if b.calls == 1 {
		timer := time.NewTimer(2200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			b.results <- nil
			return nil
		case <-ctx.Done():
		}
	} else {
		<-ctx.Done()
	}
	b.results <- ctx.Err()
	return ctx.Err()
}

func TestDisplayStreamAllowsRecoveryOnlyOnFirstInput(t *testing.T) {
	b := &recoveringInputFixture{displayFixture: newDisplayFixture(), results: make(chan error, 2)}
	s := new(deviceView).newDisplayStream(context.Background(), b, "phone", 60, func() {})
	t.Cleanup(func() { s.stop(); <-s.done })
	if !s.input.push(uiapi.DisplayInput{}) {
		t.Fatal("first input rejected")
	}
	select {
	case err := <-b.results:
		if err != nil {
			t.Fatalf("first touch recovery interrupted: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first input did not complete")
	}
	if !s.input.push(uiapi.DisplayInput{}) {
		t.Fatal("second input rejected")
	}
	select {
	case err := <-b.results:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stalled subsequent input: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subsequent input retained the initialization allowance")
	}
}
