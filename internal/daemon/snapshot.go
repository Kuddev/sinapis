package daemon

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

// Snapshot selects the engine owned by this manager. A running guest must
// never fall back to copying a live qcow2 file when QMP rejects a snapshot.
func (m *Manager) Snapshot(ctx context.Context, request uiapi.Request) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec, err := m.library.Read(request.ID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	p := m.active[spec.ID]
	profile := spec.NativeGuestID()
	if spec.Engine == "vphone-linux" {
		profile = vm.IOSARM64
	}
	stopped := p == nil || p.record.State == "stopped" || p.record.State == "failed"
	if stopped && p != nil && request.Action != "snapshot.list" {
		if err := m.interruptReclaim(ctx, p); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	if request.Action == "vm.compact" {
		m.mu.Unlock()
		if !stopped || request.SnapshotLive {
			return nil, errors.New("磁盘瘦身需要先停止设备")
		}
		if request.Directory != "" || request.Path != "" {
			return nil, errors.New("磁盘瘦身只接受已登记的设备 ID")
		}
		policy, err := vm.ParseCompactPolicy(request.Name)
		if err != nil {
			return nil, err
		}
		runtimeDir := spec.Runtime
		if request.Runtime != "" {
			if !filepath.IsAbs(request.Runtime) {
				return nil, errors.New("运行时目录必须使用绝对路径")
			}
			runtimeDir = request.Runtime
		}
		// The device owner lock arbitrates concurrent starts and estimates.
		return vm.CompactDiskWithPolicy(ctx, spec.Directory, policy, vm.SnapshotOptions{Profile: profile, RuntimeDir: runtimeDir})
	}
	if stopped {
		m.mu.Unlock()
		if request.SnapshotLive {
			return nil, errors.New("热快照需要正在运行或已暂停的设备")
		}
		return vm.ColdSnapshot(ctx, spec.Directory, request.Action, request.Name, vm.SnapshotOptions{Profile: profile, RuntimeDir: spec.Runtime})
	}
	if request.SnapshotCold {
		m.mu.Unlock()
		return nil, errors.New("冷快照需要已关机的设备，请刷新设备状态")
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return nil, engine.ErrSnapshotBusy
	}
	defer p.control.Unlock()
	state, endpoint := p.record.State, p.qmp
	restore := request.Action == "snapshot.restore"
	var screens []*displaySession
	if restore || request.Action == "snapshot.create" {
		if p.desktop != nil {
			screens = append(screens, p.desktop)
		}
		if profile == vm.IOSARM64 && p.channels != nil {
			if !p.channels.displayGate.TryLock() {
				m.mu.Unlock()
				return nil, engine.ErrSnapshotBusy
			}
			defer p.channels.displayGate.Unlock()
			for _, screen := range p.channels.phones {
				if screen != nil {
					screens = append(screens, screen)
				}
			}
		}
	}
	m.mu.Unlock()
	if state != "running" && state != "paused" {
		return nil, fmt.Errorf("设备状态 %s 不支持热快照", state)
	}
	if endpoint == "" || (spec.Engine != "sinapis-ios" && spec.Engine != "vphone-linux") {
		return nil, engine.ErrLiveSnapshotUnsupported
	}
	for _, screen := range screens {
		end, err := screen.quiesce(ctx, restore)
		if err != nil {
			return nil, err
		}
		defer end()
	}
	var retire func()
	if restore && p.channels != nil {
		m.mu.Lock()
		if !m.canProbe(p) || p.readiness != nil {
			m.mu.Unlock()
			return nil, engine.ErrSnapshotBusy
		}
		retire = p.channels.beforeRestore()
		p.restoring = true
		p.resumePending = false
		p.record.GuestReady = false
		p.record.Detail = "正在恢复客体，等待重新确认就绪"
		if m.OnState != nil {
			m.OnState(p.record)
		}
		m.mu.Unlock()
		// A lost QMP response may still mean that the guest rolled back.
		defer m.finishRestore(p)
	}
	result, err := engine.GuestLiveSnapshot(ctx, endpoint, request.Action, request.Name, profile)
	if err == nil && retire != nil {
		retire()
	}
	return result, err
}

func (m *Manager) finishRestore(p *process) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.restoring = false
	p.warmStart = true
	if m.canProbe(p) && p.record.State == "running" {
		p.record.State = "starting"
		go m.awaitNativeReady(p)
	}
}
