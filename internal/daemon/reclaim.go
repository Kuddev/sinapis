package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

const reclaimDelay = 30 * time.Second

type diskReclaim struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type reclaimDisk func(context.Context, string, vm.SnapshotOptions) (vm.CompactResult, error)

// Called with m.mu after a clean exit and release of both owner locks.
// Only one conversion may compete for storage and memory per daemon.
func (m *Manager) scheduleReclaim(p *process, compact reclaimDisk) {
	if os.Getenv("SINAPIS_AUTO_COMPACT") != "1" || p.record.State != "stopped" || p.record.NativeGuestID() == "" || p.reclaim != nil {
		return
	}
	spec := p.record.Spec
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	job := &diskReclaim{cancel: cancel, done: make(chan struct{})}
	p.reclaim = job
	go func() {
		defer cancel()
		defer close(job.done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(reclaimDelay):
		}
		if !m.reclaiming.TryLock() {
			return
		}
		defer m.reclaiming.Unlock()
		dir, err := m.library.Directory(spec.ID)
		if err != nil {
			return
		}
		lock, err := filelock.Acquire(filepath.Join(dir, ".lock"))
		if err != nil {
			return
		}
		defer lock.Close()
		current, err := m.library.Read(spec.ID)
		if err != nil || current.Directory != spec.Directory || current.Runtime != spec.Runtime || current.NativeGuestID() != spec.NativeGuestID() || ctx.Err() != nil {
			return
		}
		result, err := compact(ctx, spec.Directory, vm.SnapshotOptions{Profile: spec.NativeGuestID(), RuntimeDir: spec.Runtime})
		if err != nil || !result.Replaced {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.active[spec.ID] == p && p.record.State == "stopped" {
			p.record.Detail = fmt.Sprintf("引擎已退出，写层回收 %d 字节", result.BeforeBytes-result.AfterBytes)
			if m.OnState != nil {
				m.OnState(p.record)
			}
		}
	}()
}

// Called with m.mu. Join the cancellation outside the manager lock, then
// recheck the process generation before any foreground disk operation.
func (m *Manager) interruptReclaim(ctx context.Context, p *process) error {
	job := p.reclaim
	if job == nil {
		return nil
	}
	job.cancel()
	m.mu.Unlock()
	select {
	case <-job.done:
	case <-ctx.Done():
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.active[p.record.ID] != p {
		return errors.New("设备已重新启动，请刷新状态")
	}
	p.reclaim = nil
	return nil
}
