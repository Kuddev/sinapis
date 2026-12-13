【Sinapis 底层设计基线 v1 · 越早越好，晚做代价大】
来源：temp-build 会话（Claude）。
执行规则：
- 下文出现的格式、命名和数值都是已经做出的决定，照此实现，不要自行替换。
- 如有实现层面的障碍，在 PR 中说明原因，并给出替代方案供裁决。

## 0. 原则
1. **API 优先**：界面能做的事，必须先是 daemon API 能做的事。UI、CLI、MCP/AI、插件、远程客户端共用同一套 API，任何一方都没有旁路。
2. **一切可快照**：每个设备模型都必须能保存和恢复状态。做不到的设备要显式声明，并提供协作式降级方案。
3. **数据格式带版本、写入是原子的、可以迁移**：用户数据会持续积累，迁移成本随时间上涨。
4. **数据面零拷贝、按需付费**：画面和输入只走一条总线；没有订阅者时，不做任何额外工作。
5. **控制面在 Go，数据面在 Rust/C**：两者只通过进程边界交互。Go 不通过 cgo 链接引擎，客体内存不进 Go 堆。

## 1. P0 基线（在 v0.2 之前落地；做晚了会牵动全局）

### F1 统一 API：sinapis.v1
- **协议与传输**：
  - 使用 protobuf + gRPC。
  - Windows 走命名管道 `\\.\pipe\sinapis-<用户SID>-<数据目录哈希>`，DACL 只授予当前用户；目录哈希取小写绝对路径的 SHA-256 前 128 位，隔离同一用户的不同资料库。
  - macOS/Linux 走 `<数据目录>/run/sinapis.sock`，权限 0600。
- **服务划分**：Vms、Tasks、Engines、Devices（AI/代理）、Events、Store、Settings。
- **客户端规则**：
  - UI 只能经由这套 API 操作；internal/app 禁止 import internal/engine、internal/store，用 lint 测试强制。
  - CLI 的 `--json` 输出与 API 消息一一对应。
  - MCP server 只是 API 的薄适配层。
- **鉴权**：
  - 每个客户端持有令牌，令牌带作用域：read、operate、install、files、shell、admin、ai。
  - 默认作用域：UI 拿 admin；MCP 默认拿 read + operate，提升作用域需要在 UI 里确认。
- **审计**：所有写操作记入 `audit/*.jsonl`，追加写入。每行包含上一行的 sha256，形成哈希链；单文件 50MB 轮转。
- **远程访问**：默认关闭。开启时走 TCP + TLS（自签证书，首次连接配对）+ 令牌，并为以后的手机端、网页端预留。
- **晚做的代价**：UI 直接调内部函数的路径一旦多起来，再加 AI、自动化、远程，就得把这些路径逐条重写。

### F2 统一事件总线
- **事件结构**：`Event{seq uint64（daemon 内单调递增）, time, vm_id, task_id, type, payload}`。
- **事件类型**：
  - vm.state
  - task.progress / task.step / task.log
  - engine.state
  - metrics.sample（1Hz）
  - device.ui.changed
  - device.notification
  - guest.log
  - audit
- **订阅**：`Events.Subscribe(since=seq, filter)`。断线重连时从游标续读，不丢、不重。
- **保留策略**：
  - 内存中保留 65,536 条环形缓冲。
  - task 和 audit 两类额外持久化到磁盘。
- **消费方**：UI 刷新、AI 的 observe、遥测、诊断包，全部只消费这一条总线。
- **晚做的代价**：每个功能各自轮询、各自造通知，后面就没法统一做 diff、回放和审计。

### F3 VM 包格式 v1（用户数据，必须从现在就稳定）
- **目录**：`<数据目录>/vms/<UUIDv7>/`，目录名用 UUID，显示名只存在元数据里，这样改名时不用移动目录。
  ```
  vm.toml        schema_version=1, id, name, engine, os{family,version,build}, model, resources{cpu,ram_mb,disk_gb}, created, updated
  disks/         qcow2 覆盖层；backing 指向 CAS 中的基础镜像（按 sha256）
  nvram/         固件变量
  snapshots/tree.json  快照树，节点字段：{id, parent, name, created, kind: disk|full, disk_overlay, mem_file?, thumb}
  thumbs/        最后一帧，webp，最长边 640
  apps.json      客体内应用清单（bundle id、版本、图标路径），供「App 直达」使用
  logs/
  .lock          操作系统级独占锁，防止两个引擎同时打开同一块盘
  ```
- **写入**：一律原子写，即先写临时文件，再 fsync，再 rename。
- **迁移**：`schema_version` 每升一级，就附一个迁移函数和对应的测试。启动时自动迁移，迁移前先备份 `vm.toml`。
- **晚做的代价**：用户 VM 到时候已经遍地都是，格式一改，就得为所有旧数据写兼容和迁移。

