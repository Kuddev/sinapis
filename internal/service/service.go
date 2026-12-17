// Package service adapts host and guest operations to the UI's snapshot API.
// All methods run on workers; it has no dependency on the window or renderer.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kuddev/sinapis/internal/host"
	"github.com/Kuddev/sinapis/internal/secrets"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

var ErrUnsupported = errors.New("当前运行时尚未实现此操作")

// Service owns launcher preferences and guest operations. Runtime supplies VM
// lifecycle operations; configure Root and Runtime before calling Load or Run.
type Service struct {
	DefaultDataDir string
	Secrets        secrets.Store
	Root           string
	Runtime        uiapi.Backend

	revision   atomic.Uint64
	mu         sync.Mutex
	last       uiapi.Snapshot
	settingsMu sync.Mutex
}

var _ uiapi.Backend = (*Service)(nil)

// New does not create directories or read files. Load performs initial I/O.
func New(root string) *Service { return &Service{Root: root} }

func (s *Service) root() (string, error) {
	if s.Root != "" {
		return filepath.Abs(s.Root)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("读取用户配置目录：%w", err)
	}
	return filepath.Join(base, "sinapis"), nil
}

func (s *Service) Load(ctx context.Context) (uiapi.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return uiapi.Snapshot{}, err
	}
	settings, err := s.loadSettings()
	if err != nil {
		return uiapi.Snapshot{}, err
	}
	snapshot := uiapi.Snapshot{
		Settings: publicSettings(settings), Systems: systems(runtime.GOOS, runtime.GOARCH),
		Environment: uiapi.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()},
	}
	if s.Runtime != nil {
		s.configureRuntime(settings)
		backend, err := s.Runtime.Load(ctx)
		if err != nil {
			return uiapi.Snapshot{}, err
		}
		if len(backend.Systems) == 0 {
			backend.Systems = snapshot.Systems
		}
		if backend.Environment.OS == "" {
			backend.Environment = snapshot.Environment
		}
		snapshot = backend
		snapshot.Settings = publicSettings(settings)
	}
	if err := ctx.Err(); err != nil {
		return uiapi.Snapshot{}, err
	}
	snapshot = s.remember(snapshot)
	return snapshot, nil
}

func (s *Service) Run(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	if err := ctx.Err(); err != nil {
		return finished(uiapi.Event{}, err)
	}
	var event uiapi.Event
	var err error
	switch request.Action {
	case "recipe.list", "cache.list", "cache.remove":
		event, err = s.catalog(ctx, request)
	case "settings.save", "settings":
		if request.Settings == nil {
			err = errors.New("保存设置需要完整的设置值")
		} else {
			err = s.saveSettings(ctx, *request.Settings)
			if err == nil {
				if resolved, loadErr := s.loadSettings(); loadErr == nil {
					s.configureRuntime(resolved)
				} else {
					return finished(uiapi.Event{}, loadErr)
				}
				s.mu.Lock()
				snapshot := cloneSnapshot(s.last)
				s.mu.Unlock()
				snapshot.Settings = publicSettings(*request.Settings)
				if len(snapshot.Systems) == 0 {
					snapshot.Systems = systems(runtime.GOOS, runtime.GOARCH)
				}
				if snapshot.Environment.OS == "" {
					snapshot.Environment = uiapi.Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
				}
				snapshot = s.remember(snapshot)
				event = uiapi.Event{Snapshot: &snapshot, Stage: "设置已保存"}
			}
		}
	case "doctor":
		event, err = s.doctor(ctx, request.Name == uiapi.DoctorEnvironmentOnly)
	case "guest.health", "ipa.inspect", "ipa.install", "app.launch", "connect", "inspect", "install", "launch", "apps.list", "input.type", "device.screenshot":
		event, err = s.guest(ctx, request, emit)
	case "path.open":
		event, err = s.openPath(ctx, request.Path)
	case "proxy.test":
		event, err = s.testProxy(ctx, request.Settings)
	case "diagnostics.export", "diagnostics":
		event, err = s.diagnostics(ctx, request.Path)
	default:
		if s.Runtime == nil {
			err = fmt.Errorf("%w：%s", ErrUnsupported, request.Action)
		} else {
			settings, loadErr := s.loadSettings()
			if loadErr != nil {
				return finished(uiapi.Event{}, loadErr)
			}
			publish := func(e uiapi.Event) {
				e = s.runtimeEvent(e, settings)
				if emit != nil {
					emit(e)
				}
			}
			s.configureRuntime(settings)
			event, err = s.Runtime.Run(ctx, request, publish)
			event = s.runtimeEvent(event, settings)
		}
	}
	return finished(event, err)
}

func (s *Service) configureRuntime(settings uiapi.Settings) {
	if configurable, ok := s.Runtime.(interface{ Configure(uiapi.Settings) }); ok {
		configurable.Configure(settings)
	}
}

func (s *Service) runtimeEvent(event uiapi.Event, settings uiapi.Settings) uiapi.Event {
	if event.Snapshot == nil {
		return event
	}
	snapshot := *event.Snapshot
	snapshot.Settings = publicSettings(settings)
	if len(snapshot.Systems) == 0 {
		snapshot.Systems = systems(runtime.GOOS, runtime.GOARCH)
	}
	snapshot = s.remember(snapshot)
	event.Snapshot = &snapshot
	return event
}

