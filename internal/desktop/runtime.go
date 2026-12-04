package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"github.com/Kuddev/mujica-ui/ui"
	"github.com/Kuddev/sinapis/internal/control"
	"github.com/Kuddev/sinapis/internal/design/icons"
	"github.com/Kuddev/sinapis/internal/store"
	"github.com/Kuddev/sinapis/internal/vm"
	"github.com/Kuddev/sinapis/recipes"
)

func (m *Model) vmOptions() control.Options {
	return control.Options{DataDir: m.dataDir, WSLDistro: m.wslDistro, WSLHelper: m.wslHelper}
}

func (m *Model) refreshVMs() {
	options := m.vmOptions()
	m.start("读取 VM 资料库", func(ctx context.Context) event {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		list, err := options.List(ctx)
		return event{stage: "资料库已更新", machines: list, machinesSet: err == nil, err: err}
	})
}

func (m *Model) registerVM() {
	options := m.vmOptions()
	cid, err := strconv.ParseUint(m.vmCID, 10, 32)
	if err != nil || cid < 3 || cid == 1<<32-1 {
		m.failed = true
		m.detail = "CID 应为 3 至 4294967294 的整数，每台设备各不相同"
		return
	}
	spec := vm.Spec{Name: m.vmName, Directory: m.vmDirectory, Runtime: m.runtimeDirectory, Engine: "vphone-linux", CID: uint32(cid)}
	if runtime.GOOS == "darwin" {
		spec.Engine = "vphone-cli"
	}
	m.start("登记已有 iOS VM", func(ctx context.Context) event {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		spec, err := options.Create(ctx, spec)
		if err != nil {
			return event{err: err}
		}
		list, err := options.List(ctx)
		return event{stage: "设备已加入资料库", machines: list, machinesSet: err == nil, detail: spec.Name, err: err}
	})
}

func (m *Model) vmAction(action, id string) {
	options := m.vmOptions()
	m.start("执行设备操作", func(ctx context.Context) event {
		ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
		defer cancel()
		record, err := options.Action(ctx, action, id)
		if err != nil {
			return event{err: err}
		}
		list, err := options.List(ctx)
		stage := "引擎启动请求已接受，客体仍需就绪检查"
		if action == "stop" {
			stage = "引擎已退出"
		}
		return event{stage: stage, machines: list, machinesSet: err == nil, detail: record.Detail, err: err}
	})
}

func (m *Model) vmLog(id string) {
	options := m.vmOptions()
	m.start("读取设备日志", func(ctx context.Context) event {
		data, err := options.Log(ctx, id)
		return event{stage: "设备日志已读取", detail: data, err: err}
	})
}

func (m *Model) fetchRuntime(id string) {
	root, proxy := m.cacheDir, m.proxy
	m.start("准备下载运行时", func(ctx context.Context) event {
		recipe, err := recipes.Get(id)
		if err != nil {
			return event{err: err}
		}
		cache, err := store.New(root, proxy)
		if err != nil {
			return event{err: err}
		}
		defer cache.Close()
		var results []store.Result
		for _, artifact := range recipe.Artifacts {
			result, err := cache.Fetch(ctx, artifact, func(p store.Progress) {
				stage := "下载运行时"
				if p.Stage == "verify" {
					stage = "校验 SHA-256"
				}
				if p.Stage == "complete" {
					stage = "文件校验通过"
				}
				fraction := float32(-1)
				if p.Total > 0 {
					fraction = float32(p.Bytes) / float32(p.Total)
				}
				m.emit(event{stage: stage, progress: fraction, download: &p})
			})
			if err != nil {
				return event{err: fmt.Errorf("%w；部分下载已保留，可重试继续", err)}
			}
			results = append(results, result)
		}
		data, _ := json.MarshalIndent(results, "", "  ")
		return event{stage: "运行时文件已下载并校验（尚未安装）", detail: string(data)}
	})
}

