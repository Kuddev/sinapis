package cli

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type statsSession struct {
	updates chan uiapi.DisplayUpdate
	closes  int
}

func (s *statsSession) OpenDisplay(_ context.Context, r uiapi.DisplayRequest) (uiapi.DisplaySession, error) {
	if r != (uiapi.DisplayRequest{ID: "test-vm", Scale: 1}) {
		return nil, errors.New("must use the device refresh rate and full scale")
	}
	return s, nil
}
func (s *statsSession) Updates() <-chan uiapi.DisplayUpdate { return s.updates }
func (s *statsSession) Close() error {
	s.closes++
	return nil
}
func (s *statsSession) Send(context.Context, uiapi.DisplayInput) error {
	panic("sampling must not inject input")
}

func statsFrame(generation, sequence uint64, release func()) uiapi.DisplayUpdate {
	return uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
		Descriptor: &uiapi.FrameDescriptor{Generation: generation, Sequence: sequence, Width: 393, Height: 852},
		Release:    release,
	}}
}

func TestDisplayStatsMeasuresDeliveryAndReturnsEveryLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &statsSession{updates: make(chan uiapi.DisplayUpdate)}
		released := make(chan struct{})
		go func() {
			s.updates <- uiapi.DisplayUpdate{HealthKnown: true, Healthy: true}
			for _, f := range []struct {
				delay, generation, sequence uint64
			}{{50, 1, 12}, {10, 1, 13}, {20, 1, 16}, {30, 2, 1}} {
				time.Sleep(time.Duration(f.delay) * time.Millisecond)
				s.updates <- statsFrame(f.generation, f.sequence, func() { released <- struct{}{} })
				<-released
			}
		}()
		got, err := measureDisplay(context.Background(), s, "test-vm", 100*time.Millisecond)
		if err != nil || s.closes != 1 || got.FirstFrameMS != 50 || got.Frames != 4 || got.DeliveredFPS != 30 ||
			got.Rebinds != 1 || got.SequenceGaps != 2 || got.IntervalP50MS != 20 || got.IntervalP95MS != 30 ||
			got.IntervalP99MS != 30 || got.LongestQuietMS != 40 || got.Width != 393 || got.Height != 852 {
			t.Fatalf("stats=%+v closes=%d err=%v", got, s.closes, err)
		}
	})
}

func TestDisplayStatsIdleTimeoutAndErrors(t *testing.T) {
	for _, mode := range []string{"static", "no-first-frame", "closed", "error", "duplicate", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &statsSession{updates: make(chan uiapi.DisplayUpdate, 2)}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				leases := 0
				if mode != "no-first-frame" {
					leases++
					s.updates <- statsFrame(1, 1, func() { leases-- })
				}
				switch mode {
				case "closed":
					close(s.updates)
				case "error", "duplicate":
					leases++
					u := statsFrame(1, 1, func() { leases-- })
					if mode == "error" {
						u.Err = io.ErrUnexpectedEOF
					}
					s.updates <- u
				case "canceled":
					time.AfterFunc(time.Second, cancel)
				}
				got, err := measureDisplay(ctx, s, "test-vm", 2*time.Second)
				if s.closes != 1 || leases != 0 {
					t.Fatalf("closed %d times, %d leases left", s.closes, leases)
				}
				if mode == "static" {
					if err != nil || got.Frames != 1 || got.DeliveredFPS != 0 || got.LongestQuietMS != 2000 {
						t.Fatalf("static replay counted as motion: %+v %v", got, err)
					}
				} else if err == nil || mode == "canceled" && !errors.Is(err, context.Canceled) || mode == "error" && !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("unexpected sample result: %+v %v", got, err)
				}
			})
		})
	}
}

func TestDisplayStatsUsesPublicationClockBeforeRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &statsSession{updates: make(chan uiapi.DisplayUpdate)}
		start := time.Now()
		clock := func() uint64 { return uint64(time.Second + time.Since(start)) }
		go func() {
			for _, f := range []struct{ generation, sequence, age int }{
				{1, 5, 400}, {1, 6, 1}, {1, 8, 3}, {1, 9, -2}, {1, 10, 500},
				{2, 1, 9}, {2, 2, 2},
			} {
				time.Sleep(10 * time.Millisecond)
				u := statsFrame(uint64(f.generation), uint64(f.sequence), func() { time.Sleep(4 * time.Millisecond) })
				u.Frame.Descriptor.TimestampNS = uint64(int64(clock()) - int64(f.age)*int64(time.Millisecond))
				s.updates <- u
			}
		}()
		got, err := sampleDisplay(t.Context(), s, "test-vm", time.Second, clock)
		if err != nil || got.Delivery == nil || *got.Delivery != (deliveryLatency{Samples: 3, P50MS: 2, P95MS: 3, P99MS: 3}) ||
			got.SequenceGaps != 1 || got.Rebinds != 1 || got.Frames != 7 {
			t.Fatalf("unexpected delivery: %+v stats=%+v err=%v", got.Delivery, got, err)
		}
	})
}

func TestDisplayStatsOmitsUnmeasurableLatency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &statsSession{updates: make(chan uiapi.DisplayUpdate, 2)}
		s.updates <- statsFrame(1, 1, nil)
		s.updates <- statsFrame(1, 2, nil)
		got, err := sampleDisplay(t.Context(), s, "test-vm", time.Second, func() uint64 { return 0 })
		if err != nil || got.Delivery != nil || got.Frames != 2 {
			t.Fatal(got, err)
		}
	})
}

func TestDisplayStatsRejectsInvalidRequest(t *testing.T) {
	const id = "019acfa1-65a0-7000-8000-000000000001"
	for _, args := range [][]string{{}, {"invalid"}, {"--seconds", "0", id}, {"--seconds", "301", id}, {id, id}} {
		if err := Run(context.Background(), append([]string{"vm", "display-stats"}, args...), io.Discard, io.Discard); err == nil {
			t.Fatal("accepted", args)
		}
	}
}
