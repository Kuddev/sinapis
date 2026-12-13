package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"time"

	"github.com/Kuddev/sinapis/internal/apiv1"
	"github.com/Kuddev/sinapis/internal/framebus"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Measure delivery to a headless client, not guest rendering or monitor refresh.
type displayStats struct {
	ID             string           `json:"vm_id"`
	FirstFrameMS   float64          `json:"first_frame_ms"`
	Seconds        float64          `json:"sample_seconds"`
	Frames         int              `json:"frames"`
	DeliveredFPS   float64          `json:"delivered_fps"`
	IntervalP50MS  float64          `json:"interval_p50_ms"`
	IntervalP95MS  float64          `json:"interval_p95_ms"`
	IntervalP99MS  float64          `json:"interval_p99_ms"`
	LongestQuietMS float64          `json:"longest_quiet_ms"`
	SequenceGaps   uint64           `json:"skipped_sequences"`
	Rebinds        int              `json:"rebinds"`
	TextureFrames  int              `json:"shared_texture_descriptors"`
	Width          uint32           `json:"width"`
	Height         uint32           `json:"height"`
	Delivery       *deliveryLatency `json:"publish_to_client,omitempty"`
}

type deliveryLatency struct {
	Samples int     `json:"samples"`
	P50MS   float64 `json:"p50_ms"`
	P95MS   float64 `json:"p95_ms"`
	P99MS   float64 `json:"p99_ms"`
}

func displayPercentiles(samples []time.Duration) (p50, p95, p99 float64) {
	slices.Sort(samples)
	ms := func(p int) float64 {
		return samples[(p*len(samples)-1)/100].Seconds() * 1000
	}
	return ms(50), ms(95), ms(99)
}

func runDisplayStats(ctx context.Context, args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("vm display-stats", flag.ContinueOnError)
	flags.SetOutput(errOut)
	root := flags.String("data-dir", "", "正在运行的 daemon 数据目录")
	seconds := flags.Int("seconds", 30, "首帧后采样秒数，1 至 300；请先关闭设备画面")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 1 || !vm.ValidID(flags.Arg(0)) || *seconds < 1 || *seconds > 300 {
		return errors.New("vm display-stats 需要有效的 VM ID，采样时间为 1 至 300 秒")
	}
	client := apiv1.NewClient(*root)
	client.NoStart = true
	defer client.Close()
	stats, err := measureDisplay(ctx, client, flags.Arg(0), time.Duration(*seconds)*time.Second)
	if err != nil {
		return err
	}
	return encode(out, stats)
}

func measureDisplay(ctx context.Context, backend uiapi.DisplayBackend, id string, duration time.Duration) (stats displayStats, err error) {
	return sampleDisplay(ctx, backend, id, duration, framebus.PublicationClockNS)
}

func sampleDisplay(ctx context.Context, backend uiapi.DisplayBackend, id string, duration time.Duration, clockNS func() uint64) (stats displayStats, err error) {
	const startup = 30 * time.Second
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := time.Now()
	stopOpen := time.AfterFunc(startup, cancel)
	session, err := backend.OpenDisplay(ctx, uiapi.DisplayRequest{ID: id, Scale: 1})
	stopOpen.Stop()
	if err != nil {
		return stats, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	stats.ID = id
	deadline := start.Add(startup)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	var last time.Time
	var generation, sequence uint64
	var intervals, delivery []time.Duration
	var openedNS uint64
	var quiet time.Duration
	updates := session.Updates()
sample:
	for {
		select {
		case <-ctx.Done():
			return stats, ctx.Err()
		case <-timer.C:
			break sample
		case u, ok := <-updates:
			now := time.Now()
			receivedNS := clockNS()
			var d uiapi.FrameDescriptor
			var texture bool
			if f := u.Frame; f != nil {
				if f.Descriptor != nil {
					d = *f.Descriptor
				}
				texture = f.Texture != (framebus.SharedTexture{})
				if f.Release != nil {
					f.Release()
				}
			}
			if u.Err != nil {
				return stats, u.Err
			}
			if !ok {
				return stats, errors.New("采样结束前显示会话断开")
			}
			if !now.Before(deadline) {
				break sample
			}
			if u.Frame == nil {
				continue
			}
			if d.Generation == 0 || d.Sequence == 0 || d.Width == 0 || d.Height == 0 ||
				d.Generation < generation || d.Generation == generation && d.Sequence <= sequence {
				return stats, errors.New("显示帧描述无效或序号未递增")
			}
			if last.IsZero() {
				stats.FirstFrameMS = now.Sub(start).Seconds() * 1000
				openedNS = receivedNS
				deadline = now.Add(duration)
				timer.Reset(time.Until(deadline))
			} else {
				intervals = append(intervals, now.Sub(last))
				quiet = max(quiet, now.Sub(last))
				if generation == d.Generation {
					stats.SequenceGaps += d.Sequence - sequence - 1
					// A replay, rebind or mismatched clock must not turn into
					// either a zero-latency success or an enormous unsigned delta.
					if openedNS != 0 && d.TimestampNS >= openedNS && d.TimestampNS <= receivedNS {
						delivery = append(delivery, time.Duration(receivedNS-d.TimestampNS))
					}
				} else {
					stats.Rebinds++
					openedNS = receivedNS
				}
			}
			stats.Width, stats.Height = d.Width, d.Height
			if texture {
				stats.TextureFrames++
			}
			stats.Frames++
			generation, sequence, last = d.Generation, d.Sequence, now
		}
	}
	if last.IsZero() {
		return stats, errors.New("30 秒内未收到原生显示首帧")
	}
	// The initial image may be a replay of a static guest. Count only
	// subsequent deliveries and include trailing silence in the window.
	stats.Seconds = duration.Seconds()
	stats.DeliveredFPS = float64(len(intervals)) / stats.Seconds
	stats.LongestQuietMS = max(quiet, deadline.Sub(last)).Seconds() * 1000
	if len(intervals) != 0 {
		stats.IntervalP50MS, stats.IntervalP95MS, stats.IntervalP99MS = displayPercentiles(intervals)
	}
	if len(delivery) != 0 {
		stats.Delivery = &deliveryLatency{Samples: len(delivery)}
		stats.Delivery.P50MS, stats.Delivery.P95MS, stats.Delivery.P99MS = displayPercentiles(delivery)
	}
	return stats, ctx.Err()
}
