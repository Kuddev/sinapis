package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/Kuddev/sinapis/api/sinapis/agent/v1"
	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/framebus"
)

const tapHold = 80 * time.Millisecond

type tapPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type inputGesture struct {
	Kind       string
	Start, End tapPoint
	Duration   time.Duration
}

type tapResult struct {
	probe *inputProbe
	err   error
}

type inputProbe struct {
	Kind             string    `json:"kind"`
	X                float64   `json:"x"`
	Y                float64   `json:"y"`
	End              *tapPoint `json:"end,omitempty"`
	SentAt           time.Time `json:"sent_at"`
	HoldMS           float64   `json:"hold_ms"`
	RequestedMS      float64   `json:"requested_duration_ms"`
	EventsAccepted   uint64    `json:"events_acknowledged"`
	Acknowledged     bool      `json:"acknowledged"`
	AcknowledgeMS    float64   `json:"acknowledge_ms"`
	FirstChangeMS    *float64  `json:"first_changed_frame_ms,omitempty"`
	AfterSequence    uint64    `json:"after_sequence,omitempty"`
	AfterTimestampNS uint64    `json:"after_timestamp_ns,omitempty"`
	AfterGeneration  uint64    `json:"after_generation,omitempty"`
	AfterPNGSHA256   string    `json:"after_png_sha256,omitempty"`
	started          time.Time
}

func parseTap(value string) (*tapPoint, error) {
	if value == "" {
		return nil, nil
	}
	parts := strings.Split(value, ",")
	if len(parts) != 2 {
		return nil, errors.New("tap requires normalized X,Y in [0,1]")
	}
	var coordinates [2]float64
	for i, part := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return nil, errors.New("tap requires normalized X,Y in [0,1]")
		}
		coordinates[i] = v
	}
	return &tapPoint{X: coordinates[0], Y: coordinates[1]}, nil
}

func parseGesture(tap, swipe string, duration, sample time.Duration) (*inputGesture, error) {
	if tap != "" && swipe != "" {
		return nil, errors.New("select one of tap or swipe")
	}
	if swipe != "" {
		parts := strings.Split(swipe, ",")
		if len(parts) != 4 {
			return nil, errors.New("swipe requires normalized X1,Y1,X2,Y2 in [0,1]")
		}
		start, err := parseTap(strings.Join(parts[:2], ","))
		if err != nil {
			return nil, err
		}
		end, err := parseTap(strings.Join(parts[2:], ","))
		if err != nil {
			return nil, err
		}
		if *start == *end || duration < 50*time.Millisecond || duration > 10*time.Second || sample <= duration {
			return nil, errors.New("swipe needs distinct points, duration 50ms-10s, and a longer sample-duration")
		}
		return &inputGesture{Kind: "swipe", Start: *start, End: *end, Duration: duration}, nil
	}
	point, err := parseTap(tap)
	if err != nil || point == nil {
		return nil, err
	}
	if sample <= tapHold {
		return nil, errors.New("tap requires sample-duration longer than 80ms")
	}
	return &inputGesture{Kind: "tap", Start: *point, End: *point, Duration: tapHold}, nil
}

func newInputProbe(gesture inputGesture, now time.Time) *inputProbe {
	probe := &inputProbe{Kind: gesture.Kind, X: gesture.Start.X, Y: gesture.Start.Y,
		SentAt: now.UTC(), started: now, RequestedMS: float64(gesture.Duration) / float64(time.Millisecond)}
	if gesture.Kind == "tap" {
		probe.HoldMS = probe.RequestedMS
	} else {
		probe.End = &gesture.End
	}
	return probe
}

func waitForInput(ctx context.Context, deadline time.Time) error {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func sendGesture(ctx context.Context, display *engine.NativeDisplay, gesture inputGesture, now time.Time) (*inputProbe, error) {
	probe := newInputProbe(gesture, now)
	send := func(phase agentv1.Touch_Phase, point tapPoint) error {
		pressure := 0.0
		if phase != agentv1.Touch_END {
			pressure = 1
		}
		event := &agentv1.InputEvent{Sequence: probe.EventsAccepted + 1, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{
			Phase: phase, X: point.X, Y: point.Y, Pressure: pressure,
		}}}
		if err := display.SendInput(ctx, []*agentv1.InputEvent{event}); err != nil {
			return err
		}
		probe.EventsAccepted++
		return nil
	}
	if err := send(agentv1.Touch_BEGIN, gesture.Start); err != nil {
		return probe, err
	}
	start := time.Now()
	if gesture.Kind == "swipe" {
		// Pace moves at most 60 Hz. Slow QMP responses advance the position
		// by elapsed time instead of queueing a burst of outdated moves.
		for {
			elapsed := time.Since(start)
			if elapsed >= gesture.Duration {
				break
			}
			next := min(elapsed+time.Second/60, gesture.Duration)
			if err := waitForInput(ctx, start.Add(next)); err != nil {
				return probe, err
			}
			fraction := min(float64(time.Since(start))/float64(gesture.Duration), 1)
			point := tapPoint{X: gesture.Start.X + (gesture.End.X-gesture.Start.X)*fraction,
				Y: gesture.Start.Y + (gesture.End.Y-gesture.Start.Y)*fraction}
			if err := send(agentv1.Touch_MOVE, point); err != nil {
				return probe, err
			}
		}
	} else if err := waitForInput(ctx, start.Add(gesture.Duration)); err != nil {
		return probe, err
	}
	if err := send(agentv1.Touch_END, gesture.End); err != nil {
		return probe, err
	}
	probe.Acknowledged = true
	probe.AcknowledgeMS = float64(time.Since(now)) / float64(time.Millisecond)
	return probe, nil
}

// Ignore row padding and alpha when detecting visible pixel changes.
func rgbHash(frame *framebus.Frame) [32]byte {
	h := sha256.New()
	row := make([]byte, frame.Width*3)
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			copy(row[x*3:x*3+3], frame.Pixels[y*frame.Stride+x*4:y*frame.Stride+x*4+3])
		}
		h.Write(row)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}
