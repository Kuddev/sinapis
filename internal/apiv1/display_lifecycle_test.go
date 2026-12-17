package apiv1

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/audit"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type delayedDisplayAudit struct {
	started, resume chan struct{}
	err             error
}

func (a delayedDisplayAudit) Append(entry audit.Entry) error {
	if entry.Action == "display.input" && entry.Result == "accepted" {
		close(a.started)
		<-a.resume
		return a.err
	}
	return nil
}

func TestDisplayFramesProgressDuringInputAudit(t *testing.T) {
	for _, mode := range []string{"accepted", "failed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			path, owner := sharedFixture(t)
			a := delayedDisplayAudit{started: make(chan struct{}), resume: make(chan struct{})}
			if mode == "failed" {
				a.err = errors.New("audit storage unavailable")
			}
			c, server, backend := startDisplayAPI(t, false, func(s *Server) { s.Audit = a })
			token, err := server.Tokens.Issue("operator", "read", "operate")
			if err != nil {
				t.Fatal(err)
			}
			stream, cancel := rawDisplay(t, c, token)
			defer cancel()
			unblock := sync.OnceFunc(func() { close(a.resume) })
			defer unblock()
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			engine := receive(t, backend.opened)
			if err := stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(1)}}); err != nil {
				t.Fatal(err)
			}
			awaitClosed(t, a.started)
			frame := leaseFixture(t, path, owner, 1, 1, 1)
			engine.updates <- uiapi.DisplayUpdate{Frame: frame.frame}
			message, err := stream.Recv()
			if err != nil || message.GetFrame() == nil {
				t.Fatal("frame blocked behind audit", message, err)
			}
			if err := stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: message.GetFrame().LeaseId}}}); err != nil {
				t.Fatal(err)
			}
			receive(t, frame.released)
			if len(engine.inputs) != 0 {
				t.Fatal("input delivered before audit completed")
			}
			if mode == "revoked" {
				server.Tokens.Revoke(token)
			}
			unblock()
			if mode == "accepted" {
				receive(t, engine.inputs)
				if reply, err := stream.Recv(); err != nil || reply.GetInputResult().GetRequestId() != 1 {
					t.Fatal(reply, err)
				}
				return
			}
			want := codes.Internal
			if mode == "revoked" {
				want = codes.Unauthenticated
			}
			expectDisplayClosed(t, stream, want)
			if len(engine.inputs) != 0 {
				t.Fatal("rejected input reached backend")
			}
		})
	}
}

func TestInteractiveDisplayPreparesBeforeFirstInput(t *testing.T) {
	for _, fail := range []bool{false, true} {
		a := delayedDisplayAudit{started: make(chan struct{}), resume: make(chan struct{})}
		if fail {
			a.err = errors.New("audit storage unavailable")
		}
		c, _, backend := startDisplayAPI(t, false, func(s *Server) { s.Audit = a })
		unblock := sync.OnceFunc(func() { close(a.resume) })
		defer unblock()
		s, err := c.OpenDisplay(t.Context(), uiapi.DisplayRequest{ID: displayVM, Scale: 1, Interactive: true})
		if err != nil {
			t.Fatal(err)
		}
		engine := receive(t, backend.opened)
		awaitClosed(t, a.started)
		engine.updates <- uiapi.DisplayUpdate{HealthKnown: true, Healthy: true}
		if !receive(t, s.Updates()).Healthy || len(engine.inputs) != 0 {
			t.Fatal("preparation must allow display updates without injecting input")
		}
		unblock()
		err = s.Send(t.Context(), uiapi.DisplayInput{Events: touchBatch(1).Events})
		if fail {
			if status.Code(err) != codes.Internal || len(engine.inputs) != 0 {
				t.Fatal("failed preparation must reject input", err)
			}
		} else if err != nil || len(engine.inputs) != 1 {
			t.Fatal("input not delivered after preparation", err)
		}
		_ = s.Close()
		awaitClosed(t, s.(*remoteDisplay).done)
	}
}

