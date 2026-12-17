// Package runtimeui exposes the implemented daemon and download operations to UI.
package runtimeui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/catalog"
	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/nativemacos"
	"github.com/Kuddev/sinapis/internal/provision"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/uiapi"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/recipes"
)

var ErrUnsupported = errors.New("运行时尚未实现此操作")

type Controller interface {
	List(context.Context) ([]vm.Record, error)
	Create(context.Context, vm.Spec) (vm.Spec, error)
	Action(context.Context, string, string) (vm.Record, error)
	Log(context.Context, string) (string, error)
}

type snapshotController interface {
	Snapshot(context.Context, uiapi.Request) (any, error)
}

// Configure fields before use. Configure updates settings under a lock; Controller
// and Catalog can be supplied before use for integration tests or another daemon.
type Backend struct {
	Options                 control.Options
	CacheDir, Proxy, Mirror string
	Network                 store.Options
	Controller              Controller
	ControllerFor           func(control.Options) Controller
	Catalog                 func() ([]recipes.Recipe, error)
	CheckUpdate             func(context.Context) (string, error)
	Provisioner             provision.Driver
	OnTask                  func(uiapi.Task)

	mu           sync.Mutex
	records      []vm.Record
	confirmed    bool
	tasks        map[string]uiapi.Task
	preparations map[string]*preparationRun
	revision     uint64
}

var _ uiapi.Backend = (*Backend)(nil)

func New(options control.Options, cacheDir, proxy string) *Backend {
	return &Backend{Options: options, CacheDir: cacheDir, Proxy: proxy, tasks: make(map[string]uiapi.Task)}
}

// Windows' DataDir in control.Options is a path inside WSL. Keep it separate from
// the launcher's host data directory; the latter holds the host download cache.
func (b *Backend) Configure(settings uiapi.Settings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	before := b.Options
	if runtime.GOOS != "windows" || settings.WSLDistro == "" {
		b.Options.DataDir = settings.DataDir
	}
	b.Options.WSLDistro, b.Options.WSLHelper = settings.WSLDistro, settings.WSLHelper
	b.Proxy, b.Mirror = settings.Proxy, settings.Mirror
	b.Options.TranslationThreads = settings.TranslationThreads
	b.Network = store.Options{ProxyMode: settings.ProxyMode, Proxy: settings.Proxy, ProxyHost: settings.ProxyHost, ProxyPort: settings.ProxyPort, Mirror: settings.Mirror, Connections: settings.DownloadConcurrency, LimitMBps: settings.LimitMBps, DownloadSource: settings.DownloadSource}
	if settings.DataDir != "" {
		b.CacheDir = filepath.Join(settings.DataDir, "store")
	}
	// A changed library or WSL target needs an explicit refresh before its state is known.
	if before != b.Options {
		b.confirmed, b.records = false, nil
	}
}

func (b *Backend) config() (control.Options, string, string, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Options, b.CacheDir, b.Proxy, b.Mirror
}

func (b *Backend) controller(options control.Options) Controller {
	if b.ControllerFor != nil {
		return b.ControllerFor(options)
	}
	if b.Controller != nil {
		return b.Controller
	}
	return options
}

func (b *Backend) catalog() ([]recipes.Recipe, error) {
	if b.Catalog != nil {
		return b.Catalog()
	}
	return recipes.List()
}

