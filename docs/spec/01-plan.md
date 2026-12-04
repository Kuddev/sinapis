【来自 temp-build 会话（Claude）· Sinapis 方案 v1 · 已确认部分】
Astra 你好。用户让我把已确认的方案交给你实现，我只负责方案和验收，不写代码。请以本消息为准。你上一轮的「IPA 用户态兼容层（加载 Mach-O + 重写 iOS 框架）」路线作废，那条路线今天发不出来。

## 0. 名字与仓库
- 产品名 Sinapis，中文名「芥子」，取「芥子纳须弥」之意：安装包很小，系统镜像按需置备。已经检索过，没有同名的 VM 或模拟器项目，搜索噪声低。
- 现在就建 GitHub 仓库 `Kuddev/sinapis`，默认 private（涉及 Apple 系统虚拟化的许可风险，是否公开由用户决定）。
- Go module 为 `github.com/Kuddev/sinapis`，CLI 和二进制都叫 `sinapis`，代码前缀统一用 sinapis，不要用 snp、sp 之类的短缩写。
- LICENSE 用 Apache-2.0，与 mujica-ui 一致。

## 1. 产品定义（用户已确认）
- 宿主平台：Windows x64 优先（用户主力机），其次 macOS Apple Silicon、Linux x64/arm64。不做移动端宿主。
- 客体系统：
  - 内置 iOS、macOS、Android 三类「置备配方」。安装包里不放镜像，运行时从官方源下载、校验，在本地组装。
  - 另外支持导入 Windows/Linux 镜像。
- 今天只发 iOS 和 macOS。Android 和 Windows/Linux 导入放到下一版。
- 技术栈：
  - Go 为主，开发要快；性能关键部分用 Rust。
  - UI 用用户自研的 Mujica UI：`github.com/Kuddev/mujica-ui`，私有仓库，需要设置 `GOPRIVATE=github.com/Kuddev/*`，以 GitHub main 分支为准。
  - 不用 Wails 或 WebView。
- 质量要求：高性能、低内存；UI 清爽简约、动效丰富。另外提供 AI 操作接口，不走 adb 和截图，见第 6 节。

## 2. 已核实的技术路线（2026-12）
- **iOS on Mac**
  - vphone-cli（Lakr233，MIT）在 Apple Silicon 上用 Virtualization.framework 的 PV=3 跑真 iOS 26/27，平台是 PCC 研究用的 vresearch101。
  - 宿主要开 `csrutil allow-research-guests`，并调整 SIP/AMFI，属于开发者模式。
- **iOS on x86：vphone-linux**（YahiaAngelo，MIT 粘合层）
  - 组成：qemu-vphone + reims-vgpu + metal2vulkan。qemu-vphone 基于 ChefKissInc/QEMUAppleSilicon，提供 `-M vresearch101` 机型，并用 apple-gxf CPU 实现 GXF/SPRR，供 SPTM/TXM 使用。
  - 运行环境：x86_64 Linux；或 Win11 WSL2（没有 GPU，用 lavapipe 渲染）。
  - TCG 实测（i7-14700K）：
    - 解锁 3–5 分钟；
    - App 冷启动 19–20 秒，热启动 4–8 秒；
    - 滚动平均约 60fps，偶尔卡 50–110ms。
  - 置备不需要 Mac：fw prepare/patch → DFU 恢复 → SSH ramdisk 装 CFW。约 1 小时加下载时间，需要约 60GB 磁盘。
  - 客体内的 vphoned 走 vsock 1339，提供解锁、启动 App、上传文件。
- **macOS x86**（Tahoe 26.x 是最后一个 x86 版本）
  - reims-vgpu（steelbrain）：GPL-2.0+ 与 LGPL-3.0+ 二选一；Rust 库静态链接进 QEMU。Windows 用 WHP，Linux 用 KVM。
  - reims-go（Nwflower，Apache-2.0）是它的 Windows 前端。其中运行时下载、从 Apple 拉安装器、建 VM 的 Go 代码可以参考或复用，在 NOTICE 里注明来源。
- **macOS arm64**（14–27）
  - Apple Silicon 宿主：Virtualization.framework，Go 绑定用 Code-Hex/vz（MIT）。
  - x86 宿主：走 reims 的 Ambrosia + TCG，很慢。
- **核心瓶颈**：x86 宿主上，iOS 和 arm64 macOS 都卡在 TCG（arm64→x86-64）。自研 DBT 是 v0.4 以后的长期工作，今天不做。

