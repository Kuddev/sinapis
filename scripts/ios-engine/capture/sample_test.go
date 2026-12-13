package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/framebus"
)

func TestFrameSampleSeparatesRepeatedPublicationsFromPixelChanges(t *testing.T) {
	start := time.Unix(100, 0)
	s := newFrameSample(start, 2*time.Second, 120, 1, 1, 1000)
	frame := &framebus.Frame{Width: 2, Height: 1, Stride: 12, Pixels: []byte{1, 2, 3, 255, 4, 5, 6, 255, 0, 0, 0, 0}}
	s.observePixels(frame)
	observe := func(generation, sequence uint64) {
		if s.observe(generation, sequence, sequence*1000) {
			s.observePixels(frame)
		}
	}
	observe(1, 2)
	frame.Pixels[3], frame.Pixels[8] = 0, 99 // Alpha and row padding are not visible content.
	observe(1, 3)
	frame.Pixels[0]++
	observe(1, 6) // Two coalesced frames cannot be counted as observed changes.
	observe(2, 1) // A fresh mapping with identical pixels is still unchanged.
	frame.Width, frame.Height, frame.Stride = 1, 2, 4
	observe(2, 2) // The same RGB bytes in a different geometry are a change.
	frame.Pixels[0]++
	observe(1, 99) // Ignore stale mappings and duplicate notifications.
	observe(2, 2)
	s.finish(start.Add(2 * time.Second))
	if s.PublisherUpdates != 6 || s.ContentChanges != 2 || s.UnchangedFrames != 3 ||
		s.ChangesPerSecond != 1 || s.UpdatesPerSecond != 3 || s.FramesReceived != 6 {
		t.Fatalf("publication rate confused with visible changes: %+v", s)
	}
}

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