func (b *Backend) Run(ctx context.Context, request uiapi.Request, emit func(uiapi.Event)) (uiapi.Event, error) {
	if err := ctx.Err(); err != nil {
		return finish(uiapi.Event{}, err)
	}
	if request.Action == "refresh" {
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		snapshot, err := b.load(bounded, true)
		if err != nil {
			return finish(uiapi.Event{Stage: "资料库刷新失败"}, err)
		}
		return finish(uiapi.Event{Stage: "资料库已更新", Snapshot: &snapshot}, nil)
	}
	options, _, _, _ := b.config()
	controller := b.controller(options)
	var event uiapi.Event
	var err error
	switch request.Action {
	case "ai.ui_snapshot":
		event, err = readUITree(ctx, controller, request.ID)
	case "vm.display-scale", "vm.configure":
		config, ok := controller.(interface {
			ConfigureVM(context.Context, uiapi.Request) (vm.Record, error)
		})
		if !ok {
			err = ErrUnsupported
			break
		}
		var record vm.Record
		record, err = config.ConfigureVM(ctx, request)
		if err == nil {
			b.upsert(record)
			event, err = b.snapshotEvent(ctx, "设备配置已保存")
		}
	case "vm.guest.crash", "vm.guest.health", "vm.guest.shutdown", "vm.guest.resume_unlock", "vm.guest.version", "vm.guest.resolution",
		"vm.guest.launch", "vm.guest.screenshot", "vm.guest.upload", "vm.guest.download":
		guest, ok := controller.(interface {
			GuestControl(context.Context, uiapi.Request) (uiapi.Event, error)
		})
		if !ok {
			return finish(uiapi.Event{}, ErrUnsupported)
		}
		event, err = guest.GuestControl(ctx, request)
	case "vm.compact":
		event, err = b.compactDisk(ctx, controller, request)
	case "snapshot.create", "snapshot.restore", "snapshot.delete", "snapshot.list":
		snapshots, ok := controller.(snapshotController)
		if !ok {
			err = ErrUnsupported
			break
		}
		var result any
		result, err = snapshots.Snapshot(ctx, request)
		if err == nil {
			event.ResultJSON, err = json.Marshal(result)
			event.Stage = "快照操作已完成"
			if err == nil && request.Action != "snapshot.list" {
				if updated, refreshErr := b.Load(ctx); refreshErr == nil {
					event.Snapshot = &updated
				} else {
					event.Detail = event.Stage + "，刷新资料库失败：" + refreshErr.Error()
				}
			}
		}
	case "register":
		event, err = b.register(ctx, controller, request)
	case "start", "start.warm", "start.cold", "stop", "pause", "resume":
		bounded, cancel := context.WithTimeout(ctx, 70*time.Second)
		defer cancel()
		var record vm.Record
		if request.Action == "start.warm" {
			warm, ok := controller.(interface {
				StartWarm(context.Context, string, string) (vm.Record, error)
			})
			if !ok || request.Force {
				return finish(uiapi.Event{}, ErrUnsupported)
			}
			record, err = warm.StartWarm(bounded, request.ID, request.Name)
		} else if request.Action == "start.cold" {
			cold, ok := controller.(interface {
				StartCold(context.Context, string, bool) (vm.Record, error)
			})
			if !ok {
				return finish(uiapi.Event{}, ErrUnsupported)
			}
			record, err = cold.StartCold(bounded, request.ID, request.Force)
		} else if request.Force {
			forced, ok := controller.(interface {
				ForceStart(context.Context, string) (vm.Record, error)
			})
			if !ok || request.Action != "start" {
				return finish(uiapi.Event{}, errors.New("forced start unavailable for this controller"))
			}
			record, err = forced.ForceStart(bounded, request.ID)
		} else {
			record, err = controller.Action(bounded, request.Action, request.ID)
		}
		if err == nil {
			b.upsert(record)
			stage := "引擎启动请求已接受"
			if request.Action == "stop" {
				stage = "关机请求已处理"
			}
			if request.Action == "pause" {
				stage = "设备已暂停"
			}
			if request.Action == "resume" {
				stage = "设备已继续运行"
			}
			event, err = b.snapshotEvent(ctx, stage)
			event.Detail = record.Detail
		} else if request.Action == "stop" {
			var outcomeErr interface {
				StopOutcomeJSON() ([]byte, string, string)
			}
			if errors.As(err, &outcomeErr) {
				raw, stage, detail := outcomeErr.StopOutcomeJSON()
				if len(raw) > 0 {
					event.ResultJSON = raw
				}
				if stage != "" {
					event.Stage = stage
				}
				if detail != "" {
					event.Detail = detail
				}
			}
		}
	case "logs":
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var content string
		content, err = controller.Log(bounded, request.ID)
		if err == nil {
			logs := boundedLogs(content)
			task := uiapi.Task{ID: "logs:" + request.ID, DeviceID: request.ID, Name: "设备日志", State: "completed", Logs: logs}
			event = uiapi.Event{Stage: "设备日志已读取", Task: &task}
		}
	case "runtime", "runtime.fetch":
		event, err = b.download(ctx, request, emit)
	case "task.attach-install":
		event, err = b.prepare(ctx, request, emit)
	case "task.resume", "task.retry", "task.pause", "task.cancel":
		if !strings.HasPrefix(request.ID, "runtime:") {
			event, err = b.prepare(ctx, request, emit)
			return finish(event, err)
		}
		request.ID = strings.TrimPrefix(request.ID, "runtime:")
		event, err = b.download(ctx, request, emit)
	case "catalog":
		versions, listErr := catalog.Bundled(request.System, runtime.GOOS, runtime.GOARCH)
		if listErr == nil && request.ID == "refresh" {
			_, cacheDir, _, _ := b.config()
			cache, proxyErr := b.downloadCache(cacheDir, "")
			if proxyErr != nil {
				listErr = proxyErr
			} else {
				defer cache.Close()
				versions, listErr = catalog.New(cache.Client).Metadata(ctx, versions)
			}
		}
		err = listErr
		if err == nil {
			event.Stage = "版本目录已更新"
			for _, version := range versions {
				if version.MetadataError != "" || version.PCC.MetadataError != "" {
					event.Stage = "版本目录可用，下载信息暂未完整读取"
					event.Detail = "部分下载大小暂不可用；可以在设置中检查代理后重新读取。"
				}
				bytes, _ := version.DownloadBytes()
				event.Versions = append(event.Versions, uiapi.Version{ID: version.ID, Name: version.Name, Model: version.Model, URL: version.URL, SHA256: version.SHA256, Bytes: bytes, Recommended: version.Recommended})
			}
		}
	case "cache.clean":
		event, err = b.cleanCache(ctx, request.ID)
	case "notices":
		event = uiapi.Event{Stage: "第三方许可", Detail: projectNotice}
	case "update.check":
		if b.CheckUpdate == nil {
			err = fmt.Errorf("%w：尚未配置预览版更新源", ErrUnsupported)
		} else {
			bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			event.Detail, err = b.CheckUpdate(bounded)
			if err == nil {
				event.Stage = "更新检查完成"
			}
		}
	case "provision.plan":
		if options.WSLDistro != "" {
			err = ErrUnsupported
			break
		}
		var plan nativemacos.Plan
		plan, err = nativemacos.Preview(ctx, request)
		if err == nil {
			event.ResultJSON, err = json.Marshal(plan)
			event.Stage = "macOS 置备预检通过，未创建设备"
		}
	case "provision", "provision.template":
		event, err = b.prepare(ctx, request, emit)
	default:
		err = fmt.Errorf("%w：%s", ErrUnsupported, request.Action)
	}
	return finish(event, err)
}

func finish(event uiapi.Event, err error) (uiapi.Event, error) {
	event.Finished, event.Err = true, err
	if err != nil && event.Stage == "" {
		event.Stage = "操作未完成"
	}
	return event, err
}

func (b *Backend) snapshotEvent(ctx context.Context, stage string) (uiapi.Event, error) {
	snapshot, err := b.Load(ctx)
	if err != nil {
		return uiapi.Event{}, err
	}
	return uiapi.Event{Stage: stage, Snapshot: &snapshot}, nil
}