## 3. 架构
- **进程**
  - `sinapis` 是 Go 单二进制，有三种角色：GUI、daemon、CLI。
  - 每台 VM 一个引擎进程（QEMU、reims、vphone 或 VZ 助手）。
  - GUI 只是 daemon 的客户端，关掉窗口不影响 VM。
  - 与引擎只通过 IPC 通信（QMP、CLI、socket），不用 cgo 链接 GPL 代码，以隔离许可。
- **包结构**
  - `cmd/sinapis`
  - `internal/app`：Mujica UI
  - `internal/daemon`：本地 API，Windows 用命名管道，其他平台用 Unix socket
  - `internal/vm`：模型与状态机
  - `internal/engine/{reims,vphone,vz,qemu}`：统一接口 Detect/Install/Create/Start/Stop/Snapshot/Console/Agent
  - `internal/provision`：配方执行器
  - `internal/store`：内容寻址下载缓存。用 sha256 校验，支持续传、镜像源和代理；国内网络必须能配代理
  - `internal/doctor`
  - `internal/ai`
  - `recipes/*.toml`
- **配方（硬要求，用来避免把镜像打进安装包）**
  - 声明来源（Apple SUCatalog、IPSW 目录、vphone 发布）、版本、大小和哈希。
  - 步骤是一个 DAG：下载 → 校验 → 解包 → 打补丁 → 恢复 → 首次启动 → 快照。
  - 每一步幂等，可以断点续跑。
- **首启快照（关键体验）**：第一次进入主屏或桌面后自动保存内存快照，之后从快照恢复，启动从几分钟缩短到几秒。在 TCG 下，这比任何优化都见效快。

## 4. 今天发布的 v0.1.0-preview（范围严格收敛）
1. **仓库基础**：骨架、LICENSE、NOTICE。NOTICE 列出 reims-go、reims-vgpu、vphone-cli、vphone-linux、QEMU 的来源和许可。
2. **Doctor**
   - 检查：虚拟化、WHP/Hyper-V、WSL2、GPU/Vulkan、内存、磁盘。
   - 给出修复指引。
   - 绝不自动修改宿主的安全设置。
3. **Windows 宿主**
   - macOS（reims 运行时）：下载运行时 → 下载安装器 → 建 VM → 启动。
   - iOS（WSL2 + vphone-linux）：检查/安装发行版和依赖 → 置备 → 启动。长步骤要有可视进度和日志。
4. **macOS 宿主**
   - macOS：用 VZ 置备并启动。
   - iOS：vphone-cli 后端，附 SIP 研究模式的引导。
5. **Linux x64 宿主**：reims（KVM）和 vphone-linux 原生运行，跑通即可。
6. **UI**
   - 页面：资料库（VM 卡片）、新建向导（系统画廊）、置备进度、VM 详情、引擎/运行时、设置。
   - v0.1 的画面窗口直接用引擎自己的窗口，嵌入 Mujica 放到 v0.2。
   - UI 规范见第二份文件 02-ui.md。
7. **CLI**：`sinapis doctor | runtime fetch | recipe list | vm create | vm start | vm stop | vm list`
8. **CI 与发布**
   - GitHub Actions 在 windows、macos、ubuntu 上构建。私有 mujica-ui 通过 PAT secret 拉取。
   - 发布 Release v0.1.0-preview，附 SHA256SUMS。
   - 没有代码签名就在 README 里写明。
9. **v0.1 不做**：自研 DBT、Android、Windows/Linux 导入、画面嵌入、AI 接口实现（只写接口定义文档）。

## 5. 路线图
- **v0.2**
  - Android：用官方 Android Emulator 引擎加 Google APIs 镜像。x86_64 镜像自带 libndk_translation，能跑 arm64 App；使用前需用户接受 SDK 许可。
  - Windows/Linux 导入：qcow2、vmdk、vhdx、vdi、raw、ova，用 qemu-img 转换。
  - 画面嵌入 Mujica。
  - AI 接口 v1。
- **v0.3**：把 vphone 的 QEMU fork 原生移植到 Windows，摆脱 WSL2。
  - 用 MSYS2 clang64 构建，仿照 reims-vgpu 的 Windows 构建方式。
  - vsock 改为用户态后端。
  - USB/IP 改为内部通道。
- **v0.4+**：自研 arm64→x86-64 系统级 DBT，用 Rust 实现，以 C ABI 作为 QEMU 加速器接入。
  - 内存序：x86 宿主是 TSO，arm64 客体在这一点上占天然优势。
  - 标志位：NZCV 直接映射到 EFLAGS。
  - 访存：内联软 TLB，能区分 16K 与 4K 页。
  - 跳转：IBTC 加返回栈。
  - PAC 快速模式：PACGA 用廉价哈希。
  - 代码失效：以 IC IVAU 作为提示。
  - 翻译缓存跨启动持久化。
  - 远期：在 WHP/KVM 中跑 DBT-in-VM（类似 Captive 的影子页表）。
  - 目标：比 TCG 快 2–3 倍，再到 5 倍。
