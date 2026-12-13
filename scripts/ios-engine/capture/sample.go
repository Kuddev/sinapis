package main

import (
	"time"

	"github.com/Kuddev/sinapis/internal/framebus"
)

// Sequence deltas count native publications even when the bounded reader
// coalesces updates. A new mapping's initial snapshot is only a baseline.
type frameSample struct {
	RequestedFPS     uint32  `json:"requested_fps_limit"`
	RequestedSeconds float64 `json:"requested_seconds"`
	ObservedSeconds  float64 `json:"observed_seconds"`
	Complete         bool    `json:"complete"`
	FramesReceived   uint64  `json:"frames_received"`
	PublisherUpdates uint64  `json:"publisher_updates"`
	SequenceGaps     uint64  `json:"sequence_gaps"`
	Rebinds          uint64  `json:"rebinds"`
	UpdatesPerSecond float64 `json:"published_updates_per_second"`
	ContentChanges   uint64  `json:"observed_content_changes"`
	UnchangedFrames  uint64  `json:"unchanged_frames"`
	ChangesPerSecond float64 `json:"observed_content_changes_per_second"`
	FirstTimestampNS uint64  `json:"first_timestamp_ns"`
	LastTimestampNS  uint64  `json:"last_timestamp_ns"`

	started              time.Time
	generation, sequence uint64
	pixelsSeen           bool
	lastPixels           [32]byte
	width, height        int
}

func newFrameSample(now time.Time, duration time.Duration, fps uint32, generation, sequence, timestamp uint64) *frameSample {
	return &frameSample{RequestedFPS: fps, RequestedSeconds: duration.Seconds(),
		FramesReceived: 1, FirstTimestampNS: timestamp, LastTimestampNS: timestamp,
		started: now, generation: generation, sequence: sequence}
}

func (s *frameSample) observe(generation, sequence, timestamp uint64) bool {
	if generation < s.generation || (generation == s.generation && sequence <= s.sequence) {
		return false
	}
	if generation != s.generation {
		s.Rebinds++
	} else {
		delta := sequence - s.sequence
		s.PublisherUpdates += delta
		s.SequenceGaps += delta - 1
	}
	s.FramesReceived++
	s.generation, s.sequence, s.LastTimestampNS = generation, sequence, timestamp
	return true
}

// Count only pixel changes actually received, excluding padding and alpha.
// Coalesced frames cannot establish how often the guest rendered new content.
func (s *frameSample) observePixels(frame *framebus.Frame) [32]byte {
	digest := rgbHash(frame)
	if s.pixelsSeen {
		if digest != s.lastPixels || frame.Width != s.width || frame.Height != s.height {
			s.ContentChanges++
		} else {
			s.UnchangedFrames++
		}
	}
	s.pixelsSeen, s.lastPixels = true, digest
	s.width, s.height = frame.Width, frame.Height
	return digest
}

func (s *frameSample) finish(now time.Time) {
	s.ObservedSeconds = now.Sub(s.started).Seconds()
	if s.ObservedSeconds > 0 {
		s.UpdatesPerSecond = float64(s.PublisherUpdates) / s.ObservedSeconds
		s.ChangesPerSecond = float64(s.ContentChanges) / s.ObservedSeconds
	}
}
