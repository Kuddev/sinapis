package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

type gatedDisplay struct {
	*displayFixture
	send func(context.Context, uiapi.DisplayInput) error
}

func (s *gatedDisplay) OpenDisplay(context.Context, uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	return s, nil
}

func (s *gatedDisplay) Send(ctx context.Context, input uiapi.DisplayInput) error {
	return s.send(ctx, input)
}

func BenchmarkDisplayMailbox(b *testing.B) {
	s := &displayStream{}
	u := uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	b.ReportAllocs()
	for b.Loop() {
		s.publish(u, func() {})
		s.take()
	}
}

func TestDisplayStreamDeliversFramesWhileInputWaits(t *testing.T) {
	started, returned := make(chan struct{}), make(chan struct{})
	session := &gatedDisplay{displayFixture: newDisplayFixture()}
	session.send = func(ctx context.Context, input uiapi.DisplayInput) error {
		if input.Button != "home" {
			t.Error("queued input overtook cancellation")
			return nil
		}
		close(started)
		<-ctx.Done()
		close(returned)
		return ctx.Err()
	}
	wake := make(chan struct{}, 1)
	s := new(deviceView).newDisplayStream(t.Context(), session, "phone", 60, func() { wake <- struct{}{} })
	defer s.stop()
	if !s.input.push(uiapi.DisplayInput{Button: "home"}) || !s.input.push(uiapi.DisplayInput{Button: "lock"}) {
		t.Fatal("input queue full")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("input did not reach the session")
	}
	session.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{Frame: displayTestFrame(1)}}
	select {
	case <-wake:
		u, ok := s.take()
		if !ok || u.Frame == nil || u.Frame.Frame.Revision != 1 {
			t.Fatal("frame lost during input")
		}
	case <-time.After(time.Second):
		t.Fatal("frame delivery blocked by input acknowledgement")
	}
	s.stop()
	select {
	case <-s.done:
	case <-time.After(time.Second):
		t.Fatal("pending input held the subscription open")
	}
	select {
	case <-returned:
	default:
		t.Fatal("stream stopped before Send returned")
	}
	if _, ok := s.take(); session.closed.Load() != 1 || ok {
		t.Fatal("incorrect shutdown or late update")
	}
}

func TestDisplayStreamInputFailureRetainsPendingLease(t *testing.T) {
	failure := errors.New("input failed")
	session := &gatedDisplay{displayFixture: newDisplayFixture()}
	session.send = func(context.Context, uiapi.DisplayInput) error { return failure }
	wake := make(chan struct{}, 2)
	s := new(deviceView).newDisplayStream(t.Context(), session, "phone", 60, func() { wake <- struct{}{} })
	defer s.stop()
	released := 0
	session.updates <- uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
		Frame: displayTestFrame(1), Release: func() { released++ },
	}}
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("frame not delivered")
	}
	if !s.input.push(uiapi.DisplayInput{Button: "home"}) {
		t.Fatal("input queue full")
	}
	select {
	case <-s.done:
	case <-time.After(time.Second):
		t.Fatal("input failure did not terminate stream")
	}
	u, ok := s.take()
	if !ok || !errors.Is(u.Err, failure) || u.Frame == nil || released != 0 {
		t.Fatal("input failure lost the pending frame or error")
	}
	releaseDisplayFrame(u.Frame)
	if released != 1 || session.closed.Load() != 1 {
		t.Fatal("frame or session was not released exactly once")
	}
}

// Synthetic host path: one input generates four updates at 120 Hz before
// acknowledgement. Stop the clock at draw command creation, not GPU present.
func BenchmarkDisplayDelayedAck(b *testing.B) {
	const w, h, burst = 1179, 2556, 4
	stride, _, err := framebus.Layout(w, h)
	if err != nil {
		b.Fatal(err)
	}
	pixels := make([]byte, stride*h)
	m, _ := displayModel()
	defer m.Close()
	d := frameCanvas(m)
	v := &m.deviceView
	session := &gatedDisplay{displayFixture: newDisplayFixture()}
	session.updates = make(chan uiapi.DisplayUpdate, 1)
	var seq uint64
	session.send = func(ctx context.Context, _ uiapi.DisplayInput) error {
		ticker := time.NewTicker(time.Second / 120)
		defer ticker.Stop()
		for range burst {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
			seq++
			update := uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
				Frame: &uiapi.Frame{Revision: seq, Width: w, Height: h, Stride: stride, BGRA: pixels},
				Descriptor: &uiapi.FrameDescriptor{Path: "pixels", Sequence: seq, Generation: 1,
					Revision: seq, Width: w, Height: h, Stride: uint32(stride)},
				Dirty: []framebus.Rect{{Width: w, Height: 32}},
			}}
			select {
			case <-session.updates:
			default:
			}
			session.updates <- update
		}
		return nil
	}
	wake := make(chan struct{}, 1)
	v.stream = v.newDisplayStream(b.Context(), session, m.selected, 120, func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	var latencies []time.Duration
	var drawn, uploadBytes int64
	for b.Loop() {
		base := v.sequence
		start := time.Now()
		if !v.stream.input.push(uiapi.DisplayInput{Button: "home"}) {
			b.Fatal("input queue full")
		}
		for v.sequence < base+burst {
			select {
			case <-wake:
			case <-time.After(time.Second):
				b.Fatal("stalled frame subscription")
			}
			before := v.sequence
			m.drainDisplay()
			if before == v.sequence {
				continue
			}
			d.Canvas.Reset()
			v.paint(d)
			v.releaseRetired()
			if before == base {
				latencies = append(latencies, time.Since(start))
			}
			bm := d.Canvas.Images()[0].Bitmap
			if &bm.Pix[0] != &pixels[0] {
				b.Fatal("paint copied the source pixels")
			}
			if bm.Dirty.Empty() {
				uploadBytes += w * h * 4
			} else {
				uploadBytes += int64(bm.Dirty.Dx() * bm.Dirty.Dy() * 4)
			}
			drawn++
		}
	}
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[(len(latencies)*95-1)/100].Microseconds()), "us/input-draw-p95")
	b.ReportMetric(100*(1-float64(drawn)/float64(b.N*burst)), "skipped-%")
	b.ReportMetric(float64(uploadBytes)/float64(drawn), "B/BGRA-draw")
}
