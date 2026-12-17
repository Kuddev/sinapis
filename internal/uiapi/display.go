package uiapi

import (
	"context"
	"errors"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/framebus"
)

// Input capability names describe operations verified by the backend. Mapping
// code in a client does not grant an engine or guest these capabilities.
const (
	InputTouch      = "input.touch"
	InputMultitouch = "input.multitouch"
	InputKeyboard   = "input.keyboard"
)

// The first input may reconnect and enumerate a guest HID device (up to 5 s).
// Keep that allowance through both local and RPC clients; later input retains
// the short deadline so a stalled transport cannot hold the input queue open.
const (
	DisplayFirstInputTimeout = 7 * time.Second
	DisplayInputTimeout      = 2 * time.Second
)

// 首次按键和首次按下触点可能分属不同批次，键盘不能消耗触屏枚举的时间。
type DisplayInputBudget struct {
	started, touched bool
}

func (b *DisplayInputBudget) Timeout(events []*agentv1.InputEvent) time.Duration {
	first := !b.started
	b.started = true
	if !b.touched {
		for _, event := range events {
			if t := event.GetTouch(); t != nil && t.Phase == agentv1.Touch_BEGIN {
				b.touched = true
				return DisplayFirstInputTimeout
			}
		}
	}
	if first {
		return DisplayFirstInputTimeout
	}
	return DisplayInputTimeout
}

// DisplayBackend is the optional native display boundary. OpenDisplay runs off
// the window thread. Implementations subscribe to the shared frame bus through
// the daemon and route human input through the same agent v1 contract as AI.
type DisplayBackend interface {
	OpenDisplay(context.Context, DisplayRequest) (DisplaySession, error)
}

// DisplayBackendFunc connects a host's display opener to the API independently
// of its general Backend. The session and its frame leases pass through unchanged.
type DisplayBackendFunc func(context.Context, DisplayRequest) (DisplaySession, error)

func (f DisplayBackendFunc) OpenDisplay(ctx context.Context, request DisplayRequest) (DisplaySession, error) {
	if f == nil {
		return nil, errors.New("display backend is not configured")
	}
	return f(ctx, request)
}

type DisplayRequest struct {
	ID      string
	Display uint32
	FPS     uint32
	Scale   uint32 // 1, 2 or 4: the full frame, half size or quarter size
	// Interactive requests early input preparation. It never grants input rights.
	Interactive bool
}

// DisplayFrame retains a frame-bus lease. Frame and its pixels stay immutable
// until Release; Release is nonblocking, safe on any thread and called once.
// A nil Release denotes an owned immutable snapshot.
type DisplayFrame struct {
	Frame *Frame
	// Dirty is leased with Frame and relative to the preceding sequence in
	// this mapping. A missing base or empty list requires a full repaint.
	Dirty []framebus.Rect
	// Texture is local to this mapping. The renderer must acquire the
	// descriptor's exact sequence or draw Frame.BGRA instead.
	Texture framebus.SharedTexture
	// Descriptor names the shared frame held by Release. Local backends may
	// also supply Frame; gRPC transmits Descriptor only and maps it client-side.
	Descriptor *FrameDescriptor
	Release    func()
}

// FrameDescriptor identifies an exact immutable F7 slot by its sequence, even
// after the producer has published a newer slot. Generation changes with the
// mapping; Revision increases across generations within this display session.
type FrameDescriptor struct {
	Path                           string
	Generation, Sequence, Revision uint64
	Width, Height, Stride          uint32
	TimestampNS                    uint64
	ABIVersion, Format             uint32
}

const (
	FrameABIVersion      uint32 = 1
	FrameBGRA8           uint32 = 1
	DisplayMaxInFlight          = 2
	DisplayMaxInputBatch        = 256
)

type DisplayUpdate struct {
	Frame          *DisplayFrame
	PixelsPerPoint float32
	HealthKnown    bool
	Healthy        bool
	Err            error
	// Non-nil replaces the session's input capabilities; never infer these
	// from a client's mapping code. Backends still enforce capabilities in Send.
	Capabilities map[string]Capability
}

// DisplayInput is ordered within a session. Exactly one of Events and Button
// is set. Button names are home, multitask, lock, volume_up, volume_down,
// rotate_left and rotate_right; each requires its own button.<name> capability.
type DisplayInput struct {
	Events []*agentv1.InputEvent
	Button string
}

// DisplaySession owns the subscription and the input device. Updates closes on
// disconnect. Send honors cancellation; Close unsubscribes and releases every
// pressed key and touch owned by this session, including after a failed Send.
// These operations run off the window thread. Outstanding frame leases survive
// Close and keep their mapping valid until Release. Remote Close acknowledges
// unsubscribe before returning but keeps its release channel alive until the
// caller releases all delivered frames. It must not wait for those releases.
type DisplaySession interface {
	Updates() <-chan DisplayUpdate
	Send(context.Context, DisplayInput) error
	Close() error
}
