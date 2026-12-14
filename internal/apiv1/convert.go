package apiv1

import (
	"errors"
	"time"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"google.golang.org/protobuf/proto"
)

func nanos(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}
func instant(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}
func resources(v uiapi.Resources) *pb.Resources {
	return &pb.Resources{Cpu: int32(v.CPUs), RamMb: int64(v.MemoryGiB) * 1024, DiskGb: int64(v.DiskGiB), DisplayScale: int32(v.DisplayScale)}
}
func resourceUI(v *pb.Resources) uiapi.Resources {
	if v == nil {
		return uiapi.Resources{}
	}
	return uiapi.Resources{CPUs: int(v.Cpu), MemoryGiB: int(v.RamMb / 1024), DiskGiB: int(v.DiskGb), DisplayScale: int(v.DisplayScale)}
}
func preferences(v uiapi.Settings) *pb.Preferences {
	r := &pb.Preferences{Appearance: v.Appearance, Language: v.Language, ReduceMotion: v.ReduceMotion, Proxy: v.Proxy, Mirror: v.Mirror, Onboarded: v.Onboarded, StartAtLogin: v.StartAtLogin, CheckUpdates: v.CheckUpdates, AutoUpdateEngines: v.AutoUpdateEngines, CrashReports: v.CrashReports, CloseBehavior: v.CloseBehavior, ProxyMode: v.ProxyMode, ProxyHost: v.ProxyHost, ProxyPort: v.ProxyPort, DownloadSource: v.DownloadSource, Trim: v.Trim, DataDir: v.DataDir, LegacyWslDistro: v.WSLDistro, LegacyWslHelper: v.WSLHelper, DownloadConcurrency: int32(v.DownloadConcurrency), LimitMbps: int32(v.LimitMBps), TranslationThreads: int32(v.TranslationThreads)}
	for _, n := range v.WindowBounds {
		r.WindowBounds = append(r.WindowBounds, int32(n))
	}
	return r
}
func preferencesUI(v *pb.Preferences) uiapi.Settings {
	if v == nil {
		return uiapi.Settings{}
	}
	r := uiapi.Settings{Appearance: v.Appearance, Language: v.Language, ReduceMotion: v.ReduceMotion, Proxy: v.Proxy, Mirror: v.Mirror, Onboarded: v.Onboarded, StartAtLogin: v.StartAtLogin, CheckUpdates: v.CheckUpdates, AutoUpdateEngines: v.AutoUpdateEngines, CrashReports: v.CrashReports, CloseBehavior: v.CloseBehavior, ProxyMode: v.ProxyMode, ProxyHost: v.ProxyHost, ProxyPort: v.ProxyPort, DownloadSource: v.DownloadSource, Trim: v.Trim, DataDir: v.DataDir, WSLDistro: v.LegacyWslDistro, WSLHelper: v.LegacyWslHelper, DownloadConcurrency: int(v.DownloadConcurrency), LimitMBps: int(v.LimitMbps), TranslationThreads: int(v.TranslationThreads)}
	for i, n := range v.WindowBounds {
		if i < 4 {
			r.WindowBounds[i] = int(n)
		}
	}
	return r
}
func step(v uiapi.Step) *pb.Step {
	r := &pb.Step{Id: v.ID, Name: v.Name, State: v.State, Detail: v.Detail, Bytes: v.Bytes, Total: v.Total, BytesPerSecond: v.Rate, EtaNs: int64(v.ETA)}
	return r
}
func stepUI(v *pb.Step) uiapi.Step {
	if v == nil {
		return uiapi.Step{}
	}
	r := uiapi.Step{ID: v.Id, Name: v.Name, State: v.State, Detail: v.Detail, Bytes: v.Bytes, Total: v.Total, Rate: v.BytesPerSecond, ETA: time.Duration(v.EtaNs)}
	return r
}
func log(v uiapi.Log) *pb.Log {
	r := &pb.Log{Sequence: v.Sequence, TimeUnixNs: nanos(v.At), Text: v.Text}
	return r
}
func logUI(v *pb.Log) uiapi.Log {
	if v == nil {
		return uiapi.Log{}
	}
	r := uiapi.Log{Sequence: v.Sequence, At: instant(v.TimeUnixNs), Text: v.Text}
	return r
}
func application(v uiapi.App) *pb.Application {
	r := &pb.Application{BundleId: v.BundleID, Name: v.Name, Version: v.Version, State: v.State, Progress: v.Progress}
	return r
}
func applicationUI(v *pb.Application) uiapi.App {
	if v == nil {
		return uiapi.App{}
	}
	r := uiapi.App{BundleID: v.BundleId, Name: v.Name, Version: v.Version, State: v.State, Progress: v.Progress}
	return r
}
func metric(v uiapi.Metric) *pb.Metric {
	r := &pb.Metric{Name: v.Name, Unit: v.Unit, Value: v.Value, Known: v.Known, Samples: v.Samples}
	return r
}
func metricUI(v *pb.Metric) uiapi.Metric {
	if v == nil {
		return uiapi.Metric{}
	}
	r := uiapi.Metric{Name: v.Name, Unit: v.Unit, Value: v.Value, Known: v.Known, Samples: v.Samples}
	return r
}
func runtime(v uiapi.Runtime) *pb.Engine {
	r := &pb.Engine{Id: v.ID, Name: v.Name, Version: v.Version, Platform: v.Platform, State: v.State, Detail: v.Detail, Path: v.Path, Bytes: v.Bytes, CanInstall: v.CanInstall, CanUpdate: v.CanUpdate, CanDownload: v.CanDownload}
	return r
}
func runtimeUI(v *pb.Engine) uiapi.Runtime {
	if v == nil {
		return uiapi.Runtime{}
	}
	r := uiapi.Runtime{ID: v.Id, Name: v.Name, Version: v.Version, Platform: v.Platform, State: v.State, Detail: v.Detail, Path: v.Path, Bytes: v.Bytes, CanInstall: v.CanInstall, CanUpdate: v.CanUpdate, CanDownload: v.CanDownload}
	return r
}
func check(v uiapi.Check) *pb.Check {
	r := &pb.Check{Id: v.ID, Name: v.Name, State: v.State, Detail: v.Detail, Fix: v.Fix, Engines: append([]string(nil), v.Engines...), Blocking: v.Blocking}
	if v.Repair != nil {
		r.Repair = &pb.CheckRepair{Steps: append([]string(nil), v.Repair.Steps...), Commands: append([]string(nil), v.Repair.Commands...)}
		if v.Repair.Action != nil {
			r.Repair.Action = &pb.CheckAction{Id: v.Repair.Action.ID, Available: v.Repair.Action.Available}
		}
	}
	return r
}
func checkUI(v *pb.Check) uiapi.Check {
	if v == nil {
		return uiapi.Check{}
	}
	r := uiapi.Check{ID: v.Id, Name: v.Name, State: v.State, Detail: v.Detail, Fix: v.Fix, Engines: append([]string(nil), v.Engines...), Blocking: v.Blocking}
	if v.Repair != nil {
		r.Repair = &uiapi.CheckRepair{Steps: append([]string(nil), v.Repair.Steps...), Commands: append([]string(nil), v.Repair.Commands...)}
		if v.Repair.Action != nil {
			r.Repair.Action = &uiapi.CheckAction{ID: v.Repair.Action.Id, Available: v.Repair.Action.Available}
		}
	}
	return r
}
func version(v uiapi.Version) *pb.Version {
	r := &pb.Version{Id: v.ID, Url: v.URL, Sha256: v.SHA256, Name: v.Name, Model: v.Model, Bytes: v.Bytes, Recommended: v.Recommended}
	return r
}
func versionUI(v *pb.Version) uiapi.Version {
	if v == nil {
		return uiapi.Version{}
	}
	r := uiapi.Version{ID: v.Id, URL: v.Url, SHA256: v.Sha256, Name: v.Name, Model: v.Model, Bytes: v.Bytes, Recommended: v.Recommended}
	return r
}
func operation(v uiapi.Request) *pb.Operation {
	r := &pb.Operation{SnapshotLive: v.SnapshotLive, Force: v.Force, CacheDir: v.CacheDir, Proxy: v.Proxy, Mirror: v.Mirror, Engine: v.Engine, Action: v.Action, Id: v.ID, System: v.System, Name: v.Name, Version: v.Version, Model: v.Model, Directory: v.Directory, Runtime: v.Runtime, Endpoint: v.Endpoint, Path: v.Path, Resources: resources(v.Resources), Launch: v.Launch, GuestCid: v.GuestCID}
	r.DisplayScale, r.DisplayHz = int32(v.DisplayScale), int32(v.DisplayHz)
	r.SnapshotCold = v.SnapshotCold
	if v.Action == "input.type" {
		r.Path = v.Text
	}
	if v.Settings != nil {
		r.Settings = preferences(*v.Settings)
	}
	return r
}
func operationUI(v *pb.Operation) uiapi.Request {
	r := uiapi.Request{SnapshotLive: v.SnapshotLive, Force: v.Force, CacheDir: v.CacheDir, Proxy: v.Proxy, Mirror: v.Mirror, Engine: v.Engine, Action: v.Action, ID: v.Id, System: v.System, Name: v.Name, Version: v.Version, Model: v.Model, Directory: v.Directory, Runtime: v.Runtime, Endpoint: v.Endpoint, Path: v.Path, Resources: resourceUI(v.Resources), Launch: v.Launch, GuestCID: v.GuestCid}
	r.DisplayScale, r.DisplayHz = int(v.DisplayScale), int(v.DisplayHz)
	r.SnapshotCold = v.SnapshotCold
	if v.Action == "input.type" {
		r.Text = v.Path
	}
	if v.Settings != nil {
		p := preferencesUI(v.Settings)
		r.Settings = &p
	}
	return r
}
func task(v uiapi.Task) *pb.Task {
	r := &pb.Task{Id: v.ID, Name: v.Name, VmId: v.DeviceID, State: v.State, System: v.System, Version: v.Version, Model: v.Model, StartedUnixNs: nanos(v.Started), UpdatedUnixNs: nanos(v.Updated), Progress: v.Progress, EtaNs: int64(v.ETA), CanPause: v.CanPause, CanResume: v.CanResume, CanRetry: v.CanRetry, CanCancel: v.CanCancel, Error: v.Error}
	if v.ActionRequired != nil {
		r.ActionRequired = &pb.Guide{Title: v.ActionRequired.Title, Steps: v.ActionRequired.Steps, Action: v.ActionRequired.Action}
	}
	for _, x := range v.Steps {
		r.Steps = append(r.Steps, step(x))
	}
	for _, x := range v.Logs {
		r.Logs = append(r.Logs, log(x))
	}
	return r
}
func taskUI(v *pb.Task) uiapi.Task {
	r := uiapi.Task{ID: v.Id, Name: v.Name, DeviceID: v.VmId, State: v.State, System: v.System, Version: v.Version, Model: v.Model, Started: instant(v.StartedUnixNs), Updated: instant(v.UpdatedUnixNs), Progress: v.Progress, ETA: time.Duration(v.EtaNs), CanPause: v.CanPause, CanResume: v.CanResume, CanRetry: v.CanRetry, CanCancel: v.CanCancel, Error: v.Error}
	if v.ActionRequired != nil {
		r.ActionRequired = &uiapi.Guide{Title: v.ActionRequired.Title, Steps: v.ActionRequired.Steps, Action: v.ActionRequired.Action}
	}
	for _, x := range v.Steps {
		r.Steps = append(r.Steps, stepUI(x))
	}
	for _, x := range v.Logs {
		r.Logs = append(r.Logs, logUI(x))
	}
	return r
}
func device(v uiapi.Device) *pb.VM {
	r := &pb.VM{RuntimePath: v.RuntimePath, GuestCid: v.GuestCID, Id: v.ID, Name: v.Name, Engine: v.Engine, Os: &pb.OS{Family: v.System, Version: v.Version}, Model: v.Model, Resources: resources(v.Resources), State: v.State, Directory: v.Directory, Endpoint: v.Endpoint, Accelerator: v.Accelerator, Detail: v.Detail, Progress: v.Progress, StartedUnixNs: nanos(v.Started), LastUsedUnixNs: nanos(v.LastUsed), Display: v.Display, Network: v.Network, DiskUsedBytes: v.DiskUsedBytes, LogPath: v.LogPath, Capabilities: make(map[string]*pb.Capability)}
	r.DisplayScale, r.DisplayHz = int32(v.DisplayScale), int32(v.DisplayHz)
	r.AutoCompact, r.MemoryBudget = v.AutoCompact, memoryBudget(v.MemoryBudget)
	r.LastIpaSigningFallback = signingFallback(v.LastIPASigningFallback)
	for _, snap := range v.Snapshots {
		r.Snapshots = append(r.Snapshots, &pb.SnapshotInfo{Name: snap.Name, CreatedUnixNs: nanos(snap.CreatedAt), SizeBytes: snap.SizeBytes, Sha256: snap.SHA256, Live: snap.Live})
	}
	for k, c := range v.Capabilities {
		r.Capabilities[k] = &pb.Capability{Available: c.Available, Reason: c.Reason}
	}
	for _, x := range v.Apps {
		r.Apps = append(r.Apps, application(x))
	}
	for _, x := range v.Metrics {
		r.Metrics = append(r.Metrics, metric(x))
	}
	return r
}
func deviceUI(v *pb.VM) uiapi.Device {
	r := uiapi.Device{RuntimePath: v.RuntimePath, GuestCID: v.GuestCid, ID: v.Id, Name: v.Name, Engine: v.Engine, System: v.GetOs().GetFamily(), Version: v.GetOs().GetVersion(), Model: v.Model, Resources: resourceUI(v.Resources), State: v.State, Directory: v.Directory, Endpoint: v.Endpoint, Accelerator: v.Accelerator, Detail: v.Detail, Progress: v.Progress, Started: instant(v.StartedUnixNs), LastUsed: instant(v.LastUsedUnixNs), Display: v.Display, Network: v.Network, DiskUsedBytes: v.DiskUsedBytes, LogPath: v.LogPath, Capabilities: make(map[string]uiapi.Capability)}
	r.DisplayScale, r.DisplayHz = int(v.DisplayScale), int(v.DisplayHz)
	r.AutoCompact, r.MemoryBudget = v.AutoCompact, memoryBudgetUI(v.MemoryBudget)
	r.LastIPASigningFallback = signingFallbackUI(v.LastIpaSigningFallback)
	for _, snap := range v.Snapshots {
		r.Snapshots = append(r.Snapshots, uiapi.SnapshotInfo{Name: snap.Name, CreatedAt: instant(snap.CreatedUnixNs), SizeBytes: snap.SizeBytes, SHA256: snap.Sha256, Live: snap.Live})
	}
	for k, c := range v.Capabilities {
		r.Capabilities[k] = uiapi.Capability{Available: c.Available, Reason: c.Reason}
	}
	for _, x := range v.Apps {
		r.Apps = append(r.Apps, applicationUI(x))
	}
	for _, x := range v.Metrics {
		r.Metrics = append(r.Metrics, metricUI(x))
	}
	return r
}
func snapshot(v uiapi.Snapshot) *pb.Snapshot {
	r := &pb.Snapshot{Revision: v.Revision, Settings: preferences(v.Settings), CacheBytes: v.CacheBytes}
	r.AutoCompact, r.IpaSigningFallbackConfigured = v.AutoCompact, v.IPASigningFallbackConfigured
	for _, a := range v.RecentIPASigningFallbacks {
		r.RecentIpaSigningFallbacks = append(r.RecentIpaSigningFallbacks, signingFallback(a))
	}
	for _, x := range v.Devices {
		r.Vms = append(r.Vms, device(x))
	}
	for _, x := range v.Tasks {
		r.Tasks = append(r.Tasks, task(x))
	}
	for _, x := range v.Runtimes {
		r.Engines = append(r.Engines, runtime(x))
	}
	for _, x := range v.Systems {
		r.Systems = append(r.Systems, &pb.System{Id: x.ID, Name: x.Name, Engine: x.Engine, Method: x.Method, Detail: x.Detail, Available: x.Available, Resources: resources(x.Resources)})
	}
	e := v.Environment
	r.Environment = &pb.Environment{Os: e.OS, Arch: e.Arch, Cpus: int32(e.CPUs), MemoryGib: e.MemoryGiB, FreeDiskGib: e.FreeDiskGiB, Checked: e.Checked, CpuPercent: e.CPUPercent, MemoryUsedBytes: e.MemoryUsedBytes, DiskTotalBytes: e.DiskTotalBytes, Acceleration: e.Acceleration, CheckedAtUnixNs: nanos(e.CheckedAt), ElapsedNs: int64(e.Elapsed), Engines: append([]string(nil), e.Engines...)}
	for _, x := range e.Checks {
		r.Environment.Checks = append(r.Environment.Checks, check(x))
	}
	return r
}
func snapshotUI(v *pb.Snapshot) uiapi.Snapshot {
	r := uiapi.Snapshot{Revision: v.Revision, Settings: preferencesUI(v.Settings), CacheBytes: v.CacheBytes}
	r.AutoCompact, r.IPASigningFallbackConfigured = v.AutoCompact, v.IpaSigningFallbackConfigured
	for _, a := range v.RecentIpaSigningFallbacks {
		r.RecentIPASigningFallbacks = append(r.RecentIPASigningFallbacks, signingFallbackUI(a))
	}
	for _, x := range v.Vms {
		r.Devices = append(r.Devices, deviceUI(x))
	}
	for _, x := range v.Tasks {
		r.Tasks = append(r.Tasks, taskUI(x))
	}
	for _, x := range v.Engines {
		r.Runtimes = append(r.Runtimes, runtimeUI(x))
	}
	for _, x := range v.Systems {
		r.Systems = append(r.Systems, uiapi.System{ID: x.Id, Name: x.Name, Engine: x.Engine, Method: x.Method, Detail: x.Detail, Available: x.Available, Resources: resourceUI(x.Resources)})
	}
	if e := v.Environment; e != nil {
		r.Environment = uiapi.Environment{OS: e.Os, Arch: e.Arch, CPUs: int(e.Cpus), MemoryGiB: e.MemoryGib, FreeDiskGiB: e.FreeDiskGib, Checked: e.Checked, CPUPercent: e.CpuPercent, MemoryUsedBytes: e.MemoryUsedBytes, DiskTotalBytes: e.DiskTotalBytes, Acceleration: e.Acceleration, CheckedAt: instant(e.CheckedAtUnixNs), Elapsed: time.Duration(e.ElapsedNs), Engines: append([]string(nil), e.Engines...)}
		for _, x := range e.Checks {
			r.Environment.Checks = append(r.Environment.Checks, checkUI(x))
		}
	}
	return r
}
func update(v uiapi.Event) *pb.Update {
	r := &pb.Update{ResultJson: append([]byte(nil), v.ResultJSON...), Stage: v.Stage, Detail: v.Detail, Bytes: v.Bytes, Total: v.Total, Installed: v.Installed, Launched: v.Launched, Frontmost: v.Frontmost, BundleId: v.BundleID, Finished: v.Finished}
	r.IpaSigningFallback = signingFallback(v.IPASigningFallback)
	if v.Err != nil {
		r.Error = v.Err.Error()
	}
	if v.Snapshot != nil {
		r.Snapshot = snapshot(*v.Snapshot)
	}
	if v.Task != nil {
		r.Task = task(*v.Task)
	}
	for _, x := range v.Versions {
		r.Versions = append(r.Versions, version(x))
	}
	return r
}