### F4 内容寻址仓库（CAS）
- **存储路径**：`<数据目录>/store/sha256/<前2位>/<完整哈希>`；未下载完的文件存为 `.part`，支持 Range 续传。
- **引用计数**：`store/refs/<vm-uuid>.json` 记录每台 VM 引用了哪些对象。删除 VM 后执行 GC，回收无人引用的对象。
- **下载源**：每个对象可以配多个镜像源，按测速结果排序，失败自动切换。
- **离线导入**：用户手里已有的 IPSW 或安装器，只要哈希匹配就直接复用。这只是可选功能，主流程不依赖它。
- **共享与克隆**：多台 VM 共享同一份基础镜像，克隆时走 CoW（写时复制）覆盖层，可以秒建。

### F5 配方引擎与配方 OTA
- **定位**：配方是数据，不是代码。配方格式为 `recipe.v1`。
- **配方源**：
  - 地址：`https://<CDN>/recipes/v1/index.json`，附 `.sig` 签名文件（ed25519）。
  - 应用内嵌一份配方快照，配方源不可用时用它兜底。
  - 配方更新不依赖发应用新版本。Apple 改了目录或补丁之后，要能在几小时内修复。这是维护速度上的护城河。
- **步骤类型**（每一步都必须幂等，并在完成后持久化检查点）：
  - download（CAS）
  - verify
  - extract
  - engine.run（在引擎内执行命令，并按正则解析进度）
  - guest.wait（等待客体健康）
  - user.action（图文指引 +「我已完成」按钮）
  - snapshot
- **兼容约束**：每个配方声明所需的宿主 OS/架构、引擎版本范围和最小资源；不满足约束的配方在 UI 中直接隐藏。

### F6 引擎契约
- **能力声明**：每个引擎用能力位集合声明自己支持什么：
  - 生命周期：start / stop / pause / resume
  - 快照与克隆：snapshot.disk、snapshot.full、clone
  - 画面：frames.shm、frames.gpu、console.embed
  - 输入：input.touch、input.keyboard、input.text
  - 其他：agent.vsock、gpu.accel、net.policy
- **UI 规则**：UI 只根据能力位决定显示什么，不允许写「如果是 vphone 引擎就……」这类分支。
- **进程模型**：每台 VM 一个引擎宿主进程（Rust/C 侧），对 daemon 暴露小型本地 RPC，内容为 QMP 加我们的扩展。双方先协商版本再通信。
- **崩溃处理**：引擎崩溃时，VM 状态切到 crashed；同时收集 minidump 和最后 2000 行日志，并发出 engine.state 事件。

### F7 画面总线与输入总线（UI、缩略图、AI、录屏、远程共用）
- **画面（共享内存）**：
  - 段名：`sinapis-frames-<vm>-<display>`。
  - 头部字段：magic、version、seq（原子递增）、width、height、stride、format=BGRA8、timestamp_ns，以及最多 16 个脏矩形。
  - 三缓冲。
  - 缩放规格：full、1/2、1/4，只在有订阅者时才生成。
  - 写入方是引擎（Rust），读取方是 daemon/UI（Go 用 mmap 读）。
  - 订阅时需声明 fps 和缩放比例；没有订阅者时引擎完全不做额外工作。
- **画面（GPU 共享纹理，P1）**：用于嵌入控制台和录屏。各平台句柄：Windows 为 D3D11 NT handle，macOS 为 IOSurface ID，Linux 为 dmabuf fd。
- **输入**：
  - 统一的 InputEvent 结构：
    - touch{id 0–9, phase, x, y 归一化到 0–1 的客体显示坐标, pressure}
    - key{USB HID usage page 与 code, 修饰键}
    - text{UTF-8 提交，用于输入法}
    - pointer / scroll / gamepad / sensor
  - 统一在宿主侧注入虚拟设备，人和 AI 用的是同一条路径。
  - 宿主侧处理时延小于 2ms。
- **晚做的代价**：嵌入控制台、缩略图、AI 截图、录屏、串流会各自接一遍画面，各自转换坐标，后面全部要返工。

### F8 客体代理协议：sinapis.agent.v1
- **传输**：protobuf，帧格式为 4 字节小端长度 + 消息体。
  - 首选 vsock 端口 6201。1339 已被 vphoned 占用，不要冲突。
  - 回退方案：virtio-serial；或经 NAT 网关的 TCP，需带令牌。
- **握手**：`{agent_version, os, capabilities[]}`。宿主可以自动更新代理。
- **能力**：
  - 健康检查、对时、关机
  - 剪贴板、文件
  - 应用：list / install / launch / terminate / uninstall
  - UI：ui.snapshot / ui.observe / ui.act
  - 通知、日志
  - 输入法文本提交
