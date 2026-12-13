package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/vm"
)

// BootWatch binds the provisioning driver to one child, even if the same
// device is stopped and started elsewhere between two status requests.
type BootWatch struct {
	Started  time.Time
	Caches   BootCaches
	Record   vm.Record
	LogStart os.FileInfo
	Done     <-chan struct{}
	Ready    func(context.Context) (vm.Record, error)
	Stop     func(context.Context, string) error
}

func (m *Manager) FirstBoot(ctx context.Context, id string, start bool) (BootWatch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if start {
		r, err := m.startLocked(ctx, id, false, "", true, true)
		if err != nil {
			return BootWatch{}, err
		}
		id = r.ID
	}
	p := m.active[id]
	if p == nil || p.record.NativeGuestID() != vm.IOSARM64 || p.channels == nil || p.migrationPlugin != "" ||
		(p.record.State != "starting" && p.record.State != "running") {
		return BootWatch{}, errors.New("首次启动的 iOS 进程不可用")
	}
	w := BootWatch{Record: p.record, Started: p.bootStart, Caches: p.bootCaches, Done: p.done, LogStart: p.bootLog,
		Ready: func(ctx context.Context) (vm.Record, error) { return m.waitProcessReady(ctx, p) }}
	// A manual launch may be probed, but never stopped by provisioning.
	if p.bootLog != nil {
		w.Stop = func(ctx context.Context, plugin string) error { return m.stopMigration(ctx, id, p, plugin) }
	}
	return w, nil
}

// A clean QMP quit after a guest panic is still a failed boot.
func (p *process) markMigrationFailure() {
	p.record.State = "failed"
	p.record.GuestReady = false
	p.record.Detail = "首次数据迁移 " + p.migrationPlugin + " 挂起，请检查任务日志和 engine.log"
}

func (m *Manager) stopMigration(ctx context.Context, id string, p *process, plugin string) error {
	if plugin != "SpringBoard.migrator" && plugin != "MobileMailMigrator.migrator" {
		return errors.New("未识别的首次迁移看门狗事件")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.active[id] != p || p.bootLog == nil || !p.control.TryLock() {
		m.mu.Unlock()
		return errors.New("迁移进程已更换或正在处理其他操作")
	}
	defer p.control.Unlock()
	select {
	case <-p.done:
		err := m.interruptReclaim(ctx, p)
		if err == nil {
			p.migrationPlugin = plugin
			p.markMigrationFailure()
			if m.OnState != nil {
				m.OnState(p.record)
			}
		}
		m.mu.Unlock()
		return err
	default:
	}
	if p.record.State != "starting" && p.record.State != "running" {
		m.mu.Unlock()
		return errors.New("迁移进程已离开运行状态")
	}
	p.recovering = true
	p.migrationPlugin = plugin
	p.record.GuestReady = false
	p.record.Detail = "首次数据迁移 " + plugin + " 挂起，正在停机"
	if m.OnState != nil {
		m.OnState(p.record)
	}
	m.mu.Unlock()
	defer func() { m.mu.Lock(); p.recovering = false; m.mu.Unlock() }()
	// Give the agent or ACPI a chance to shut down. A panicked kernel may
	// never service either. QMP quit still drains the block devices.
	grace, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.channels.probe.Shutdown(grace); err != nil && grace.Err() == nil {
		_ = engine.PowerDown(grace, p.qmp)
	}
	select {
	case <-p.done:
		return nil
	case <-grace.Done():
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-p.done:
		return nil
	default:
	}
	err := engine.Quit(ctx, p.qmp)
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("无法确认迁移进程已退出: %w", errors.Join(ctx.Err(), err))
	}
}

// BootCaches reports stable, non-reversible directory identifiers only.
// Reusing a directory does not assert a cache hit in the graphics driver.
type BootCaches struct {
	Shader   string `json:"shader,omitempty"`
	Pipeline string `json:"pipeline,omitempty"`
}

func firstBootCaches(env []string) BootCaches {
	id := func(dir string) string {
		if !filepath.IsAbs(dir) {
			return ""
		}
		dir = filepath.Clean(dir)
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return ""
		}
		sum := sha256.Sum256([]byte(dir))
		return fmt.Sprintf("%x", sum[:12])
	}
	var c BootCaches
	disabled := false
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(k) {
		case "MESA_SHADER_CACHE_DIR":
			c.Shader = id(v)
		case "MESA_SHADER_CACHE_DISABLE":
			disabled = strings.EqualFold(v, "true") || v == "1"
		case "SINAPIS_PIPELINE_CACHE_DIR":
			c.Pipeline = id(v)
		}
	}
	if disabled {
		c.Shader = ""
	}
	return c
}
