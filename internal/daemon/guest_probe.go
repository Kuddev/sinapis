package daemon

import (
	"context"
	"encoding/json"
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
	handler := s.client.BridgeHandler()
	if s.checkRX != nil {
		handler = s.coldHealthBridge(handler)
	}
	s.http = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 64 << 10}
	s.wg.Add(1)
	go func() { defer s.wg.Done(); _ = s.http.Serve(bridge) }()
	return iosProbe{client: s.client, spec: *spec}, nil
}

// 冷启动等待期间直接告知本地健康检查稍后重试，避免代理误报 502。
func (s *nativeChannels) coldHealthBridge(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/health" && r.Header.Get("Origin") == "" {
			s.mu.Lock()
			waiting := s.checkRX != nil
			s.mu.Unlock()
			if waiting {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "正在等待客体提供 vsock 接收缓冲", http.StatusServiceUnavailable)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// phoneClockResponded sends a strictly read-only time.clock query. A valid
// receipt only shows transport/daemon responsiveness; callers MUST NEVER
// promote it to GuestReady or satisfy GateGuestService.
func phoneClockResponded(ctx context.Context, client *guest.Client) bool {
	if client == nil || ctx.Err() != nil {
		return false
	}
	data, err := client.RPC(ctx, "time.clock", struct{}{})
	var clock struct {
		Time      float64 `json:"time"`
		Automatic *bool   `json:"automatic"`
	}
	return err == nil && ctx.Err() == nil && json.Unmarshal(data, &clock) == nil && clock.Time > 0 && clock.Automatic != nil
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