- **过渡期**：在我们自己的 iOS 代理就绪之前，宿主侧提供 vphoned 适配器，把它映射到同一套接口。
- **晚做的代价**：剪贴板、装应用、AI 各自开一条通道，之后要合并非常痛苦。

### F9 快照与分叉契约
- **设备要求**：每个设备都必须实现 save/load。做不到的设备（目前是 apple-gfx）必须在能力位里声明 `snapshot.full=false`，系统自动降级为两种方式之一：
  - 磁盘快照 + 关机；
  - 挂起保活。
- **客体内存后端**：一律使用可共享的内存对象（Linux 用 memfd，Windows 用节对象/文件映射，VZ 用其自带机制）。这是快速快照、CoW 分叉和 GPU 零拷贝的共同前提。
- **快照树与分叉**：快照树见 F3。分叉就是新建一个 VM 包，以父快照的覆盖层作为 backing，秒级完成。
- **apple-gfx**：先写设计文档，明确两点：保存哪些客体可见状态（寄存器、命令环）；恢复时如何通过重放资源创建命令，在宿主侧重建资源。
- **晚做的代价**：设备模型写完后再补状态保存，最难的就是显卡，眼下的阻断就是这个原因。

### F10 资源调度与多开
- **优先级**：daemon 统一调度三档：前台、后台、设备池。
  - Windows 用 Job Object 实现 CPU 限速、亲和性和 kill-on-close。
  - Linux 用 cgroups v2；macOS 用 QoS。
- **内存准入**：宿主可用内存小于「VM 内存 + 2GB」时拒绝启动，但用户可以强制启动。宿主内存压力超过 90% 并持续 10 秒时，自动挂起后台 VM。
- **WSL 引擎**：Doctor 要检查 `.wslconfig` 中 memory 和 processors 的设置（默认只给宿主内存的 50%），给出建议值，并提示修改后需要重启 WSL。绝不自动修改。
- **设备池 API**：`Pool.Lease(template, n)` / `Pool.Return(id)`，基于 CoW 克隆。人做多开、AI 做并行，都走这一个接口。

### F11 签名与更新
- **签名密钥**：ed25519 两级密钥。离线根密钥只用来签发布密钥；发布密钥签具体的清单。清单里写明 key_id；密钥轮换通过根密钥签名的密钥列表完成。
- **组件**：应用、引擎、配方、客体代理、固件。每个组件都有独立的签名清单和兼容范围，并区分 stable 和 preview 两个通道。
- **安装方式**：A/B 两个目录原子切换，可以回滚。引擎支持差分更新（zstd 的 patch-from）。
- **晚做的代价**：签名体系上线之后再补，等于给所有已分发的旧客户端留下一个无签名的更新入口。

### F12 安全基线
- **引擎进程**：
  - 不需要管理员权限。
  - Windows 上用受限令牌 + Job Object 启动；AppContainer 列为 P1。
  - WSL 发行版内部以 root 运行（DFU 需要），隔离边界就是 WSL 虚拟机本身。
- **凭据**：一律放在系统钥匙串里（Windows DPAPI、macOS Keychain、Linux libsecret），不写进明文配置。
- **插件**：使用 WASM，运行时用 wazero（纯 Go，无 cgo），按能力授权。插件可以扩展的范围：配方、设备模板、键位方案、AI 工具、主题。插件必须签名。

## 2. P1 基线
- **F13 语义 UI 模型 v1（AI 的地基，下游依赖它，schema 一旦定下就不能随意改）**
  - 节点：`Node{ref（稳定字符串）, role（约 30 种枚举）, name, value, description, bounds{客体像素 + 归一化}, states 位集, actions 位集, children}`
  - 快照：`Snapshot{seq, app, window, nodes, truncated, token_estimate}`
  - 增量：`Diff{from, to, added, removed, changed}`
  - 需写成规范的内容：ref 的稳定性规则、脱敏规则、面向 LLM 的文本渲染格式。
- **F14 可编程网络**：每台 VM 一个 gvisor-tap-vsock 实例，配一个策略对象：
  - `proxy: none | system | manual`
  - `forwards[]`
  - `isolation`（默认隔离）
  - `capture: off | pcap`
  - `mitm: off | on`（证书经代理一键装入客体）
  - `shaping{latency_ms, kbps}`
  
  以上全部可以通过 API 控制，AI 可以借此观察和模拟网络请求。
- **F15 遥测、兼容库与崩溃收集**：
  - 默认关闭，用户主动开启。
  - 上报事件：provision_result（配方/步骤/结果/耗时/宿主类别）、perf_sample（启动/解锁/App 启动/fps P50 与 P95）、crash{signature}。
  - 引擎侧用 crashpad 收集 minidump。
  - 收集到的数据为将来的公开兼容库做准备（类似 ProtonDB），这是网络效应上的护城河。
