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


---------- 第二部分 ----------

【来自 temp-build 会话（Claude）· Sinapis UI 规范 + Mujica 打磨清单】
UI 用 GitHub main 上的 Kuddev/mujica-ui，我审过的是 3c348b5。用户要的是：清爽、简约、动效丰富、性能极好。

## A. 现状结论
**Mujica 已有的能力，直接用，不要重写**
- 保留场景，静止时零帧
- 弹簧和多种缓动（gfx/motion.go）
- 阴影、模糊、Mica/Acrylic 背景（app/backdrop.go）
- 矢量图标基建（gfx/icon*.go）
- presence 进出场
- 识别系统的「减少动态」设置
- 虚拟化列表、命令面板、Toast、Drawer、Chart

**需要打磨的地方**
1. 动效只有一个全局 `Theme.Transition`（150ms EaseInOut），没有分级的动效 token，各组件节奏不统一。
2. `Metrics` 只有 FontSizeS/M/L 三档字号，缺字号阶梯、间距阶梯、圆角阶梯、阴影层级，也缺状态层透明度。
3. 颜色缺 Warning、Info、SuccessForeground，表面也只有 Card、CardElevated、Popover 三级。
4. 浅色主题的 Primary 是「柔和底 + 深色字」（#dce9f4 / #284f70）。在截图里，主按钮「保存」看起来像禁用状态，主操作不够醒目。
5. 边框是实色 #cbd3dd，偏重。深色主题是蓝灰 #242a33，显得过时。
6. 没有成套的命名图标。旧 showcase 的导航图标用的是 Unicode 字形（⚙ ⌁），观感粗糙。
7. docs/images/m3-native-showcase.png 还写着旧名「Gop UI」，需要更新。

## B. Token 规范（在 gfx.Theme 上做向后兼容的扩展，Lyt/Pura 必须照常编译、测试通过）

**颜色·浅色**

| 用途 | 色值 |
|---|---|
| Background | #F7F8F8 |
| Card | #FFFFFF |
| Sidebar | #F1F3F3 |
| Foreground | #1A1D1F |
| MutedForeground | #636B70 |
| Placeholder | #8C9499 |
| Border | 前景色 10% 透明度（发丝线） |
| Input 边框 | 前景色 16% |
| Primary（芥绿） | #087A60，文字 #FFFFFF（对比度 4.8:1） |
| Hover | #066B54 |
| Tonal 底 | #E3F2EE，文字 #075E4A |
| Ring | #087A60，2px，外扩 2px |
| Success | #1F9D55 |
| Warning | #C27C0E |
| Danger | #D93D3D |
| Info | #2F6FDB |

**颜色·深色（中性深灰，去掉蓝灰）**

| 用途 | 色值 |
|---|---|
| Background | #0F1112 |
| Card | #16191A |
| Elevated | #1D2122 |
| Sidebar | #131617 |
| Foreground | #E8EBEC |
| Muted | #9AA3A7 |
| Border | 前景色 8% |
| Input 边框 | 前景色 14% |
| Primary | #3DD6AC，文字 #052A21 |
| Tonal 底 | #12332B，文字 #7FE6C8 |
| Success | #3FBF77 |
| Warning | #E3A33B |
| Danger | #F06464 |
| Info | #6EA0FF |

深色模式少用阴影，用更亮的表面加 1px 内高光表达层级。

**按钮变体**
- Solid：主操作，每屏最多 1 个
- Tonal：现在的柔和样式改名为 Tonal
- Outline、Ghost、Danger
- 高度：默认 32，紧凑 28，大号 CTA 40

**状态层**：hover 5%、pressed 9%（取前景色），selected 12%（取 Primary）。用叠加层实现，不要为每个状态单独硬编码颜色。

**字号**（逻辑像素，字号/行高）

| 级别 | 规格 |
|---|---|
| Caption | 12/16 |
| Label | 13/18，Medium |
| Body | 14/22 |
| BodyL | 16/24 |
| Title | 18/26，Semibold |
| Headline | 22/30，Semibold |
| Display | 28/36，Semibold，字距 -0.2 |

- 统计数字用等宽数字。
- 字体用系统字体，不打包 CJK 字体，以控制体积：
  - Windows：Segoe UI Variable + Microsoft YaHei UI
  - macOS：SF + PingFang SC
  - Linux：Noto Sans + Noto Sans CJK SC

**间距**：4 / 8 / 12 / 16 / 20 / 24 / 32 / 40 / 48 / 64

**圆角**：6（徽标）、8（控件）、12（卡片）、16（对话框/面板）、999（胶囊）

**阴影层级**

