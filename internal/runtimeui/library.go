package runtimeui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/engine"
	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/guest"
	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
)

func (b *Backend) Load(ctx context.Context) (uiapi.Snapshot, error) {
	return b.load(ctx, false)
}

// Daemon loads and explicit desktop refreshes each need one authoritative
// inventory. Standalone cold loads must not start an engine controller.
func (b *Backend) load(ctx context.Context, refresh bool) (uiapi.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return uiapi.Snapshot{}, err
	}
	options, cacheDir, proxy, _ := b.config()
	controller := b.controller(options)
	if b.ControllerFor != nil {
		var err error
		cacheDir, err = store.DataRoot(options.DataDir)
		if err != nil {
			return uiapi.Snapshot{}, err
		}
	}
	var records []vm.Record
	confirmed := refresh || b.ControllerFor != nil
	if confirmed {
		var err error
		records, err = controller.List(ctx)
		if err != nil {
			return uiapi.Snapshot{}, err
		}
	}
	b.mu.Lock()
	if confirmed {
		if b.Options == options {
			b.records, b.confirmed = append([]vm.Record(nil), records...), true
		}
	} else {
		records, confirmed = append([]vm.Record(nil), b.records...), b.confirmed
	}
	tasks := make([]uiapi.Task, 0, len(b.tasks))
	for _, task := range b.tasks {
		tasks = append(tasks, cloneTask(task))
	}
	b.revision++
	revision := b.revision
	b.mu.Unlock()
	if !confirmed && (runtime.GOOS != "windows" || options.WSLDistro == "") {
		root := options.DataDir
		if root == "" {
			var err error
			root, err = vm.DefaultRoot()
			if err != nil {
				return uiapi.Snapshot{}, err
			}
		}
		specs, err := (vm.Library{Root: root}).List()
		if err != nil {
			return uiapi.Snapshot{}, fmt.Errorf("读取本地资料库：%w", err)
		}
		for _, spec := range specs {
			records = append(records, vm.Record{Spec: spec, DiskUsage: vm.MeasureDiskUsage(spec.Directory), State: "unknown", Detail: "尚未向后台确认状态；刷新资料库后可操作。", Log: filepath.Join(root, "vms", spec.ID, "logs", "engine.log")})
		}
	}
	cache, err := store.New(cacheDir, proxy)
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	defer cache.Close()
	entries, err := cache.List()
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	catalog, err := b.catalog()
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	environment := uiapi.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
	memory, free := host.Capacity(options.DataDir)
	environment.MemoryGiB, environment.FreeDiskGiB = memory>>30, free>>30
	snapshot := uiapi.Snapshot{Revision: revision, Systems: systemRoutes(), Tasks: tasks, Environment: environment}
	if len(records) != 0 {
		snapshot.Devices = make([]uiapi.Device, 0, len(records))
	}
	// Cache immutable engine capabilities for this inventory only. Each
	// device applies its own lifecycle gates to an independent copy.
	runtimes := make(map[string]map[string]uiapi.Capability)
	snapshots, _ := controller.(snapshotController)
	inventoryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, record := range records {
		var item uiapi.Device
		if len(records) > 1 && record.Engine == uiapi.NativeIOSEngine {
			caps := runtimes[record.Runtime]
			if caps == nil {
				caps = engine.Capabilities(record.Engine, record.Runtime)
				runtimes[record.Runtime] = caps
			}
			item = projectDevice(record, confirmed, maps.Clone(caps))
		} else {
			item = device(record, confirmed)
		}
		if confirmed && snapshots != nil && (record.Engine == uiapi.NativeIOSEngine || record.Engine == "vphone-linux") {
			item.Capabilities["vm.compact"] = compactCapability(record)
			loadSnapshotInfo(inventoryCtx, snapshots, &item)
		}
		snapshot.Devices = append(snapshot.Devices, item)
	}
	var registeredDirs map[string]struct{}
	taskStore := b.taskStore()
	prepared, err := taskStore.List()
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	for _, record := range prepared {
		task := record.Task.Clone()
		b.mu.Lock()
		run := b.preparations[filepath.Join(taskStore.Root, task.ID)]
		b.mu.Unlock()
		if run != nil {
			run.mu.Lock()
			if run.latest.ID != "" {
				task = run.latest.Clone()
			}
			run.mu.Unlock()
		}
		snapshot.Tasks = append(snapshot.Tasks, task)
		if task.State != "completed" && task.State != "cancelled" {
			if registeredDirs == nil {
				registeredDirs = make(map[string]struct{}, len(records))
				for i := range records {
					if key := normalizedDeviceDir(records[i].Directory); key != "" {
						registeredDirs[key] = struct{}{}
					}
				}
			}
			if _, exists := registeredDirs[normalizedDeviceDir(record.Request.Directory)]; exists {
				continue
			}
			snapshot.Devices = append(snapshot.Devices, uiapi.Device{ID: task.DeviceID, Name: record.Request.Name, System: record.Request.System, Version: record.Request.Version, Model: record.Request.Model, Directory: record.Request.Directory, State: "preparing", Progress: task.Progress, Resources: record.Request.Resources})
		}
	}
	for _, entry := range entries {
		snapshot.CacheBytes += entry.Bytes
	}
	for _, recipe := range catalog {
		item := uiapi.Runtime{ID: recipe.ID, Name: recipe.Name, Platform: recipe.Host + " / " + recipe.Arch, State: "available", Detail: recipe.Note, CanDownload: true}
		complete, partial := 0, false
		for _, artifact := range recipe.Artifacts {
			item.Bytes += artifact.Size
			if item.Version == "" {
				item.Version = artifact.Version
			}
			for _, entry := range entries {
				if !strings.EqualFold(entry.SHA256, artifact.SHA256) {
					continue
				}
				if entry.Partial {
					partial = true
				} else if artifact.Size == 0 || entry.Bytes == artifact.Size {
					complete++
				}
			}
		}
		if len(recipe.Artifacts) > 0 && complete == len(recipe.Artifacts) {
			item.State, item.Detail = "downloaded", "运行时文件已缓存；使用前会再次校验，解包安装尚未执行。"
			item.Path, _ = cache.Path(recipe.Artifacts[0].SHA256)
		} else if partial {
			item.State, item.Detail = "partial", "部分下载已保留，可继续下载并校验。"
		}
		snapshot.Runtimes = append(snapshot.Runtimes, item)
	}
	sort.Slice(snapshot.Tasks, func(i, j int) bool { return snapshot.Tasks[i].ID < snapshot.Tasks[j].ID })
	return snapshot, ctx.Err()
}

