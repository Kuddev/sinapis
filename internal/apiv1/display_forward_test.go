package apiv1

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/runtimeui"
	"github.com/Kuddev/sinapis/internal/service"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// A service can expose Load/Run while the host supplies displays separately.
type displayControlOnly struct{ uiapi.Backend }

type liveDisplayController struct {
	runtimeui.Controller
	*displayBackendFixture
	device uiapi.Device
}

func (b liveDisplayController) List(context.Context) ([]vm.Record, error) {
	return nil, errors.New("unexpected library scan")
}

func (b liveDisplayController) ActiveDisplayTarget(id string) (uiapi.DisplayBackend, *uiapi.Device) {
	if id != displayVM {
		return nil, nil
	}
	return b.displayBackendFixture, &b.device
}

func (b liveDisplayController) OpenDisplay(context.Context, uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	return nil, errors.New("unexpected second display lookup")
}

func TestDisplayChecksLiveDeviceWithoutLibraryScan(t *testing.T) {
	for _, tc := range []struct {
		state string
		shm   bool
		want  codes.Code
	}{{"starting", true, codes.OK}, {"stopped", true, codes.FailedPrecondition}, {"running", false, codes.FailedPrecondition}} {
		var lookups atomic.Int32
		c, _, backend := startDisplayAPI(t, false, func(s *Server) {
			b := s.Backend.(*displayBackendFixture)
			b.capabilities["frames.shm"] = uiapi.Capability{Available: tc.shm}
			host := service.New(t.TempDir())
			host.Runtime = &runtimeui.Backend{ControllerFor: func(control.Options) runtimeui.Controller {
				lookups.Add(1)
				return liveDisplayController{displayBackendFixture: b, device: uiapi.Device{ID: displayVM, State: tc.state, Capabilities: b.capabilities}}
			}}
			s.Backend = host
		})
		session, err := c.OpenDisplay(t.Context(), uiapi.DisplayRequest{ID: displayVM, Scale: 1})
		if status.Code(err) != tc.want {
			t.Fatalf("%s shm=%t: got %v, want %v", tc.state, tc.shm, err, tc.want)
		}
		if session != nil {
			session.Close()
		} else if len(backend.opened) != 0 {
			t.Fatal("ineligible VM reached display bind")
		}
		if lookups.Load() != 1 {
			t.Fatalf("resolved display controller %d times", lookups.Load())
		}
	}
}

func TestDisplaySeparateBackendForwardsRequestInputAndLeases(t *testing.T) {
	path, owner := sharedFixture(t)
	requests := make(chan uiapi.DisplayRequest, 1)
	contexts := make(chan context.Context, 1)
	c, _, backend := startDisplayAPI(t, false, func(server *Server) {
		host := server.Backend.(uiapi.DisplayBackend)
		server.Backend = displayControlOnly{server.Backend}
		server.DisplayBackend = uiapi.DisplayBackendFunc(func(ctx context.Context, request uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
			requests <- request
			contexts <- ctx
			return host.OpenDisplay(ctx, request)
		})
	})
	request := uiapi.DisplayRequest{ID: displayVM, Display: 2, FPS: 30, Scale: 2}
	s, err := c.OpenDisplay(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if got := receive(t, requests); got != request {
		t.Fatalf("display selection changed: got %+v, want %+v", got, request)
	}
	ctx := receive(t, contexts)
	engine := receive(t, backend.opened)
	tracked := leaseFixture(t, path, owner, 1, 1, 1)
	engine.updates <- uiapi.DisplayUpdate{Frame: tracked.frame}
	frame := receive(t, s.Updates()).Frame
	defer frame.Release()
	touch := touchBatch(1).Events[0]
	touch.Display = request.Display
	if err := s.Send(context.Background(), uiapi.DisplayInput{Events: []*agentv1.InputEvent{touch}}); err != nil {
		t.Fatal(err)
	}
	input := receive(t, engine.inputs)
	if len(input.Events) != 1 || !proto.Equal(input.Events[0], touch) {
		t.Fatal("agent input changed while forwarding")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	awaitClosed(t, ctx.Done())
	awaitClosed(t, engine.closed)
	if tracked.count.Load() != 0 || frame.Frame.BGRA[0] != 17 {
		t.Fatal("forwarder invalidated a lease on Close")
	}
	frame.Release()
	receive(t, tracked.released)
	awaitClosed(t, s.(*remoteDisplay).done)
}

func TestDisplayExplicitBackendErrorIsPreserved(t *testing.T) {
	c, _, backend := startDisplayAPI(t, false, func(server *Server) {
		server.DisplayBackend = uiapi.DisplayBackendFunc(func(context.Context, uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
			return nil, errors.New("display bind failed")
		})
	})
	s, err := c.OpenDisplay(context.Background(), uiapi.DisplayRequest{ID: displayVM, Scale: 1})
	if s != nil || status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "display bind failed") {
		t.Fatal("explicit backend failure was lost", s, err)
	}
	if len(backend.opened) != 0 {
		t.Fatal("failed bind opened another backend")
	}
}

func TestDisplayTouchOnlyBackendRejectsUnverifiedInputs(t *testing.T) {
	for _, name := range []string{"multitouch", "keyboard", "text", "pointer", "scroll", "home"} {
		t.Run(name, func(t *testing.T) {
			c, _, backend := startDisplayAPI(t, false, func(server *Server) {
				host := server.Backend.(*displayBackendFixture)
				delete(host.capabilities, "button.home")
				server.Backend = displayControlOnly{host}
				server.DisplayBackend = uiapi.DisplayBackendFunc(host.OpenDisplay)
			})
			s, engine := openRemote(t, c, backend)
			// The verified single-touch path still reaches the backend.
			if err := s.Send(context.Background(), uiapi.DisplayInput{Events: touchBatch(1).Events}); err != nil {
				t.Fatal(err)
			}
			receive(t, engine.inputs)
			event := touchBatch(2).Events[0]
			input := uiapi.DisplayInput{Events: []*agentv1.InputEvent{event}}
			switch name {
			case "multitouch":
				event.GetTouch().Id = 1
			case "keyboard":
				event.Event = &agentv1.InputEvent_Key{Key: &agentv1.Key{UsagePage: 7, Code: 4, Pressed: true}}
			case "text":
				event.Event = &agentv1.InputEvent_Text{Text: &agentv1.Text{Utf8: "a"}}
			case "pointer":
				event.Event = &agentv1.InputEvent_Pointer{Pointer: &agentv1.Pointer{X: .5, Y: .5, Buttons: 1}}
			case "scroll":
				event.Event = &agentv1.InputEvent_Scroll{Scroll: &agentv1.Scroll{Dy: 1}}
			case "home":
				input = uiapi.DisplayInput{Button: "home"}
			}
			if err := s.Send(context.Background(), input); status.Code(err) != codes.FailedPrecondition {
				t.Fatal("unverified operation accepted", err)
			}
			awaitClosed(t, engine.closed)
			if len(engine.inputs) != 0 {
				t.Fatal("unverified operation reached the host")
			}
		})
	}
}
