<div align="center">

<img src="assets/sinapis-icon.svg" width="128" height="128" alt="Sinapis · 芥子" />

# Sinapis · 芥子

**芥子纳须弥 —— 基于 Go 与 Mujica 构建的跨平台原生虚拟机启动器**

**简体中文** · [English](README.en.md)

[![Build and validate](https://github.com/Kuddev/sinapis/actions/workflows/build.yml/badge.svg)](https://github.com/Kuddev/sinapis/actions/workflows/build.yml)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/github/license/Kuddev/sinapis?style=flat-square&color=087A60)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-2F6FDB?style=flat-square)](docs/architecture.md)
[![UI](https://img.shields.io/badge/UI-Mujica_Native-087A60?style=flat-square)](https://github.com/Kuddev/mujica-ui)
[![Portable](https://img.shields.io/badge/Portable-%E2%89%A4%2040%20MB-1F9D55?style=flat-square)](docs/validation.md)

[![GitHub Stars](https://img.shields.io/github/stars/Kuddev/sinapis?style=flat-square&logo=github&color=087A60)](https://github.com/Kuddev/sinapis/stargazers)
[![GitHub Forks](https://img.shields.io/github/forks/Kuddev/sinapis?style=flat-square&logo=github)](https://github.com/Kuddev/sinapis/network/members)
[![GitHub Issues](https://img.shields.io/github/issues/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis/issues)
[![Last Commit](https://img.shields.io/github/last-commit/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis/commits/main)
[![Repo Size](https://img.shields.io/github/repo-size/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis)
[![Top Language](https://img.shields.io/github/languages/top/Kuddev/sinapis?style=flat-square&color=00ADD8)](https://github.com/Kuddev/sinapis)
[![Release](https://img.shields.io/github/v/release/Kuddev/sinapis?include_prereleases&style=flat-square&label=Release)](https://github.com/Kuddev/sinapis/releases)

[特性概览](#-核心特性) · [界面预览](#-界面预览) · [平台支持](#-平台支持矩阵) · [快速构建](#-快速构建) · [使用指南](#-使用已有-ios-vm) · [架构设计](#-项目架构) · [上游与许可](#-上游项目与开源许可)

</div>

---

**Sinapis（芥子）** 是一款以 **Go + [Mujica UI](https://github.com/Kuddev/mujica-ui)** 打造的原生跨平台虚拟机启动器与管理工具，取“芥子纳须弥”之意——启动器本体轻巧克制，不携带 WebView，也不分发系统镜像、固件或预装 VM，所有外部虚拟化运行时均按需校验并独立进程运行。

当前处于 **v0.1 开发预览阶段**，优先聚焦原生桌面界面架构、独立后台进程管理、外部引擎 IPC 控制以及完整 iOS 虚拟机的 IPA 检查、流式安装与启动路径。

## ✨ 核心特性

- **原生轻量化 UI（零 WebView）**：基于 [Mujica UI](https://github.com/Kuddev/mujica-ui) 实现设备资料库、应用安装、引擎与运行时、环境诊断（Doctor）、设置五大页面；内置**芥绿浅色 / 深色**、**Classic 浅色 / 深色**主题，并尊重系统「减少动态效果」设置。
- **单程序三角色架构**：单一 `sinapis` 可执行文件同时提供原生桌面窗口、独立后台 `daemon` 与完整 `CLI`；关闭桌面窗口不会中止 daemon 托管的虚拟机进程。
- **跨平台本地 IPC 与独占进程锁**：Windows 使用仅限当前用户的命名管道，Linux / macOS 使用本地 Unix Domain Socket；VM 启动持有可继承的独占文件锁，避免同一磁盘被重复启动导致数据损坏。
- **安全只读 IPA 检查与流式安装**：直接读取 IPA 中的 XML / binary `Info.plist`（不解压到宿主机磁盘），拒绝畸形归档与模拟器包；通过 `vphoned` 流式上传、安装并可选立即启动，明确区分「已安装」与「已安装但启动失败」。
- **Linux / WSL 直连 vsock + Windows 回环桥接**：Linux / WSL 原生直连 `AF_VSOCK`；Windows 桌面端可通过随包附带的 `wsl/sinapis` helper 与 `ios bridge` 回环 HTTP 桥接管理 WSL2 内的 VM 并直接从 Windows 路径流式上传 IPA。
- **可校验、可续传的运行时下载缓存**：内置固定版本与 SHA-256 哈希的 TOML 下载配方，支持内容寻址缓存、HTTP `Range` / `If-Range` 断点续传、镜像源回退、`HTTP(S)` / `SOCKS5` 代理以及单条目安全清理。
- **宿主机环境诊断（Doctor）**：检测物理内存、磁盘空间、Linux KVM / Vulkan ICD、Windows WHP 与 WSL 能力、macOS Hypervisor 支持，并给出明确下一步指引，绝不擅自修改系统安全设置。

> [!NOTE]
> **当前范围说明**：v0.1 接入已经置备完成的完整 iOS VM（支持登记、启动、正常关机、日志读取与 IPA 安装/启动）。自动固件置备、完整新建向导、macOS VZ 生命周期、内存保存状态、画面嵌入、MCP 与 CPU 转译仍在后续开发范围。详情见 [验证记录](docs/validation.md)。

## 🖼 界面预览

以下为 Linux arm64 离屏渲染生成的真实启动器界面（未伪造 iOS 客体画面）：

| 芥绿浅色 · 设备资料库 | 芥绿深色 · 应用安装 |
| :---: | :---: |
| ![芥绿浅色设备页](docs/screenshots/1280x800-devices-light.png) | ![芥绿深色应用页](docs/screenshots/1280x800-apps-dark.png) |

## 💻 平台支持矩阵

| 宿主平台 | 原生 UI 后端 | 本地 IPC 通道 | 当前虚拟机与客体接入方式 | 构建要求 |
| :--- | :--- | :--- | :--- | :--- |
| **Windows** (`amd64`) | Win32 / Direct3D / DirectWrite | Named Pipe | 桌面端通过随包 `wsl/sinapis` 与 `ios bridge` 管理 WSL2 内的 `vphone-linux` | Go 1.26+ (`CGO_ENABLED=0`) |
| **macOS** (`arm64` / `amd64`) | Cocoa / Metal (CGO) | Unix Socket | 登记与拉起 `vphone-cli`，并通过显式本地回环代理接入 `vphoned` | macOS + Xcode CLT + CGO |
| **Linux** (`amd64` / `arm64`) | X11 / XCB + Vulkan + Pango/Cairo | Unix Socket | 直接管理 `vphone-linux` 引擎、QMP 关机及 `AF_VSOCK` 直连 `vphoned` | Go 1.26+ + 系统图形开发库 |

## 🏗 项目架构

详细设计边界与 UI 规范请参阅 [架构文档](docs/architecture.md) 与 [UI 规范](docs/ui-spec.md)。

```text
sinapis/
├── cmd/
│   ├── sinapis/          # 统一入口：原生桌面窗口 / 独立 daemon / CLI
│   └── sinapisctl/       # 精简 CLI 构建入口（Windows 便携包中的 wsl/sinapis）
├── internal/
│   ├── cli/              # 命令行解析、JSON/文本输出与退出码契约
│   ├── control/          # 原生 IPC 与 Windows → WSL CLI 适配层
│   ├── daemon/           # 独立后台进程、IPC 服务端、独占锁与日志管理
│   ├── design/           # 芥绿 / Classic 主题、设计 Token、动效与 Lucide 图标
│   ├── desktop/          # 桌面页面、UI 状态机与有界后台事件回流
│   ├── engine/           # 外部虚拟化引擎启动、vphone 适配与 QMP 正常断电
│   ├── filelock/         # 跨进程可继承独占文件锁
│   ├── guest/            # vphoned HTTP / Linux AF_VSOCK 协议客户端与回环桥接
│   ├── host/             # 宿主机 OS / 架构 / 虚拟化能力 Doctor 诊断
│   ├── ipa/              # 只读 ZIP 检查与 XML/binary Info.plist 解析
│   ├── store/            # SHA-256 内容寻址缓存、Range 续传与代理下载
│   ├── vm/               # 设备定义持久化与状态模型
│   └── workflow/         # UI 与 CLI 复用的 IPA 检查、上传、安装与启动编排
├── recipes/              # 内置固定版本与哈希的 TOML 运行时下载配方
├── scripts/              # 跨平台便携包构建（build.py）与冒烟验证（smoke.py）
└── docs/                 # 架构、UI 规范、上游核对记录、验证记录与截图
```

## 🚀 快速构建

需要 **Go 1.26+**；构建便携归档另需 **Python 3**。全部 Go 依赖均已随仓库 `vendor/` 固定，支持完全离线复现与 CI 构建。

```sh
# 运行单元测试与静态检查
go test -mod=vendor ./...
go vet -mod=vendor ./...

# 启动原生桌面端
go run -mod=vendor ./cmd/sinapis

# 构建当前平台的便携包并生成 SHA-256 校验文件
python3 scripts/build.py
```

- Windows 便携包包含本机 `sinapis.exe` 与 Linux CLI helper `wsl/sinapis`。
- `scripts/build.py` 为每个归档输出 `.sha256` 校验文件，并对超过 **40 MB** 的产物直接报错拦截。
- macOS 便携包中的 `.app` 为开发构建，目前不含 Developer ID 签名与公证。
- CI 流水线 [`.github/workflows/build.yml`](.github/workflows/build.yml) 在 Ubuntu、Windows 与 macOS 原生 runner 上执行测试、打包与程序级 CLI/IPC 冒烟检查。

## 📖 使用已有 iOS VM

运行时核对记录见 [上游记录](docs/upstream.md)。请先按照 `vphone-linux` 或 `vphone-cli` 的官方文档完成 VM 置备与启动（Sinapis 不分发任何系统镜像或固件）。

### 1. Linux / WSL 直连操作

当完整 iOS VM 已启动且 `vphoned` 监听 CID `3` / 端口 `1339` 时：

```sh
sinapis doctor
sinapis ios health --endpoint vsock://3:1339
sinapis ipa inspect ./Example.ipa
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis ios launch --endpoint vsock://3:1339 dev.example.app
```

> 标志需置于文件路径或 Bundle ID 之前。标准结果输出至 `stdout`，进度与错误输出至 `stderr`。安装成功但启动失败时，JSON 输出会明确保留 `installed: true, launched: false`。

### 2. Windows 桌面端 → WSL2 → iOS

1. 在 WSL2 中按 `vphone-linux` 文档置备并启动虚拟机。
2. 将便携包内的 `wsl/sinapis` 复制到 WSL Linux 文件系统并赋予执行权限，启动回环桥接：

```sh
chmod +x ./sinapis
./sinapis ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

3. 确保 WSL `localhost` 转发已开启；在 Windows 启动 `sinapis.exe`，设备页保持 `http://127.0.0.1:1339` 并执行连接检查。
4. 在应用页直接选择 Windows 本地 `.ipa` 文件即可流式上传安装，无需手动复制到 WSL。

macOS 可在建立本地回环端口转发后使用相同的 `http://127.0.0.1:1339` 地址接入。

### 3. 设备资料库与独立 Daemon

```sh
# 登记已有 VM bundle
sinapis vm create \
  --name myphone \
  --directory /absolute/path/to/vm \
  --runtime /absolute/path/to/vphone-linux \
  --cid 3

sinapis vm list
sinapis vm start <VM_ID>
sinapis vm log <VM_ID>
sinapis vm stop <VM_ID>
```

- `vm create` 当前仅登记已有 bundle；daemon 按需拉起，VM 子进程继承独占锁描述符。
- 停止 VM 时先通过 `vphoned` 请求正常关机，Linux 失败后回退至 QMP `system_powerdown`，绝不使用全局进程匹配或粗暴强杀。
- macOS 登记时指定 `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`。

### 4. 运行时配方、代理与缓存管理

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis runtime fetch --recipe ./custom.toml --mirror https://mirror.example.com/runtime.zip
sinapis cache list
sinapis cache remove <SHA256>
```

未指定 `--proxy` 时自动遵循 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY`；显式代理另支持 `socks5://` 与 `socks5h://`。断点续传在完整文件通过 SHA-256 校验后才原子提交，活动下载持锁期间拒绝清理。

## 🧪 验证与性能目标

详细测试矩阵与真机待验证项见 [验证记录](docs/validation.md)。协议测试使用合成 IPA 与模拟 `vphoned`，仅用于验证代码与协议顺序，不等同于真实客体应用兼容性保证。

便携包 **≤ 40 MB**、冷启动 **≤ 1 s**、空闲内存 **≤ 80 MB**、静止 **0 帧刷新** 为启动器本体独立验收指标（不含虚拟机自身开销），在获得对应宿主实测证据前均不标记为通过。

## 🔗 上游项目与开源许可

Sinapis 通过命令行与本地 IPC 集成以下必要上游项目（外部虚拟化引擎不包含在源码或便携包中）：

| 上游项目 | 许可协议 | 用途说明 |
| :--- | :--- | :--- |
| [Kuddev/mujica-ui](https://github.com/Kuddev/mujica-ui) | Apache-2.0 | 跨平台原生 UI 框架 |
| [Lakr233/vphone-cli](https://github.com/Lakr233/vphone-cli) | MIT | macOS 外部 iOS 虚拟化引擎 |
| [YahiaAngelo/vphone-linux](https://github.com/YahiaAngelo/vphone-linux) | MIT（子模块各有独立许可） | Linux 外部 iOS 虚拟化运行胶水与 `vphoned` 协议 |
| [QEMU](https://www.qemu.org/) / [YahiaAngelo/qemu-vphone](https://github.com/YahiaAngelo/qemu-vphone) | GPL-2.0 | 外部虚拟化仿真引擎 |

- **法律与合规声明**：Sinapis 不分发任何 Apple 操作系统镜像、固件、ROM 或预装虚拟机；iOS/macOS 虚拟化能力仅面向研究与开发用途，请遵守对应硬件与系统许可条款。
- **第三方依赖声明**：完整的第三方开源声明见 [NOTICE](NOTICE) 与 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
- **开源协议**：本项目采用 [Apache License 2.0](LICENSE) 开源许可协议。