func device(record vm.Record, confirmed bool) uiapi.Device {
	return projectDevice(record, confirmed, engine.Capabilities(record.Engine, record.Runtime))
}

func projectDevice(record vm.Record, confirmed bool, capabilities map[string]uiapi.Capability) uiapi.Device {
	state := record.State
	switch state {
	case "starting", "running", "paused", "stopping", "stopped", "failed", "needs_attention", "unknown":
	default:
		state = "unknown"
	}
	if !confirmed {
		state = "unknown"
	}
	for _, action := range []string{"start", "stop", "pause", "resume"} {
		capability := capabilities[action]
		allowed := false
		switch action {
		case "start":
			allowed = state == "stopped" || state == "failed"
		case "stop":
			allowed = state == "starting" || state == "running" || state == "paused"
		case "pause":
			allowed = state == "starting" || state == "running"
		case "resume":
			allowed = state == "paused"
		}
		capability.Available = capability.Available && confirmed && allowed
		capabilities[action] = capability
	}
	capabilities["logs"] = uiapi.Capability{Available: confirmed, Reason: "刷新资料库后读取后台日志。"}
	ready := confirmed && record.GuestReady && state == "running"
	capabilities[uiapi.GuestReady] = uiapi.Capability{Available: ready}
	capabilities["app.install"] = uiapi.Capability{Available: ready && record.NativeGuestID() == vm.IOSARM64, Reason: "iOS 客体代理就绪后可以安装 IPA"}
	capabilities["console"] = capabilities["console.embed"]
	capabilities["snapshot"] = uiapi.Capability{Reason: "刷新资料库后读取快照。"}

	d := uiapi.Device{RuntimePath: record.Runtime, GuestCID: record.CID, Endpoint: record.Endpoint, ID: record.ID, Name: record.Name, System: "ios", Engine: record.Engine, State: state, Directory: record.Directory, LogPath: record.Log, Detail: record.Detail, Capabilities: capabilities}
	if record.System != "" {
		d.System = record.System
	}
	d.Version, d.Model = record.Version, record.Model
	d.Resources = uiapi.Resources{CPUs: record.CPUs, MemoryGiB: record.MemoryGiB, DiskGiB: record.DiskGiB}
	d.SetDiskUsage(record.SharedBaseBytes, record.PrivateLayerBytes)
	switch state {
	case "starting", "running", "paused", "stopping":
		d.MemoryBudget = record.MemoryBudget
	}
	if record.Engine == "sinapis-ios" {
		d.Accelerator = "ARM64 → x86-64 转译"
		if runtime.GOARCH == "arm64" {
			d.Accelerator = "ARM64 · TCG"
		}
		if confirmed && record.Accelerator == "whpx" {
			d.Accelerator = "Windows ARM64 · WHPX"
		}
		d.Network = "NAT (virtio-net)"
		d.DisplayHz = engine.DisplayHz(record.DisplayHz)
		if record.NativeGuestID() == vm.IOSARM64 {
			d.Display, d.DisplayScale = nativeDisplaySummary(record.Directory, d.DisplayHz)
			// A native bridge is bound by the owning daemon for one process.
			// Never substitute a host default or a previous guest's port.
			if state != "starting" && state != "running" && state != "paused" {
				d.Endpoint = ""
			}
		} else {
			// Native v1 stays inside the daemon.
			d.Endpoint = ""
		}
		return d
	}
	if d.Endpoint == "" && runtime.GOOS == "linux" && record.Engine == "vphone-linux" {
		d.Endpoint = fmt.Sprintf("vsock://%d:1339", record.CID)
	}
	if d.Endpoint == "" {
		d.Endpoint = guest.DefaultEndpoint()
	}
	return d
}