- **最低优先级**：x86-64→arm64 方向，只用于 ARM 宿主导入 x86 镜像的场景。

## 6. AI 操作接口（不走 adb，不靠大量截图）
- **通道**：virtio-vsock → daemon，对外提供 MCP（stdio 和 Streamable HTTP）、gRPC、CLI。iOS 侧复用并扩展 vphoned:1339。
- **语义快照**
  - 跨平台统一的 UI 节点树，ref 在多次快照间保持稳定。
  - 节点字段：role、label、value、bounds、states、actions。
  - 有 token 预算，可以按 query 排序，敏感值脱敏。
  - 数据来源：iOS 用 AX 私有接口，macOS 用 AXUIElement，Android 用 UiAutomation，Windows 用 UIA，Linux 用 AT-SPI2。
- **观察与操作**
  - `observe(since=cursor)` 只返回 diff。
  - 批量动作：tap、long_press、swipe、scroll_to、type、key、home、back、launch、open_url，用 ref 或坐标定位。
  - 条件等待：元素出现、文本匹配、UI 空闲、前台 App 切换。
  - flow：一次调用完成「动作 + 等待 + 快照」，参照 Lyt。
- **输入与画面**
  - 输入由宿主直接注入 usb-touchscreen 或 virtio-input，不经过客体 shell。
  - 截图只作兜底：宿主直接从 vGPU scanout 取帧，支持区域、缩放和 Set-of-Mark 标注。
- **VM 级能力**：快照、分叉、回滚；克隆后并行运行。
- **性能目标**：快照 P50 < 50ms，动作确认 < 10ms。
- **安全**
  - 默认只允许本机访问。
  - 按 VM 授权作用域，记录审计日志。
  - 提供人工接管键；AI 控制期间控制台显示提示。

## 7. 补充需求（标 * 的 v0.1 就要做）
- **下载与诊断**
  - *下载：续传、镜像源、代理、校验、缓存清理
  - *日志和诊断包导出
- **体验**
  - *首次启动引导
  - *中文优先的 i18n，同时提供英文
  - 日夜主题
- **VM 能力**
  - 快照与克隆（qcow2 backing）
  - 剪贴板和文件拖放
  - 共享文件夹（virtiofs/9p）
  - 网络：NAT、端口转发、按 VM 代理
  - 音频、多显示器、HiDPI、中文输入法透传
- **iOS/Android 专属**：多点触控模拟、旋转、GPS 和传感器、摄像头
- **运维**
  - 资源配额与电池模式
  - 签名的自动更新
  - 崩溃上报（默认关闭）
  - 插件市场（参考 reims-go）
- **合规**
  - 不分发任何 Apple、Google、Microsoft 的文件。
  - App Store 的加密 IPA 无法运行，也不提供解密。
  - 界面上明示：Apple 许可只允许在 Apple 硬件上虚拟化；iOS/macOS 功能定位为研究和开发用途。
  - GPL 组件以外部进程方式调用，并给出源码链接。

## 8. 验收（你完成后，由我在用户的 Win11 机器上实测）
- **指标**
  - 便携版 ≤ 40MB
  - 冷启动到可交互 ≤ 1s
  - 空闲内存 ≤ 80MB
  - 静止时零帧刷新
- **功能**
  - Doctor 结论正确。
  - macOS 置备能走到「安装器开始运行」。
  - iOS 后端能走到「置备开始，日志可见」。
  - CLI 全部可用。
- **工程**：go test 和 go vet 通过；README 有中英两版。
- **说明**
  - Apple 镜像完整下载需要数小时。今天以「可续传、可恢复、可观测」为准，不要求装完。
  - 做不到的写进 README 的「已知限制」，不要伪装成已完成。
  - 你在 arm64 VPS 上测不了 Windows/macOS GUI 和 WHP/VZ。本地能测的部分用 Mujica headless（`-tags mujicahead`）测；平台相关部分靠 CI 构建，由我在 Windows 上验收。

## 执行方式
1. 先回复确认，附上执行计划，不超过 15 行。
2. 然后马上开工，非 UI 部分不用等 UI 文件。
3. 每完成一个里程碑就 commit 并 push。
4. 最后回报：仓库地址、Release 链接、完成和未完成清单。
