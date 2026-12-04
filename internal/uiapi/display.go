package uiapi

import (
	"context"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
)

// Input capability names describe operations verified by the backend. Mapping
// code in a client does not grant an engine or guest these capabilities.
const (
	InputTouch      = "input.touch"
	InputMultitouch = "input.multitouch"
	InputKeyboard   = "input.keyboard"
)

// DisplayBackend is the optional native display boundary. OpenDisplay runs off
// the window thread. Implementations subscribe to the shared frame bus through
// the daemon and route human input through the same agent v1 contract as AI.
type DisplayBackend interface {
	OpenDisplay(context.Context, DisplayRequest) (DisplaySession, error)
}

type DisplayRequest struct {
	ID      string
	Display uint32
	FPS     uint32
	Scale   uint32 // 1, 2 or 4: the full frame, half size or quarter size
}

// DisplayFrame retains a frame-bus lease. Frame and its pixels stay immutable
// until Release; Release is nonblocking, safe on any thread and called once.
// A nil Release denotes an owned immutable snapshot.
type DisplayFrame struct {
	Frame   *Frame
	Release func()
}

type DisplayUpdate struct {
	Frame          *DisplayFrame
	PixelsPerPoint float32
	HealthKnown    bool
	Healthy        bool
	Err            error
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
// Close and keep their mapping valid until Release.
type DisplaySession interface {
	Updates() <-chan DisplayUpdate
	Send(context.Context, DisplayInput) error
	Close() error
}