func (b *Backend) setRecords(records []vm.Record) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.records = append([]vm.Record(nil), records...)
	b.confirmed = true
}

func (b *Backend) upsert(record vm.Record) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.records {
		if b.records[i].ID == record.ID {
			b.records[i] = record
			b.confirmed = true
			return
		}
	}
	b.records = append(b.records, record)
	b.confirmed = true
}

func (b *Backend) register(ctx context.Context, controller Controller, request uiapi.Request) (uiapi.Event, error) {
	engine := request.Engine
	if engine == "" {
		engine = "sinapis-ios"
		if runtime.GOOS == "darwin" {
			engine = "vphone-cli"
		}
	}
	cid := request.GuestCID
	if cid == 0 {
		cid = 3
	}
	endpoint := request.Endpoint
	if endpoint == "" && engine != "sinapis-ios" {
		endpoint = guest.DefaultEndpoint()
	}
	if endpoint != "" {
		client, err := guest.New(endpoint)
		if err != nil {
			return uiapi.Event{}, err
		}
		client.Close()
	}
	u, _ := url.Parse(endpoint)
	if u.Scheme == "vsock" {
		n, err := strconv.ParseUint(u.Hostname(), 10, 32)
		if err != nil {
			return uiapi.Event{}, err
		}
		cid = uint32(n)
		if u.Port() != "1339" {
			return uiapi.Event{}, errors.New("vphoned端口应为1339")
		}
	}
	if cid < 3 || cid == ^uint32(0) {
		return uiapi.Event{}, errors.New("设备CID应为3至4294967294")
	}
	bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	spec, err := controller.Create(bounded, vm.Spec{Name: request.Name, Engine: engine, Directory: request.Directory, Runtime: request.Runtime, CID: cid, Endpoint: endpoint, CPUs: request.Resources.CPUs, MemoryGiB: request.Resources.MemoryGiB, DiskGiB: request.Resources.DiskGiB, System: request.System, Version: request.Version, Model: request.Model, DisplayHz: request.DisplayHz})
	if err != nil {
		return uiapi.Event{}, err
	}
	// Create confirms registration, not process state. Only List confirms stopped/running.
	records, refreshErr := controller.List(bounded)
	if refreshErr == nil {
		b.setRecords(records)
	} else {
		b.upsert(vm.Record{Spec: spec, State: "unknown", Detail: "已登记；请刷新确认引擎状态。"})
	}
	event, err := b.snapshotEvent(ctx, "设备已加入资料库")
	if refreshErr != nil {
		event.Detail = "设备已登记，状态刷新失败：" + refreshErr.Error()
	}
	return event, err
}

func systemRoutes() []uiapi.System {
	ios := uiapi.System{ID: "ios", Name: "iPhone", Engine: "vphone-linux", Method: "TCG · 实验性", Detail: provisionReason("ios"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 6, DiskGiB: 64}}
	mac := uiapi.System{ID: "macos", Name: "Mac", Engine: "reims", Method: "KVM", Detail: provisionReason("macos"), Resources: uiapi.Resources{CPUs: 4, MemoryGiB: 8, DiskGiB: 100}}
	if runtime.GOOS == "windows" {
		ios.Method = "WSL2 · 实验性 · 较慢"
		mac.Method = "WHP"
	}
	if runtime.GOOS == "darwin" {
		ios.Engine, ios.Method = "vphone-cli", "Apple Silicon · 研究模式"
		mac.Engine, mac.Method = "vz", "Apple Virtualization.framework"
	}
	return []uiapi.System{ios, mac, {ID: "android", Name: "Android", Detail: "即将推出 · v0.2"}, {ID: "import", Name: "导入 Windows / Linux", Detail: "即将推出 · v0.2"}}
}

