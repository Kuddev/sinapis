package main

import (
	"slices"
	"time"

	"github.com/Kuddev/sinapis/internal/framebus"
)

// Elapsed publisher time between observed RGB changes. The initial
// screenshot and the delay before the first change are outside this sample.
type contentIntervals struct {
	Count    int     `json:"count"`
	P50MS    float64 `json:"p50_ms"`
	P95MS    float64 `json:"p95_ms"`
	MaxMS    float64 `json:"max_ms"`
	Over33MS int     `json:"over_33ms"`
}

// Sequence deltas count native publications even when the bounded reader
// coalesces updates. A new mapping's initial snapshot is only a baseline.
type frameSample struct {
	RequestedFPS     uint32            `json:"requested_fps_limit"`
	RequestedSeconds float64           `json:"requested_seconds"`
	ObservedSeconds  float64           `json:"observed_seconds"`
	Complete         bool              `json:"complete"`
	FramesReceived   uint64            `json:"frames_received"`
	PublisherUpdates uint64            `json:"publisher_updates"`
	SequenceGaps     uint64            `json:"sequence_gaps"`
	Rebinds          uint64            `json:"rebinds"`
	UpdatesPerSecond float64           `json:"published_updates_per_second"`
	ContentChanges   uint64            `json:"observed_content_changes"`
	UnchangedFrames  uint64            `json:"unchanged_frames"`
	ChangesPerSecond float64           `json:"observed_content_changes_per_second"`
	FirstTimestampNS uint64            `json:"first_timestamp_ns"`
	LastTimestampNS  uint64            `json:"last_timestamp_ns"`
	ContentIntervals *contentIntervals `json:"content_intervals,omitempty"`

	started              time.Time
	generation, sequence uint64
	pixelsSeen           bool
	lastPixels           [32]byte
	width, height        int
	lastChangeNS         uint64
	intervalsNS          []uint64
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
	// A missed publication may itself contain a change. Never count that
	// gap, a rebind or a clock discontinuity as a measured render stall.
	if generation != s.generation || sequence != s.sequence+1 || timestamp <= s.LastTimestampNS {
		s.lastChangeNS = 0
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
			if s.lastChangeNS != 0 {
				s.intervalsNS = append(s.intervalsNS, s.LastTimestampNS-s.lastChangeNS)
			}
			s.lastChangeNS = s.LastTimestampNS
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
	if n := len(s.intervalsNS); n > 0 {
		slices.Sort(s.intervalsNS)
		// Nearest rank keeps the reported tail on an observed interval.
		percentile := func(p int) float64 {
			return float64(s.intervalsNS[(n*p-1)/100]) / float64(time.Millisecond)
		}
		firstLong, _ := slices.BinarySearch(s.intervalsNS, uint64(33*time.Millisecond)+1)
		s.ContentIntervals = &contentIntervals{Count: n, P50MS: percentile(50),
			P95MS: percentile(95), MaxMS: percentile(100), Over33MS: n - firstLong}
	}
}
