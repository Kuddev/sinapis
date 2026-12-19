<div align="center">

<img src="assets/sinapis-icon.svg" width="128" height="128" alt="Sinapis · 芥子" />

# Sinapis · 芥子

**芥子纳须弥 —— 基于 Go 与 Mujica 构建的跨平台原生虚拟机启动器**

便携启动器 <= 40 MB · 搭载 [FastQVM](https://github.com/Kuddev/fastqvm) 引擎 · 支持 Windows x64、Linux 与 macOS Apple Silicon

<p>
  <a href="https://sinapis.ketty.ccwu.cc/?lang=zh"><img src="https://img.shields.io/badge/Website-sinapis.ketty.ccwu.cc-087A60?style=flat-square" alt="官方网站" /></a>
  <a href="https://github.com/Kuddev/sinapis/actions/workflows/build.yml"><img src="https://github.com/Kuddev/sinapis/actions/workflows/build.yml/badge.svg" alt="构建与校验" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+" /></a>
  <a href="docs/architecture.md"><img src="https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-2F6FDB?style=flat-square" alt="支持平台" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Kuddev/sinapis?style=flat-square&color=087A60" alt="许可证" /></a>
</p>

<p>
  <a href="https://github.com/Kuddev/sinapis/stargazers"><img src="https://img.shields.io/github/stars/Kuddev/sinapis?style=flat-square&logo=github&color=087A60" alt="GitHub Stars" /></a>
  <a href="https://github.com/Kuddev/sinapis/releases"><img src="https://img.shields.io/github/v/release/Kuddev/sinapis?include_prereleases&style=flat-square&label=Release" alt="最新预览版" /></a>
  <a href="https://linux.do"><img src="https://img.shields.io/badge/%E5%8F%8B%E9%93%BE-linux.do-ffb003?style=flat-square&logo=discourse&logoColor=white" alt="linux.do" /></a>
</p>

[English](README.md) · **简体中文**

</div>

---

Sinapis（芥子）是基于 Go 与 [Mujica UI](https://github.com/Kuddev/mujica-ui) 构建的跨平台原生虚拟机启动器，取“芥子纳须弥”之意：安装包保持轻巧，运行时与系统镜像按需准备。`v0.1.2-preview` 优先面向原生 Windows x64，兼顾 Linux x64 与 macOS Apple Silicon。

配合独立虚拟化引擎 [FastQVM](https://github.com/Kuddev/fastqvm)，Sinapis 可管理已置备的完整 iOS 虚拟机，支持会话恢复与多指手势输入、通过 `vphoned` 执行 IPA 构建安装启动闭环、使用 `qcow2` 快照隔离测试基线，并内置 stdio MCP 服务器供 AI Agent 执行语义化 UI 自动化。

- **官方网站：** [sinapis.ketty.ccwu.cc](https://sinapis.ketty.ccwu.cc/?lang=zh)
- **Windows 安装与验收：** [docs/windows-test.md](docs/windows-test.md)
- **Windows iOS 应用开发循环：** [docs/windows-ios-devloop.md](docs/windows-ios-devloop.md)

<p align="center">
  <img src="docs/screenshots/v2/library-dark-1280x800.png" alt="Sinapis 深色设备资料库" width="1040" />
</p>

<p align="center">
  <img src="docs/screenshots/v2/detail-apps-dark-1280x800.png" alt="Sinapis IPA 应用管理" width="1040" />
</p>

截图来自原生 Mujica 离屏渲染，设备与任务进度使用界面示例数据。

## 核心能力

- **原生 Mujica 桌面与统一 CLI：** 覆盖设备资料库、新建向导、任务时间线、设备视图、运行时管理、环境检测与设置；内置芥绿浅/深色主题、Classic 风格、跟随系统、中英双语、减少动态效果与完整键盘操作。
- **高密度虚拟化界面：** 1000 设备资料库在预热后的原生渲染帧耗时约 0.50 ms 且零堆分配，配备有界命令搜索、日志抽屉、可取消任务与诊断包导出。
- **独立常驻后台守护进程：** 关闭桌面窗口后运行中的虚拟机保持存活；提供设备登记、正常关机、防双写运行锁、启动/恢复后的时间与时区同步，以及恢复亮屏与解锁回执的明确区分。
- **低延迟设备输入与音频：** 120 Hz 输入调度队列，保留双指末次位移并处理滚轮续接与输入目标切换；搭配签名客体 HAL 支持经 DirectSound 的 VirtIO 音频与欠载恢复。
- **IPA 开发闭环：** 支持 XML/binary plist 校验、流式上传安装、启动与崩溃日志收集，分别回报安装状态、进程 PID 与 RunningBoard 前台确认。
- **基线快照与 AI MCP 自动化：** 基于 `qcow2` 外部写层与 SHA-256 校验管理快拆快照；内置基于 `virtio-vsock` 的 stdio MCP JSON-RPC 2.0 服务（`sinapis mcp`），提供 `ios_ui_snapshot`、`ios_ui_query`、`ios_ui_click`、`ios_ui_fill`、`ios_ui_wait_for`、`ios_ui_assert`、`ios_ui_diff` 等语义元素树工具。
- **可核验运行时缓存：** 固定 TOML 运行时配方、SHA-256 内容缓存、断点续传、单文件镜像源、HTTP(S)/SOCKS5 代理与缓存清理。

> **当前预览版边界：** 新建向导离线读取受支持的机型与 iOS 配方，支持 1–2048 GiB 稀疏磁盘。原生准备已接入两份 Apple 固件的下载、续传和机型/版本校验，缺少完整准备组件时保留文件并明确暂停。Windows 从原始 IPSW 到首次启动的完整自动恢复流程仍在收口中，详见 [本轮修复与验证](docs/windows-creation-fixes.md) 与 [开发接续记录](docs/handoff-20261206-native-ios.md)。

## FastQVM 引擎性能对照（对比 QEMU / `qemu-vphone`）

在 Windows 11 x64 同机环境（AMD Ryzen 9 8940HX，16 核 32 线程）下，通过 `scripts/ios-engine/tests/tcg-compare.py` 运行相同裸机 AArch64（`apple-gxf`）工作负载（64 MiB 翻译缓存，每项 8 对交替先后，校验操作次数与校验和一致），将当前 [FastQVM](https://github.com/Kuddev/fastqvm)（`2ee6f5a`）与 `vphone-windows v0.5.43` 内置 `qemu-vphone`（`43f3f0a`）及此前 FastQVM 基线（`12280ec`）对照如下（耗时中位数，ms，越低越好）：

| 测试项目 | `qemu-vphone` (`43f3f0a`) | FastQVM 基线 (`12280ec`) | FastQVM 当前 (`2ee6f5a`) | 较 `qemu-vphone` 耗时变化 | 胜出对数 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 冷翻译 (`cold`) | 97.878 | 67.852 | **59.813** (对照旧版 58.547) | **-38.89%** | 8/8 |
| 间接分支 (`branch`) | 72.385 | 56.326 | **56.237** | **-22.31%** | 8/8 |
| 直接跳转 (`direct`，默认配置) | 2.197 | 5.932 | **2.127** | **-3.23%** | 8/8 |
| 分支切换 (`switches`) | 133.162 | 90.442 | **91.756** | **-31.09%** | 8/8 |
| 2 核直接重映射 (`direct-remap`) | 126.340 | 44.063 | **45.225** | **-64.20%** | 8/8 |
| 2 核返回重映射 (`return-remap`) | 175.966 | 133.407 | **132.642** | **-24.62%** | 8/8 |

- **iOS 26.6.2 冷启与退页实测：** 同机 iOS 26.6.2（3 GiB / 4 vCPU）冷启至 `health_ok` 三轮实测为 `151.62 s`、`144.20 s`、`134.98 s`（此前同规格记录 `185.10 s`）；启用独立 `tb_arena`（192 B 紧凑 TB，较上游 320 B 5 出口布局缩减 40%）后，`1536 MiB` 纯代码区可装入约 301–304 万个翻译块，就绪前 0 次缓存全清，flush 时自动退页归还约 551–584 MiB 宿主机内存（耗时 111–120 ms）。
- **启动器默认策略：** 启动器已默认启用 `SINAPIS_TCG_LONG_TB=3`、`SINAPIS_TCG_TB_ARENA=1`（均支持 `=0` 回退），并补齐物理核 / P-core vCPU 上限钳位与混合核少 P 核 `tiered` 线程级分层绑核。
- **实测边界：** 以上裸机微基准仅度量 CPU 翻译与分支执行，不包含 GPU 渲染、磁盘 I/O 与客体后台服务负载。

## 快速开始

### Windows 原生启动

将 Windows 启动器解压到可写目录，将原生引擎 FastQVM（`fastqvm.exe`、配套 DLL 与清单）解压到其中的 `engine` 子目录。原生 iOS 设备需要 FastQVM，旧版 QEMU 包需更新引擎后才能启动。在启动器目录打开 PowerShell，按实际路径与容量登记设备，并将 `VM_ID` 替换为返回标识（已登记设备跳过 `vm create`）：

```powershell
.\sinapisctl.exe doctor
.\sinapisctl.exe vm create --engine sinapis-ios --name iPhone16 --directory 'D:\SinapisVMs\iPhone16' --runtime "$PWD\engine" --cpus 4 --memory-gib 4 --disk-gib 32 --cid 3
.\sinapisctl.exe vm list
.\sinapisctl.exe vm start VM_ID
.\sinapisctl.exe vm status VM_ID
.\sinapis.exe
```

在设备视图中解锁客体，待代理就绪后即可安装 IPA；使用 `.\sinapisctl.exe vm stop VM_ID` 正常关机。关闭桌面窗口会保留后台运行中的虚拟机。详见 [Windows 安装与验收](docs/windows-test.md) 与 [Windows iOS 开发循环](docs/windows-ios-devloop.md)。

### Linux / WSL CLI

登记并操作已置备的 `vphone-linux` bundle：

```sh
sinapis doctor
sinapis vm create --name myphone --directory /absolute/path/to/vm --runtime /absolute/path/to/vphone-linux --cid 3 --endpoint vsock://3:1339
sinapis vm list
sinapis vm start VM_ID
sinapis ios health --endpoint vsock://3:1339
sinapis ipa inspect ./Example.ipa
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis ios launch --endpoint vsock://3:1339 dev.example.app
sinapis vm log VM_ID
sinapis vm stop VM_ID
```

标志参数写在位置参数之前。结构化结果输出到 stdout，阶段与错误输出到 stderr，取消或失败返回非零退出码；若安装完成而启动失败，结果仍保留 `installed: true`。

macOS 使用 [vphone-cli](https://github.com/Lakr233/vphone-cli) 准备研究模式和 bundle，登记时指定 `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`，客体 HTTP 通道需按上游方式显式转发到回环端口。

### 下载与缓存

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove SHA256
```

下载中断后重跑相同命令即可自动续传。`--cache DIR` 指定缓存目录；`--mirror URL` 为单文件配方添加镜像地址，同时仍严格校验原配方的 SHA-256 摘要；省略 `--proxy` 时自动读取标准代理环境变量。

## 从源码构建

需要 Go 1.26+，打包另需 Python 3。Linux 原生 UI 需要 X11/XCB、Vulkan、Pango/Cairo 开发包；macOS GUI 需在 Mac 上使用 Apple SDK 与 CGO 构建。

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

- 构建产物附带 `BUILD.json` 和 SHA-256 清单，便携包超过 40 MB 时打包脚本会主动报错拦截。
- 当前开发预览包未配置代码签名，macOS `.app` 未公证；实际下载地址、目标架构与校验值以 GitHub Release 附件为准。
- Mujica 固定在 `sinapis-polish` 提交 `a9b3347` 并已 vendor 源码，构建不需要任何私有访问令牌。

## 文档与许可

- [系统架构](docs/architecture.md) · [UI 标准实施表](docs/ui-spec.md) · [Mujica 集成](docs/mujica-ui.md)
- [AI 接口契约草案](docs/ai-api.md) · [验证记录](docs/validation.md) · [上游版本记录](docs/upstream.md) · [第三方声明](THIRD_PARTY_NOTICES.md)

Sinapis 源码采用 [Apache-2.0](LICENSE) 许可。运行时组件与 [FastQVM](https://github.com/Kuddev/fastqvm) 按各自上游许可执行；Sinapis 安装包不包含任何 guest 系统镜像。
