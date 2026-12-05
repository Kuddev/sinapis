package apiv1

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"testing"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func expectDisplayClosed(t *testing.T, stream grpc.BidiStreamingClient[pb.DisplayClientMessage, pb.DisplayServerMessage], code codes.Code) {
	t.Helper()
	message, err := stream.Recv()
	if err != nil || message.GetClosed() == nil || codes.Code(message.GetClosed().Code) != code {
		t.Fatalf("want Closed(%v), got %v, %v", code, message, err)
	}
}

func TestDisplayCloseCancelsBlockedInputWithoutEndingLease(t *testing.T) {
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
	if err := s.Close(); err != nil {
		t.Fatal("Close waited for blocked input's timeout", err)
	}
	if err := receive(t, sent); status.Code(err) != codes.FailedPrecondition {
		t.Fatal("pending input not completed on Closed", err)
	}
	awaitClosed(t, engine.closed)
	if tracked.count.Load() != 0 || frame.Frame.BGRA[0] != 17 {
		t.Fatal("canceling input released the delivered frame")
	}
	frame.Release()
	receive(t, tracked.released)
	awaitClosed(t, s.done)
}

func TestDisplaySendCancellationAndFailureRetainLease(t *testing.T) {
	for _, mode := range []string{"cancel", "failure"} {
		t.Run(mode, func(t *testing.T) {
			path, owner := sharedFixture(t)
			c, _, backend := startDisplayAPI(t, mode == "cancel")
			if mode == "failure" {
				backend.inputErr = errors.New("input transport failed after partial write")
			}
			s, engine := openRemote(t, c, backend)
			tracked := leaseFixture(t, path, owner, 1, 1, 1)
			engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
			frame := receive(t, s.Updates()).Frame
			defer frame.Release()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sent := make(chan error, 1)
			go func() { sent <- s.Send(ctx, uiapi.DisplayInput{Events: touchBatch(1).Events}) }()
			receive(t, engine.inputs)
			if mode == "cancel" {
				cancel()
			}
			err := receive(t, sent)
			if (mode == "cancel" && !errors.Is(err, context.Canceled)) || (mode == "failure" && status.Code(err) != codes.Unavailable) {
				t.Fatal("input failure was lost", err)
			}
			awaitClosed(t, s.closeAck)
			awaitClosed(t, engine.closed)
			if tracked.count.Load() != 0 || frame.Frame.BGRA[0] != 17 {
				t.Fatal("input failure invalidated a retained frame")
			}
			frame.Release()
			receive(t, tracked.released)
			awaitClosed(t, s.done)
		})
	}
}

func TestDisplayDisconnectRetainsLocalMapping(t *testing.T) {
	path, owner := sharedFixture(t)
	c, _, backend := startDisplayAPI(t, false)
	s, engine := openRemote(t, c, backend)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	frame := receive(t, s.Updates()).Frame
	defer frame.Release()
	c.Close()
	awaitClosed(t, engine.closed)
	receive(t, tracked.released)
	awaitClosed(t, s.done)
	if frame.Frame.BGRA[0] != 17 {
		t.Fatal("connection failure unmapped retained pixels")
	}
	frame.Release()
	if tracked.count.Load() != 1 {
		t.Fatal("late local release double-released the server frame")
	}
}

func TestDisplayRejectsInvalidHandshakeAndSubscription(t *testing.T) {
	c, server, backend := startDisplayAPI(t, false)
	conn, token, err := c.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		first *pb.DisplayClientMessage
		code  codes.Code
	}{
		{"empty", &pb.DisplayClientMessage{}, codes.InvalidArgument},
		{"input_first", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Input{Input: touchBatch(1)}}, codes.InvalidArgument},
		{"invalid_id", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: "invalid", Scale: 1}}}, codes.InvalidArgument},
		{"invalid_scale", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: displayVM, Scale: 3}}}, codes.InvalidArgument},
		{"invalid_fps", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: displayVM, Scale: 1, Fps: 241}}}, codes.InvalidArgument},
		{"invalid_display", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: displayVM, Scale: 1, Display: 16}}}, codes.InvalidArgument},
		{"unknown_vm", &pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: "019acfa1-65a0-7000-8000-000000000002", Scale: 1}}}, codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			stream, err := pb.NewDevicesClient(conn).Display(bearer(ctx, token))
			if err != nil {
				t.Fatal(err)
			}
			_ = stream.Send(tc.first)
			if _, err := stream.Recv(); status.Code(err) != tc.code {
				t.Fatalf("want %v, got %v", tc.code, err)
			}
		})
	}
	unauthenticated, cancel := rawDisplay(t, c, "")
	defer cancel()
	if _, err := unauthenticated.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Fatal("missing token accepted", err)
	}
	if len(backend.opened) != 0 {
		t.Fatal("invalid request reached backend")
	}
	delete(backend.capabilities, "frames.shm")
	readToken, _ := server.Tokens.Issue("reader", "read")
	stream, cancel2 := rawDisplay(t, c, readToken)
	defer cancel2()
	if _, err := stream.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatal("display without shared-frame capability opened", err)
	}
}

