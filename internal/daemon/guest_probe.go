package daemon

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/vm"
)

// A probe belongs to one process generation. Only the compatibility
// transport publishes a vphoned HTTP endpoint.
type guestProbe interface {
	Open(context.Context) (guest.Control, func(), error)
	Health(context.Context) error
	Shutdown(context.Context) error
}

var guestProbes = map[vm.GuestProfileID]func(*nativeChannels, *vm.Spec) (guestProbe, error){
	vm.IOSARM64: bindIOS,
	vm.MacOSARM64: func(s *nativeChannels, spec *vm.Spec) (guestProbe, error) {
		spec.Endpoint = ""
		return agentProbe{os: "macos", dial: s.dialGuest}, nil
	},
}

type iosProbe struct {
	client *guest.Client
	spec   vm.Spec
}

type warmDialDeadline struct{}

func iosProbeClient(dial func(context.Context, uint32) (net.Conn, error)) *guest.Client {
	return guest.NewWithDialer(func(ctx context.Context, _, _ string) (net.Conn, error) {
		// net/http detaches the dial from the request's cancellation. Only
		// apply the first post-restore budget to the vsock handshake.
		if d, ok := ctx.Value(warmDialDeadline{}).(time.Time); ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, d)
			defer cancel()
		}
		return dial(ctx, 1339)
	})
}

func bindIOS(s *nativeChannels, spec *vm.Spec) (guestProbe, error) {
	bridge, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	spec.Endpoint = "http://" + bridge.Addr().String()
	s.client = iosProbeClient(s.dialGuest)
	s.http = &http.Server{Handler: s.client.BridgeHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 64 << 10}
	s.wg.Add(1)
	go func() { defer s.wg.Done(); _ = s.http.Serve(bridge) }()
	return iosProbe{client: s.client, spec: *spec}, nil
}

func (p iosProbe) Health(ctx context.Context) error {
	_, err := p.client.Health(ctx)
	return err
}

func (p iosProbe) Shutdown(ctx context.Context) error {
	return engine.Shutdown(ctx, p.spec)
}

type agentProbe struct {
	os   string
	dial func(context.Context, uint32) (net.Conn, error)
}

// Open a fresh stream so a reset or failed handshake cannot leave the
// next readiness check bound to an obsolete session.
func (p agentProbe) connect(ctx context.Context) (*guest.AgentClient, error) {
	conn, err := p.dial(ctx, agentproto.Port)
	if err != nil {
		return nil, err
	}
	return guest.ConnectAgent(ctx, conn, p.os, "")
}

func (p agentProbe) Health(ctx context.Context) error {
	client, err := p.connect(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.Health(ctx)
}

func (p agentProbe) Shutdown(ctx context.Context) error {
	client, err := p.connect(ctx)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.Shutdown(ctx)
}

func (p iosProbe) Open(context.Context) (guest.Control, func(), error) {
	return guest.VphonedControl{Client: p.client}, func() {}, nil
}

func (p agentProbe) Open(ctx context.Context) (guest.Control, func(), error) {
	c, err := p.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	return c, func() { c.Close() }, nil
}
