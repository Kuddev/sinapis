package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/framebus"
)

func captureFixture(t *testing.T, publish, uniform bool, inputHook ...func(string, []json.RawMessage) (uint64, error)) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var unbound atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		encoder, decoder := json.NewEncoder(conn), json.NewDecoder(conn)
		encoder.Encode(map[string]any{"QMP": map[string]any{}})
		var path string
		for {
			var request struct {
				ID        uint64
				Execute   string
				Arguments struct {
					Path   string
					Events []json.RawMessage
				}
			}
			if decoder.Decode(&request) != nil {
				return
			}
			result := map[string]any{}
			switch request.Execute {
			case "x-sinapis-display-info":
				width, height := 0, 0
				if publish {
					width, height = 3, 2
				}
				result = map[string]any{"width": width, "height": height}
			case "x-sinapis-display-bind":
				path = request.Arguments.Path
				if err := publishCapturePixels(request.Arguments.Path, uniform); err != nil {
					t.Error(err)
					return
				}
				encoder.Encode(map[string]any{"event": "SINAPIS_FRAME", "data": map[string]any{"display": 0, "seq": 1}})
			case "input-send-event":
				if len(inputHook) > 0 {
					sequence, err := inputHook[0](path, request.Arguments.Events)
					if err != nil {
						t.Error(err)
						return
					}
					if sequence > 0 {
						encoder.Encode(map[string]any{"event": "SINAPIS_FRAME", "data": map[string]any{"display": 0, "seq": sequence}})
					}
				}
			case "x-sinapis-display-unbind":
				unbound.Add(1)
			}
			if encoder.Encode(map[string]any{"return": result, "id": request.ID}) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("capture left the QMP connection open")
		}
	})
	return "tcp://" + listener.Addr().String(), &unbound
}

// Publish deterministic pixels through the real shared file and production reader.
func publishCapturePixels(path string, uniform bool) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	stride, _, err := framebus.Layout(3, 2)
	if err != nil {
		return err
	}
	pixels := bytes.Repeat([]byte{0xEE}, stride*2)
	for y := range 2 {
		for x := range 3 {
			copy(pixels[y*stride+x*4:], []byte{byte(30 + x), byte(20 + y), byte(10 + x + y), 255})
			if uniform {
				// Padding and alpha may vary without adding visible RGB content.
				copy(pixels[y*stride+x*4:], []byte{0, 0, 0, byte(128 + x + y)})
			}
		}
	}
	if _, err := f.WriteAt(pixels, framebus.HeaderBytes); err != nil {
		return err
	}
	var slot [320]byte
	binary.LittleEndian.PutUint64(slot[8:], 1)
	binary.LittleEndian.PutUint64(slot[16:], 987654321)
	if _, err := f.WriteAt(slot[:], 128); err != nil {
		return err
	}
	var sequence [8]byte
	binary.LittleEndian.PutUint64(sequence[:], 1)
	_, err = f.WriteAt(sequence[:], 16)
	return err
}

func readReport(t *testing.T, directory string) captureReport {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "capture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report captureReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestCaptureFrameWritesPixelsAndEvidence(t *testing.T) {
	endpoint, unbound := captureFixture(t, true, false)
	bundle := t.TempDir()
	output := filepath.Join(t.TempDir(), "capture 芥子")
	args := []string{"--qmp", endpoint, "--bundle", bundle, "--output", output, "--timeout", "2s", "--wait-for-content"}
	var stdout bytes.Buffer
	if err := run(context.Background(), args, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if unbound.Load() != 1 {
		t.Fatal("capture did not release the engine's publisher")
	}
	pixels, err := os.ReadFile(filepath.Join(output, "frame.png"))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(pixels))
	if err != nil {
		t.Fatal(err)
	}
	for y := range 2 {
		for x := range 3 {
			got := color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)
			want := color.NRGBA{R: byte(10 + x + y), G: byte(20 + y), B: byte(30 + x), A: 255}
			if got != want {
				t.Fatalf("PNG changed BGRA pixels or included stride padding at %d,%d: %v", x, y, got)
			}
		}
	}
	report := readReport(t, output)
	hash := sha256.Sum256(pixels)
	if !report.FrameObserved || report.IOSBootVerified || report.Error != "" ||
		report.Width != 3 || report.Height != 2 || report.Sequence != 1 || report.TimestampNS != 987654321 ||
		report.PNGSHA256 != hex.EncodeToString(hash[:]) || report.CapturedAt.IsZero() {
		t.Fatalf("incorrect frame evidence: %+v", report)
	}
	if err := run(context.Background(), args, io.Discard, io.Discard); !errors.Is(err, os.ErrExist) {
		t.Fatal("capture allowed overwriting previous evidence", err)
	}
}

func TestCaptureTimeoutDoesNotClaimFrame(t *testing.T) {
	endpoint, _ := captureFixture(t, false, false)
	output := filepath.Join(t.TempDir(), "no-frame")
	err := run(context.Background(), []string{"--qmp", endpoint, "--bundle", t.TempDir(),
		"--output", output, "--timeout", "100ms"}, io.Discard, io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	report := readReport(t, output)
	if report.FrameObserved || report.IOSBootVerified || report.PNGSHA256 != "" || report.Error == "" {
		t.Fatalf("timeout produced success evidence: %+v", report)
	}
	if _, err := os.Stat(filepath.Join(output, "frame.png")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("timeout left a screenshot", err)
	}
}

func TestCapturePreservesActiveDisplaySession(t *testing.T) {
	bundle := t.TempDir()
	directory := filepath.Join(bundle, ".sinapis-display")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := filelock.Acquire(filepath.Join(directory, "display-0.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	_, err = capture(context.Background(), "tcp://127.0.0.1:1", bundle, t.TempDir(), captureOptions{FPS: 120})
	if !errors.Is(err, filelock.ErrBusy) {
		t.Fatal("capture ignored an existing display binding", err)
	}
}

func TestCaptureWaitForContentSkipsUniformFrame(t *testing.T) {
	for _, wait := range []bool{false, true} {
		t.Run(fmt.Sprint(wait), func(t *testing.T) {
			endpoint, unbound := captureFixture(t, true, true)
			output := filepath.Join(t.TempDir(), "capture")
			args := []string{"--qmp", endpoint, "--bundle", t.TempDir(), "--output", output, "--timeout", "300ms"}
			if wait {
				args = append(args, "--wait-for-content")
			}
			err := run(context.Background(), args, io.Discard, io.Discard)
			report := readReport(t, output)
			if wait {
				if !errors.Is(err, context.DeadlineExceeded) || report.UniformFramesSkipped != 1 || report.FrameObserved {
					t.Fatalf("uniform frame was accepted: %+v, %v", report, err)
				}
				if _, err := os.Stat(filepath.Join(output, "frame.png")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("uniform capture created a screenshot", err)
				}
			} else if err != nil || !report.FrameObserved || report.UniformFramesSkipped != 0 {
				t.Fatalf("default capture rejected uniform pixels: %+v, %v", report, err)
			}
			if unbound.Load() != 1 {
				t.Fatal("capture did not unbind after waiting")
			}
		})
	}
}
