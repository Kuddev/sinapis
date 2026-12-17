package daemon

import (
	"context"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/guest"
)

type desktopResolution struct {
	generation uint64
	guest.Resolution
}

func (r desktopResolution) match(generation uint64, w, h, scale int) float32 {
	if scale < 1 || generation == 0 || r.generation != generation ||
		(r.Width+scale-1)/scale != w || (r.Height+scale-1)/scale != h ||
		!(r.PixelsPerPoint > 0 && r.PixelsPerPoint <= 16) {
		return 0
	}
	return r.PixelsPerPoint / float32(scale)
}

func (s *displaySession) requestResolution() {
	select {
	case s.rescan <- struct{}{}:
	default:
	}
}

// One worker coalesces mode notifications. Guest metadata never holds a pixel
// lease or blocks the first frame, and late replies cannot resize a new mode.
func (s *displaySession) resolveDesktop(m *Manager, p *process) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.rescan:
		}
		gen := s.generation.Load()
		m.mu.Lock()
		ready := m.canProbe(p) && p.record.GuestReady && p.record.State == "running" && p.channels != nil && p.channels.probe != nil
		m.mu.Unlock()
		if !ready || gen == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		client, release, err := p.channels.probe.Open(ctx)
		if err != nil {
			cancel()
			continue
		}
		r, err := client.Resolution(ctx)
		release()
		cancel()
		if err == nil {
			select {
			case s.resolved <- desktopResolution{gen, r}:
			case <-s.ctx.Done():
				return
			}
		}
	}
}

func (s *displaySession) quiesce(ctx context.Context, restore bool) (func(), error) {
	if !s.inputMu.TryLock() {
		return nil, engine.ErrSnapshotBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.native.QuiesceInput(ctx); err != nil {
		s.inputMu.Unlock()
		return nil, err
	}
	return func() {
		if restore {
			s.inputReady = false
			s.inputReadyGen = 0
			s.firstInputSeen = false
			if s.touchCoord != nil {
				s.touchCoord.invalidate()
			}
			s.native.RefreshAfterRestore()
		}
		s.inputMu.Unlock()
	}, nil
}
