package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"
)

func TestCaptureSwipePacesMovesAndReleasesAtDestination(t *testing.T) {
	for _, cancelOnMove := range []bool{false, true} {
		name := "complete"
		if cancelOnMove {
			name = "cancel during move"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type input struct {
				Type string
				Data struct {
					Axis   string
					Value  int
					Button string
					Down   bool
				}
			}
			commands := make(chan []input, 64)
			published := false
			endpoint, unbound := captureFixture(t, true, false, func(path string, events []json.RawMessage) (uint64, error) {
				inputs := make([]input, len(events))
				for i, value := range events {
					if err := json.Unmarshal(value, &inputs[i]); err != nil {
						return 0, err
					}
				}
				commands <- inputs
				if len(inputs) == 2 {
					if cancelOnMove {
						cancel()
					} else if !published {
						published = true
						return 2, publishTapResponse(path)
					}
				}
				return 0, nil
			})
			output := filepath.Join(t.TempDir(), "swipe")
			err := run(ctx, []string{"--qmp", endpoint, "--bundle", t.TempDir(), "--output", output,
				"--timeout", "2s", "--sample-duration", "400ms", "--swipe", "0.5,0.8,0.5,0.2",
				"--swipe-duration", "100ms"}, io.Discard, io.Discard)
			report := readReport(t, output)
			var actual [][]input
			for len(commands) > 0 {
				actual = append(actual, <-commands)
			}
			if len(actual) < 3 || len(actual[0]) != 3 || !actual[0][2].Data.Down ||
				len(actual[len(actual)-1]) != 3 || actual[len(actual)-1][2].Data.Down || unbound.Load() != 1 {
				t.Fatalf("swipe did not pair begin/release: %+v, %v", actual, err)
			}
			if cancelOnMove {
				if !errors.Is(err, context.Canceled) || report.Input.Acknowledged || report.Sampling.Complete {
					t.Fatalf("cancelled swipe claimed completion: %+v, %v", report, err)
				}
				return
			}
			last := actual[len(actual)-1]
			if err != nil || last[0].Data.Value != 16384 || last[1].Data.Value != 6553 ||
				!report.Input.Acknowledged || report.Input.Kind != "swipe" || report.Input.RequestedMS != 100 ||
				report.Input.AcknowledgeMS < 100 || report.Input.EventsAccepted != uint64(len(actual)) ||
				report.Input.FirstChangeMS == nil || report.Sampling.PublisherUpdates != 1 || !report.Sampling.Complete {
				t.Fatalf("incorrect swipe evidence: %+v, %+v, %v", report, report.Input, err)
			}
			for i := 1; i < len(actual)-1; i++ {
				if len(actual[i]) != 2 || actual[i][1].Data.Value > actual[i-1][1].Data.Value {
					t.Fatalf("move order is not monotonic: %+v", actual)
				}
			}
		})
	}
}

func TestSwipeRejectsUnboundedOrAmbiguousActions(t *testing.T) {
	for _, test := range []struct {
		tap, swipe       string
		duration, sample time.Duration
	}{
		{"0.5,0.5", "0,0,1,1", time.Second, 2 * time.Second},
		{"", "0,0,1", time.Second, 2 * time.Second},
		{"", "0,0,0,0", time.Second, 2 * time.Second},
		{"", "0,0,2,1", time.Second, 2 * time.Second},
		{"", "0,0,1,1", 0, time.Second},
		{"", "0,0,1,1", 11 * time.Second, 12 * time.Second},
		{"", "0,0,1,1", time.Second, time.Second},
	} {
		if _, err := parseGesture(test.tap, test.swipe, test.duration, test.sample); err == nil {
			t.Fatalf("accepted invalid gesture: %+v", test)
		}
	}
}