func TestDisplayReleaseProgressesWhileInputIsBlocked(t *testing.T) {
	path, owner := sharedFixture(t)
	c, _, backend := startDisplayAPI(t, true)
	s, engine := openRemote(t, c, backend)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	frame := receive(t, s.Updates()).Frame
	defer frame.Release()
	sent := make(chan error, 1)
	go func() { sent <- s.Send(context.Background(), uiapi.DisplayInput{Events: touchBatch(1).Events}) }()
	receive(t, engine.inputs)
	frame.Release()
	receive(t, tracked.released)
	select {
	case err := <-sent:
		t.Fatal("release waited for input to finish", err)
	default:
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	receive(t, sent)
	awaitClosed(t, s.done)
}

func TestDisplayBackendFailureAndMalformedFramesDrainLeases(t *testing.T) {
	for _, kind := range []string{"disconnect", "error", "missing", "invalid", "repeated", "generation", "header", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			path, owner := sharedFixture(t)
			c, _, backend := startDisplayAPI(t, false)
			s, engine := openRemote(t, c, backend)
			a := leaseFixture(t, path, owner, 1, 1, 1)
			engine.updates <- uiapi.DisplayUpdate{Frame: a.frame}
			frame := receive(t, s.Updates()).Frame
			defer frame.Release()
			var bad *trackedFrame
			switch kind {
			case "disconnect":
				close(engine.updates)
			case "error":
				engine.updates <- uiapi.DisplayUpdate{Err: errors.New("display source failed")}
			default:
				bad = leaseFixture(t, path, owner, 2, 1, 2)
				switch kind {
				case "missing":
					bad.frame.Descriptor = nil
				case "invalid":
					bad.frame.Descriptor.Stride = 1
				case "repeated":
					bad.frame.Descriptor.Sequence = 1
				case "generation":
					bad.frame.Descriptor.Path += ".changed"
				case "header":
					bad.frame.Descriptor.TimestampNS++
				case "unavailable":
					bad.frame.Descriptor.Sequence = 999
				}
				engine.updates <- uiapi.DisplayUpdate{Frame: bad.frame}
			}
			update := receive(t, s.Updates())
			if update.Err == nil {
				t.Fatal("display failure was hidden")
			}
			awaitClosed(t, engine.closed)
			if bad != nil {
				receive(t, bad.released)
				if bad.count.Load() != 1 {
					t.Fatal("invalid frame lease not returned exactly once")
				}
			}
			if frame.Frame.BGRA[0] != 17 {
				t.Fatal("display failure invalidated mapped pixels")
			}
			if kind != "header" && kind != "unavailable" && a.count.Load() != 0 {
				t.Fatal("graceful failure released delivered lease")
			}
			frame.Release()
			receive(t, a.released)
			awaitClosed(t, s.done)
		})
	}
}

func TestDisplayOrderedInputHasSessionAudit(t *testing.T) {
	c, server, backend := startDisplayAPI(t, false)
	token, _ := server.Tokens.Issue("operator", "read", "operate")
	stream, cancel := rawDisplay(t, c, token)
	defer cancel()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	engine := receive(t, backend.opened)
	for id := uint64(1); id <= 3; id++ {
		if err := stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(id)}}); err != nil {
			t.Fatal(err)
		}
	}
	for id := uint64(1); id <= 3; id++ {
		message, err := stream.Recv()
		if err != nil || message.GetInputResult().GetRequestId() != id {
			t.Fatal("input acknowledgements out of order", message, err)
		}
		input := receive(t, engine.inputs)
		if input.Events[0].Sequence != id {
			t.Fatal("backend input out of order")
		}
	}
	if server.Bus.Last() != 1 {
		t.Fatal("input path did not write one session acceptance audit")
	}
	_ = stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Close{Close: &pb.DisplayClose{}}})
	expectDisplayClosed(t, stream, codes.OK)
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if server.Bus.Last() != 2 {
		t.Fatal("input session completion audit missing")
	}
}

