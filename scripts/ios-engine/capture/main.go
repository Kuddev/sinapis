// Command capture exports a frame from a running native engine for host acceptance.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/framebus"
)

type captureReport struct {
	Schema               int          `json:"schema"`
	Source               string       `json:"source"`
	QMP                  string       `json:"qmp"`
	FrameObserved        bool         `json:"frame_observed"`
	IOSBootVerified      bool         `json:"ios_boot_verified"`
	CapturedAt           time.Time    `json:"captured_at,omitempty"`
	Width                int          `json:"width,omitempty"`
	Height               int          `json:"height,omitempty"`
	Sequence             uint64       `json:"sequence,omitempty"`
	TimestampNS          uint64       `json:"timestamp_ns,omitempty"`
	Generation           uint64       `json:"generation,omitempty"`
	UniformFramesSkipped uint64       `json:"uniform_frames_skipped,omitempty"`
	Sampling             *frameSample `json:"sampling,omitempty"`
	Input                *inputProbe  `json:"input,omitempty"`
	PNGSHA256            string       `json:"png_sha256,omitempty"`
	Error                string       `json:"error,omitempty"`
}

// PNG encoding reads the shared pixels while the frame's lease is held.
type bgraImage struct{ frame *framebus.Frame }

func (b bgraImage) ColorModel() color.Model { return color.NRGBAModel }
func (b bgraImage) Bounds() image.Rectangle {
	return image.Rect(0, 0, b.frame.Width, b.frame.Height)
}
func (b bgraImage) At(x, y int) color.Color {
	if !image.Pt(x, y).In(b.Bounds()) {
		return color.NRGBA{}
	}
	offset := y*b.frame.Stride + x*4
	p := b.frame.Pixels[offset : offset+4]
	return color.NRGBA{R: p[2], G: p[1], B: p[0], A: p[3]}
}

func uniformFrame(frame *framebus.Frame) bool {
	first := frame.Pixels[:3]
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			p := frame.Pixels[y*frame.Stride+x*4:]
			if p[0] != first[0] || p[1] != first[1] || p[2] != first[2] {
				return false
			}
		}
	}
	return true
}

type captureOptions struct {
	WaitForContent bool
	SampleDuration time.Duration
	FPS            uint32
	Gesture        *inputGesture
}

