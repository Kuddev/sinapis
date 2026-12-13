# 当前核心实施记录

2026-12-07：在 `fix/windows-guest-preparation-20261206` 补齐续装与首启中断的恢复路径。
验收脚本支持直接续跑已绑定任务；完整上传暂存经哈希复核后复用；SSH 未响应时可以取消；
JSON CLI 和安装过程保留进度。ramdisk 正常退出后独立保存检查点，根快照/NVRAM 中断
从离线阶段继续。新增 `ios unlock`，IPA 验收先取得明确解锁响应。
实现提交 `dfd482f`、`12359d5`、`bd239d2`、`7de7b06`、`aa9fa95`、`002fcfa`。
验证证据见 [12 月 7 日记录](validation.md#2026-12-07续装中断恢复与应用验收衔接)，
下一步在原 Windows 保存现场执行 [续装与应用验收](windows-acceptance-20261207.md)。

2026-12-06 晚间，准备明日 Windows 验收：
`a2b64f7` 接入 SFTP 16 请求并行读回；5 ms 延迟模型中 2 MiB 读取由约 344–352 ms
降至约 31 ms。`5eb3189` 用 SFTP 设置所有者和权限，减少基础清单 6436 次客体进程启动。
`3b50246` 接通 daemon 的安装输入绑定，复核恢复回执、备份原输入并固定清单摘要；
已完成恢复保持原样，重试进入安装步骤。`0607cbc` 提供续装/IPA 验收脚本，
`8e80929` / `a54a0aa` / `db19132` 修复实际打包和样例构建缺口，加入帧采集器及验收文档。
Linux 整仓 test/vet/race 与 Windows 整仓交叉编译通过；Windows 原生执行和真实客体验收
留待用户的保存现场。步骤见 [12 月 7 日验收说明](windows-acceptance-20261207.md)。该轮结束时提交尚未 push。

2026-12-06 服务器接续：已拉取统一交接 `9134d50`，本地分支
`fix/windows-guest-preparation-20261206` 新增 `555c69a` / `8eec066`，修正安装准入并提供
`ios prepare-guest` 正式入口，接通四项组件处理、原件哈希记录及最终清单生成。
三个相关包 test/race/vet、Windows GUI/CLI 及测试程序交叉编译通过；运行使用自制 fixture。
交接中的固件与 Windows 图形引擎 CI 已确认成功。真实 Windows 现场仍在原机器，
下一步按交接处理真实原件并续跑安装。新提交尚未 push。

2026-12-06 关机接续：系统恢复已完成，客体组件待安装。用户选择保存现场并推送，开机后继续。
Mujica `22fcf4b` 已推送，Sinapis 正式 vendor、稳定交互及 UI 架构已更新，与安装代码合并后
全仓 Go 测试和 Windows GUI 构建通过。现有 Apple-PV 桥接已在本机明确选择 RTX 5060；
真实 iOS 首帧仍未验收。GEXIT 按需诊断补丁已推送，新引擎 CI 最终结果见上方服务器接续记录。
最新状态和操作顺序见 [统一接续记录](handoff-20261206-native-ios.md)；以下为按时间保留的历史证据。

2026-12-04 最新裁决：原生 Windows/Linux、独立引擎进程和固定版本产物；首发 iOS，性能为基线。
08 的旧 WSL 首发安排已由用户裁决覆盖。当前 UI 优先 07 §4 设备视图、§6.1 环境检测和未完成入口隐藏。

2026-12-06 Windows 恢复崩溃续验：真实任务在取得 SHSH 票据后停于阶段 1 的 30%。
本机 GDB 确认 `dfu_client_free → finalize_progress → RtlEnterCriticalSection`，
首次传输注册之前的清理访问了未初始化的 `prog_mutex`；上游
[idevicerestore #798](https://github.com/libimobiledevice/idevicerestore/issues/798)
记录了相同的锁生命周期问题。`0e58eff` 使清理、更新和分配进度编号三个入口共享
`thread_once` 初始化，并在已有原生组件检查中覆盖各入口的首次调用。
Windows [原生构建](https://github.com/Kuddev/sinapis/actions/runs/47636156853) 的
12 项 VUSB、8 项恢复入口、15 项组件/进度、3 项下载失败检查全部通过；
本机组件安装及恢复传输测试通过。固定产物 8,210,722 字节，SHA-256 为
`0927992885ece5f6801a5b421ae4250f57a7e3476991425d1eaaf78930ebf0b5`。
原任务已换用该工具，并更新至包含 USB 重连修复的 Windows 启动器；真实恢复越过
30% 崩溃点，串口确认 `Loaded iBSS`、`Loaded iBEC`。完整 RestoreOS 恢复继续验证，
尚无本轮 Windows 首屏或 IPA 成功结果。

同轮 ASR 续验：RestoreOS 已完成分区和格式化，首次系统镜像校验失败。
GDB 在 `asr_send_validation_packet_info` 确认声明长度为 0，实际文件为
8,187,281,408 字节；生成的 Windows 二进制调用 `fstat64i32`，且忽略失败。
`333c67d` 启用 64 位文件长度、检查 stat 错误，并以 `_fseeki64/_ftelli64`
保持 FILE 缓冲和逻辑偏移一致。Windows [构建 47639145766](https://github.com/Kuddev/sinapis/actions/runs/47639145766)
共 39 项原生检查通过，包含 5 GiB 稀疏文件长度及跨 4 GiB 的定位读取；新工具已安装，
当前任务从恢复步骤继续实测。APFS helper 的低映像基址链接修复 `2e17201` 单独构建中。

2026-12-06 Windows 下载续验：并发上限改为 16，使用有界滑动窗口持续分配分块，
保留中断分块的已接收前缀并校验后续传。总速度按全部连接整秒新增字节计算；
修复下载数字双层叠字、进度弹簧超调、摘要扫描回退和窗口激活刷新旧任务进度。
Windows 五包 test/vet 通过；16 路并发、慢块期间补充请求、块内中断续传、
实时快照与数字中间帧回归通过。Apple 实际断点为 7,784,628,224 字节，
部署后的续传吞吐量和完整镜像校验继续实测。

2026-12-06 后续：首次启动路径匹配、Windows USB 重连通知与显示会话取消已修复；
APFS Go 调用层完成，Linux 原生镜像 7 项检查通过。Windows APFS 工具继续验证，
自动 SSH 恢复盘/CFW 准备尚未接入。三平台原生全量测试通过，Windows 包内 doctor
冒烟失败仍待排查。[提交与验证结果](validation.md#2026-12-06-windows-准备链路续作)。

2026-12-06 Windows 本机续验：按用户要求取消客体磁盘的 64 GiB 硬下限，支持
1–2048 GiB 自定义整数容量，保留宿主准备空间的独立检查。Windows amd64 上
`provision/iosbuild/nativeios/cli/hostapp/app` 六包测试通过：界面接受 16/32 GiB，
32 GiB 经创建请求传入后端，任务持久化保留容量，实际稀疏文件逻辑长度为 32 GiB。
这些结果验证容量传递和本机协议；真实 iOS 恢复、首帧和 IPA 运行继续执行。

2026-12-06 续验：Linux 已显示真实 iOS 26.6.2、安装并运行 Hello，GUI 三次点击确认，
应用列表/前台/截图/日志/崩溃列表调试通过。Settings 持续滑动在 2 vCPU 下实测为
10.0 和 21.7 FPS，首次变化约 512 和 318 ms；4 vCPU 对照为 14.7 和 18.4 FPS，
首次变化约 469 和 227 ms。TCG 转译占用高，增加核心没有稳定改善，120 FPS 尚未通过。
`3d8d37b` 修复首触初始化期限，`84a9970` 修复真实安装回复的小写注册类型，
`028f31a` 修复 Linux 拖放吞掉窗口唤醒；部署后 GUI 拖入安装/启动、重启后首触和三次计数均通过。
客体文本输入、停止应用、重新启动并确认新 PID/计数重置通过；Sinapis 全量 test/vet 通过。
`21eb51b` 修复服务层截短显式应用启动期限，31 秒 HTTP 回归与短期限取消检查通过。
恢复 2 vCPU 重启后，锁屏期间启动超时；进入主屏后 Hello 启动用时 12.818 秒，前台确认通过。
原生设备视图的宿主物理键盘透传仍未启用。
Windows 已有原生 GUI/CLI 和引擎测试包，实机由用户验收；完整 Windows 固件置备仍待闭环。
详见[实际滑动、IPA 与调试](validation.md#2026-12-06-实际滑动ipa-与调试)。

2026-12-06 02:38（北京时间），原生 Linux 已取得并查看真实 iOS 26.6.2 的 Apple
启动画面与锁屏；首次数据迁移和设置完成均有客体响应。`51c6ea1` 将匿名共享 RAM
按 2 MiB 对齐，GPU 任务开始实际运行。10 秒共享帧采样为 79.49 次发布/秒；动态应用
帧率、输入、IPA 拖入安装及前台调试继续验收。`674364d` 的 1 倍缩放已在客体设备树
核实，锁屏仍使用旧 MobileGestalt 缓存的 3 倍尺寸，现已保留缓存并正常重启以刷新。
详细范围见[真实首帧验证](validation.md#2026-12-06-原生-linux-真实首帧与迁移完成)。

2026-12-05 夜间，C7/C8：新增原生 UIKit `Sinapis Hello` IPA 和应用列表、前台查询、
停止、日志、崩溃报告、截图 CLI。安装前核对客体实际 iOS 版本；相对 IPA 路径由客户端
解析后发送给 daemon。相关协议与工作流 race 检查通过，Linux/Windows amd64 CLI、
Linux 桌面构建通过；Instabox 上不同工作目录的 CLI/daemon 已成功检查真实样例 IPA。
真实客体安装、拖拽、前台画面和帧率仍待系统组件安装及正常首启后验收。
提交与实测范围见[安装和调试验证](validation.md#2026-12-05-ipa-安装预检与基础调试)。

2026-12-05 续接：TSS 拒绝截断传输和 HTTP 错误中的成功标记，依赖缓存随覆盖源码变化
重编译。Linux arm64 与 x64 各五项实际二进制检查通过。真实恢复已取得 SHSH 票据并进入
iBSS 恢复模式。诊断确认适配层多余的 `SET_INTERFACE(0,0)` 被 iBSS 拒绝，导致宿主
不发布重连事件；现已按上游语义修正默认接口认领。Linux arm64/x64 各 11 项 VUSB
和 8 项恢复入口检查通过，真实恢复继续重试，尚未取得真实 iOS 首帧。
后续实测发现相邻 remove/add 回调会覆盖恢复线程等待的断开状态；模式切换现先报告
移除，下次探测再次确认后报告加入。两台 Linux 主机的 12 项 VUSB 检查通过。
真实启动已到 iBEC；iBSS/iBEC 使用同一产品号，Go 传输层现将控制器 reset 保留到下一次
恢复连接，使事件线程能识别这类重连。iosbuild/nativeios/daemon 三包 race 通过。
恢复 C 传输启用 TCP_NODELAY，避免同步 USB 请求的短帧头与负载触发 Nagle/延迟 ACK
等待；Linux arm64/x64 的 12 项 VUSB 检查通过。
RestoreOS 已启动；其 USB 控制器因默认 alternate 的 SET_INTERFACE 请求 panic。
mux 配置现只发送 SET_CONFIGURATION 并使用描述符中的默认端点；新增回归修复前失败，
修复后 iosbuild/nativeios 两包 race 通过。SSH ramdisk 已在隔离 APFS 环境生成。
第八次实测发现握手重试重复设置已激活的 USB 配置，仍会触发控制器 panic；现先查询
当前配置并复用，查询失败立即返回。五种配置状态回归及 iosbuild/nativeios race 通过。
USB mux 握手改为双向并行收发，消除客体先回复再确认写入时的等待；失败会取消并回收
另一个方向。回归在旧实现上超时，修复后的 iosbuild/nativeios race 通过。
第九次真实诊断定位设备登记失败：RestoreOS 序列号尾部含 UTF-16 NUL 填充。解析现
去除尾部填充，带真实格式的模式切换、设备发布与端口连接回归及两包 race 通过。

2026-12-05 用户要求两位 Astra 并行、先处理耗时核心，以一天内取得真实 iOS 首帧和
拖入 IPA 后安装、启动、前台确认为推进目标。当前分支负责固件/图形；`mydev vm3` 的
`sinapis/native-boot-vm3` 负责恢复、客体组件安装与启动。界面收尾在启动链路之后。
固件 `b7e0860` 的 123 项实际二进制组件检查通过；恢复入口已合入 `6ad88ed`，九个相关
Go 包测试通过。[本轮验证与剩余首帧门槛](validation.md#2026-12-05-原生固件组件与恢复入口续接)。

2026-12-05 vm3 续作：增加已准备 SSH 恢复树与 CFW 文件集的安装路径，使用客体 SSH/SFTP
上传、读回校验和原子替换；停机后处理 APFS 根快照/NVRAM，再由 daemon 正常启动。
guest-ready、迁移完成、设置完成和解锁分别依赖客体响应。相关六包 race、Windows CLI
交叉编译通过。Windows 组件 helper 仍仅支持组件命令；真实安装还需要匹配版本的 SSH
恢复树与完整已处理 CFW 文件集，真实客体首帧尚未取得。

2026-12-05 vm3：复用原生固件/恢复传输与持久化任务，`vm provision` 的恢复步骤已接入
daemon 持有的 headless 引擎，核对 DFU ECID 后执行原生恢复工具。取消/失败终止该会话；
成功要求工具正常退出、QMP 关闭引擎并保存恢复凭据。Linux aarch64 宿主进程与合成协议
测试、竞争检测通过，Windows amd64 CLI 交叉编译通过。真实恢复、SSH ramdisk 安装和
iOS 首帧仍待对应固件与目标宿主验证。

2026-12-05：桌面使用的 `apiv1.Client` 已接入 `DisplayBackend`，通过本机双向 gRPC
流接收原生共享内存描述符并发送输入。此次集成 vm3 的精确序号读取、帧租约和会话实现；
关闭视图后已交付帧仍保持有效，直到客户端归还。协议、权限和后端接入见
[display-rpc.md](arch/display-rpc.md)。apiv1、framebus、uiapi、hostapp 定向测试通过，
apiv1 和 framebus 全量 race 通过；
测试使用真实本机 gRPC、共享映射与合成像素，iOS 客体画面验收继续进行。

- `be872fb`：环境报告时间/耗时/适用引擎/修复说明接口，新增明确的多指能力名。uiapi/apiv1/service/runtimeui 测试通过；RPC字段由vm2接入。
- 输入映射按单指、多指、键盘实际 capability 分别启用，撤销能力时释放按键/触点。`iPhone17,3` 显示为 iPhone 16，固件请求仍保留 ProductType。app/design/uiapi测试通过。
- 环境抽屉代码接入报告保留、原生引擎过滤、时间/耗时、原地重检、修复步骤和命令复制；Blocking失败阻止创建。app/design/uiapi回归及环境/能力专项race通过，16张环境fixture截图可导出；真实检测由vm2接入元数据后实测。
- 2026-12-05，`b766c36`：Windows QEMU 已接入固定 Apple-PV DLL，原生设备初始化、共享节内存、共享帧 publisher、vsock 及移除构建 PATH 后的便携运行通过。Windows/Linux 引擎与三平台启动器 CI 全部成功，下载产物的哈希、报告与源码已核验；[完整记录及产物哈希](validation.md#2026-12-05-windows-apple-pv-引擎集成)。Windows 运行时仍记录 `graphics=false`、`ios_boot_verified=false`，下一步是原生固件置备/恢复与真实客体验证。
- C1–C8 与 G1–G7 仍待真实 Windows/Linux 客体验证；以下旧核对保留历史时间和证据范围。

---

# 三份计划完成度核对
三份计划尚未全部完成：现已具备可打包的原生启动器、UI主流程、运行时下载缓存、已有iOS VM管理和IPA安装代码。
核心缺口是从零置备iOS/macOS、Reims/VZ引擎闭环、完整VM保存状态，以及目标宿主的真实客体和性能验收。
下一步先在Win11用已有VM验收安装包与IPA链路，再按新计划补齐自动置备和剩余能力。
核对：2026-12-04，发布包代码 `814e2bb`（UI `17a0459`），Mujica `412bbbb`。`00-send-to-astra.md` 完整包含 `01-plan.md` 与 `02-ui.md`，重复要求仅计一次；原文保持不变。下表“已完成”指该行所列实现和证据范围，“待实机验证”指代码已有但目标运行结果尚缺。

| 来源/计划项 | 状态 | 当前证据与欠缺 |
| --- | --- | --- |
| 01§0 仓库/命名/Apache-2.0/NOTICE | 已完成 | Kuddev/sinapis联网核实PRIVATE；module/程序名统一；上游来源和许可齐备 |
| 01§1 Go+原生Mujica、不带系统镜像 | 已完成 | 无Wails/WebView；启动器/helper与源码vendor，不捆绑guest镜像 |
| 01§3 GUI/daemon/CLI、每VM进程、IPC | 已完成 | app→uiapi→service/runtimeui→control/daemon/engine/store/guest；有界事件/进度合并、独占锁、关窗VM继续；合成进程与IPC测试通过 |
| 01§3 全引擎统一能力接口 | 部分完成 | 已有vphone启动/关机/日志与capability；Install/Create/Snapshot/Console/Agent未全部实现 |
| 01§4 Windows macOS/Reims | 部分完成 | 固定运行时下载/校验；Apple安装器、建VM、启动未接，未达到“安装器开始运行” |
| 01§4 Windows iOS/WSL2 | 部分完成 | helper/WSL CLI、CID与loopback端点、已有VM登记/启动/关机已接；发行版依赖自动安装、从零固件置备未接 |
| 01§4 Linux x64 iOS/Reims | 部分完成 | vphone已有VM适配代码完成；Reims/KVM macOS生命周期未接；真实guest未测 |
| 01§4 Mac ARM iOS/VZ | 部分完成 | vphone-cli外部launch/stop与研究模式指引；VZ macOS置备/启动未接，Mac实机未测 |
| 01§1 Linux ARM宿主 | 部分完成 | 启动器可构建；当前ARM64 VPS不支持iOS目录/置备，不能等同Apple Silicon专用KVM |
| 01§3 官方目录/配方/DAG | 部分完成 | iOS固定上游兼容清单+Apple HEAD、运行时TOML有版本/大小/哈希；元数据缺哈希明确标记；下载→补丁→恢复→首启DAG未接 |
| 01§7 下载续传/代理/镜像/缓存 | 已完成 | SHA-256原子提交、Range/If-Range/区间验证、HTTP(S)/SOCKS5、镜像回退、锁与清理；真实上游包续传通过 |
| 01§3/7 可恢复任务 | 部分完成 | 下载取消保留part、resume/retry可用；独立pause和持久化DAG检查点未完成，Task仍进程内map |
| 01§4 Doctor | 部分完成 | 内存/主目录分区磁盘、WHP、KVM、WSL命令、Linux ICD、Mac hypervisor与指引；WSL2版本/完整GPU特性/研究权限验证未齐 |
| 01§4 CLI | 部分完成 | doctor/runtime fetch/recipe list/vm list/start/stop/log、IPA操作已接；vm create目前登记已有bundle，不创建固件 |
| 01§7 日志/诊断/引导/i18n | 已完成 | 有界日志、脱敏ZIP、欢迎→检测→目录、中文英文、设置保存与草稿保护 |
| 01§2/4 IPA与vsock | 待实机验证 | XML/binary检查、流式上传、install/launch/前台确认、回环桥接代码与模拟协议测试通过；真实IPA运行无本机VM证据 |
| 01§3 首启内存快照/秒开 | 未完成 | 固定QEMU的apple-gfx阻止迁移，详见下方；磁盘快照不能替代完整状态 |
| 02 B/C 主题/token/按钮/图标 | 已完成 | 指定芥绿/Classic、字号/间距/圆角/阴影/状态层/Motion、Solid/Tonal、75图形+4名称、静态路径和许可 |
| 02 B/C 全组件token化/字体/数字/showcase | 部分完成 | 主要按钮/浮层/开关已迁移；全旧组件、指定字体链实测、tabular数字/Display tracking、旧Gop展示图未齐 |
| 02 C 保留动画/性能基元 | 部分完成 | opacity/color/VisualTransform、Stagger helper、弹簧追值和数字过渡，布局/文字排版输入保留；通用骨架shimmer仍未提供 |
| 02 D 资料库/导航/命令 | 已完成 | 240/64侧栏、Ctrl+K、任务数、AI灰显、筛选/网格/列表、4:3卡片、空状态、1000设备首帧虚拟化 |
| 02 D 卡片缩略图/悬停菜单 | 部分完成 | 系统图标和查看/启动按钮；真实guest缩略图、仅hover出现操作、更多菜单未接 |
| 02 D 四步向导 | 部分完成 | iOS目录/大小/推荐、资源、确认/许可UI齐备；macOS目录与自动置备未接，开始置备禁用；资源默认仍为固定值 |
| 02 D 时间线/日志 | 部分完成 | 实际下载校验、字节/速率/ETA、取消/继续/重试、虚拟日志/跟随已接；完整固件步骤、pause未接；系统通知已调用，宿主投递待验收 |
| 02 D 详情/运行时/设置 | 部分完成 | 六标签页、IPA面板、配置/缓存/代理/声明齐备；真实资源采样、快照、console重聚焦、运行时自动安装/更新源未接 |
| 02 E 启动/侧栏/页面 | 部分完成 | 220ms+6px、40ms错峰、Snappy选中条、90ms旧页/180ms新页已接；旧新页可重叠，未严格串行 |
| 02 E 卡片 | 部分完成 | hover -2px/e1/icon1.02、press.985；press共用Fast非独立Snappy；2.4s运行点呼吸未接 |
| 02 E 向导 | 部分完成 | 24ms瓷片入场、180ms/16px步骤进入、选中环；选环弹簧和旧步骤退出未接 |
| 02 E 时间线 | 部分完成 | 240ms对勾、Snappy进度、100ms数字、1.2s未知进度已接；完成整行短暂高亮未接 |
| 02 E Drawer/Toast/Modal | 部分完成 | Gentle Drawer/Toast、4s暂停计时/退出8px、180ms遮罩/.97面板/140ms退出已接；日志新行120ms未接 |
| 02 E Doctor/品牌/减少动态 | 部分完成 | 品牌1.1s一次播放，可直接下一步；entrance减少动态120ms纯透明；Doctor逐项/形变、独立跳过、全浮层统一120ms仍缺 |
| 02 F 可访问性/文案 | 部分完成 | 64组合bounds/主控件Tab、modal焦点/Escape恢复通过；主色对比检查；全错误文案及全状态AA尚未系统验收 |
| 02 G 截图 | 已完成 | 12场景×2主题×2尺寸共48张原生离屏fixture截图，非guest运行证明 |
| 01/02 工程验证 | 已完成 | Sinapis全量test/vet、目标race、UI四尺寸主题分组race通过；Lyt/Pura测试构建通过；Mujica11个全量失败在原始基线复现 |
| 01/02 本机绘制性能 | 已完成 | Linux arm64：1000设备0.533ms/op、时间线0.240ms/op，均0B/op、0allocs/op |
| 01/02 ≤40MB/三平台CI/发布 | 部分完成 | Windows包8,867,505字节、SHA-256/BUILD核验通过；代码已push sinapis/ui-spec，私有v0.1.0-preview已上传；三平台原生CI正在运行 |
| 02 G 原生首帧200ms/交互1s/80MB/零帧/120Hz | 待实机验证 | headless停帧通过；尚无Win11/Mac原生启动、内存、GPU、遮挡和帧率测量 |
| 02 G 缩略图≤1fps/隐藏暂停 | 未完成 | 尚无缩略图采集任务 |
| 01§6 AI定义文档 | 已完成 | ai-api定义ref/epoch/cursor/diff/flow/预算/授权/接管；MCP服务、语义树与动作执行属于后续，当前未实现 |
| 01§7 其他宿客与运维能力 | 未完成 | 快照克隆、剪贴板拖放/共享目录、VM网络配置、音频多屏/IME透传、触控传感器摄像头、配额电池、签名更新、插件市场；崩溃上传保持关闭 |
| 01§7 分发与许可说明 | 部分完成 | 不带guest镜像/不提供IPA解密、外部GPL进程和来源链接已完成；界面采用适用条款提示，未逐字采用原文研究用途文案；private不构成许可结论 |

**计划内后续，不算 v0.1 完成**
| 版本 | 内容 | 状态 |
| --- | --- | --- |
| v0.2 | Android/Google APIs与SDK许可、Windows/Linux六类镜像导入、嵌入画面、AI v1、共享元素/FLIP/手势交接/主题淡化 | 未完成 |
| v0.3 | Windows原生vphone QEMU、MSYS2构建、用户态vsock、内部USB通道 | 未完成 |
| v0.4+及低优先级 | Rust ARM64→x86-64系统DBT、软TLB/IBTC/返回栈/PAC/缓存/失效/DBT-in-VM；反向x86→ARM | 未完成；2–3倍/5倍为目标，无引擎基准 |

技术假设核对：vphone-linux `5c4e0ec` 的QEMU `be35519d` 在 [apple-gfx.c:1044](https://github.com/YahiaAngelo/qemu-vphone/blob/be35519d/hw/display/apple-gfx.c#L1044) 调用 `migrate_add_blocker`，完整快照秒开先受此阻塞；NZCV不能整体直接映射EFLAGS，减法C/CF语义就不同；PACGA任意廉价哈希不能保证PAC正确性。TSO仍需验证原子/屏障/设备内存，IC IVAU不能单独覆盖全部代码失效。原文速度数字来自特定上游环境，不能当作Sinapis实测。

原计划“今天不必装完系统”只放宽耗时，未取消“置备开始、可恢复、可观察”的功能要求；因此自动固件置备仍记未完成。操作见 [Windows手册](windows-test.md)，验证范围见 [validation.md](validation.md)。

[Windows 包直链](https://github.com/Kuddev/sinapis/releases/download/v0.1.0-preview/sinapis-0.1.0-preview-windows-amd64.zip) · [预览版 Release](https://github.com/Kuddev/sinapis/releases/tag/v0.1.0-preview) · [当前原生 CI](https://github.com/Kuddev/sinapis/actions/runs/47268608940)
