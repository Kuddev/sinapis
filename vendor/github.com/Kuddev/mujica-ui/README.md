# Mujica UI · 母鸡卡

可独立依赖的 Go 原生 UI 框架，面向 Windows、macOS 和 Linux。Mujica 提供应用入口、多窗口和日夜主题，提供 GPU 渲染、保留场景、布局、文本、输入法、焦点与无障碍系统。

定位：原生、高速、丰富组件与生动动效。视觉效果和性能共同约束架构：组件共用原生输入与 GPU 后端，变化时更新保留场景，静止时停止刷新；性能用可复现测量验证。

模块：`github.com/Kuddev/mujica-ui`，根包名为 `mujica`。框架、完整组件、平台后端、通用 WebView、项目生成器和示例均在本仓库；Lyt 浏览器的导航、书签、密码、插件策略及 AI/MCP 服务由应用仓库维护。

## 创建项目

需要 Go 1.26+。Windows 使用系统 Win32 / Direct3D 11 / DirectWrite；macOS 需要 Xcode command-line tools；Linux 需要 X11、XCB、Vulkan、Pango 和 Cairo。

仓库为私有，先使用已有 GitHub 账号访问权限克隆。生成器直接引用本地检出目录，适合同时开发框架和多个应用：

```sh
git clone https://github.com/Kuddev/mujica-ui.git
cd mujica-ui
go run ./cmd/mujica init -mujica . ../my-app
cd ../my-app
go test ./...
go run .
```

生成的项目包含 `main.go`、按钮交互测试、`mujica.toml` 和面向开发者及 AI agent 的 `AGENTS.md`。已有项目可以在为私有 Go 模块配置好 Git 认证、并将 `github.com/Kuddev/*` 加入 `GOPRIVATE` 后执行 `go get github.com/Kuddev/mujica-ui@main`，Go 会记录具体提交版本。本地联调可通过 `go mod edit -replace=github.com/Kuddev/mujica-ui=../mujica-ui` 指定框架目录。

```go
package main

import (
    "log"
    "github.com/Kuddev/mujica-ui"
    "github.com/Kuddev/mujica-ui/ui"
)

func main() {
    name := ""
    err := mujica.RunWindow(mujica.WindowOptions{
        Title: "Hello Mujica", Width: 480, Height: 320,
        Content: mujica.View(func(c ui.C) {
            ui.Column(c).Fill().Pad(24).Gap(16).Children(func() {
                ui.Text(c, "Hello Mujica").FontSize(24)
                ui.TextField(c, &name, "Name", "Your name")
            })
        }),
    })
    if err != nil { log.Fatal(err) }
}
```

## 保存即预览

在框架目录执行：

```sh
go run ./cmd/mujica dev -C ../my-app .
```

保存应用源码后自动增量编译并替换绘制 worker，宿主窗口保持打开；编译失败继续显示上一版。生成模板通过 `app.ReloadConfig` 保存和恢复计数状态。当前热重载使用 `ui.Run` 单窗口入口；多窗口 `mujica.Run` 和原生 WebView 生命周期尚未接入此协议。

## Pura 原生笔记应用

[Pura](examples/pura/README.md) 在本仓库验证真实写作工作流：即时 Markdown 编辑、源码/阅读切换、文件与大纲、查找替换、WebDAV 快照和本地插件。新增的 `ui.MarkdownEditor` 与源码映射能力属于框架公共组件。

```powershell
cd examples/pura
go run .
```

Pura 子模块需要 Go 1.27.3；Windows 可从仓库根运行 `powershell -ExecutionPolicy Bypass -File examples/pura/build.ps1`，产物为 `build/Pura.exe`。具体实现范围与实测数据见 [验证记录](examples/pura/docs/validation.md)。

## 架构与模块

| 模块 | 职责 |
| --- | --- |
| 根包 `mujica` | `Run`、`RunWindow`、多窗口、`Window.Update`、日夜主题 |
| `app` | 原生窗口、系统事件、剪贴板、拖放、无障碍和通用 WebView |
| `ui`、`components` | 声明式布局、状态生命周期与完整控件集 |
| `gfx`、`text`、`internal` | GPU 绘制、文本、布局、场景和平台实现 |
| `headless`、`diagnostics`、`inspector` | 无窗口交互验证、诊断与检查工具 |
| `cmd/mujica`、`tools` | 项目生成、组件复制、开发、构建、打包及文档生成 |
| `examples`、`cmd/showcase` | 最小窗口、工作台与组件演示 |

UI 状态由窗口线程持有，后台任务使用 `Window.Update` / `Post` 发送更新。队列为 256 项有界 FIFO，队列已满或窗口关闭时返回 `false`。组件及平台功能共用一套保留场景和渲染器。

通用 WebView 按需调用平台引擎；普通原生界面无需创建 WebView。`headless` 保留原生框架的 stdin 控制协议，支持语义查询、点击、输入和截图；应用可在这套能力上接入自己的 MCP 服务。

[架构与线程约定](docs/mujica-ui.md) · [组件与交互规范](docs/mujica-components.md) · [拆分边界](docs/extraction.md) · [性能测量](docs/benchmarks/README.md)

## 开发与验证

```sh
go run ./examples/mujica-hello
go run ./examples/mujica
go run ./cmd/showcase
go test ./... -count=1
go vet ./...
go run ./tools/docs -check
```

开发命令为 `mujica`，配置文件为 `mujica.toml`，环境变量使用 `MUJICA_` 前缀。`website` 提供本地文档及组件预览。发布与部署由本项目单独配置。

## 授权

Mujica 使用 Apache-2.0。依赖与来源署名集中在 [LICENSE](LICENSE)、[NOTICE](NOTICE) 和 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