// MarshalTaskProgress serializes a daemon-owned preparation update for the
// durable event stream, so progress can continue after the initiating RPC ends.
func MarshalTaskProgress(task uiapi.Task) ([]byte, error) {
	copy := task.Clone()
	return proto.Marshal(update(uiapi.Event{Task: &copy}))
}

func updateUI(v *pb.Update) uiapi.Event {
	r := uiapi.Event{ResultJSON: append([]byte(nil), v.ResultJson...), Stage: v.Stage, Detail: v.Detail, Bytes: v.Bytes, Total: v.Total, Installed: v.Installed, Launched: v.Launched, Frontmost: v.Frontmost, BundleID: v.BundleId, Finished: v.Finished}
	r.IPASigningFallback = signingFallbackUI(v.IpaSigningFallback)
	if v.Error != "" {
		r.Err = errors.New(v.Error)
	}
	if v.Snapshot != nil {
		s := snapshotUI(v.Snapshot)
		r.Snapshot = &s
	}
	if v.Task != nil {
		t := taskUI(v.Task)
		r.Task = &t
	}
	for _, x := range v.Versions {
		r.Versions = append(r.Versions, versionUI(x))
	}
	return r
}

// Operation converts an immutable UI/CLI request to the public API message.
func Operation(r uiapi.Request) *pb.Operation { return operation(r) }
