// Package daemon owns engine processes independently of the desktop window.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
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
	requestStart := time.Now()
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
	bootTimingEnabled := !first && channels != nil && spec.NativeGuestID() == vm.IOSARM64 && os.Getenv("SINAPIS_BOOT_TIMING") == "1"
	isIOSTCG := channels != nil && spec.Engine == "sinapis-ios" && spec.NativeGuestID() == vm.IOSARM64 && !first &&
		len(cmd.Args) >= 3 && cmd.Args[1] == "-accel" && strings.HasPrefix(cmd.Args[2], "tcg,")
	var affinityPlan IOSAffinityPlan
	if isIOSTCG {
		affinityPlan = planIOSLaunchAffinity(cmd, spec.CPUs)
		applyIOSLaunchAffinityEnv(cmd, affinityPlan)
	}
	if err := startOwned(cmd, lock, packageLock); err != nil {
		log.Close()
		return vm.Record{}, err
	}
	engineCreated := time.Now()
	child := cmd.Process
	// Even if job binding fails, the child can already have written data.
	undoMarker = false
	releaseOwner, err := bindProcessOwner(cmd)
	if err != nil {
		child.Kill()
		cmd.Wait()
		releaseOwnedEnginePolicy(child)
		log.Close()
		return vm.Record{}, err
	}
	if isIOSTCG {
		recordIOSLocalityPlanEnv(child.Pid, affinityPlan)
	}
	if isIOSTCG && affinityPlan.EnableProcessLocality {
		guestCPUs := affinityPlan.GuestCPUs
		channels.interactive = sync.OnceFunc(func() { setIOSLocalityForCPUs(child, guestCPUs) })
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
	p.ensureGenerationLocked()
	if spec.Engine == "sinapis-ios" && len(cmd.Args) >= 3 && cmd.Args[1] == "-accel" && cmd.Args[2] == "whpx" {
		p.record.Accelerator = "whpx"
	}
	p.bootLog, p.bootStart, p.bootCaches = bootLog, bootStart, caches
	if bootTimingEnabled {
		p.bootTiming = newPhoneBootTimingWithOrigin(os.Stderr, requestStart, engineCreated, child.Pid, true)
		if effectiveWarm != "" {
			p.bootTiming.setMissingReason(BootStageRX, "warm_start_no_cold_rx")
		}
	}
	p.warmStart = effectiveWarm != ""
	p.record.CaptureMemoryBudget(cmd)
	if prior != nil {
		prior.cancelGenerationLocked()
	}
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
		p.cancelGenerationLocked()
		p.background = false
		p.highLoad = false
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
		if p.bootTiming != nil {
			for _, stage := range canonicalBootTimingStages {
				p.bootTiming.setMissingReason(stage, "process_exited_before_stage")
			}
		}
		if p.migrationPlugin != "" {
			p.markMigrationFailure()
		}
		// Ensure policy controller & process handle are released by original
		// *os.Process identity on both normal and abnormal exit before signaling done.
		releaseOwnedEnginePolicy(child)
		m.syncDaemonPowerPolicyLocked()
		if m.OnState != nil {
			m.OnState(p.record)
		}
		m.scheduleReclaim(p, vm.CompactAfterStop)
		close(p.done)
	}()
	return p.record, nil
}

func effectiveCommandCPUs(specCPUs int, args []string) int {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-smp" {
			continue
		}
		firstPart, _, _ := strings.Cut(strings.TrimSpace(args[i+1]), ",")
		firstPart = strings.TrimPrefix(firstPart, "cpus=")
		if n, err := strconv.Atoi(strings.TrimSpace(firstPart)); err == nil && n > 0 {
			return n
		}
	}
	return specCPUs
}