func finished(event uiapi.Event, err error) (uiapi.Event, error) {
	event.Finished = true
	if err == nil {
		err = event.Err
	}
	if err != nil {
		event.Err = err
		var outcomeErr interface {
			StopOutcomeJSON() ([]byte, string, string)
		}
		if errors.As(err, &outcomeErr) {
			raw, stage, detail := outcomeErr.StopOutcomeJSON()
			if len(event.ResultJSON) == 0 && len(raw) > 0 {
				event.ResultJSON = raw
			}
			if event.Stage == "" && stage != "" {
				event.Stage = stage
			}
			if event.Detail == "" && detail != "" {
				event.Detail = detail
			}
		}
		if event.Stage == "" {
			event.Stage = "操作未完成"
		}
	}
	return event, err
}

func (s *Service) doctor(ctx context.Context, environmentOnly bool) (uiapi.Event, error) {
	started := time.Now()
	var snapshot uiapi.Snapshot
	var err error
	if environmentOnly {
		// The first desktop inventory just loaded. Never take VM locks or
		// query QMP again to check the host's graphics and storage.
		var settings uiapi.Settings
		settings, err = s.loadSettings()
		snapshot.Settings.DataDir = settings.DataDir
	} else {
		snapshot, err = s.Load(ctx)
	}
	if err != nil {
		return uiapi.Event{}, err
	}
	report := host.InspectDirectory(snapshot.Settings.DataDir)
	if err := ctx.Err(); err != nil {
		return uiapi.Event{}, err
	}
	environment := uiapi.Environment{OS: report.OS, Arch: report.Arch, CPUs: runtime.NumCPU(), Checked: true,
		CheckedAt: time.Now(), Elapsed: time.Since(started), Engines: []string{uiapi.NativeIOSEngine}, Acceleration: "ARM 指令转译"}
	for _, check := range report.Checks {
		if check.Resource == "memory" {
			environment.MemoryGiB = check.Bytes >> 30
		}
		if check.Resource == "disk" {
			environment.FreeDiskGiB = check.Bytes >> 30
		}
		row := uiapi.Check{ID: check.Name, Name: check.Name, State: check.State, Detail: check.Detail,
			Fix: check.Fix, Blocking: check.Blocking, Engines: []string{uiapi.NativeIOSEngine}}
		if check.Fix != "" {
			row.Repair = &uiapi.CheckRepair{Steps: []string{check.Fix}}
		}
		environment.Checks = append(environment.Checks, row)
	}
	snapshot.Environment = environment
	if environmentOnly {
		return uiapi.Event{Snapshot: &snapshot, Stage: "环境检测完成"}, nil
	}
	snapshot = s.remember(snapshot)
	data, _ := json.Marshal(report)
	return uiapi.Event{ResultJSON: data, Snapshot: &snapshot, Stage: "环境检测完成", Detail: report.Next}, nil
}

func (s *Service) remember(snapshot uiapi.Snapshot) uiapi.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.last.Environment
	if !snapshot.Environment.Checked && previous.Checked &&
		(snapshot.Environment.OS == "" || snapshot.Environment.OS == previous.OS) &&
		(snapshot.Environment.Arch == "" || snapshot.Environment.Arch == previous.Arch) {
		snapshot.Environment = previous.Clone()
	}
	s.applyStatus(&snapshot)
	snapshot.Revision = s.revision.Add(1)
	s.last = cloneSnapshot(snapshot)
	return snapshot
}

func cloneSnapshot(s uiapi.Snapshot) uiapi.Snapshot {
	s.Systems = append([]uiapi.System(nil), s.Systems...)
	s.Runtimes = append([]uiapi.Runtime(nil), s.Runtimes...)
	s.Environment = s.Environment.Clone()
	s.RecentIPASigningFallbacks = cloneFallbacks(s.RecentIPASigningFallbacks)
	s.Devices = append([]uiapi.Device(nil), s.Devices...)
	for i := range s.Devices {
		d := &s.Devices[i]
		d.LastIPASigningFallback = d.LastIPASigningFallback.Clone()
		d.Thumbnail = d.Thumbnail.Clone()
		d.Snapshots = append([]uiapi.SnapshotInfo(nil), d.Snapshots...)
		d.Apps = append([]uiapi.App(nil), d.Apps...)
		for j := range d.Apps {
			d.Apps[j].Icon = d.Apps[j].Icon.Clone()
		}
		if d.Capabilities != nil {
			capabilities := make(map[string]uiapi.Capability, len(d.Capabilities))
			for name, capability := range d.Capabilities {
				capabilities[name] = capability
			}
			d.Capabilities = capabilities
		}
		d.Metrics = append([]uiapi.Metric(nil), d.Metrics...)
		for j := range d.Metrics {
			d.Metrics[j].Samples = append([]float64(nil), d.Metrics[j].Samples...)
		}
	}
	s.Tasks = append([]uiapi.Task(nil), s.Tasks...)
	for i := range s.Tasks {
		s.Tasks[i] = s.Tasks[i].Clone()
	}
	return s
}
