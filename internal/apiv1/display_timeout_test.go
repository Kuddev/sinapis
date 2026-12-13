package apiv1

import (
	"context"
	"errors"
	"testing"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type recoveringDisplaySession struct {
	displaySessionFixture
	calls int
}

func (s *recoveringDisplaySession) Send(ctx context.Context, _ uiapi.DisplayInput) error {
	s.calls++
	if s.calls == 1 {
		timer := time.NewTimer(2200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil
		case <-ctx.Done():
		}
	} else {
		<-ctx.Done()
	}
	return ctx.Err()
}

func TestDisplayServerAllowsRecoveryOnlyOnFirstInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inputs := make(chan *pb.DisplayInput, 2)
	results := make(chan displayInputResult, 2)
	done := make(chan struct{})
	go runDisplayInputs(ctx, &recoveringDisplaySession{}, inputs, results, done, func() error { return nil })
	t.Cleanup(func() { cancel(); <-done })
	inputs <- &pb.DisplayInput{RequestId: 1}
	select {
	case result := <-results:
		if result.err != nil || result.id != 1 {
			t.Fatalf("first touch recovery interrupted: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first input did not complete")
	}
	inputs <- &pb.DisplayInput{RequestId: 2}
	select {
	case result := <-results:
		if !errors.Is(result.err, context.DeadlineExceeded) || result.id != 2 {
			t.Fatalf("stalled subsequent input: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subsequent input retained the initialization allowance")
	}
}