// applyIOSLaunchAffinityEnv updates SINAPIS_TCG_TIERED_CPUS before process
// start: injecting "=1" when tiered thread pinning is selected, or clearing an
// inherited value when process-wide / disabled affinity was chosen to prevent
// conflicting process and thread masks.
func applyIOSLaunchAffinityEnv(cmd *exec.Cmd, plan IOSAffinityPlan) {
	if cmd == nil {
		return
	}
	const key = "SINAPIS_TCG_TIERED_CPUS"
	if plan.ClearTieredEnv {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		out := cmd.Env[:0]
		for _, entry := range cmd.Env {
			k, _, ok := strings.Cut(entry, "=")
			if ok && strings.EqualFold(k, key) {
				continue
			}
			out = append(out, entry)
		}
		cmd.Env = out
		return
	}
	if !plan.InjectTieredEnv {
		return
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	emptyIdx := -1
	for i, entry := range cmd.Env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(k, key) {
			continue
		}
		if strings.TrimSpace(v) != "" {
			return
		}
		emptyIdx = i
	}
	if emptyIdx >= 0 {
		cmd.Env[emptyIdx] = key + "=1"
		return
	}
	cmd.Env = append(cmd.Env, key+"=1")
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

// StopState identifies the shutdown result and safe recovery options.
type StopState string

const (
	StopStateExitedNormally StopState = "exited_normally"
	StopStateExitFailed     StopState = "exit_failed"
	StopStateUnconfirmed    StopState = "shutdown_unconfirmed"
	StopStateStillStopping  StopState = "still_stopping"
	StopStateGuestTimeout   StopState = "guest_timeout"
	StopStateLockHeld       StopState = "lock_held"
	StopStateStaleMarker    StopState = "stale_marker"
)

// StopOutcome provides structured shutdown status and explicit non-destructive
// recovery instructions for each stop state.
type StopOutcome struct {
	ID              string    `json:"id,omitempty"`
	State           string    `json:"state,omitempty"`
	StopState       StopState `json:"stop_state"`
	Stage           string    `json:"stage"`
	Detail          string    `json:"detail,omitempty"`
	LockRetained    bool      `json:"lock_retained"`
	ProcessRetained bool      `json:"process_retained"`
	MarkerPresent   bool      `json:"marker_present"`
	RecoverySteps   []string  `json:"recovery_steps"`
}

// StopError wraps a shutdown failure/timeout with its structured StopOutcome
// while preserving the underlying error (such as context.DeadlineExceeded).
type StopError struct {
	Outcome StopOutcome
	Message string
	Err     error
}

func (e *StopError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Outcome.Stage
}

func (e *StopError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// StopOutcomeJSON encodes the structured stop outcome for service/CLI layers
// without creating package import cycles.
func (e *StopError) StopOutcomeJSON() ([]byte, string, string) {
	if e == nil {
		return nil, "", ""
	}
	raw, err := json.Marshal(e.Outcome)
	if err != nil {
		return nil, e.Outcome.Stage, e.Outcome.Detail
	}
	return raw, e.Outcome.Stage, e.Outcome.Detail
}

// BuildStopOutcome constructs a structured StopOutcome with state-specific
// non-destructive recovery steps.
func BuildStopOutcome(stopState StopState, id, vmState, detail string, lockRetained, processRetained, markerPresent bool) StopOutcome {
	outcome := StopOutcome{
		ID:              id,
		State:           vmState,
		StopState:       stopState,
		Detail:          detail,
		LockRetained:    lockRetained,
		ProcessRetained: processRetained,
		MarkerPresent:   markerPresent,
	}
	switch stopState {
	case StopStateExitedNormally:
		outcome.Stage = "引擎已正常退出并释放写锁"
		outcome.RecoverySteps = []string{
			"引擎已正常退出且写锁已释放，无需恢复操作。",
			"可安全执行下次启动或冷快照操作。",
		}
	case StopStateExitFailed:
		outcome.Stage = "引擎异常退出"
		outcome.RecoverySteps = []string{"查看引擎日志与磁盘检查结果，确认写锁已释放后再冷启动。"}
	case StopStateUnconfirmed:
		outcome.Stage = "尚未确认关机请求已送达"
		outcome.RecoverySteps = []string{"通过 vm status 核对当前状态。引擎仍在运行时可重试 vm stop，请保留进程和写锁。"}
	case StopStateStillStopping:
		outcome.Stage = "关机请求已发出，引擎仍在停止"
		outcome.RecoverySteps = []string{
			"原引擎进程与磁盘写锁已安全保留，禁止强杀进程、禁止删除锁文件、禁止复制热盘。",
			"等待客体完成磁盘落盘后，通过 vm list 或 vm status 确认状态变为 stopped。",
			"在确认退出并释放写锁前，勿启动共享同一磁盘或写层的其他实例。",
		}
	case StopStateGuestTimeout:
		outcome.Stage = "客体关机响应超时，已保留原进程与写锁"
		outcome.RecoverySteps = []string{
			"客体代理未在时限内确认关机；原进程与写锁均已保留，禁止强杀进程、禁止删除锁文件、禁止复制热盘。",
			"检查 engine.log 与客体服务状态（vm guest health），确认客体是否仍在落盘或阻塞。",
			"稍后重试正常停机（vm stop），在状态确认为 stopped 前勿操作底层磁盘或锁文件。",
		}
	case StopStateLockHeld:
		outcome.Stage = "磁盘写锁仍被占用，未发送关机信号"
		outcome.RecoverySteps = []string{
			"当前 daemon 未接管活动引擎，但磁盘写锁（.sinapis-owner.lock）仍处于持有状态。",
			"禁止手动删除锁文件、强杀未知进程或复制正在写入的磁盘。",
			"核对当前持锁的引擎进程并等待其正常退出，再通过 vm list 复核状态。",
		}
	case StopStateStaleMarker:
		outcome.Stage = "写锁已释放，但检测到上次运行残留标记"
		outcome.RecoverySteps = []string{
			"未检测到活动引擎且写锁已释放，但存在上次运行的残留标记（.sinapis-run.json）。",
			"禁止手动删除标记文件或复制热盘；请执行冷启动（vm start --cold）触发只读磁盘核验，随后正常关机以清理标记。",
			"若只读磁盘检查未通过，请保留原盘与写层并恢复已知完好的冷快照。",
		}
	default:
		outcome.Stage = "停机状态待核查"
		outcome.RecoverySteps = []string{
			"禁止强杀进程、删除锁文件或复制热盘；请通过 vm list 与 engine.log 核对当前状态。",
		}
	}
	return outcome
}

func hasRunMarker(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(dir, ".sinapis-run.json"))
	return err == nil
}

func isOwnerLockHeld(dir string) bool {
	if dir == "" {
		return false
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".sinapis-owner.lock"))
	if err != nil {
		return true
	}
	_ = lock.Close()
	return false
}

