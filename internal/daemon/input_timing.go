package daemon

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	inputTimingEnvVar   = "SINAPIS_INPUT_TIMING"
	inputTimingCapacity = 256
)

var (
	inputTimingEpoch   = time.Now()
	inputTimingSeq     atomic.Uint64
	inputTimingDefault = newInputTimingCollector(inputTimingCapacity)
)

// InputTimingRecord captures stage timestamps for an input event using a
// single process-local monotonic clock base and monotonic sequence number.
// It intentionally contains no input text, key codes, or coordinates.
type InputTimingRecord struct {
	Seq                uint64 `json:"seq"`
	Display            uint32 `json:"display"`
	FirstInput         bool   `json:"first_input"`
	Channel            string `json:"channel"`
	EnqueueNS          int64  `json:"enqueue_ns"`
	FirstTouchPrepNS   int64  `json:"first_touch_prep_ns"`
	DispatchNS         int64  `json:"dispatch_ns"`
	AckNS              int64  `json:"ack_ns"`
	FirstFrameChangeNS int64  `json:"first_frame_change_ns"`
	PrepWaitNS         int64  `json:"prep_wait_ns"`
	AckLatencyNS       int64  `json:"ack_latency_ns"`
	FrameLatencyNS     int64  `json:"frame_latency_ns"`
	Err                string `json:"err,omitempty"`
}

var (
	inputTimingEnvOnce   sync.Once
	inputTimingEnvCached bool
)

func inputTimingEnabled() bool {
	inputTimingEnvOnce.Do(func() {
		inputTimingEnvCached = strings.TrimSpace(os.Getenv(inputTimingEnvVar)) == "1"
	})
	return inputTimingEnvCached
}

func inputTimingNowNS() int64 {
	return time.Since(inputTimingEpoch).Nanoseconds()
}

type inputTimingCollector struct {
	mu      sync.Mutex
	ring    []InputTimingRecord
	head    int
	count   int
	pending map[uint32]int // display -> ring index waiting for first frame change
}

func newInputTimingCollector(capacity int) *inputTimingCollector {
	if capacity <= 0 {
		capacity = inputTimingCapacity
	}
	return &inputTimingCollector{
		ring:    make([]InputTimingRecord, capacity),
		pending: make(map[uint32]int),
	}
}

func (c *inputTimingCollector) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.ring)
	c.head = 0
	c.count = 0
	clear(c.pending)
}

func (c *inputTimingCollector) record(rec InputTimingRecord, waitFrame bool) {
	if rec.Seq == 0 {
		rec.Seq = inputTimingSeq.Add(1)
	}
	if rec.FirstTouchPrepNS > 0 && rec.DispatchNS >= rec.FirstTouchPrepNS {
		rec.PrepWaitNS = rec.DispatchNS - rec.FirstTouchPrepNS
	}
	if rec.DispatchNS > 0 && rec.AckNS >= rec.DispatchNS {
		rec.AckLatencyNS = rec.AckNS - rec.DispatchNS
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	idx := (c.head + c.count) % len(c.ring)
	if c.count == len(c.ring) {
		// Evict oldest entry; clear any pending pointer referencing it.
		for d, pIdx := range c.pending {
			if pIdx == idx {
				delete(c.pending, d)
			}
		}
		c.head = (c.head + 1) % len(c.ring)
	} else {
		c.count++
	}
	c.ring[idx] = rec
	if waitFrame && rec.Err == "" {
		c.pending[rec.Display] = idx
	}
}

func (c *inputTimingCollector) markFrameChange(display uint32, frameNS int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	idx, ok := c.pending[display]
	if !ok {
		return
	}
	rec := &c.ring[idx]
	if rec.FirstFrameChangeNS == 0 && frameNS >= rec.DispatchNS {
		rec.FirstFrameChangeNS = frameNS
		if rec.EnqueueNS > 0 && frameNS >= rec.EnqueueNS {
			rec.FrameLatencyNS = frameNS - rec.EnqueueNS
		} else if rec.DispatchNS > 0 {
			rec.FrameLatencyNS = frameNS - rec.DispatchNS
		}
		delete(c.pending, display)
	}
}

func (c *inputTimingCollector) snapshot() []InputTimingRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.count == 0 {
		return nil
	}
	out := make([]InputTimingRecord, c.count)
	for i := 0; i < c.count; i++ {
		out[i] = c.ring[(c.head+i)%len(c.ring)]
	}
	return out
}

// InputTimingSnapshot returns a read-only copy of recent in-memory input
// timing records collected while SINAPIS_INPUT_TIMING=1 is enabled.
func InputTimingSnapshot() []InputTimingRecord {
	return inputTimingDefault.snapshot()
}