| 层级 | 场景 | 规格 |
|---|---|---|
| e1 | 卡片悬停 | 0 1 2 / 6% + 0 2 8 / 4% |
| e2 | 菜单、弹出层 | 0 4 16 / 10% |
| e3 | 对话框 | 0 12 40 / 18% |

**动效 token**（新增 `Theme.Motion`。保留 `Transition` 作为 Normal 的别名，兼容旧代码）

| Token | 参数 | 用于 |
|---|---|---|
| Fast | 120ms EaseOut | 悬停、按下、焦点 |
| Normal | 180ms Emphasized 减速 | 页面、标签切换、弹出层 |
| Slow | 260ms Emphasized | 对话框、面板、共享元素 |
| SpringSnappy | 刚度 420，阻尼 34 | 选中指示条、开关、拖拽释放 |
| SpringGentle | 刚度 220，阻尼 26 | 卡片抬升、Toast |
| Stagger | 24ms/项，最多 8 项 | 列表依次入场 |

开启「减少动态」时，只保留 120ms 透明度渐变，不做位移和缩放，不做 shimmer（骨架屏静态显示），不做呼吸灯。

## C. Mujica 改动清单
提交到 mujica-ui 的 sinapis-polish 分支，Sinapis 用 go get 固定到对应提交。

**P0（今天完成）**
1. 落地 B 节的全部 token。现有组件全部改为读取 token，不再写死数值。LightTheme 和 DarkTheme 换成新配色，同时保留旧配色，名为 ClassicLight/ClassicDark，供 Lyt/Pura 按需切换。
2. 按钮拆成 Solid 和 Tonal 两种变体，修正主操作不醒目的问题。
3. 边框统一改成带透明度的发丝线，按物理像素对齐，保证 HiDPI 下清晰。
4. 内置图标：
   - 引入 lucide 子集（ISC 许可，在 THIRD_PARTY_NOTICES 中注明），约 60 个；
   - 编译期把 SVG 转成 gfx path 表；
   - 统一 1.5px 描边，尺寸为 16/20/24；
   - 禁止再用 Unicode 字形充当图标。
5. 动效基元：
   - 对保留节点的 opacity、transform、color 做隐式动画；
   - 补齐 Stagger 辅助、数字滚动（number ticker）、骨架 shimmer、进度条弹簧追值；
   - 已有能力（presence、spring）直接复用。
6. 性能守则（写进 docs/mujica-ui.md 并配测试）：
   - 动画只改合成属性，不触发重排，也不触发文本重新排版；
   - 动画结束立即停帧；
   - 窗口隐藏或被遮挡时停帧；
   - 动画期间每帧 CPU 不超过 2ms，按 120Hz 计；
   - paint 热路径零分配。
7. 更新 showcase 截图，去掉「Gop」旧名。

**P1（v0.2）**
- 共享元素过渡：卡片展开成详情页的头图
- FLIP 布局动画：网格重排
- 手势速度交接
- 主题切换时整窗交叉淡化
- 120Hz 实测

## D. Sinapis 信息架构

```
┌ 侧栏 240（可折叠成 64 图标栏）┐ ┌ 标题栏集成工具条：⌕ 搜索/命令(Ctrl+K)        [＋ 新建] ┐
│ ◇ 资料库                      │ │ 资料库                            [全部 iOS macOS ▾] ▦ ☰ │
│   iOS · macOS · 导入的        │ │ ┌──────────┐ ┌──────────┐ ┌──────────┐                   │
│ ↧ 置备任务  (2)               │ │ │ 缩略图    │ │ 缩略图    │ │ 系统插画  │  卡片 4:3，圆角12 │
│ ⚙ 引擎与运行时                │ │ │ iPhone 17│ │ macOS 26 │ │ iOS 27   │  悬停浮出：         │
│ ✦ AI 接口（v0.2，灰显）       │ │ │ ●运行中   │ │ ○已停止   │ │ ◐置备 42%│  启动/控制台/⋯     │
│ ⚙ 设置                        │ │ └──────────┘ └──────────┘ └──────────┘                   │
│ ─────                         │ │ 空状态：插画 + 三张系统瓷片 + 「创建第一台设备」           │
│ ● 环境良好（Doctor）          │ └──────────────────────────────────────────────────────────┘
```

**新建向导**（大号面板，四步，顶部有步骤点）
1. 选择系统：瓷片依次为 iPhone、Mac、Android（即将推出）、导入 Windows/Linux（即将推出）。
   - 每张瓷片标注本机可用的方式，例如 Windows 上「iOS · WSL2 · 实验性 · 较慢」。