// InspectStopState inspects the current shutdown, ownership lock, and run
// marker state for id without mutating locks, markers, or live processes (E08).
func (m *Manager) InspectStopState(id string) (StopOutcome, error) {
	resolved, err := m.library.Read(id)
	if err != nil {
		return StopOutcome{}, err
	}
	id = resolved.ID
	m.mu.Lock()
	p := m.active[id]
	var state, detail string
	active := false
	if p != nil {
		state = p.record.State
		detail = p.record.Detail
		active = state != "stopped" && state != "failed"
	}
	m.mu.Unlock()
	if active {
		stage := StopStateUnconfirmed
		if state == "stopping" {
			stage = StopStateStillStopping
		}
		return BuildStopOutcome(stage, id, state, detail, true, true, hasRunMarker(resolved.Directory)), nil
	}
	return inspectInactiveStopOutcome(resolved, state, detail), nil
}

func inspectInactiveStopOutcome(spec vm.Spec, vmState, detail string) StopOutcome {
	if vmState == "" {
		vmState = "stopped"
	}
	lockHeld := isOwnerLockHeld(spec.Directory)
	marker := hasRunMarker(spec.Directory)
	switch {
	case lockHeld:
		return BuildStopOutcome(StopStateLockHeld, spec.ID, "needs_attention", detail, true, true, marker)
	case marker:
		return BuildStopOutcome(StopStateStaleMarker, spec.ID, vmState, detail, false, false, true)
	case vmState == "failed":
		return BuildStopOutcome(StopStateExitFailed, spec.ID, vmState, detail, false, false, false)
	default:
		return BuildStopOutcome(StopStateExitedNormally, spec.ID, vmState, detail, false, false, false)
	}
}

