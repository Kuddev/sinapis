package guest

import (
	"context"
	"encoding/json"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

// LaunchTiming separates the host's apps.launch round trip from a possible
// second apps.foreground call. Guest durations are nested in the round trip
// and use the guest's own monotonic clock.
type LaunchTiming struct {
	RPCUS        int64               `json:"rpc_us"`
	SendUS       *int64              `json:"send_us,omitempty"`
	WaitUS       *int64              `json:"wait_first_byte_us,omitempty"`
	ReceiveUS    *int64              `json:"receive_us,omitempty"`
	Bridge       *BridgeLaunchTiming `json:"bridge,omitempty"`
	Guest        *GuestLaunchTiming  `json:"guest,omitempty"`
	ForegroundUS *int64              `json:"foreground_rpc_us,omitempty"`
	Verified     bool                `json:"frontmost_verified"`
}

type GuestLaunchTiming struct {
	PreflightUS  int64              `json:"preflight_us"`
	LaunchAppUS  int64              `json:"launch_app_us"`
	ForegroundUS int64              `json:"foreground_us"`
	StagesMS     *GuestLaunchStages `json:"stages_ms,omitempty"`
}

// PIDReady and ForegroundConfirm are elapsed times since acceptance. They
// may overlap each other and PIDQueries. Missing evidence stays absent.
type GuestLaunchStages struct {
	LSQuery           float64  `json:"ls_query"`
	RBSBefore         float64  `json:"rbs_before"`
	Spawn             float64  `json:"spawn"`
	PIDQueries        float64  `json:"pid_queries"`
	PIDReady          *float64 `json:"pid_ready,omitempty"`
	ForegroundConfirm *float64 `json:"foreground_confirm,omitempty"`
	Total             float64  `json:"total"`
}

func launchStages(data json.RawMessage) *GuestLaunchStages {
	s := GuestLaunchStages{LSQuery: -1, RBSBefore: -1, Spawn: -1, PIDQueries: -1}
	if len(data) == 0 || json.Unmarshal(data, &s) != nil || s.Total <= 0 || s.Total > float64(maxOperationTimeout.Milliseconds()) {
		return nil
	}
	for _, v := range []*float64{&s.LSQuery, &s.RBSBefore, &s.Spawn, &s.PIDQueries, s.PIDReady, s.ForegroundConfirm} {
		if v != nil && (*v < 0 || *v > s.Total) {
			return nil
		}
	}
	if s.LSQuery+s.RBSBefore+s.Spawn > s.Total+0.001 {
		return nil
	}
	return &s
}

type launchTimingKey struct{}

// WithLaunchTiming installs a request-local observer for a single launch.
func WithLaunchTiming(ctx context.Context, report func(LaunchTiming)) context.Context {
	return context.WithValue(ctx, launchTimingKey{}, report)
}

func LaunchObserver(ctx context.Context) func(LaunchTiming) {
	report, _ := ctx.Value(launchTimingKey{}).(func(LaunchTiming))
	return report
}

type launchRPC = func(context.Context, string, any) (json.RawMessage, error)

func (t *LaunchTiming) observe(rpc launchRPC) launchRPC {
	return func(ctx context.Context, method string, params any) (json.RawMessage, error) {
		if method == "apps.foreground" {
			start := time.Now()
			data, err := rpc(ctx, method, params)
			t.ForegroundUS = new(time.Since(start).Microseconds())
			return data, err
		}
		request, finish := t.trace(ctx)
		data, err := rpc(request, method, params)
		finish(data)
		return data, err
	}
}

func (t *LaunchTiming) trace(ctx context.Context) (context.Context, func(json.RawMessage)) {
	start := time.Now()
	// net/http may call hooks from different goroutines, even after cancellation.
	var wrote, first atomic.Int64
	// A complete exchange can take zero ticks on Windows. Keep that
	// measurement distinct from a callback that never ran.
	wrote.Store(-1)
	first.Store(-1)
	ctx = context.WithValue(ctx, launchRequestKey{}, t)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				wrote.CompareAndSwap(-1, time.Since(start).Nanoseconds())
			}
		},
		GotFirstResponseByte: func() { first.CompareAndSwap(-1, time.Since(start).Nanoseconds()) },
	})
	return ctx, func(data json.RawMessage) {
		t.RPCUS = time.Since(start).Microseconds()
		if b := t.Bridge; b != nil && b.ConnectUS+b.SendUS+b.WaitUS > t.RPCUS {
			t.Bridge = nil
		}
		w, f := wrote.Load(), first.Load()
		if w >= 0 && w/1000 <= t.RPCUS {
			t.SendUS = new(w / 1000)
			if f >= w && f/1000 <= t.RPCUS {
				t.WaitUS = new(f/1000 - *t.SendUS)
				t.ReceiveUS = new(t.RPCUS - f/1000)
			}
		}
		// Missing, partial or faulty telemetry cannot change launch evidence.
		var reply struct {
			Timing struct {
				Preflight  *int64          `json:"preflight_us"`
				Launch     *int64          `json:"launch_app_us"`
				Foreground *int64          `json:"foreground_us"`
				Stages     json.RawMessage `json:"stages_ms"`
			} `json:"sinapis_timing"`
		}
		if json.Unmarshal(data, &reply) != nil {
			return
		}
		g := reply.Timing
		for _, v := range []*int64{g.Preflight, g.Launch, g.Foreground} {
			if v == nil || *v < 0 || *v > maxOperationTimeout.Microseconds() {
				return
			}
		}
		t.Guest = &GuestLaunchTiming{PreflightUS: *g.Preflight, LaunchAppUS: *g.Launch, ForegroundUS: *g.Foreground, StagesMS: launchStages(g.Stages)}
	}
}
