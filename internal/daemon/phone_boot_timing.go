package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/nativevsock"
)

// BootTimingStage identifies one canonical milestone along the iOS cold-boot /
// resume-to-effective-operation timeline (E01).
type BootTimingStage string

const (
	BootStageStartRequest     BootTimingStage = "start_request"
	BootStageEngineCreate     BootTimingStage = "engine_create"
	BootStageRX               BootTimingStage = "rx"
	BootStageReset            BootTimingStage = "reset"
	BootStageConnect          BootTimingStage = "connect"
	BootStageHTTPFirstByte    BootTimingStage = "http_first_byte"
	BootStageHealth           BootTimingStage = "health"
	BootStageScreenAwake      BootTimingStage = "screen_awake"
	BootStageUnlock           BootTimingStage = "unlock"
	BootStageFirstEffectiveOp BootTimingStage = "first_effective_op"
)

var canonicalBootTimingStages = []BootTimingStage{
	BootStageStartRequest,
	BootStageEngineCreate,
	BootStageRX,
	BootStageReset,
	BootStageConnect,
	BootStageHTTPFirstByte,
	BootStageHealth,
	BootStageScreenAwake,
	BootStageUnlock,
	BootStageFirstEffectiveOp,
}

// BootTimingPoint records a single milestone. Unreached milestones MUST keep
// ElapsedMS == nil and carry an explicit MissingReason (never fabricated 0).
type BootTimingPoint struct {
	Stage         BootTimingStage `json:"stage"`
	Reached       bool            `json:"reached"`
	ElapsedMS     *int64          `json:"elapsed_ms,omitempty"`
	Source        string          `json:"source,omitempty"`
	MissingReason string          `json:"missing_reason,omitempty"`
}

// BootTimingSnapshot is an immutable snapshot of all 10 canonical boot timing
// milestones for an engine process.
type BootTimingSnapshot struct {
	PID    int               `json:"pid"`
	Origin time.Time         `json:"origin,omitempty"`
	Points []BootTimingPoint `json:"points"`
}

// Only attach to the daemon's own boot health/lifecycle milestones. HTTP
// callbacks can outlive their caller, so each milestone is recorded at most
// once per engine process.
type phoneBootTiming struct {
	rx, reset, health func()
	trace             httptrace.ClientTrace

	mu            sync.Mutex
	out           io.Writer
	origin        time.Time
	pid           int
	emitAllStages bool
	points        map[BootTimingStage]BootTimingPoint
}

func legacyLogStageName(stage BootTimingStage) string {
	switch stage {
	case BootStageRX:
		return "rx_ready"
	case BootStageReset:
		return "vsock_reset"
	case BootStageConnect:
		return "vsock_connected"
	case BootStageHTTPFirstByte:
		return "http_first_byte"
	case BootStageHealth:
		return "health_ok"
	case BootStageUnlock:
		return "unlock_ok"
	default:
		return string(stage)
	}
}

func newPhoneBootTiming(out io.Writer, start time.Time, pid int) *phoneBootTiming {
	return newPhoneBootTimingWithOrigin(out, start, time.Time{}, pid, false)
}

func newPhoneBootTimingWithOrigin(out io.Writer, origin, engineCreated time.Time, pid int, emitAllStages bool) *phoneBootTiming {
	b := &phoneBootTiming{
		out:           out,
		origin:        origin,
		pid:           pid,
		emitAllStages: emitAllStages,
		points:        make(map[BootTimingStage]BootTimingPoint, len(canonicalBootTimingStages)),
	}
	for _, stage := range canonicalBootTimingStages {
		b.points[stage] = BootTimingPoint{
			Stage:         stage,
			MissingReason: "not_reached",
		}
	}
	if emitAllStages && !origin.IsZero() {
		b.recordAt(BootStageStartRequest, origin, "daemon.start_request")
	} else {
		b.setMissingReason(BootStageStartRequest, "origin_not_supplied")
	}
	if !engineCreated.IsZero() {
		b.recordAt(BootStageEngineCreate, engineCreated, "daemon.engine_create")
	} else {
		b.setMissingReason(BootStageEngineCreate, "engine_create_not_supplied")
	}

	b.rx = sync.OnceFunc(func() { b.recordNow(BootStageRX, "qmp.vsock_rx") })
	b.reset = sync.OnceFunc(func() { b.recordNow(BootStageReset, "vsock.guest_reset") })
	b.health = sync.OnceFunc(func() { b.recordNow(BootStageHealth, "guest.health") })
	connected := sync.OnceFunc(func() { b.recordNow(BootStageConnect, "httptrace.got_conn") })
	firstByte := sync.OnceFunc(func() { b.recordNow(BootStageHTTPFirstByte, "httptrace.first_byte") })
	b.trace = httptrace.ClientTrace{
		GotConn:              func(httptrace.GotConnInfo) { connected() },
		GotFirstResponseByte: firstByte,
	}
	return b
}

