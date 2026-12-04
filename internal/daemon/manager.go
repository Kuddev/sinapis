// Package daemon owns engine processes independently of the desktop window.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

type process struct {
	record  vm.Record
	command *exec.Cmd
	done    chan struct{}
}
type Manager struct {
	mu      sync.Mutex
	library vm.Library
	active  map[string]*process
}

func NewManager(root string) *Manager {
	return &Manager{library: vm.Library{Root: root}, active: map[string]*process{}}
}

func (m *Manager) Create(spec vm.Spec) (vm.Spec, error) {
	if err := engine.Validate(spec); err != nil {
		return spec, err
	}
	return m.library.Create(spec)
}

func (m *Manager) List() ([]vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	specs, err := m.library.List()
	if err != nil {
		return nil, err
	}
	result := []vm.Record{}
	for _, spec := range specs {
		dir, _ := m.library.Directory(spec.ID)
		r := vm.Record{Spec: spec, State: "stopped", Log: filepath.Join(dir, "engine.log")}
		if p, ok := m.active[spec.ID]; ok {
			r = p.record
		} else {
			// Check disk ownership on each explicit refresh, never by polling.
			lock, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
			if err == nil {
				lock.Close()
			} else {
				r.State = "needs_attention"
				r.Detail = "磁盘所有权未释放或无法访问；未假定 VM 已停止"
			}
		}
		result = append(result, r)
	}
	return result, nil
}

func (m *Manager) Start(id string) (vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.active[id]; ok && p.record.State != "stopped" && p.record.State != "failed" {
		return p.record, errors.New("这台设备的引擎已经启动")
	}
	spec, err := m.library.Read(id)
	if err != nil {
		return vm.Record{}, err
	}
	if err := engine.Validate(spec); err != nil {
		return vm.Record{}, err
	}
	dir, _ := m.library.Directory(id)
	lock, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return vm.Record{}, err
	}
	qmp := filepath.Join(dir, "qmp.sock")
	if spec.Engine == "vphone-linux" && len(qmp) > 100 {
		lock.Close()
		return vm.Record{}, errors.New("数据目录过长，QMP Unix socket 路径需少于 100 字节")
	}
	if info, err := os.Lstat(qmp); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			lock.Close()
			return vm.Record{}, errors.New("QMP 路径已存在且不是 socket")
		}
		if err := os.Remove(qmp); err != nil {
			lock.Close()
			return vm.Record{}, err
		}
	}
	cmd, err := engine.Command(spec, qmp)
	if err != nil {
		lock.Close()
		return vm.Record{}, err
	}
	log, err := os.OpenFile(filepath.Join(dir, "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		lock.Close()
		return vm.Record{}, err
	}
	fmt.Fprintf(log, "\n[%s] start %s\n", time.Now().UTC().Format(time.RFC3339), spec.Name)
	cmd.Stdout, cmd.Stderr = log, log
	inheritOwnership(cmd, lock)
	if err := cmd.Start(); err != nil {
		log.Close()
		lock.Close()
		return vm.Record{}, err
	}
	p := &process{record: vm.Record{Spec: spec, State: "starting", Log: log.Name(), Detail: "引擎进程已创建；客体就绪须另行检查"}, command: cmd, done: make(chan struct{})}
	m.active[id] = p
	go func() {
		err := cmd.Wait()
		log.Close()
		lock.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		p.record.State = "stopped"
		p.record.Detail = "引擎进程已退出"
		if err != nil {
			p.record.State = "failed"
			p.record.Detail = err.Error()
		}
		close(p.done)
	}()
	return p.record, nil
}

func (m *Manager) Stop(ctx context.Context, id string) (vm.Record, error) {
	m.mu.Lock()
	p, ok := m.active[id]
	if !ok || p.record.State == "stopped" || p.record.State == "failed" {
		m.mu.Unlock()
		return vm.Record{}, errors.New("没有由当前 daemon 管理的活动引擎；未发送信号")
	}
	spec, done := p.record.Spec, p.done
	m.mu.Unlock()
	grace, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := engine.Shutdown(grace, spec)
	cancel()
	if err != nil && spec.Engine == "vphone-linux" {
		dir, _ := m.library.Directory(id)
		err = engine.PowerDown(ctx, filepath.Join(dir, "qmp.sock"))
	}
	if err != nil {
		return vm.Record{}, fmt.Errorf("无法请求正常关机；设备仍可能运行：%w", err)
	}
	m.mu.Lock()
	if p.record.State == "starting" || p.record.State == "running" {
		p.record.State = "stopping"
		p.record.Detail = "已请求客体正常关机"
	}
	m.mu.Unlock()
	select {
	case <-done:
		m.mu.Lock()
		r := p.record
		m.mu.Unlock()
		return r, nil
	case <-ctx.Done():
		return vm.Record{}, fmt.Errorf("关机尚未完成；没有强制结束进程：%w", ctx.Err())
	}
}

func (m *Manager) Log(id string) ([]byte, error) {
	dir, err := m.library.Directory(id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(dir, "engine.log"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offset := max(info.Size()-(128<<10), 0)
	buffer := make([]byte, info.Size()-offset)
	_, err = f.ReadAt(buffer, offset)
	return buffer, err
}
