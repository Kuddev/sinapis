package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"
)

func TestFrameSampleCountsPublicationsAcrossCoalescingAndRebinds(t *testing.T) {
	start := time.Unix(100, 0)
	s := newFrameSample(start, 2*time.Second, 120, 1, 10, 1000)
	s.observe(1, 10, 1000) // A repeated notification adds no frame.
	s.observe(1, 11, 1100)
	s.observe(1, 15, 1500) // Three publications coalesced in the reader.
	s.observe(2, 1, 1600)  // A resize creates a new mapping and initial snapshot.
	s.observe(2, 4, 1900)
	s.observe(1, 50, 2000) // A stale mapping cannot inflate the count.
	s.finish(start.Add(2 * time.Second))
	if s.PublisherUpdates != 8 || s.SequenceGaps != 5 || s.Rebinds != 1 || s.FramesReceived != 5 ||
		s.UpdatesPerSecond != 4 || s.ObservedSeconds != 2 || s.FirstTimestampNS != 1000 || s.LastTimestampNS != 1900 {
		t.Fatalf("incorrect publication sample: %+v", s)
	}
}

func TestCaptureSamplingIdleGuestCompletesWithZeroUpdates(t *testing.T) {
	endpoint, unbound := captureFixture(t, true, false)
	output := filepath.Join(t.TempDir(), "idle-sample")
	err := run(context.Background(), []string{"--qmp", endpoint, "--bundle", t.TempDir(),
		"--output", output, "--timeout", "2s", "--sample-duration", "50ms", "--fps", "120"}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	report := readReport(t, output)
	s := report.Sampling
	if !report.FrameObserved || s == nil || !s.Complete || s.RequestedFPS != 120 ||
		s.FramesReceived != 1 || s.PublisherUpdates != 0 || s.UpdatesPerSecond != 0 || s.ObservedSeconds < 0.05 {
		t.Fatalf("idle snapshot inflated FPS or prevented completion: %+v, %+v", report, s)
	}
	if unbound.Load() != 1 {
		t.Fatal("sampling did not release the display")
	}
}

func TestCaptureInterruptedSamplingKeepsScreenshotAndPartialEvidence(t *testing.T) {
	endpoint, unbound := captureFixture(t, true, false)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	report, err := capture(ctx, endpoint, t.TempDir(), t.TempDir(), captureOptions{FPS: 120, SampleDuration: time.Second})
	if !errors.Is(err, context.DeadlineExceeded) || !report.FrameObserved || report.PNGSHA256 == "" ||
		report.Sampling == nil || report.Sampling.Complete || report.Sampling.ObservedSeconds <= 0 {
		t.Fatalf("interrupted sample lost its evidence: %+v, %v", report, err)
	}
	if unbound.Load() != 1 {
		t.Fatal("interrupted sampling did not release the display")
	}
}