func TestDisplayRejectsRepeatedOpenAndForeignRelease(t *testing.T) {
	path, owner := sharedFixture(t)
	c, server, backend := startDisplayAPI(t, false)
	token, _ := server.Tokens.Issue("reader", "read")
	one, cancel := rawDisplay(t, c, token)
	defer cancel()
	if _, err := one.Recv(); err != nil {
		t.Fatal(err)
	}
	engine := receive(t, backend.opened)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	message, err := one.Recv()
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []*pb.DisplayClientMessage{
		{Message: &pb.DisplayClientMessage_Open{Open: &pb.DisplayOpen{Id: displayVM, Scale: 1}}},
		{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: message.GetFrame().LeaseId}}},
	} {
		other, stop := rawDisplay(t, c, token)
		if _, err := other.Recv(); err != nil {
			t.Fatal(err)
		}
		otherEngine := receive(t, backend.opened)
		_ = other.Send(invalid)
		if _, err := other.Recv(); status.Code(err) != codes.InvalidArgument {
			t.Fatal("cross-session release or repeated open accepted", err)
		}
		awaitClosed(t, otherEngine.closed)
		if tracked.count.Load() != 0 {
			t.Fatal("another session released the owner's lease")
		}
		stop()
	}
	_ = one.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: message.GetFrame().LeaseId}}})
	receive(t, tracked.released)
	_ = one.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: message.GetFrame().LeaseId}}})
	if _, err := one.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatal("duplicate release accepted", err)
	}
	if tracked.count.Load() != 1 {
		t.Fatal("duplicate release called backend twice")
	}
}

func TestDisplayTokenLossClosesButDrainsLeases(t *testing.T) {
	for _, mode := range []string{"revoked", "expired"} {
		t.Run(mode, func(t *testing.T) {
			path, owner := sharedFixture(t)
			c, server, backend := startDisplayAPI(t, false)
			token, _ := server.Tokens.Issue("reader", "read")
			if mode == "expired" {
				server.Tokens.mu.Lock()
				key := sha256.Sum256([]byte(token))
				principal := server.Tokens.entries[key]
				principal.Expires = time.Now().Add(300 * time.Millisecond)
				server.Tokens.entries[key] = principal
				server.Tokens.mu.Unlock()
			}
			stream, cancel := rawDisplay(t, c, token)
			defer cancel()
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			engine := receive(t, backend.opened)
			tracked := leaseFixture(t, path, owner, 1, 1, 1)
			engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
			message, err := stream.Recv()
			if err != nil || message.GetFrame() == nil {
				t.Fatal(message, err)
			}
			if mode == "revoked" {
				server.Tokens.Revoke(token)
				server.Tokens.Revoke(token) // Repeated revocation is idempotent.
			}
			expectDisplayClosed(t, stream, codes.Unauthenticated)
			awaitClosed(t, engine.closed)
			if tracked.count.Load() != 0 {
				t.Fatal("token loss released the delivered frame")
			}
			_ = stream.Send(&pb.DisplayClientMessage{Message: &pb.DisplayClientMessage_Release{Release: &pb.DisplayRelease{LeaseId: message.GetFrame().LeaseId}}})
			if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
				t.Fatal("release required live token authority", err)
			}
			if tracked.count.Load() != 1 {
				t.Fatal("lease leaked after token loss")
			}
		})
	}
}

func TestDisplayInputValidationAndCapabilityWithdrawal(t *testing.T) {
	for _, kind := range []string{"multitouch", "withdrawn", "sequence", "display", "coordinates", "batch", "button"} {
		t.Run(kind, func(t *testing.T) {
			c, _, backend := startDisplayAPI(t, false)
			s, engine := openRemote(t, c, backend)
			if err := s.Send(context.Background(), uiapi.DisplayInput{Events: touchBatch(1).Events}); err != nil {
				t.Fatal(err)
			}
			receive(t, engine.inputs)
			input := uiapi.DisplayInput{Events: touchBatch(2).Events}
			want := codes.InvalidArgument
			switch kind {
			case "multitouch":
				input.Events[0].GetTouch().Id = 1
				want = codes.FailedPrecondition
			case "withdrawn":
				engine.updates <- uiapi.DisplayUpdate{Capabilities: map[string]uiapi.Capability{}, HealthKnown: true, Healthy: true}
				receive(t, s.Updates()) // Ensures the replacement was applied.
				want = codes.FailedPrecondition
			case "sequence":
				input.Events[0].Sequence = 1
			case "display":
				input.Events[0].Display = 1
			case "coordinates":
				input.Events[0].GetTouch().X = math.NaN()
			case "batch":
				input.Events = make([]*agentv1.InputEvent, uiapi.DisplayMaxInputBatch+1)
			case "button":
				input = uiapi.DisplayInput{Button: "shell"}
			}
			if err := s.Send(context.Background(), input); status.Code(err) != want {
				t.Fatalf("invalid input returned %v, want %v", err, want)
			}
			awaitClosed(t, engine.closed)
			if len(engine.inputs) != 0 {
				t.Fatal("invalid or unsupported input reached backend")
			}
		})
	}
}
