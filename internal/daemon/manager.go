// Package daemon owns engine processes independently of the desktop window.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/scheduler"
	"github.com/Kuddev/sinapis/internal/vm"
)

type process struct {
	control          sync.Mutex
	record           vm.Record
	command          *exec.Cmd
	done             chan struct{}
	qmp              string
	channels         *nativeChannels
	desktop          *displaySession
	readiness        *readyCheck
	resumeWait       chan struct{} // explicit iOS health waiters while paused, protected by Manager.mu
	resumePending    bool          // same-process resume after a confirmed iOS health response
	generation       uint64
	genCtx           context.Context
	genCancel        context.CancelFunc
	clockResponded   bool
	postReadyClock   bool
	primedPhones     [16]*displaySession
	primedDesktopGen uint64
	background       bool
	highLoad         bool
	cancelStart      context.CancelFunc
	warmStart        bool
	restoring        bool
	cancelTrim       func()
	reclaim          *diskReclaim
	bootLog          os.FileInfo
	bootStart        time.Time
	bootTiming       *phoneBootTiming
	bootCaches       BootCaches
	recovering       bool
	migrationPlugin  string
}
type Manager struct {
	Admission           *scheduler.Admission
	OnState             func(vm.Record)
	translationThreads  int
	mu                  sync.Mutex
	library             vm.Library
	active              map[string]*process
	reclaiming          sync.Mutex
	daemonPowerActive   bool
	applyDaemonPower    func(bool)
	postReadyClockDelay *time.Duration
	postReadyClockHook  func(context.Context, *process, uint64)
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
		if p := m.active[spec.ID]; p != nil {
			r = p.record
		}
		if r.State == "stopped" || r.State == "failed" {
			// A cached exit belongs to the previous process. Another library
			// may now own the bundle, and the package may have been updated.
			r.Spec = spec
			if spec.NativeGuestID() != "" {
				r.Endpoint = ""
			}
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
	return m.start(context.Background(), id, force, "", false)
}

func (m *Manager) StartCold(ctx context.Context, id string, force bool) (vm.Record, error) {
	return m.start(ctx, id, force, "", true)
}

func (m *Manager) StartWarm(ctx context.Context, id, slot string) (vm.Record, error) {
	tag, err := vm.WarmTag(slot)
	if err != nil {
		return vm.Record{}, err
	}
	return m.start(ctx, id, false, tag, false)
}

func (m *Manager) start(ctx context.Context, id string, force bool, warmTag string, cold bool) (vm.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startLocked(ctx, id, force, warmTag, false, cold)
}

func (m *Manager) startLocked(ctx context.Context, id string, force bool, warmTag string, first, cold bool) (_ vm.Record, resultErr error) {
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
	prior := m.active[id]
	if prior != nil {
		if prior.recovering {
			return prior.record, errors.New("首次迁移正在关闭客体")
		}
		if prior.record.State != "stopped" && prior.record.State != "failed" {
			return prior.record, errors.New("这台设备的引擎已经启动")
		}
	}
	// Publish a cancellable preparation, separate from the child that will
	// own the native channels. Stop can cancel it until the spawn commits.
	ctx, cancel := context.WithCancel(ctx)
	dir, _ := m.library.Directory(id)
	pending := &process{
		record:      vm.Record{Spec: spec, State: "starting", Log: filepath.Join(dir, "logs", "engine.log"), Detail: "正在准备启动引擎"},
		cancelStart: cancel, done: make(chan struct{}),
	}
	if spec.NativeGuestID() != "" {
		// Only bindIOS can publish a bridge for this generation.
		pending.record.Endpoint = ""
	}
	m.active[id] = pending
	start := preparedStart{threads: m.translationThreads, admission: m.Admission}
	launched, undoMarker := false, false
	defer func() {
		cancel()
		if undoMarker {
			resultErr = errors.Join(resultErr, vm.FinishNativeRun(spec.Directory))
		}
		if start.release != nil {
			start.release()
		}
		if !launched {
			start.channels.Close()
			start.owner.Close()
			start.packageLock.Close()
		}
		if m.active[id] == pending {
			if prior == nil {
				delete(m.active, id)
			} else {
				m.active[id] = prior
			}
		}
		close(pending.done)
	}()
	if prior != nil && prior.reclaim != nil {
		// Keep the pending start visible while joining the post-stop disk job.
		pending.reclaim = prior.reclaim
		if err := m.interruptReclaim(ctx, pending); err != nil {
			return vm.Record{}, err
		}
		prior.reclaim = nil
	}
	m.mu.Unlock()
	err = start.prepare(ctx, m.library, &spec, dir, warmTag, first, force, cold)
	if err == nil && spec.NativeGuestID() != "" {
		// Sync before spawn, outside the global control lock. The bundle
		// remains exclusively owned throughout preparation and publication.
		if err = vm.MarkNativeRun(spec, start.interrupted); err != nil {
			err = fmt.Errorf("无法保存启动前磁盘记录，已取消启动：%w", err)
		} else {
			undoMarker = !start.interrupted
		}
	}
	m.mu.Lock()
	if errors.Is(err, errStartSpecChanged) {
		// Drop the old stopped record so List reads the new configuration.
		prior = nil
	}
	if err != nil {
		return vm.Record{}, err
	}
	if err := ctx.Err(); err != nil {
		return vm.Record{}, err
	}
	if m.active[id] != pending {
		return vm.Record{}, errors.New("启动准备期间设备状态已变化")
	}
	// Keep spawn, ownership binding and publication atomic for Stop and List.
	cmd, channels, qmp := start.command, start.channels, start.qmp
	lock, packageLock := start.owner, start.packageLock
	effectiveWarm := start.warmTag
	if effectiveWarm != "" {
		// QEMU must restore before the first instruction. Missing or incompatible
		// state fails startup; never retry as an ordinary boot on that disk.
		cmd.Args = append(cmd.Args, "-loadvm", effectiveWarm)
	}
	log, err := os.OpenFile(filepath.Join(dir, "logs", "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return vm.Record{}, err
	}
	fmt.Fprintf(log, "\n[%s] start %s\n", time.Now().UTC().Format(time.RFC3339), spec.Name)
	var bootLog os.FileInfo
	if first {
		bootLog, err = log.Stat()
		if err != nil || !bootLog.Mode().IsRegular() {
			log.Close()
			return vm.Record{}, errors.New("无法定位首次启动的引擎日志")
		}
	}
	cmd.Stdout, cmd.Stderr = log, log
	releaseToken, err := restrictEngine(cmd)
	if err != nil {
		log.Close()
		return vm.Record{}, err
	}
	defer releaseToken()

	var bootStart time.Time
	var caches BootCaches
	if first {
		caches = firstBootCaches(cmd.Environ())
		bootStart = time.Now()
	}
	if err := ctx.Err(); err != nil {
		log.Close()
		return vm.Record{}, err
	}
	var timingStart time.Time
	if !first && effectiveWarm == "" && channels != nil && spec.NativeGuestID() == vm.IOSARM64 && os.Getenv("SINAPIS_BOOT_TIMING") == "1" {
		timingStart = time.Now()
	}
	if err := startOwned(cmd, lock, packageLock); err != nil {
		log.Close()
		return vm.Record{}, err
	}
	// Even if job binding fails, the child can already have written data.
	undoMarker = false
	releaseOwner, err := bindProcessOwner(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		log.Close()
		return vm.Record{}, err
	}
	if channels != nil && spec.Engine == "sinapis-ios" && spec.NativeGuestID() == vm.IOSARM64 && spec.CPUs == 4 && !first &&
		len(cmd.Args) >= 3 && cmd.Args[1] == "-accel" && strings.HasPrefix(cmd.Args[2], "tcg,") {
		child := cmd.Process
		channels.interactive = sync.OnceFunc(func() { setIOSLocality(child) })
	}
	detail := "引擎进程已创建；客体就绪须另行检查"
	if start.interrupted {
		detail = "上次运行中断，已核对磁盘布局和现有 qcow2 镜像，正在冷启动并等待客体就绪"
	} else if start.quickBootSlot != "" {
		detail = fmt.Sprintf("正在从预热快照槽位 %s 快速恢复；客体就绪须另行检查", start.quickBootSlot)
	} else if effectiveWarm != "" {
		detail = "正在从预热快照恢复；客体就绪须另行检查"
	}
	p := &process{record: vm.Record{Spec: spec, State: "starting", Log: log.Name(), Detail: detail}, command: cmd, done: make(chan struct{}), qmp: qmp, channels: channels}
	if spec.Engine == "sinapis-ios" && len(cmd.Args) >= 3 && cmd.Args[1] == "-accel" && cmd.Args[2] == "whpx" {
		p.record.Accelerator = "whpx"
	}
	p.bootLog, p.bootStart, p.bootCaches = bootLog, bootStart, caches
	if !timingStart.IsZero() {
		p.bootTiming = newPhoneBootTiming(os.Stderr, timingStart, cmd.Process.Pid)
	}
	p.warmStart = effectiveWarm != ""
	p.record.CaptureMemoryBudget(cmd)
	m.active[id] = p
	m.syncDaemonPowerPolicyLocked()
	launched = true
	if channels != nil {
		go m.awaitNativeReady(p)
	}
	if m.OnState != nil {
		m.OnState(p.record)
	}
	go func() {
		err := cmd.Wait()
		channels.Close()
		if channels != nil && err == nil {
			err = vm.FinishNativeRun(spec.Directory)
		}
		releaseOwner()
		log.Close()
		lock.Close()
		packageLock.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		p.stopIdleTrim()
		p.record.State = "stopped"
		p.record.GuestReady = false
		if channels != nil {
			p.record.Endpoint = ""
		}
		p.record.Accelerator = ""
		p.record.MemoryBudget = vm.MemoryBudget{}
		p.record.Detail = "引擎进程已退出"
		if err != nil {
			p.record.State = "failed"
			p.record.Detail = err.Error()
			if channels != nil {
				p.record.Detail += "。未确认正常退出，下次启动将先检查磁盘。"
			}
		}
		if p.migrationPlugin != "" {
			p.markMigrationFailure()
		}
		m.syncDaemonPowerPolicyLocked()
		if m.OnState != nil {
			m.OnState(p.record)
		}
		m.scheduleReclaim(p, vm.CompactAfterStop)
		close(p.done)
	}()
	return p.record, nil
}

type preparedStart struct {
	threads            int
	admission          *scheduler.Admission
	owner, packageLock *filelock.Lock
	release            func()
	command            *exec.Cmd
	channels           *nativeChannels
	qmp                string
	warmTag            string
	quickBootSlot      string
	interrupted        bool
}

var errStartSpecChanged = errors.New("启动准备期间设备配置已变化，请刷新后重新启动")

func (s *preparedStart) prepare(ctx context.Context, library vm.Library, spec *vm.Spec, dir, warmTag string, first, force, cold bool) error {
	// Another library client may have committed a configuration change
	// between resolving the ID and joining an in-flight disk reclaim.
	var err error
	s.packageLock, err = filelock.AcquireForEngine(filepath.Join(dir, ".lock"))
	if err != nil {
		return err
	}
	current, err := library.Read(spec.ID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, *spec) {
		return errStartSpecChanged
	}
	// Validate before writing even the owner lock into the external bundle.
	if err := engine.Validate(*spec); err != nil {
		return err
	}
	s.warmTag = warmTag
	if s.warmTag != "" {
		switch spec.Engine {
		case "vphone-cli":
			return engine.ErrLiveSnapshotUnsupported
		case "sinapis-ios":
			manifest, err := engine.ReadManifest(spec.Runtime)
			if err != nil || !manifest.Capabilities.MemorySnapshot {
				return engine.ErrLiveSnapshotUnsupported
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.owner, err = filelock.AcquireForEngine(filepath.Join(spec.Directory, ".sinapis-owner.lock"))
	if err != nil {
		return err
	}
	if spec.NativeGuestID() != "" {
		s.interrupted, err = vm.CheckInterruptedRun(ctx, *spec)
		if err != nil {
			return fmt.Errorf("上次运行中断，磁盘检查未通过，已阻止启动。请保留原盘及写层：%w", err)
		}
		if s.interrupted && warmTag != "" {
			return errors.New("上次运行中断，请先冷启动以保留当前写层，暂不加载热快照")
		}
	}
	if !s.interrupted && s.warmTag == "" && !cold && !first && !force {
		s.warmTag, s.quickBootSlot = resolveQuickBootTag(*spec)
	}
	if s.admission != nil {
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
		s.release, err = s.admission.Reserve(spec.ID, uint64(memory)<<20, scheduler.Foreground, force)
		if err != nil {
			return err
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if spec.NativeGuestID() == vm.MacOSARM64 {
		if err := prepareDesktopStart(ctx, *spec, s.warmTag != ""); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	} else if spec.NativeGuestID() == vm.IOSARM64 {
		if err := prepareIOSStart(ctx, *spec, warmTag != ""); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.qmp, err = startMonitor(spec.Engine, dir)
	if err != nil {
		return err
	}
	if spec.Engine == "sinapis-ios" {
		s.command, s.channels, err = prepareNativeBoot(spec, s.qmp, s.threads, first, s.warmTag != "")
	} else {
		s.command, err = engine.CommandWithOptions(*spec, s.qmp, s.threads)
	}
	return err
}

func prepareDesktopStart(ctx context.Context, spec vm.Spec, warm bool) error {
	if warm {
		// A blank or converted VARS bank cannot contain the saved generation.
		format, err := vm.ARM64VarsFormat(spec.Directory)
		if err != nil {
			return err
		}
		if format != "qcow2" {
			return errors.New("预热启动需要含快照的 qcow2 变量盘")
		}
		return nil
	}
	return engine.PrepareDesktopStorage(ctx, spec)
}

func prepareIOSStart(ctx context.Context, spec vm.Spec, warm bool) error {
	if warm {
		// A freshly converted companion drive cannot contain the saved
		// generation. Require verified qcow2 companions before -loadvm.
		_, ready, err := vm.IOSLiveStorageReady(spec.Directory)
		if err != nil {
			return err
		}
		if !ready {
			return errors.New("预热启动需要含快照的 iOS qcow2 伴生盘（aux-pci.qcow2）")
		}
		return nil
	}
	return engine.PrepareIOSStorage(ctx, spec)
}

func startMonitor(engineName, dir string) (string, error) {
	if engineName == "sinapis-ios" {
		return nativeMonitorAddress()
	}
	qmp := filepath.Join(dir, "qmp.sock")
	if engineName == "vphone-linux" {
		if len(qmp) > 100 {
			return "", errors.New("数据目录过长，QMP Unix socket 路径需少于 100 字节")
		}
		if info, err := os.Lstat(qmp); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				return "", errors.New("QMP 路径已存在且不是 socket")
			}
			if err := os.Remove(qmp); err != nil {
				return "", err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return qmp, nil
}

func (m *Manager) SetPaused(ctx context.Context, id string, paused bool) (vm.Record, error) {
	return m.setPaused(ctx, id, paused, false)
}

// The optional unlock stays under the same process control lock as resume.
// The daemon owns the transport; no saved endpoint or caller-selected port is used.
func (m *Manager) setPaused(ctx context.Context, id string, paused, unlock bool) (vm.Record, error) {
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
	if unlock && (paused || p.record.State != "paused" || !p.resumePending || p.record.NativeGuestID() != vm.IOSARM64 ||
		p.channels == nil || p.channels.client == nil || !m.canProbe(p)) {
		m.mu.Unlock()
		return vm.Record{}, errors.New("仅支持继续并解锁暂停前已就绪的原生 iOS 设备")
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
	if m.active[id] != p || p.record.State == "stopped" || p.record.State == "failed" {
		record := p.record
		m.mu.Unlock()
		if unlock {
			return vm.Record{}, errors.New("设备进程已退出或切换，未发送解锁请求")
		}
		return record, errors.New("设备进程在操作期间退出")
	}
	if state.Status == "paused" && !state.Running {
		p.pausePhoneHealth()
		if p.command != nil {
			setEnginePowerPolicy(p.command.Process, false)
		}
		m.scheduleIdleTrim(p, engine.QueryState, trimWorkingSet)
	} else if state.Running && p.command != nil {
		setEnginePowerPolicy(p.command.Process, true)
	}
	p.record.State = state.Status
	if !paused && state.Running && p.record.GuestReady && p.channels != nil && p.channels.client != nil && spec.NativeGuestID() == vm.IOSARM64 {
		gen, genCtx := p.ensureGenerationLocked()
		m.schedulePostReadyClockLocked(p, gen, genCtx)
	}
	if state.Running {
		p.wakeResumeWaiters()
	}
	p.record.Detail = "引擎已确认运行状态：" + state.Status
	if state.Running && p.channels != nil && !p.record.GuestReady {
		p.record.State = "starting"
		p.record.Detail = "引擎已恢复，正在重新确认客体服务。"
		if p.readiness == nil {
			go m.awaitNativeReady(p)
		}
	}
	m.syncDaemonPowerPolicyLocked()
	if m.OnState != nil {
		m.OnState(p.record)
	}
	record := p.record
	m.mu.Unlock()
	if unlock {
		if !state.Running {
			return record, errors.New("引擎未确认恢复，未发送解锁请求")
		}
		return m.unlockResumedPhone(ctx, p)
	}
	return record, nil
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
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return vm.Record{}, err
	}
	if p.cancelStart != nil {
		p.cancelStart()
		m.mu.Unlock()
		select {
		case <-p.done:
			return vm.Record{Spec: resolved, State: "stopped", Detail: "已取消引擎启动"}, nil
		case <-ctx.Done():
			return vm.Record{}, ctx.Err()
		}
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
	if p.record.State == "starting" || p.record.State == "running" || p.record.State == "paused" {
		p.record.State = "stopping"
		p.wakeResumeWaiters()
		p.record.GuestReady = false
		if p.channels != nil {
			p.record.Endpoint = ""
		}
		p.record.Detail = "已请求客体正常关机，正在等待引擎退出"
		if check := p.readiness; check != nil && check.cancel != nil {
			check.cancel()
		}
		if m.OnState != nil {
			m.OnState(p.record)
		}
	}
	m.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.record.State == "stopped" || p.record.State == "failed" {
		return p.record, nil
	}
	if m.active[id] == p && p.record.State == "stopping" {
		p.record.Detail = "等待关机已中断，引擎尚未确认退出。请勿启动共享此磁盘的设备。"
		if m.OnState != nil {
			m.OnState(p.record)
		}
	}
	return p.record, fmt.Errorf("关机尚未完成，未强制结束进程：%w", ctx.Err())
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