func provisionReason(system string) string {
	if system == "ios" {
		if runtime.GOOS == "windows" {
			return "需要 WSL2、vphone-linux 和已置备的 iOS VM；固件目录可浏览；自动恢复步骤尚未接入，可先登记已有设备。"
		}
		if runtime.GOOS == "darwin" {
			return "需要 Apple Silicon、研究模式和 vphone-cli；固件目录可浏览；自动恢复步骤尚未接入，可先登记已有设备。"
		}
		return "需要 vphone-linux 及受支持的主机环境；固件目录可浏览；自动恢复步骤尚未接入，可先登记已有设备。"
	}
	if system == "macos" {
		return "需要对应平台的 reims 或 VZ 运行时；Apple 安装器目录、解包和系统安装步骤尚未接入。"
	}
	return "该系统的置备配方将在后续版本提供。"
}

func normalizedDeviceDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	cleaned := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = filepath.Clean(resolved)
	}
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func loadSnapshotInfo(ctx context.Context, controller snapshotController, device *uiapi.Device) {
	live := device.State == "running" || device.State == "paused"
	if !live && device.State != "stopped" && device.State != "failed" {
		return
	}
	kind := "snapshot.disk"
	if live {
		kind = "snapshot.full"
		if device.Engine == uiapi.NativeIOSEngine && !device.Capabilities[kind].Available {
			device.Capabilities["snapshot"] = device.Capabilities[kind]
			return
		}
	}
	request := uiapi.Request{ID: device.ID, Action: "snapshot.list", SnapshotLive: live, SnapshotCold: !live}
	result, err := controller.Snapshot(ctx, request)
	// Only retry the read. A simultaneous refresh or mutation may own the
	// monitor; a busy monitor does not revoke verified engine support.
	for delay := 5 * time.Millisecond; errors.Is(err, engine.ErrSnapshotBusy) || errors.Is(err, filelock.ErrBusy); delay *= 2 {
		if device.Capabilities[kind].Available {
			device.Capabilities["snapshot"] = device.Capabilities[kind]
		}
		if delay > 20*time.Millisecond {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		result, err = controller.Snapshot(ctx, request)
	}
	if err != nil {
		device.Capabilities["snapshot"] = uiapi.Capability{Reason: err.Error()}
		device.Capabilities[kind] = device.Capabilities["snapshot"]
		if !live {
			loadOfflineWarmSlots(device)
		}
		return
	}
	records, ok := result.([]vm.SnapshotRecord)
	if !ok {
		if !live {
			loadOfflineWarmSlots(device)
		}
		return
	}
	device.Capabilities["snapshot"] = uiapi.Capability{Available: true}
	device.Capabilities[kind] = device.Capabilities["snapshot"]
	for _, rec := range records {
		device.Snapshots = append(device.Snapshots, uiapi.SnapshotInfo{Name: rec.Name, CreatedAt: rec.CreatedAt, SizeBytes: rec.OverlayBytes + rec.VMStateBytes, SHA256: rec.OverlaySHA256, Live: rec.Live})
	}
	if !live {
		loadOfflineWarmSlots(device)
	}
}

func loadOfflineWarmSlots(device *uiapi.Device) {
	if device.Engine != uiapi.NativeIOSEngine || !device.Capabilities["snapshot.full"].Available || device.Directory == "" {
		return
	}
	profile := vm.IOSARM64
	if device.System == "macos" {
		profile = vm.MacOSARM64
	}
	if warmSlots, err := vm.FindWarmSlots(device.Directory, profile); err == nil && len(warmSlots) > 0 {
		device.Capabilities["start.warm"] = uiapi.Capability{Available: true}
		for _, rec := range warmSlots {
			device.Snapshots = append(device.Snapshots, uiapi.SnapshotInfo{Name: rec.Name, CreatedAt: rec.CreatedAt, SizeBytes: rec.VMStateBytes, Live: true})
		}
	}
}

func nativeDisplaySummary(dir string, hz int) (string, int) {
	if dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "gfx-res")); err == nil {
			res := strings.TrimSpace(string(raw))
			if res != "" {
				scale := 0
				for candidate := 1; candidate <= 3; candidate++ {
					if res == fmt.Sprintf("%dx%d", 393*candidate, 852*candidate) {
						scale = candidate
					}
				}
				return fmt.Sprintf("%s @ %d Hz", strings.ReplaceAll(res, "x", "×"), hz), scale
			}
		}
	}
	return fmt.Sprintf("原生共享画面 @ %d Hz", hz), 0
}
