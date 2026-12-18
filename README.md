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

</div>

Sinapis 是 Go + Mujica 原生虚拟机启动器，取“芥子纳须弥”：安装包保持轻巧，运行时与系统镜像
按需准备。`v0.1.0-preview` 面向 Windows x64，兼顾 Linux 与 macOS Apple Silicon。

当前可以管理已有完整 iOS VM、下载校验运行时，并通过 vphoned 安装和启动 IPA。
**在 Windows 上开始使用，请按 [Windows 安装与验收](docs/windows-test.md) 操作。**

![浅色资料库](docs/screenshots/library-light-1280x800.png)
![深色设备详情](docs/screenshots/detail-dark-1280x800.png)

截图来自原生 Mujica 离屏渲染；设备与进度使用界面示例数据。

## 功能

- 资料库、四步新建向导、任务时间线、设备详情、运行时、环境检测和设置。
- 芥绿浅深主题、Classic、跟随系统、中文/英文、减少动态效果与键盘操作。
- 1000 设备虚拟列表、有界命令搜索、日志抽屉、可取消任务和诊断包导出。
- 已有 iOS VM 登记、启动、正常关机、日志；独立 daemon 使关闭界面后 VM 继续运行。
- IPA 的 XML/binary plist 检查，流式上传、安装、启动；分别显示安装结果、进程启动和前台确认。
- TOML 运行时配方、SHA-256 缓存、下载续传、镜像源、HTTP(S)/SOCKS5 代理及缓存清理。

新建向导离线读取受支持的机型与 iOS 配方，可自定义 1–2048 GiB 稀疏磁盘，保留实际输入的容量。
原生准备已接入两份 Apple 固件的下载、续传和机型/版本校验；缺少完整准备组件时保留下载并明确暂停。
Windows 从原始 IPSW 到首次启动的完整恢复流程仍待闭环，见 [本轮修复与验证](docs/windows-creation-fixes.md)。
2026-12-06 的实际恢复检查点、原生组件准备、服务器迁移清单及首帧待办见 [开发接续记录](docs/handoff-20261206-native-ios.md)。

## Windows 原生启动

将 Windows 启动器解压到可写目录，将原生引擎解压到其中的 `engine` 子目录，保留 DLL 和清单。
原生 iOS 设备需要 FastQVM（`fastqvm.exe`）。旧版 QEMU 包需要更新引擎后才能启动。
在启动器目录打开 PowerShell。以下示例登记已置备的 32 GiB 设备，路径和容量按实际配置填写。
将 `VM_ID` 换成登记返回的标识，已登记的设备跳过 `vm create`。

```powershell
.\sinapisctl.exe doctor
.\sinapisctl.exe vm create --engine sinapis-ios --name iPhone16 --directory 'D:\SinapisVMs\iPhone16' --runtime "$PWD\engine" --cpus 4 --memory-gib 4 --disk-gib 32 --cid 3
.\sinapisctl.exe vm list
.\sinapisctl.exe vm start VM_ID
.\sinapisctl.exe vm status VM_ID
.\sinapis.exe
```

在设备视图中解锁客体。代理就绪后可安装 IPA，用 `.\sinapisctl.exe vm stop VM_ID` 正常关机。
关闭桌面窗口会保留运行中的虚拟机。详见 [Windows 安装与验收](docs/windows-test.md)。

## Linux / WSL CLI

下例使用已经置备的 vphone-linux bundle，`vm create` 将其登记到资料库：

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

把 `VM_ID` 换为登记返回的 id；标志放在文件或 id 参数之前。CLI 结果写 stdout，阶段与错误写
stderr，取消/失败返回非零状态。若安装完成而启动失败，结果保留 `installed: true`。

