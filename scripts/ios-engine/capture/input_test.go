package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Kuddev/sinapis/internal/framebus"
)

func publishTapResponse(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	stride, _, err := framebus.Layout(3, 2)
	if err != nil {
		return err
	}
	pixels := bytes.Repeat([]byte{100, 150, 200, 255}, stride*2/4)
	if _, err := f.WriteAt(pixels, int64(framebus.HeaderBytes+stride*2)); err != nil {
		return err
	}
	var slot [320]byte
	binary.LittleEndian.PutUint64(slot[8:], 2)
	binary.LittleEndian.PutUint64(slot[16:], 987654999)
	if _, err := f.WriteAt(slot[:], 128+320); err != nil {
		return err
	}
	var published [4]byte
	binary.LittleEndian.PutUint32(published[:], 1)
	if _, err := f.WriteAt(published[:], 24); err != nil {
		return err
	}
	var sequence [8]byte
	binary.LittleEndian.PutUint64(sequence[:], 2)
	_, err = f.WriteAt(sequence[:], 16)
	return err
}

func inputPressed(events []json.RawMessage) (bool, error) {
	if len(events) != 3 {
		return false, fmt.Errorf("expected x, y, button input: %s", events)
	}
	var event struct {
		Type string
		Data struct {
			Button string
			Down   bool
		}
	}
	if err := json.Unmarshal(events[2], &event); err != nil {
		return false, err
	}
	if event.Type != "btn" || event.Data.Button != "left" {
		return false, fmt.Errorf("unexpected button event: %+v", event)
	}
	return event.Data.Down, nil
}

func TestCaptureTapRecordsAcknowledgementAndChangedPixels(t *testing.T) {
	for _, change := range []bool{true, false} {
		t.Run(fmt.Sprint(change), func(t *testing.T) {
			var presses, releases atomic.Int32
			endpoint, unbound := captureFixture(t, true, false, func(path string, events []json.RawMessage) (uint64, error) {
				down, err := inputPressed(events)
				if err != nil {
					return 0, err
				}
				if down {
					presses.Add(1)
				} else {
					releases.Add(1)
					if change {
						return 2, publishTapResponse(path)
					}
				}
				return 0, nil
			})
			output := filepath.Join(t.TempDir(), "tap")
			err := run(context.Background(), []string{"--qmp", endpoint, "--bundle", t.TempDir(),
				"--output", output, "--timeout", "2s", "--sample-duration", "300ms", "--tap", "0.5,0.6"}, io.Discard, io.Discard)
			report := readReport(t, output)
			if report.Input == nil || !report.Input.Acknowledged || report.Input.HoldMS != 80 ||
				presses.Load() != 1 || releases.Load() != 1 || unbound.Load() != 1 {
				t.Fatalf("tap was not completed and released: %+v, %v", report, err)
			}
			if change {
				if err != nil || report.Input.FirstChangeMS == nil || report.Input.AfterSequence != 2 ||
					report.Input.AfterPNGSHA256 == "" || report.Input.AfterPNGSHA256 == report.PNGSHA256 || report.Sampling.PublisherUpdates != 1 ||
					report.Sampling.ContentChanges != 1 || report.Sampling.ChangesPerSecond <= 0 {
					t.Fatalf("changed pixels lost: %+v, %+v, %v", report, report.Input, err)
				}
				if _, err := os.Stat(filepath.Join(output, "after.png")); err != nil {
					t.Fatal(err)
				}
			} else if err == nil || report.Input.FirstChangeMS != nil || report.Input.AfterPNGSHA256 != "" ||
				report.Sampling.ContentChanges != 0 || report.Sampling.ChangesPerSecond != 0 {
				t.Fatalf("QMP acknowledgement claimed a visible response: %+v, %v", report, err)
			}
		})
	}
}

func TestCaptureTapCancellationReleasesPressedTouch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var presses, releases atomic.Int32
	endpoint, _ := captureFixture(t, true, false, func(path string, events []json.RawMessage) (uint64, error) {
		down, err := inputPressed(events)
		if down {
			presses.Add(1)
			cancel()
		} else {
			releases.Add(1)
		}
		return 0, err
	})
	output := filepath.Join(t.TempDir(), "cancelled-tap")
	err := run(ctx, []string{"--qmp", endpoint, "--bundle", t.TempDir(), "--output", output,
		"--timeout", "2s", "--sample-duration", "1s", "--tap", "0.5,0.5"}, io.Discard, io.Discard)
	report := readReport(t, output)
	if !errors.Is(err, context.Canceled) || presses.Load() != 1 || releases.Load() != 1 || report.Input.Acknowledged {
		t.Fatalf("cancelled tap remained pressed or claimed completion: %d/%d, %+v, %v", presses.Load(), releases.Load(), report, err)
	}
}

func TestTapCoordinatesAndVisibleHash(t *testing.T) {
	for _, value := range []string{"1", "0,0,0", "NaN,0", "0,+Inf", "-0.1,0", "0,1.1"} {
		if _, err := parseTap(value); err == nil {
			t.Fatalf("accepted coordinates %q", value)
		}
	}
	a := &framebus.Frame{Width: 1, Height: 1, Stride: 8, Pixels: []byte{10, 20, 30, 0, 1, 2, 3, 4}}
	b := &framebus.Frame{Width: 1, Height: 1, Stride: 8, Pixels: []byte{10, 20, 30, 255, 5, 6, 7, 8}}
	if rgbHash(a) != rgbHash(b) {
		t.Fatal("alpha or row padding counted as a visible response")
	}
	b.Pixels[1]++
	if rgbHash(a) == rgbHash(b) {
		t.Fatal("visible pixel change was ignored")
	}
}