- **F16 远程与串流**：在 API 传输层预留远程通道；串流用宿主硬件编码器（H.264/HEVC/AV1）+ WebRTC，供手机和浏览器控制 PC 上的设备。

## 3. P2（启动自研转译时必须一起带上的底座）
- **C ABI**：带版本号，以 QEMU 加速器的形式接入。
- **精确异常元数据**：宿主 PC 能映射回客体指令边界和寄存器状态。
- **持久化翻译缓存**：带版本，键为（客体页哈希、CPU 配置哈希、引擎版本）。
- **可观测性**：输出 perf map / jitdump，并把统计计数接入 metrics 总线。
- **差分测试**：第一天就要有，对比 QEMU，用 risu 式随机指令，并与真机对照。
- **时间控制抽象**：暂停、恢复，以及确定性模式的开关，为以后 AI 评测所需的可复现环境留出接口。

## 4. 功能路线（用户爽点，全部建立在上述基线之上）
- **P0**
  - 挂起秒开。
  - App 直达：把 iOS 应用钉到 Windows 的开始菜单或任务栏，点一下就恢复设备，并以单应用窗口打开该 App。
  - 拖进来就装：支持 .ipa、.dmg、.pkg、.app。
  - 剪贴板和文件互通。
  - 中文输入法直通。
  - 设备时光机：快照树带缩略图，一键回到过去。
  - 多开：从模板 CoW 克隆，秒建。
  - 录屏和截图。
  - 性能 HUD：fps、CPU、转译统计。
- **P1**
  - iOS 游戏的键位映射和手柄支持。
  - 多开同步操作。
  - 位置、传感器、推送、深链模拟。
  - 内置抓包和改包。
  - 一键研究工具链：SSH、Frida、lldb。
  - macOS 融合窗口：把单个窗口映射到宿主。
  - 远程串流控制。
- **P2**
  - 公开兼容库。
  - 配方、模板、键位方案市场。
  - GitHub Actions 自托管 iOS 测试 runner。
  - Android、Windows、Linux 客体。

## 5. AI 功能路线
- **P0**
  - 设备协议 + MCP：语义树、增量 diff、批量动作、条件等待、flow、宿主侧注入、直接从 framebuffer 取帧并加 Set-of-Mark 标注。
  - Agent 时光机：checkpoint、rollback、fork。
  - 录制 → 回放 → 配方：把一次成功的轨迹固化下来，之后重放不再消耗 token。
  - 内置助手：用自然语言操作设备，并智能排障。助手调用的就是同一套协议，我们自己先用。
- **P1**
  - iOS 开发闭环：用 xtool 或 Xcode 构建 → 安装 → 运行 → 语义验证 → 日志回传，封装成一个 MCP 工具 `ios.build_run_verify`。
  - 设备池：并行运行 N 台。
  - 事件订阅：通知、日志、崩溃、网络请求。
  - AI 探索测试报告：包含崩溃、卡顿、UI 异常，并附复现轨迹和视频。
- **P2**
  - 由 AI 识别界面后生成键位方案。
  - 界面实时翻译覆盖层。
  - 安全研究助手：Frida 和抓包结果交给 AI 分析。
  - 多设备、多语言截图生成。
  - 无障碍审计。

## 6. App Store / FairPlay 立场（待用户最终拍板，在此之前按此执行）
- **技术上已可行**：社区的 vphone-apps 已经做到在 App Store 登录、移除 FairPlay、装进 vphone。但登录 App Store 需要先把设备标识补丁成有效值。
- **风险不同**：这和「在非 Apple 硬件上虚拟化」不是同一类风险。移除 FairPlay 属于绕过 DRM（反规避条款），伪造设备标识的风险更高。
- **核心规则**：
  - 核心产品不内置解密，也不内置标识伪造。
  - 官方市场不上架此类插件。
  - 支持用户自行导入 IPA，责任在用户，与 vphone 的做法一致。
- **对产品定位的影响**：消费级「随便装 App Store 应用」受此限制，竞品同样受限。早期主攻开发者、安全研究者和 AI Agent 这三类用户。

## 7. 验收
- **P0 基线**：
  - 每一项都要有设计文档（docs/arch/F*.md）和对应的接口测试。
  - API、包格式、事件总线、画面总线、代理协议，这五样必须在 v0.2 之前冻结 v1。
- **lint 检查**：
  1. app 层不得直接 import 引擎层或仓库层；
  2. 页面代码中不得出现色值或尺寸字面量；
  3. Go 侧不得出现链接引擎库的 cgo。
- **我的验收方式**：我会对照本文件逐项核查接口和数据格式。凡是没有带版本、没有原子写、没有能力位的实现，一律打回。