func capturePNG(output, name string, frame *framebus.Frame, report *captureReport, generation uint64) error {
	defer frame.Release()
	path := filepath.Join(output, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	err = png.Encode(io.MultiWriter(file, hash), bgraImage{frame})
	err = errors.Join(err, file.Close())
	if err != nil {
		os.Remove(path)
		return err
	}
	report.FrameObserved, report.CapturedAt = true, time.Now().UTC()
	report.Width, report.Height = frame.Width, frame.Height
	report.Sequence, report.TimestampNS, report.Generation = frame.Sequence, frame.TimestampNS, generation
	report.PNGSHA256 = hex.EncodeToString(hash.Sum(nil))
	return nil
}

func capture(ctx context.Context, endpoint, bundle, output string, options captureOptions) (report captureReport, err error) {
	report = captureReport{Schema: 1, Source: "native-qmp-shared-frame", QMP: endpoint}
	// Use the daemon's lock namespace so a capture cannot steal an active UI binding.
	session, err := engine.OpenNativeDisplay(ctx, endpoint, filepath.Join(bundle, ".sinapis-display"), 0, options.FPS, 1)
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	var timer *time.Timer
	var sampled <-chan time.Time
	var baseline [32]byte
	var inputDone <-chan tapResult
	inputCtx, cancelInput := context.WithCancel(ctx)
	defer cancelInput()
	defer func() {
		if timer != nil {
			timer.Stop()
			report.Sampling.finish(time.Now())
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return report, ctx.Err()
		case <-sampled:
			report.Sampling.Complete = true
			if report.Input != nil && !report.Input.Acknowledged {
				return report, errors.New("input did not finish before sampling ended")
			}
			if report.Input != nil && report.Input.FirstChangeMS == nil {
				return report, errors.New("input was acknowledged but no changed frame was observed during sampling")
			}
			return report, nil
		case result := <-inputDone:
			inputDone = nil
			report.Input.Acknowledged, report.Input.AcknowledgeMS = result.probe.Acknowledged, result.probe.AcknowledgeMS
			report.Input.EventsAccepted = result.probe.EventsAccepted
			if result.err != nil {
				return report, result.err
			}
		case update, ok := <-session.Updates():
			if !ok {
				if ctx.Err() != nil {
					return report, ctx.Err()
				}
				return report, errors.New("native display closed before capture")
			}
			if update.Err != nil {
				if update.Frame != nil {
					update.Frame.Release()
				}
				return report, update.Err
			}
			frame := update.Frame
			if frame == nil {
				continue
			}
			if report.Sampling != nil {
				if !report.Sampling.observe(update.Generation, frame.Sequence, frame.TimestampNS) {
					frame.Release()
					continue
				}
				digest := report.Sampling.observePixels(frame)
				if probe := report.Input; probe != nil && probe.FirstChangeMS == nil &&
					(frame.Width != report.Width || frame.Height != report.Height || digest != baseline) {
					elapsed := float64(time.Since(probe.started)) / float64(time.Millisecond)
					var after captureReport
					if err := capturePNG(output, "after.png", frame, &after, update.Generation); err != nil {
						return report, err
					}
					probe.FirstChangeMS, probe.AfterSequence, probe.AfterTimestampNS = &elapsed, after.Sequence, after.TimestampNS
					probe.AfterGeneration, probe.AfterPNGSHA256 = after.Generation, after.PNGSHA256
					continue
				}
				frame.Release()
				continue
			}
			if options.WaitForContent && uniformFrame(frame) {
				report.UniformFramesSkipped++
				frame.Release()
				continue
			}
			if options.SampleDuration > 0 {
				report.Sampling = newFrameSample(time.Now(), options.SampleDuration, options.FPS,
					update.Generation, frame.Sequence, frame.TimestampNS)
				baseline = report.Sampling.observePixels(frame)
				timer = time.NewTimer(options.SampleDuration)
				sampled = timer.C
			}
			if err := capturePNG(output, "frame.png", frame, &report, update.Generation); err != nil {
				return report, err
			}
			if options.Gesture != nil {
				now, gesture := time.Now(), *options.Gesture
				report.Input = newInputProbe(gesture, now)
				result := make(chan tapResult, 1)
				inputDone = result
				go func() {
					probe, err := sendGesture(inputCtx, session, gesture, now)
					result <- tapResult{probe, err}
				}()
			}
			if report.Sampling == nil {
				return report, nil
			}
		}
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("sinapis-frame-capture", flag.ContinueOnError)
	flags.SetOutput(stderr)
	endpoint := flags.String("qmp", "", "running engine's local QMP endpoint")
	bundle := flags.String("bundle", "", "selected VM bundle directory")
	output := flags.String("output", "", "new directory for frame.png and capture.json")
	timeout := flags.Duration("timeout", 10*time.Minute, "maximum total wait for capture and sampling")
	waitForContent := flags.Bool("wait-for-content", false, "skip frames containing only one RGB color while waiting for visible content")
	sampleDuration := flags.Duration("sample-duration", 0, "observe publisher updates for this duration after the first captured frame")
	fps := flags.Uint("fps", framebus.DefaultFPS, "publisher rate limit while observing frames (1-240)")
	tap := flags.String("tap", "", "tap normalized X,Y after capture and save the first changed frame (requires sample-duration)")
	swipe := flags.String("swipe", "", "swipe normalized X1,Y1,X2,Y2 during sampling (exclusive with tap)")
	swipeDuration := flags.Duration("swipe-duration", 500*time.Millisecond, "swipe travel time, 50ms-10s and shorter than sample-duration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *endpoint == "" || *bundle == "" || *output == "" || *timeout <= 0 {
		return errors.New("--qmp, --bundle, --output and a positive timeout are required")
	}
	if *sampleDuration < 0 || *sampleDuration >= *timeout || *fps < 1 || *fps > 240 {
		return errors.New("sample-duration must be nonnegative and shorter than timeout; fps must be 1-240")
	}
	gesture, err := parseGesture(*tap, *swipe, *swipeDuration, *sampleDuration)
	if err != nil {
		return err
	}
	*bundle, err = filepath.Abs(*bundle)
	if err != nil {
		return err
	}
	if info, err := os.Stat(*bundle); err != nil || !info.IsDir() {
		return errors.New("selected VM bundle directory does not exist")
	}
	*output, err = filepath.Abs(*output)
	if err != nil {
		return err
	}
	if err = os.Mkdir(*output, 0700); err != nil {
		return fmt.Errorf("capture requires a new output directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	report, err := capture(ctx, *endpoint, *bundle, *output, captureOptions{
		WaitForContent: *waitForContent, SampleDuration: *sampleDuration, FPS: uint32(*fps), Gesture: gesture,
	})
	if err != nil {
		report.Error = err.Error()
	}
	data, encodeErr := json.MarshalIndent(report, "", "  ")
	if encodeErr != nil {
		return errors.Join(err, encodeErr)
	}
	err = errors.Join(err, os.WriteFile(filepath.Join(*output, "capture.json"), append(data, '\n'), 0600))
	if err == nil {
		_, err = fmt.Fprintln(stdout, filepath.Join(*output, "frame.png"))
	}
	return err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