func TestDisplayInputQueueOverflowClosesSession(t *testing.T) {
	c, server, backend := startDisplayAPI(t, true)
	token, _ := server.Tokens.Issue("operator", "read", "operate")
	stream, cancel := rawDisplay(t, c, token)
	defer cancel()
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	engine := receive(t, backend.opened)
	_ = stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(1)}})
	receive(t, engine.inputs)
	for id := uint64(2); id <= 18; id++ {
		if err := stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(id)}}); err != nil {
			t.Fatal(err)
		}
	}
	expectDisplayClosed(t, stream, codes.ResourceExhausted)
	awaitClosed(t, engine.closed)
	if len(engine.inputs) != 0 {
		t.Fatal("queued input executed after cancellation")
	}
}

func TestDisplayOpenHonorsCanceledContext(t *testing.T) {
	c, _, backend := startDisplayAPI(t, false)
	if _, _, err := c.connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, err := c.OpenDisplay(ctx, uiapi.DisplayRequest{ID: displayVM, Scale: 1})
	if s != nil || (!errors.Is(err, context.Canceled) && status.Code(err) != codes.Canceled) {
		t.Fatal("canceled open returned a live session", s, err)
	}
	if len(backend.opened) != 0 {
		t.Fatal("canceled open reached backend")
	}
}

func TestDisplayHealthCoalescesWithRetainedFrame(t *testing.T) {
	// Exercise the bounded client mailbox without scheduling-dependent reads.
	s := &remoteDisplay{updates: make(chan uiapi.DisplayUpdate, 1)}
	releases := 0
	frame := &uiapi.DisplayFrame{Release: func() { releases++ }}
	s.publish(uiapi.DisplayUpdate{Frame: frame, HealthKnown: true, Healthy: true})
	s.publish(uiapi.DisplayUpdate{PixelsPerPoint: 3})
	combined := receive(t, s.Updates())
	if combined.Frame != frame || !combined.HealthKnown || !combined.Healthy || combined.PixelsPerPoint != 3 || releases != 0 {
		t.Fatal("health update lost the queued frame or last known health")
	}
	s.publish(combined)
	s.publish(uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{}})
	combined = receive(t, s.Updates())
	if releases != 1 || !combined.HealthKnown || !combined.Healthy || combined.PixelsPerPoint != 3 {
		t.Fatal("latest frame did not release its predecessor or retain health")
	}
}

func TestDisplayDeclaredKeyboardMultitouchAndButtonReachBackend(t *testing.T) {
	c, _, backend := startDisplayAPI(t, false)
	backend.capabilities[uiapi.InputMultitouch] = uiapi.Capability{Available: true}
	backend.capabilities[uiapi.InputKeyboard] = uiapi.Capability{Available: true}
	s, engine := openRemote(t, c, backend)
	touch := touchBatch(1).Events[0]
	touch.GetTouch().Id = 1
	key := &agentv1.InputEvent{Sequence: 2, Event: &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: 4, Pressed: true}}}
	if err := s.Send(context.Background(), uiapi.DisplayInput{Events: []*agentv1.InputEvent{touch, key}}); err != nil {
		t.Fatal(err)
	}
	input := receive(t, engine.inputs)
	if len(input.Events) != 2 || input.Events[0].GetTouch().Id != 1 || input.Events[1].GetKey().Code != 4 {
		t.Fatal("declared input was dropped or reordered")
	}
	if err := s.Send(context.Background(), uiapi.DisplayInput{Button: "home"}); err != nil {
		t.Fatal(err)
	}
	if receive(t, engine.inputs).Button != "home" {
		t.Fatal("declared button was dropped")
	}
}

type eofDisplayWriter struct {
	grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage]
}

func (eofDisplayWriter) Send(*pb.DisplayClientMessage) error { return io.EOF }

func TestDisplaySendEOFWaitsForReceiverStatus(t *testing.T) {
	// Send may report EOF before Recv consumes the peer's Closed message.
	// Canceling at that point would replace a normal close with an EOF failure.
	s := &remoteDisplay{stream: eofDisplayWriter{}, closeRequest: make(chan struct{}), closeAck: make(chan struct{}), done: make(chan struct{}), cancel: func() { t.Error("writer canceled before receiving status") }}
	close(s.closeRequest)
	s.write()
	if err := s.failure(); err != nil {
		t.Fatal("writer replaced receiver status", err)
	}
}
