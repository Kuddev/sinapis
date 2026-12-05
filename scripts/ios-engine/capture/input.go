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

type tapPoint struct{ X, Y float64 }

type tapResult struct {
	probe *inputProbe
	err   error
}

type inputProbe struct {
	X                float64   `json:"x"`
	Y                float64   `json:"y"`
	SentAt           time.Time `json:"sent_at"`
	HoldMS           float64   `json:"hold_ms"`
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

func newInputProbe(point tapPoint, now time.Time) *inputProbe {
	return &inputProbe{X: point.X, Y: point.Y, SentAt: now.UTC(), started: now, HoldMS: float64(tapHold / time.Millisecond)}
}

func sendTap(ctx context.Context, display *engine.NativeDisplay, point tapPoint, now time.Time) (*inputProbe, error) {
	probe := newInputProbe(point, now)
	event := func(sequence uint64, phase agentv1.Touch_Phase) *agentv1.InputEvent {
		pressure := 0.0
		if phase == agentv1.Touch_BEGIN {
			pressure = 1
		}
		return &agentv1.InputEvent{Sequence: sequence, Event: &agentv1.InputEvent_Touch{Touch: &agentv1.Touch{
			Phase: phase, X: point.X, Y: point.Y, Pressure: pressure,
		}}}
	}
	if err := display.SendInput(ctx, []*agentv1.InputEvent{event(1, agentv1.Touch_BEGIN)}); err != nil {
		return probe, err
	}
	timer := time.NewTimer(tapHold)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return probe, ctx.Err() // Closing the display releases the outstanding touch.
	case <-timer.C:
	}
	if err := display.SendInput(ctx, []*agentv1.InputEvent{event(2, agentv1.Touch_END)}); err != nil {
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