// BootTiming returns the structured 10-milestone boot timeline snapshot for id
// when SINAPIS_BOOT_TIMING was active for the process (E01).
func (m *Manager) BootTiming(id string) (BootTimingSnapshot, bool) {
	resolved, err := m.activeID(id)
	if err != nil {
		return BootTimingSnapshot{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.active[resolved]
	if p == nil || p.bootTiming == nil {
		return BootTimingSnapshot{}, false
	}
	return p.bootTiming.snapshot(), true
}

// SetEngineBackground applies or clears the D09 background scheduling policy on
// the active engine process by original *os.Process identity.
func (m *Manager) SetEngineBackground(id string, background bool) (EnginePolicyDecision, error) {
	resolved, err := m.activeID(id)
	if err != nil {
		return EnginePolicyDecision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.active[resolved]
	if p == nil || p.command == nil || p.command.Process == nil || !m.canProbe(p) {
		return EnginePolicyDecision{}, errors.New("没有可调整后台调度策略的活动引擎")
	}
	if p.record.State == "paused" {
		return EnginePolicyDecision{}, errors.New("设备已暂停，暂停态调度策略优先于后台策略")
	}
	p.background = background
	return setEngineBackgroundPolicy(p.command.Process, background), nil
}

// SetEngineHighLoad applies or clears the D09 high-load scheduling policy on
// the active engine process by original *os.Process identity.
func (m *Manager) SetEngineHighLoad(id string, highLoad bool) (EnginePolicyDecision, error) {
	resolved, err := m.activeID(id)
	if err != nil {
		return EnginePolicyDecision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.active[resolved]
	if p == nil || p.command == nil || p.command.Process == nil || !m.canProbe(p) {
		return EnginePolicyDecision{}, errors.New("没有可调整高负载调度策略的活动引擎")
	}
	if p.record.State == "paused" {
		return EnginePolicyDecision{}, errors.New("设备已暂停，暂不应用高负载策略")
	}
	p.highLoad = highLoad
	return setEngineHighLoadPolicy(p.command.Process, highLoad), nil
}

// SetEngineLifecyclePolicy applies an explicit lifecycle state transition bound
// to the live process generation and original *os.Process identity (D09).
func (m *Manager) SetEngineLifecyclePolicy(id string, state EngineLifecycleState) (EnginePolicyDecision, error) {
	resolved, err := m.activeID(id)
	if err != nil {
		return EnginePolicyDecision{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.active[resolved]
	if p == nil || p.command == nil || p.command.Process == nil || !m.canProbe(p) {
		return EnginePolicyDecision{}, errors.New("没有可应用生命周期策略的活动引擎")
	}
	if (state == EngineStateBackground || state == EngineStateHighLoad) && p.record.State == "paused" {
		return EnginePolicyDecision{}, errors.New("设备已暂停，暂不覆盖暂停态调度策略")
	}
	gen, _ := p.ensureGenerationLocked()
	switch state {
	case EngineStateBackground:
		p.background = true
	case EngineStateHighLoad:
		p.highLoad = true
	case EngineStateResumed, EngineStateInteractive, EngineStateRunning:
		p.background = false
		if state != EngineStateHighLoad {
			p.highLoad = false
		}
	}
	return applyEngineLifecyclePolicy(p.command.Process, EngineTransitionKey{State: state, Generation: gen}), nil
}

func (m *Manager) SetPaused(ctx context.Context, id string, paused bool) (vm.Record, error) {
	return m.setPaused(ctx, id, paused, false)
}

func (m *Manager) setPaused(ctx context.Context, id string, paused, unlock bool) (vm.Record, error) {
	record, _, err := m.setPausedWithUnlock(ctx, id, paused, unlock)
	return record, err
}

// The optional unlock stays under the same process control lock as resume.
// The daemon owns the transport; no saved endpoint or caller-selected port is used.
func (m *Manager) setPausedWithUnlock(ctx context.Context, id string, paused, unlock bool) (vm.Record, ResumeUnlockStatus, error) {
	spec, readErr := m.library.Read(id)
	if readErr != nil {
		return vm.Record{}, ResumeUnlockStatus{}, readErr
	}
	id = spec.ID
	m.mu.Lock()
	p, ok := m.active[id]
	if !ok || p.qmp == "" || (p.record.State != "starting" && p.record.State != "running" && p.record.State != "paused") {
		m.mu.Unlock()
		return vm.Record{}, ResumeUnlockStatus{}, errors.New("没有可暂停或继续的活动设备")
	}
	if unlock && (paused || p.record.State != "paused" || !p.resumePending || p.record.NativeGuestID() != vm.IOSARM64 ||
		p.channels == nil || p.channels.client == nil || !m.canProbe(p)) {
		m.mu.Unlock()
		return vm.Record{}, ResumeUnlockStatus{}, errors.New("仅支持继续并解锁暂停前已就绪的原生 iOS 设备")
	}
	if p.record.Engine == "vphone-cli" {
		m.mu.Unlock()
		return vm.Record{}, ResumeUnlockStatus{}, errors.New("此引擎尚未提供暂停接口")
	}
	if !p.control.TryLock() {
		m.mu.Unlock()
		return vm.Record{}, ResumeUnlockStatus{}, errors.New("设备正在处理另一项控制操作")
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
			return vm.Record{}, ResumeUnlockStatus{}, err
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
		return vm.Record{}, ResumeUnlockStatus{}, err
	}
	m.mu.Lock()
	if m.active[id] != p || p.record.State == "stopped" || p.record.State == "failed" {
		record := p.record
		m.mu.Unlock()
		if unlock {
			return vm.Record{}, ResumeUnlockStatus{}, errors.New("设备进程已退出或切换，未发送解锁请求")
		}
		return record, ResumeUnlockStatus{}, errors.New("设备进程在操作期间退出")
	}
	if state.Status == "paused" && !state.Running {
		p.pausePhoneHealth()
		p.background = false
		p.highLoad = false
		if p.command != nil {
			setEnginePowerPolicy(p.command.Process, false)
		}
		m.scheduleIdleTrim(p, engine.QueryState, trimWorkingSet)
	} else if state.Running && p.command != nil {
		p.background = false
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
			return record, ResumeUnlockStatus{}, errors.New("引擎未确认恢复，未发送解锁请求")
		}
		return m.unlockResumedPhoneWithStatus(ctx, p)
	}
	return record, ResumeUnlockStatus{}, nil
}

// Called with a snapshot of the original process after its exit handler ran.
func stoppedRecord(record vm.Record) (vm.Record, error) {
	if record.State == "failed" {
		outcome := inspectInactiveStopOutcome(record.Spec, record.State, record.Detail)
		return record, &StopError{Outcome: outcome, Message: "引擎异常退出：" + record.Detail}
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
		var lastState, lastDetail string
		if ok {
			lastState, lastDetail = p.record.State, p.record.Detail
		}
		m.mu.Unlock()
		outcome := inspectInactiveStopOutcome(resolved, lastState, lastDetail)
		return vm.Record{}, &StopError{
			Outcome: outcome,
			Message: "没有由当前 daemon 管理的活动引擎；未发送信号",
		}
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
			outcome := BuildStopOutcome(StopStateStillStopping, id, "starting", "取消启动等待超时，原准备流程仍在收尾", true, true, hasRunMarker(resolved.Directory))
			return vm.Record{}, &StopError{Outcome: outcome, Message: fmt.Sprintf("关机尚未完成，未强制结束进程：%v", ctx.Err()), Err: ctx.Err()}
		}
	}
	if p.record.State == "stopping" {
		// Repeated stop while already stopping: wait without re-sending signals,
		// force-killing, deleting locks, or copying live disks.
		done := p.done
		m.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		m.mu.Lock()
		record := p.record
		m.mu.Unlock()
		if record.State == "stopped" || record.State == "failed" {
			return stoppedRecord(record)
		}
		outcome := BuildStopOutcome(StopStateStillStopping, id, record.State, record.Detail, true, true, hasRunMarker(resolved.Directory))
		return record, &StopError{
			Outcome: outcome,
			Message: fmt.Sprintf("关机尚未完成，未强制结束进程：%v", ctx.Err()),
			Err:     ctx.Err(),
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
	guestTimedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(grace.Err(), context.DeadlineExceeded)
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
		// The engine may have exited while its shutdown reply was in flight.
		m.mu.Lock()
		record := p.record
		m.mu.Unlock()
		if record.State == "stopped" || record.State == "failed" {
			return stoppedRecord(record)
		}
		stopState := StopStateUnconfirmed
		if guestTimedOut || errors.Is(err, context.DeadlineExceeded) {
			stopState = StopStateGuestTimeout
		}
		outcome := BuildStopOutcome(stopState, id, record.State, err.Error(), true, true, hasRunMarker(spec.Directory))
		return vm.Record{}, &StopError{
			Outcome: outcome,
			Message: fmt.Sprintf("无法请求正常关机；设备仍可能运行：%v", err),
			Err:     err,
		}
	}
	m.mu.Lock()
	if p.record.State == "starting" || p.record.State == "running" || p.record.State == "paused" {
		p.record.State = "stopping"
		p.cancelGenerationLocked()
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
	if p.record.State == "stopped" || p.record.State == "failed" {
		record := p.record
		m.mu.Unlock()
		return stoppedRecord(record)
	}
	if m.active[id] == p && p.record.State == "stopping" {
		p.record.Detail = "等待关机已中断，引擎尚未确认退出。请勿启动共享此磁盘的设备。"
		if m.OnState != nil {
			m.OnState(p.record)
		}
	}
	record := p.record
	m.mu.Unlock()
	stopState := StopStateStillStopping
	if guestTimedOut {
		stopState = StopStateGuestTimeout
	}
	outcome := BuildStopOutcome(stopState, id, record.State, record.Detail, true, true, hasRunMarker(spec.Directory))
	return record, &StopError{
		Outcome: outcome,
		Message: fmt.Sprintf("关机尚未完成，未强制结束进程：%v", ctx.Err()),
		Err:     ctx.Err(),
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
