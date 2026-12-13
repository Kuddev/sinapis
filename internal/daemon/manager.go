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
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/vm"
)

type process struct {
	control         sync.Mutex
	record          vm.Record
	command         *exec.Cmd
	done            chan struct{}
	qmp             string
	channels        *nativeChannels
	desktop         *displaySession
	readiness       *readyCheck
	restoring       bool
	cancelTrim      func()
	reclaim         *diskReclaim
	bootLog         os.FileInfo
	bootStart       time.Time
	bootCaches      BootCaches
	recovering      bool
	migrationPlugin string
}
type Manager struct {
	Admission          *scheduler.Admission
	OnState            func(vm.Record)
	translationThreads int
	mu                 sync.Mutex
	library            vm.Library
	active             map[string]*process
	reclaiming         sync.Mutex
}

func NewManager(root string) *Manager {
	return &Manager{library: vm.Library{Root: root}, active: map[string]*process{}}
}

func (m *Manager) SetTranslationThreads(threads int) {
	m.mu.Lock()
	m.translationThreads = threads
	m.mu.Unlock()
}

func (m *Manager) Create(spec vm.Spec) (vm.Spec, error) {
	if err := engine.Validate(spec); err != nil {
		return spec, err
	}
	return m.library.Create(spec)
}

func (m *Manager) CreatePrepared(spec vm.Spec, publish vm.PublishBundle) (vm.Spec, error) {
	return m.library.CreatePrepared(spec, func() (func() error, error) {
		undo, err := publish()
		if err != nil {
			return nil, err
		}
		if err := engine.Validate(spec); err != nil {
			return nil, errors.Join(err, undo())
		}
		return undo, nil
	})
}

func (m *Manager) List() ([]vm.Record, error) {
	records, err := m.listStates()
	// Filesystem allocation queries must not hold the process control mutex.
	for i := range records {
		records[i].DiskUsage = vm.MeasureDiskUsage(records[i].Directory)
	}
	return records, err
}