2. 版本与机型：列表从官方目录实时获取，带大小和「推荐」徽标。
3. 资源：CPU、内存、磁盘滑块，默认值按本机情况计算，超限时给出警告。
4. 确认：
   - 显示下载量、所需磁盘、预计时长、存储位置；
   - Apple 许可提示必须勾选；
   - 按钮「开始置备」。

**置备进度**（时间线）
- 每个步骤显示状态：等待 / 进行中 / 完成 / 失败 / 跳过。
- 当前步骤展开，显示进度条、速度、ETA 和字节数。
- 支持暂停、继续、取消。
- 失败时就地显示原因，提供「从此步重试」。
- 右侧日志抽屉：
  - 虚拟化的等宽列表；
  - 自动跟随最新日志，用户上滚时出现「回到最新」胶囊。
- 完成时弹出 Toast 并发系统通知。

**VM 详情**
- 头部：设备图、名称、状态和一个主操作（启动或打开控制台）。
- 标签页：概览（CPU/内存/磁盘/网络迷你曲线、IP、运行时长）、硬件、存储、网络、快照（v0.2）、高级（引擎、加速器、日志路径）。

**其他页面**
- 引擎与运行时：
  - 已装运行时，含版本、大小、更新按钮；
  - WHP/WSL2/VZ 状态；
  - Doctor 结果和修复指引。
- 设置：
  - 外观：浅色 / 深色 / 跟随系统
  - 语言
  - 存储与缓存：占用、清理
  - 网络：代理、镜像源
  - 更新、隐私、关于（列出 NOTICE）
- 首次启动三步：欢迎 → 环境检测 → 选择数据目录。

**v0.1 画面**：用引擎自带窗口。打开控制台后，详情页显示「控制台已在独立窗口打开」，并附快捷键提示。

## E. 具体动效（全部使用 token）
1. **启动**：内容透明度 0→1，同时上移 6px，220ms 减速；侧栏和主区错开 40ms。
2. **侧栏选中条**：用 SpringSnappy 在项与项之间滑动，同时过渡位置和高度。
3. **页面切换**：旧页 90ms 淡出；新页淡入并上移 6px，用 Normal。
4. **设备卡片**
   - 悬停：抬升 2px，加 e1 阴影，缩略图放大到 1.02，用 Fast。
   - 按下：缩到 0.985，用 SpringSnappy。
   - 运行中：状态点呼吸光晕，周期 2.4s；窗口不可见时暂停。
5. **新建向导**
   - 瓷片依次入场（Stagger）；选中环用 SpringSnappy。
   - 步骤切换：横向滑动 16px 并淡入淡出，用 Normal。
   - 「开始置备」：今天先直接淡入置备页；P1 改成按钮形变为进度条。
6. **置备时间线**
   - 步骤完成：对勾描边动画 240ms，所在行底色短暂高亮。
   - 进度条用弹簧追值；速度和 ETA 用数字滚动（100ms 插值）。
   - 进度未知时用 shimmer，周期 1.2s。
7. **日志抽屉**：从右侧滑入，用 SpringGentle；新行淡入 120ms。
8. **Toast**：在右下角以 SpringGentle 弹入；4s 后淡出并下沉 8px；鼠标悬停时暂停计时。
9. **对话框**：遮罩 180ms 淡入；面板从 0.97 缩放到 1 并淡入，用 Slow；关闭时反向播放，140ms。
10. **Doctor**：检查项逐个出现；结果图标从 spinner 形变为 ✓ 或 !。
11. **首次启动品牌动画**：一粒芥子扩散成同心圆，再环绕出系统图标。时长不超过 1.2s，只播放一次，可以跳过。

## F. 文案与可用性
- 中文简洁，按钮以动词开头，例如「开始置备」「打开控制台」。
- 状态统一用：运行中 / 已停止 / 置备中 / 需要处理。
- 未完成的任务绝不显示「成功」。错误信息必须带下一步操作。
- 所有控件都要有可读名称，支持键盘导航。焦点环始终可见。对比度达到 AA。

## G. 交付与验收
- **交付物**：每个页面的截图，浅色和深色各一套，尺寸分别为 1280×800 和 960×700。用 headless 或 CI 生成，放进 docs/screenshots/。
- **验收标准**（我在 Win11 上实测）：
  - 冷启动到首帧不超过 200ms，到可交互不超过 1s；
  - 空闲内存不超过 80MB；
  - 静止时零帧、零 CPU；
  - 动画期间不掉帧；
  - 1000 张设备卡片滚动流畅；
  - 缩略图刷新不超过 1fps，窗口隐藏时暂停。
- **mujica 改动的硬性要求**：附上 Lyt 和 Pura 的编译与测试结果，证明没有破坏它们。