func (b *phoneBootTiming) recordNow(stage BootTimingStage, source string) {
	if b == nil {
		return
	}
	b.recordAt(stage, time.Now(), source)
}

func (b *phoneBootTiming) recordAt(stage BootTimingStage, at time.Time, source string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, ok := b.points[stage]; ok && cur.Reached {
		return
	}
	elapsed := at.Sub(b.origin).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	b.points[stage] = BootTimingPoint{
		Stage:     stage,
		Reached:   true,
		ElapsedMS: &elapsed,
		Source:    source,
	}
	if b.out != nil {
		if b.emitAllStages {
			fmt.Fprintf(b.out, "ios_boot pid=%d stage=%s elapsed_ms=%d source=%s\n", b.pid, legacyLogStageName(stage), elapsed, source)
		} else {
			fmt.Fprintf(b.out, "ios_boot pid=%d stage=%s elapsed_ms=%d\n", b.pid, legacyLogStageName(stage), elapsed)
		}
	}
}

func (b *phoneBootTiming) setMissingReason(stage BootTimingStage, reason string) {
	if b == nil || reason == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := b.points[stage]
	if cur.Reached {
		return
	}
	cur.Stage = stage
	cur.MissingReason = reason
	b.points[stage] = cur
}

func (b *phoneBootTiming) markScreenAwake(source string) {
	if b == nil {
		return
	}
	if source == "" {
		source = "guest.screen"
	}
	b.recordNow(BootStageScreenAwake, source)
}

func (b *phoneBootTiming) markUnlock(source string) {
	if b == nil {
		return
	}
	if source == "" {
		source = "guest.screen_unlock"
	}
	b.recordNow(BootStageUnlock, source)
}

func (b *phoneBootTiming) markFirstEffectiveOp(source string) {
	if b == nil {
		return
	}
	if source == "" {
		source = "guest.control"
	}
	b.recordNow(BootStageFirstEffectiveOp, source)
}

func (b *phoneBootTiming) snapshot() BootTimingSnapshot {
	if b == nil {
		return BootTimingSnapshot{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := BootTimingSnapshot{
		PID:    b.pid,
		Origin: b.origin,
		Points: make([]BootTimingPoint, 0, len(canonicalBootTimingStages)),
	}
	for _, stage := range canonicalBootTimingStages {
		pt := b.points[stage]
		if pt.Reached && pt.ElapsedMS != nil {
			v := *pt.ElapsedMS
			pt.ElapsedMS = &v
		} else {
			// Never fabricate 0 for unreached milestones.
			pt.ElapsedMS = nil
			if pt.MissingReason == "" {
				pt.MissingReason = "not_reached"
			}
		}
		out.Points = append(out.Points, pt)
	}
	return out
}

func (b *phoneBootTiming) observe(ctx context.Context, probe guestProbe) error {
	// WithClientTrace may compose hooks with a caller's trace. Never mutate
	// the shared callbacks or retain previous requests across retries.
	trace := b.trace
	err := probe.Health(httptrace.WithClientTrace(ctx, &trace))
	if ctx.Err() == nil {
		switch {
		case errors.Is(err, nativevsock.ErrGuestReset):
			b.reset()
		case err == nil:
			b.health()
		}
	}
	return err
}