func (m *Manager) listStates() ([]vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	specs, err := m.library.List()
	if err != nil {
		return nil, err
	}
	result := []vm.Record{}
	for _, spec := range specs {
		dir, _ := m.library.Directory(spec.ID)
		r := vm.Record{Spec: spec, State: "stopped", Log: filepath.Join(dir, "logs", "engine.log")}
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

func (m *Manager) Start(id string) (vm.Record, error) { return m.StartWithOptions(id, false) }
func (m *Manager) StartWithOptions(id string, force bool) (vm.Record, error) {
	return m.start(context.Background(), id, force, "")
}

func (m *Manager) StartWarm(ctx context.Context, id, slot string) (vm.Record, error) {
	tag, err := vm.WarmTag(slot)
	if err != nil {
		return vm.Record{}, err
	}
	return m.start(ctx, id, false, tag)
}

func (m *Manager) start(ctx context.Context, id string, force bool, warmTag string) (vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startLocked(ctx, id, force, warmTag, false)
}

func (m *Manager) startLocked(ctx context.Context, id string, force bool, warmTag string, first bool) (vm.Record, error) {
	if err := ctx.Err(); err != nil {
		return vm.Record{}, err
	}
	spec, err := m.library.Read(id)
	if err != nil {
		return vm.Record{}, err
	}
	id = spec.ID
	if first && spec.NativeGuestID() != vm.IOSARM64 {
		return vm.Record{}, errors.New("首次迁移需要原生 iOS 客体")
	}
	if p := m.active[id]; p != nil {
		if p.recovering {
			return p.record, errors.New("首次迁移正在关闭客体")
		}
		if p.record.State != "stopped" && p.record.State != "failed" {
			return p.record, errors.New("这台设备的引擎已经启动")
		}
		if err := m.interruptReclaim(ctx, p); err != nil {
			return vm.Record{}, err
		}
	}
	if err := engine.Validate(spec); err != nil {
		return vm.Record{}, err
	}
	if warmTag != "" && (spec.Engine == "vphone-cli" ||
		(spec.Engine == "sinapis-ios" && !engine.Capabilities(spec.Engine, spec.Runtime)["snapshot.full"].Available)) {
		return vm.Record{}, engine.ErrLiveSnapshotUnsupported
	}
	if m.Admission != nil {
		memory := spec.MemoryMB
		if spec.NativeGuestID() != "" {
			// Native commands allocate whole GiB, including rounded package values.
			memory = spec.NativeMemoryGiB() * 1024
		} else if memory == 0 {
			memory = spec.MemoryGiB * 1024
		}
		if memory == 0 {
			memory = 6 * 1024
		}
		release, err := m.Admission.Reserve(spec.ID, uint64(memory)<<20, scheduler.Foreground, force)
		if err != nil {
			return vm.Record{}, err
		}
		defer release()
	}

	dir, _ := m.library.Directory(id)
	packageLock, err := filelock.Acquire(filepath.Join(dir, ".lock"))
	if err != nil {
		return vm.Record{}, err
	}
	keepPackage := false
	defer func() {
		if !keepPackage {
			packageLock.Close()
		}
	}()
	lock, err := filelock.Acquire(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return vm.Record{}, err
	}
	if spec.NativeGuestID() == vm.MacOSARM64 {
		// An old bundle or a cold reset can supply raw VARS. Keep both
		// file locks during conversion, but let other VMs service controls.
		prior := m.active[id]
		m.mu.Unlock()
		err = engine.PrepareDesktopStorage(ctx, spec)
		m.mu.Lock()
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && m.active[id] != prior {
			err = errors.New("准备变量盘时设备状态已变化")
		}
		if err != nil {
			lock.Close()
			return vm.Record{}, err
		}
	}
	qmp := filepath.Join(dir, "qmp.sock")
	if spec.Engine == "sinapis-ios" {
		qmp, err = nativeMonitorAddress()
		if err != nil {
			lock.Close()
			return vm.Record{}, err
		}
	}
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
	var cmd *exec.Cmd
	var channels *nativeChannels
	if spec.Engine == "sinapis-ios" {
		cmd, channels, err = prepareNativeBoot(&spec, qmp, m.translationThreads, first)
	} else {
		cmd, err = engine.CommandWithOptions(spec, qmp, m.translationThreads)
	}
	if err != nil {
		lock.Close()
		return vm.Record{}, err
	}
	if warmTag != "" {
		// QEMU must restore before the first instruction. Missing or incompatible
		// state fails startup; never retry as an ordinary boot on that disk.
		cmd.Args = append(cmd.Args, "-loadvm", warmTag)
	}
	log, err := os.OpenFile(filepath.Join(dir, "logs", "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		channels.Close()
		lock.Close()
		return vm.Record{}, err
	}
	fmt.Fprintf(log, "\n[%s] start %s\n", time.Now().UTC().Format(time.RFC3339), spec.Name)
	var bootLog os.FileInfo
	if first {
		bootLog, err = log.Stat()
		if err != nil || !bootLog.Mode().IsRegular() {
			channels.Close()
			log.Close()
			lock.Close()
			return vm.Record{}, errors.New("无法定位首次启动的引擎日志")
		}
	}
	cmd.Stdout, cmd.Stderr = log, log
	inheritOwnership(cmd, lock)
	inheritOwnership(cmd, packageLock)
	releaseToken, err := restrictEngine(cmd)
	if err != nil {
		channels.Close()
		log.Close()
		lock.Close()
		return vm.Record{}, err
	}
	defer releaseToken()

	var bootStart time.Time
	var caches BootCaches
	if first {
		caches = firstBootCaches(cmd.Environ())
		bootStart = time.Now()
	}
	if err := cmd.Start(); err != nil {
		channels.Close()
		log.Close()
		lock.Close()
		return vm.Record{}, err
	}
	releaseOwner, err := bindProcessOwner(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		channels.Close()
		log.Close()
		lock.Close()
		return vm.Record{}, err
	}
	p := &process{record: vm.Record{Spec: spec, State: "starting", Log: log.Name(), Detail: "引擎进程已创建；客体就绪须另行检查"}, command: cmd, done: make(chan struct{}), qmp: qmp, channels: channels}
	if spec.Engine == "sinapis-ios" && len(cmd.Args) >= 3 && cmd.Args[1] == "-accel" && cmd.Args[2] == "whpx" {
		p.record.Accelerator = "whpx"
	}
	p.bootLog, p.bootStart, p.bootCaches = bootLog, bootStart, caches
	p.record.CaptureMemoryBudget(cmd)
	m.active[id] = p
	if channels != nil {
		go m.awaitNativeReady(p)
	}
	if m.OnState != nil {
		m.OnState(p.record)
	}
	keepPackage = true
	go func() {
		err := cmd.Wait()
		channels.Close()
		releaseOwner()
		log.Close()
		lock.Close()
		packageLock.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		p.stopIdleTrim()
		p.record.State = "stopped"
		p.record.GuestReady = false
		p.record.Accelerator = ""
		p.record.MemoryBudget = vm.MemoryBudget{}
		p.record.Detail = "引擎进程已退出"
		if err != nil {
			p.record.State = "failed"
			p.record.Detail = err.Error()
		}
		if p.migrationPlugin != "" {
			p.markMigrationFailure()
		}
		if m.OnState != nil {
			m.OnState(p.record)
		}
		m.scheduleReclaim(p, vm.CompactAfterStop)
		close(p.done)
	}()
	return p.record, nil
}

func (m *Manager) SetPaused(ctx context.Context, id string, paused bool) (vm.Record, error) {
	spec, readErr := m.library.Read(id)
	if readErr != nil {
		return vm.Record{}, readErr
	}
	id = spec.ID
	m.mu.Lock()
	p, ok := m.active[id]
	if !ok || p.qmp == "" || (p.record.State != "starting" && p.record.State != "running" && p.record.State != "paused") {
		m.mu.Unlock()
		return vm.Record{}, errors.New("没有可暂停或继续的活动设备")
	}
	if p.record.Engine == "vphone-cli" {
		m.mu.Unlock()
		return vm.Record{}, errors.New("此引擎尚未提供暂停接口")
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return vm.Record{}, errors.New("设备正在处理另一项控制操作")
	}
	defer p.control.Unlock()
	if !paused {
		p.stopIdleTrim()
	}
	qmp, desktop := p.qmp, p.desktop
	m.mu.Unlock()
	if desktop != nil {
		end, err := desktop.quiesce(ctx, false)
		if err != nil {
			return vm.Record{}, err
		}
		defer end()
	}
	var state engine.MonitorState
	var err error
	if paused {
		state, err = engine.Pause(ctx, qmp)
	} else {
		state, err = engine.Resume(ctx, qmp)
	}
	if err != nil {
		return vm.Record{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active[id] != p || p.record.State == "stopped" || p.record.State == "failed" {
		return p.record, errors.New("设备进程在操作期间退出")
	}
	p.record.State = state.Status
	if state.Status == "paused" && !state.Running {
		m.scheduleIdleTrim(p, engine.QueryState, trimWorkingSet)
	}
	if state.Running && p.channels != nil && !p.record.GuestReady {
		p.record.State = "starting"
		if p.readiness == nil {
			go m.awaitNativeReady(p)
		}
	}
	p.record.Detail = "引擎已确认运行状态：" + state.Status
	if m.OnState != nil {
		m.OnState(p.record)
	}
	return p.record, nil
}

func (m *Manager) Stop(ctx context.Context, id string) (vm.Record, error) {
	resolved, readErr := m.library.Read(id)
	if readErr != nil {
		return vm.Record{}, readErr
	}
	id = resolved.ID
	m.mu.Lock()
	p, ok := m.active[id]
	if !ok || p.record.State == "stopped" || p.record.State == "failed" {
		m.mu.Unlock()
		return vm.Record{}, errors.New("没有由当前 daemon 管理的活动引擎；未发送信号")
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return vm.Record{}, errors.New("设备正在处理另一项控制操作")
	}
	defer p.control.Unlock()
	p.stopIdleTrim()
	spec, done, qmp, desktop := p.record.Spec, p.done, p.qmp, p.desktop
	m.mu.Unlock()
	// A wedged console must not prevent the agent shutdown or ACPI fallback.
	if desktop != nil {
		if end, err := desktop.quiesce(ctx, false); err == nil {
			defer end()
		}
	}
	grace, cancel := context.WithTimeout(ctx, 10*time.Second)
	var err error
	if p.channels != nil {
		err = p.channels.probe.Shutdown(grace)
	} else {
		err = engine.Shutdown(grace, spec)
	}
	cancel()
	if err != nil && (spec.Engine == "vphone-linux" || p.channels != nil) {
		target := qmp
		if target == "" && spec.Engine == "vphone-linux" {
			dir, _ := m.library.Directory(id)
			target = filepath.Join(dir, "qmp.sock")
		}
		if target != "" {
			err = engine.PowerDown(ctx, target)
		}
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
	f, err := os.Open(filepath.Join(dir, "logs", "engine.log"))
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
