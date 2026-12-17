package daemon

import (
	"context"
	"errors"
	"sync"
	"time"
)

type touchProbeOutcome uint8

const (
	probeUnknown touchProbeOutcome = iota
	probeReady
	probeMissing
	probeError
)

const (
	touchProbeMaxAttempts    = 3
	touchProbeTotalBudget    = 5 * time.Second
	touchProbeForegroundWait = 5 * time.Second
)

var errTouchProbeGenerationChanged = errors.New("客体状态已变化，本次触屏准备已作废")

type touchProbeRun struct {
	generation uint64
	done       chan struct{}
	cancel     context.CancelFunc
	outcome    touchProbeOutcome
	err        error
}

// touchProbeCoordinator tracks guest touchscreen HID enumeration per process
// and guest generation. Its mutex is a leaf lock (never acquires Manager.mu or
// displaySession.inputMu), so pause/restore/close can safely invalidate it from
// any lifecycle hook.
type touchProbeCoordinator struct {
	mu           sync.Mutex
	generation   uint64
	active       *touchProbeRun
	readyGen     uint64
	attempts     int
	budgetWindow time.Time
	budgetStart  time.Time
}

func newTouchProbeCoordinator() *touchProbeCoordinator {
	return &touchProbeCoordinator{generation: 1}
}

// invalidate advances the guest generation and cancels any in-flight probe so
// stale enumeration receipts from before pause, restore, or instance swap
// cannot poison the new generation.
func (c *touchProbeCoordinator) invalidate() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	c.generation++
	gen := c.generation
	active := c.active
	c.active = nil
	c.readyGen = 0
	c.attempts = 0
	c.budgetStart = time.Time{}
	c.budgetWindow = time.Time{}
	c.mu.Unlock()
	if active != nil && active.cancel != nil {
		active.cancel()
	}
	return gen
}

func (c *touchProbeCoordinator) currentGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

func (c *touchProbeCoordinator) isReady(gen uint64) bool {
	if c == nil || gen == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation == gen && c.readyGen == gen
}

// startBackground launches at most one background enumeration probe for the
// current generation. Returns nil if already ready, already running, or if the
// retry/budget limit has been exhausted.
func (c *touchProbeCoordinator) startBackground(parent context.Context) (*touchProbeRun, context.Context) {
	if c == nil {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.readyGen == c.generation || c.active != nil {
		return nil, nil
	}
	if c.attempts >= touchProbeMaxAttempts {
		return nil, nil
	}
	now := time.Now()
	if !c.budgetWindow.IsZero() && !now.Before(c.budgetWindow) {
		return nil, nil
	}
	if c.budgetWindow.IsZero() {
		c.budgetStart = now
		c.budgetWindow = now.Add(touchProbeTotalBudget)
	}
	c.attempts++
	probeCtx, cancel := context.WithDeadline(parent, c.budgetWindow)
	run := &touchProbeRun{
		generation: c.generation,
		done:       make(chan struct{}),
		cancel:     cancel,
	}
	c.active = run
	return run, probeCtx
}

// finish records the outcome of a background or foreground probe run if its
// generation is still current.
func (c *touchProbeCoordinator) finish(run *touchProbeRun, ok bool, err error) {
	if c == nil || run == nil {
		return
	}
	c.mu.Lock()
	switch {
	case err != nil:
		run.outcome = probeError
		run.err = err
	case ok:
		run.outcome = probeReady
		if c.generation == run.generation {
			c.readyGen = run.generation
		}
	default:
		run.outcome = probeMissing
	}
	if c.active == run {
		c.active = nil
	}
	close(run.done)
	c.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
}

// joinOrStart checks whether the current generation is already ready or has an
// in-flight probe to share. If an in-flight probe exists, it returns it with
// started=false so the caller waits on run.done (bounded by waitLimit) instead
// of issuing a duplicate NativeTouchscreenReady RPC.
func (c *touchProbeCoordinator) joinOrStart(parent context.Context) (gen uint64, ready bool, run *touchProbeRun, probeCtx context.Context, started bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	gen = c.generation
	if c.readyGen == gen {
		return gen, true, nil, nil, false, nil
	}
	if c.active != nil && c.active.generation == gen {
		return gen, false, c.active, nil, false, nil
	}
	now := time.Now()
	if !c.budgetWindow.IsZero() && !now.Before(c.budgetWindow) {
		// A new foreground input can retry after a failed or expired
		// preflight. Never leave that generation permanently unusable.
		c.budgetWindow = time.Time{}
		c.budgetStart = time.Time{}
		c.attempts = 0
	}
	if c.attempts >= touchProbeMaxAttempts {
		return gen, false, nil, nil, false, errors.New("触屏预探测重试次数已达上限")
	}
	if c.budgetWindow.IsZero() {
		c.budgetStart = now
		c.budgetWindow = now.Add(touchProbeTotalBudget)
	}
	c.attempts++
	probeCtx, cancel := context.WithDeadline(parent, c.budgetWindow)
	run = &touchProbeRun{
		generation: gen,
		done:       make(chan struct{}),
		cancel:     cancel,
	}
	c.active = run
	return gen, false, run, probeCtx, true, nil
}

func (c *touchProbeCoordinator) remainingBudget() time.Duration {
	if c == nil {
		return touchProbeTotalBudget
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.budgetWindow.IsZero() {
		return touchProbeTotalBudget
	}
	rem := time.Until(c.budgetWindow)
	if rem < 0 {
		return 0
	}
	return rem
}

func (c *touchProbeCoordinator) markReady(gen uint64) {
	if c == nil || gen == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == gen {
		c.readyGen = gen
	}
}