func (m *Model) library(c ui.C) {
	m.card(c, func() {
		ui.Row(c).FillWidth().Items(ui.Center).Children(func() {
			ui.Text(c, "VM 资料库").FontSize(20).Bold()
			ui.Spacer(c)
			if ui.Button(c, "登记设备").Secondary().Disabled(m.busy).Clicked() {
				c.After(func() { m.showRegistration = !m.showRegistration })
			}
			if ui.Button(c, "刷新设备").Icon(icons.RefreshCw).Secondary().Disabled(m.busy).Clicked() {
				c.After(m.refreshVMs)
			}
		})
		if len(m.machines) == 0 {
			ui.Wrap(c, "尚未读取到设备。可刷新资料库，或登记已经置备的完整 iOS VM。").FillWidth().Muted()
		}
		for _, record := range m.machines {
			record := record
			ui.Column(c.Key(record.ID)).FillWidth().Gap(8).PadY(10).Children(func() {
				ui.Text(c, record.Name).FontSize(16).Bold()
				label := map[string]string{"starting": "引擎已启动 · 等待客体就绪", "running": "运行中", "stopping": "正在关机", "stopped": "已停止", "failed": "需要处理", "needs_attention": "需要处理"}[record.State]
				ui.Wrap(c, label+" · "+record.Detail).FillWidth().FontSize(12).Muted()
				ui.Row(c).Gap(8).Children(func() {
					active := record.State == "starting" || record.State == "running" || record.State == "stopping"
					if ui.Button(c, "启动 "+record.Name).Small().Secondary().Disabled(m.busy || active).Clicked() {
						c.After(func() { m.vmAction("start", record.ID) })
					}
					if ui.Button(c, "关机 "+record.Name).Small().Outline().Disabled(m.busy || !active).Clicked() {
						c.After(func() { m.vmAction("stop", record.ID) })
					}
					if ui.Button(c, "日志 "+record.Name).Small().Ghost().Disabled(m.busy).Clicked() {
						c.After(func() { m.vmLog(record.ID) })
					}
				})
			})
		}
	})
	if !m.showRegistration {
		return
	}
	m.card(c, func() {
		ui.Text(c, "登记已有设备").FontSize(20).Bold()
		ui.Wrap(c, "此操作登记已置备的 VM，不会创建系统镜像。启动后的引擎由后台 daemon 管理，关闭启动器窗口不会关机。").FillWidth().Muted()
		ui.TextField(c, &m.vmName, "设备名称", "iPhone").FillWidth().Disabled(m.busy)
		ui.TextField(c, &m.vmCID, "唯一的 vsock CID", "3").FillWidth().Disabled(m.busy)
		ui.TextField(c, &m.vmDirectory, "VM bundle 绝对路径", "/path/to/vm").FillWidth().Disabled(m.busy)
		placeholder := "/path/to/vphone-linux"
		if runtime.GOOS == "darwin" {
			placeholder = "/path/to/vphone-cli"
		}
		ui.TextField(c, &m.runtimeDirectory, "运行时目录或可执行文件", placeholder).FillWidth().Disabled(m.busy)
		if runtime.GOOS == "windows" {
			ui.Wrap(c, "这里填写 WSL 内的 Linux 路径；WSL helper 可在运行时页面配置。").FillWidth().FontSize(12).Muted()
		}
		if ui.Button(c, "加入资料库").Secondary().Disabled(m.busy || m.vmDirectory == "" || m.runtimeDirectory == "").Clicked() {
			c.After(m.registerVM)
		}
	})
}

func (m *Model) runtimes(c ui.C) {
	heading(c, "按需置备", "引擎与运行时", "运行时文件按需下载；系统镜像不会随启动器分发。")
	m.card(c, func() {
		ui.Text(c, "下载设置").FontSize(20).Bold()
		ui.TextField(c, &m.cacheDir, "下载缓存目录", "留空使用系统缓存目录").FillWidth().Disabled(m.busy)
		ui.TextField(c, &m.proxy, "下载代理", "http://127.0.0.1:7890；留空读取代理环境变量").FillWidth().Disabled(m.busy)
		ui.Wrap(c, "中断后保留部分文件与校验信息；再次点击下载会继续。校验失败的文件不会作为已完成缓存使用。").FillWidth().FontSize(12).Muted()
	})
	for _, recipe := range m.runtimeRecipes {
		recipe := recipe
		m.card(c, func() {
			ui.Text(c, recipe.Name).FontSize(18).Bold()
			ui.Wrap(c, recipe.Note).FillWidth().Muted()
			var total int64
			for _, a := range recipe.Artifacts {
				total += a.Size
			}
			ui.Text(c, fmt.Sprintf("%s / %s · %s", recipe.Host, recipe.Arch, sizeLabel(total))).FontSize(12).Muted()
			if ui.Button(c.Key(recipe.ID), "下载 / 继续 "+recipe.ID).Icon(icons.Upload).Secondary().Disabled(m.busy).Clicked() {
				c.After(func() { m.fetchRuntime(recipe.ID) })
			}
		})
	}
	if runtime.GOOS == "windows" {
		m.card(c, func() {
			ui.Text(c, "WSL 运行设置").FontSize(20).Bold()
			ui.TextField(c, &m.wslDistro, "WSL 发行版", "留空使用默认发行版").FillWidth().Disabled(m.busy)
			ui.TextField(c, &m.wslHelper, "WSL helper Linux 绝对路径", "留空使用便携包里的 wsl/sinapis").FillWidth().Disabled(m.busy)
			ui.TextField(c, &m.dataDir, "WSL 资料库目录", "留空使用 WSL 用户配置目录").FillWidth().Disabled(m.busy)
		})
	}
}