macOS 使用 [vphone-cli](https://github.com/Lakr233/vphone-cli) 手动准备研究模式和 bundle，
登记时指定 `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`。
客体 HTTP 通道需要按上游方式显式转发到回环端口。

## 下载与缓存

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove SHA256
```

中断后重跑相同命令即可续传。`--cache DIR` 指定缓存；`--mirror URL` 为单文件配方添加镜像，
校验值仍来自原配方。省略 `--proxy` 时读取标准代理环境变量。
下载文件通过 SHA-256 后进入缓存；解包安装与系统置备是后续步骤。

## FastQVM 引擎性能对照（对比 QEMU / `qemu-vphone`）

在 Windows 11 x64 同机环境（AMD Ryzen 9 8940HX，16 核 32 线程）下，通过
`scripts/ios-engine/tests/tcg-compare.py` 运行相同裸机 AArch64（`apple-gxf`）工作负载（64 MiB 翻译缓存，
每项 8 对交替先后，校验操作次数与校验和一致），将当前 FastQVM（`2ee6f5a`）与
`vphone-windows v0.5.43` 内置 `qemu-vphone`（`43f3f0a`）及此前 FastQVM 基线（`12280ec`）对照如下（耗时中位数，ms，越低越好）：

| 测试项目 | `qemu-vphone` (`43f3f0a`) | FastQVM 基线 (`12280ec`) | FastQVM 当前 (`2ee6f5a`) | 较 `qemu-vphone` 耗时变化 | 胜出对数 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 冷翻译 (`cold`) | 97.878 | 67.852 | **59.813** (对照旧版 58.547) | **-38.89%** | 8/8 |
| 间接分支 (`branch`) | 72.385 | 56.326 | **56.237** | **-22.31%** | 8/8 |
| 直接跳转 (`direct`，默认配置) | 2.197 | 5.932 | **2.127** | **-3.23%** | 8/8 |
| 分支切换 (`switches`) | 133.162 | 90.442 | **91.756** | **-31.09%** | 8/8 |
| 2 核直接重映射 (`direct-remap`) | 126.340 | 44.063 | **45.225** | **-64.20%** | 8/8 |
| 2 核返回重映射 (`return-remap`) | 175.966 | 133.407 | **132.642** | **-24.62%** | 8/8 |

- 同机 iOS 26.6.2（3 GiB / 4 vCPU）冷启至 `health_ok` 三轮实测为 `151.62 s`、`144.20 s`、`134.98 s`（此前同规格记录 `185.10 s`），启用独立 `tb_arena`（192 B 紧凑 TB）后 `1536 MiB` 纯代码区可装入约 301–304 万个翻译块，就绪前 0 次缓存全清，flush 时自动退页归还约 551–584 MiB 宿主机内存。
- 启动器侧已同步默认启用 `SINAPIS_TCG_LONG_TB=3`、`SINAPIS_TCG_TB_ARENA=1`（均支持 `=0` 回退），并补齐物理核 / P-core vCPU 上限钳位与混合核少 P 核 `tiered` 线程级分层绑核。
- 以上裸机微基准仅度量 CPU 翻译与分支执行，不包含 GPU 渲染、磁盘 I/O 与客体后台服务负载。

## 构建与开发

需要 Go 1.26+，打包另需 Python 3。Linux 原生 UI 需要 X11/XCB、Vulkan、Pango/Cairo；
macOS GUI 需在 Mac 上使用 Apple SDK 与 CGO 构建。

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

构建产物附 `BUILD.json` 和 SHA-256 文件，便携包超过 40MB 时打包失败。
当前开发包未配置代码签名；macOS `.app` 未公证。三平台构建由 GitHub Actions 执行。
发布包的下载地址、目标架构和校验值以Release 的实际附件为准。

Mujica 固定 `sinapis-polish` 提交 `a9b3347` 并 vendor 源码，构建不需要私有依赖令牌。
Lyt/Pura 兼容验证与本机性能结果见 [验证记录](docs/validation.md)。1000 设备资料库的本机
预热绘制约 0.50ms、零堆分配；原生宿主启动、内存和 GPU 指标另行验收。

- [架构](docs/architecture.md) · [UI 标准实施表](docs/ui-spec.md) · [Mujica 集成](docs/mujica-ui.md)
- [AI 接口契约草案](docs/ai-api.md) · [上游记录](docs/upstream.md) · [第三方声明](THIRD_PARTY_NOTICES.md)

Sinapis 源码采用 Apache-2.0。运行时按各自许可处理；安装包不包含 guest 系统镜像。
