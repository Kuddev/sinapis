package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Snapshot selects the engine owned by this manager. A running guest must
// never fall back to copying a live qcow2 file when QMP rejects a snapshot.
func (m *Manager) Snapshot(ctx context.Context, id, op, name string, requireLive bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec, err := m.library.Read(id)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	p := m.active[spec.ID]
	if p == nil || p.record.State == "stopped" || p.record.State == "failed" {
		m.mu.Unlock()
		if requireLive {
			return nil, errors.New("热快照需要正在运行或已暂停的设备")
		}
		return vm.ColdSnapshot(ctx, spec.Directory, op, name, vm.SnapshotOptions{RuntimeDir: spec.Runtime})
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return nil, errors.New("设备正在处理另一项控制操作")
	}
	defer p.control.Unlock()
	state, endpoint := p.record.State, p.qmp
	m.mu.Unlock()
	if state != "running" && state != "paused" {
		return nil, fmt.Errorf("设备状态 %s 不支持热快照", state)
	}
	if endpoint == "" || (spec.Engine != "sinapis-ios" && spec.Engine != "vphone-linux") {
		return nil, engine.ErrLiveSnapshotUnsupported
	}
	return engine.LiveSnapshot(ctx, endpoint, op, name)
}
