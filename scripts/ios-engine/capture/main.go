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
	Schema               int       `json:"schema"`
	Source               string    `json:"source"`
	QMP                  string    `json:"qmp"`
	FrameObserved        bool      `json:"frame_observed"`
	IOSBootVerified      bool      `json:"ios_boot_verified"`
	CapturedAt           time.Time `json:"captured_at,omitempty"`
	Width                int       `json:"width,omitempty"`
	Height               int       `json:"height,omitempty"`
	Sequence             uint64    `json:"sequence,omitempty"`
	TimestampNS          uint64    `json:"timestamp_ns,omitempty"`
	Generation           uint64    `json:"generation,omitempty"`
	UniformFramesSkipped uint64    `json:"uniform_frames_skipped,omitempty"`
	PNGSHA256            string    `json:"png_sha256,omitempty"`
	Error                string    `json:"error,omitempty"`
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

func capture(ctx context.Context, endpoint, bundle, output string, waitForContent bool) (report captureReport, err error) {
	report = captureReport{Schema: 1, Source: "native-qmp-shared-frame", QMP: endpoint}
	// Use the daemon's lock namespace so a capture cannot steal an active UI binding.
	session, err := engine.OpenNativeDisplay(ctx, endpoint, filepath.Join(bundle, ".sinapis-display"), 0, 1, 1)
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	for {
		select {
		case <-ctx.Done():
			return report, ctx.Err()
		case update, ok := <-session.Updates():
			if !ok {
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
			if waitForContent && uniformFrame(frame) {
				report.UniformFramesSkipped++
				frame.Release()
				continue
			}
			defer frame.Release()
			file, err := os.OpenFile(filepath.Join(output, "frame.png"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return report, err
			}
			hash := sha256.New()
			err = png.Encode(io.MultiWriter(file, hash), bgraImage{frame})
			err = errors.Join(err, file.Close())
			if err != nil {
				os.Remove(filepath.Join(output, "frame.png"))
				return report, err
			}
			report.FrameObserved, report.CapturedAt = true, time.Now().UTC()
			report.Width, report.Height = frame.Width, frame.Height
			report.Sequence, report.TimestampNS, report.Generation = frame.Sequence, frame.TimestampNS, update.Generation
			report.PNGSHA256 = hex.EncodeToString(hash.Sum(nil))
			return report, nil
		}
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("sinapis-frame-capture", flag.ContinueOnError)
	flags.SetOutput(stderr)
	endpoint := flags.String("qmp", "", "running engine's local QMP endpoint")
	bundle := flags.String("bundle", "", "selected VM bundle directory")
	output := flags.String("output", "", "new directory for frame.png and capture.json")
	timeout := flags.Duration("timeout", 10*time.Minute, "maximum wait for the engine's first published frame")
	waitForContent := flags.Bool("wait-for-content", false, "skip frames containing only one RGB color while waiting for visible content")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *endpoint == "" || *bundle == "" || *output == "" || *timeout <= 0 {
		return errors.New("--qmp, --bundle, --output and a positive timeout are required")
	}
	var err error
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
	report, err := capture(ctx, *endpoint, *bundle, *output, *waitForContent)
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
