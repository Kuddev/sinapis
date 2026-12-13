# 验证记录

更新至 2026-12-07。本轮开发主机为 Linux arm64、Go 1.27.3；真实 iOS 的历史验收使用独立 Linux amd64 主机。
当前 Mujica 固定为 `a51206ac6791e696bd153d59eef8a1010f7c22f6`，历史记录保留各自版本。

## 2026-12-07：续装中断恢复与应用验收衔接

从 `801635a` 继续完成以下修复：

- `dfd482f`：验收脚本增加 `resume --resume-only`，已绑定任务可在安装或首启失败后
  直接续跑，避免再次绑定被完成步骤拒绝。参数缺失和与新输入混用在创建证据目录前拒绝。
- `12359d5`：SSH 通道创建、exec 确认和命令等待支持取消；未响应的连接可关闭，避免
  安装任务持续占锁。测试覆盖命令/SFTP 的未确认请求、错误主机公钥及单命令取消后的连接复用。
- `bd239d2`：CLI JSON 模式保留 stderr 进度，stdout 仍为单个最终 JSON。真实本地
  daemon/gRPC 测试同时核对最终任务和进度输出。
- `7de7b06`：完整暂存文件在重试时重新核对哈希后复用；短文件、同长度损坏文件和
  超长文件重新上传，符号链接占位拒绝。上传和读回输出文件序号、路径及字节进度。
- `aa9fa95`：干净关闭 ramdisk 后先保存 `RamdiskStopped`，再切换根快照和写 NVRAM。
  中断续跑持有 VM 锁完成离线操作。自制稀疏磁盘测试注入 NVRAM 失败、重放快照日志，
  验证未重启 ramdisk、未修改恢复回执，且活动 VM 锁与未校验文件状态均被拒绝。
- `002fcfa`：新增 `ios unlock`，首启与验收共用客体确认逻辑。验收在确认解锁后安装
  Hello，继续分别核对 Installed、Launched、Frontmost。虚拟时钟测试覆盖暂时失败、
  仍锁定、缺失/错误状态，以及调用方期限和五分钟上限；CLI 测试实际请求协议 fixture。

源码 `002fcfa` 在 Linux arm64 上完成以下检查，均退出 0：

```sh
go test -mod=vendor -race -count=1 ./internal/iosbuild ./internal/nativeios \
  ./internal/provision ./internal/runtimeui ./internal/daemon ./internal/guest \
  ./internal/cli ./internal/workflow ./internal/service ./internal/apiv1
go vet -mod=vendor ./internal/iosbuild ./internal/nativeios ./internal/provision \
  ./internal/runtimeui ./internal/daemon ./internal/guest ./internal/cli \
  ./internal/workflow ./internal/service ./internal/apiv1
python3 -m unittest discover -s scripts -p test_accept_native.py -v
git diff --check
```

10 个 Go 包的竞争检测用时 149.640 秒，静态检查 20.042 秒；执行时以 `GOFLAGS=-p=1`
限制编译并发。验收脚本 8 项测试通过。Windows 保存现场的真实 CFW 续装、首帧与触摸仍待执行，操作见
[验收说明](windows-acceptance-20261207.md)。本轮没有生成新的应用或引擎分发包。

## 2026-12-06 晚间：Windows 续装、性能与验收准备

- `a2b64f7`：SFTP 读取使用 16 个在途请求、32 KiB 分块，按 ID 重排并填补短读取。
  并行读取和关闭错误两个用例在旧实现失败；修复后相关包 race 通过。覆盖 EOF 后数据、
  重复/未知 ID、超长/畸形响应、取消、输出错误及后续调用流对齐。
- `3b50246`：`task attach-install` 经 Tasks API 的 install 权限绑定输入，持有任务及 VM 锁，
  复核完成步骤、恢复回执、固件摘要和 payload，备份旧输入并原子固定内容摘要。
  正向测试确认恢复回执和磁盘标记未变，续跑从 install 开始；并发、取消、不同输入、
  旧回执和缺失 bundle 均拒绝。CLI 通过真实本地 gRPC 传递调用方绝对路径。
- `5eb3189`：使用 SFTP 顺序设置 root 所有者/组及权限，保留 set-ID 位，避免每文件启动
  两个客体进程。属性失败保留原件，重试仍核对已完成文件的权限。后续检查还修复了
  SFTP 写入关闭错误被忽略的问题；旧用例复现，修复后 iosbuild/nativeios race 与 vet 通过。
- `0607cbc`：验收脚本分开执行续装和 IPA 验证，记录耗时、退出状态、标准输出/错误；
  waiting、部分安装成功和错误前台均记为未通过，截图要求小于 1 MiB。
- `8e80929`：实际 Windows 打包失败于 vendor 缺少 `mujica-ui/tools/winres`；加入 tools
  导入并从原固定 `22fcf4b` 重新生成 vendor，唯一源码增量为 winres。实际 PE 图标/版本
  写入及后续打包成功。`a54a0aa` 加入可选验收脚本、帧采集器、源码提交及 dirty 状态。
- `db19132`：Hello 构建原先把 `ld64.lld` 符号链接解析成通用 `lld`，`--version` 即失败。
  保留调用名称后原生 Clang/LLD 编译成功，IPA 为 9623 bytes，SHA-256
  `9db55303eeb190db3520370a2054722674afe013dc204a2c1e5b06cd33264432`，与已有验证版一致。
- `0ebdd78`：包内 CLI/IPC 冒烟统一使用隔离的受控 daemon，覆盖 Windows GUI/CLI 两入口，
  失败保留具体 stderr。本机 Linux 二进制运行通过；旧 Windows doctor 的本机复测待验收。

实际检查：Linux arm64 的 `go test -mod=vendor -p 1 ./...`、`go vet -mod=vendor -p 1 ./...`
和 `go test -race -mod=vendor -p 1 ./...` 全部通过。最终 SFTP 关闭改动另行完成
iosbuild/nativeios 两包 race/vet。`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test
-mod=vendor -p 1 -exec /bin/true ./...` 全部编译通过，`/bin/true` 只作编译出口，未执行 Windows 测试。
验收脚本 6 项、打包冒烟脚本 2 项通过；Linux 实际 daemon、doctor、recipe 和 IPA inspect 通过。

2 MiB、每响应延迟 5 ms 的读取基准三组结果：串行 343.97–352.45 ms、5.95–6.10 MB/s；
窗口读取 31.20–31.50 ms、66.58–67.22 MB/s。真实 Windows 的 6.4 GB CFW、首帧和
Settings 动态帧率按 [验收说明](windows-acceptance-20261207.md) 记录。

验收 ZIP 的 CRC、完整文件清单/摘要、GUI/CLI/帧采集器 x64 PE 及子系统已核验。
该轮结束时，编译产物和 Hello IPA 保存在服务器，开发提交尚未 push，Windows 尚未同步。

## 2026-12-06 Windows 客体准备入口：服务器接续

从 `origin/fix/windows-component-install` 的统一交接 `9134d50` 接续，开发分支为
`fix/windows-guest-preparation-20261206`，工作树位于
`/home/dev/projects/sinapis-windows-iteration-20261206`。

- `555c69a`：安装前拒绝缺少 iOS 26.6.2 启动服务、路径冲突和目录顺序错误的清单。
  七个回归场景在旧代码上全部失败；修复后的 nativeios 整包 race 和 vet 通过。
- `8eec066`：新增 `ios prepare-guest`，复用原生固件助手处理实际 Preboot 路径及
  seputil、launchd_cache_loader、mobileactivationd，生成带原件哈希的最终清单。
  原件、助手与 donor 摘要保存在准备记录，Cryptex 文件沿用基础清单路径。

实际验证：

- `iosbuild`、`nativeios`、`cli` 三包整包 test、race、vet 均通过。
- 自编原生子进程 fixture 验证四项调用和最终清单进入正式安装器；覆盖错误 build、
  缺失原件、多个 Preboot、基础文件损坏、失败退出、无输出、活动进程取消、输入变化
  和并发发布同一路径。完整性预检及输入副本变化两个用例先暴露错误，修正后通过。
- Windows amd64 GUI、CLI 交叉编译通过；iosbuild/nativeios Windows 测试程序交叉编译通过。
- Linux arm64 CLI 实际执行 `ios prepare-guest --help`，退出 0。
- 重新查询交接中的固件运行 [47657919596](https://github.com/Kuddev/sinapis/actions/runs/47657919596)：
  `eeb4bf4` 的 Windows/Linux 两项成功。引擎运行
  [47659242549](https://github.com/Kuddev/sinapis/actions/runs/47659242549)：`ebee2e1` 的 Windows 图形构建成功。

本次代码验证使用自制文件；Windows 的真实原件、CFW 与已恢复磁盘仍在 `E:\Sinapis`，
尚未转入此服务器。真实文件处理、续装、首帧与 IPA 仍按
[统一接续记录](handoff-20261206-native-ios.md) 继续。新提交保存在服务器本地分支，未 push。

## 2026-12-06 Windows 准备链路续作

分支 `fix/windows-provision-iteration-20261206` 基于 `12baa8e`，已逐项提交并推送：

- `e6db131`：首次启动登记使用规范化的运行时路径，避免重试误报已有 VM 不匹配。
  带非规范路径的回归在旧实现失败，修复后通过。
- `3adf026`：USB 恢复连接读完请求后再发送待处理的控制器重置通知，避免 Windows
  因未读请求产生 TCP RST；提前断开的客户端不消耗通知。新增回归在旧实现失败。
- `91a30e6`：显示会话打开前同步检查取消状态，覆盖全量竞态检查发现的已取消请求
  偶发到达后端的问题。`apiv1` 整包竞态检查通过。
- `05fca7b`：APFS Go 调用层完成流式读写、进程取消、响应上限和失败状态保留。
  异常响应、截断写入及取消后，关闭接口继续返回失败；缺失文件查询可继续复用会话。
  相关回归在上一轮未完成实现中失败，修复后 `iosbuild` 竞态检查通过。
- `1182a1e`、`588ce67`、`3660daf`、`7dc02fa`：修正 APFS C 类型、Windows Unicode
  路径入口、LKL LP64 编译器与 MinGW 兼容头文件，加入真实 APFS 镜像检查。

验证结果：

- 本机 `iosbuild`、`nativeios` 的整包测试、竞态检查和 vet 通过。
- [启动器运行 47627487186](https://github.com/Kuddev/sinapis/actions/runs/47627487186)
  在 `91a30e6` 上的 Linux 全量 test/vet/race、Windows/macOS 原生全量测试通过。
  Linux/macOS CLI/IPC 冒烟检查通过；Windows 的包内 `doctor` 命令退出 1，
  整体运行失败，该入口仍待排查。
- [APFS 运行 47627101537](https://github.com/Kuddev/sinapis/actions/runs/47627101537)
  的 Linux 原生编译与 7 项真实镜像测试通过，覆盖关闭后重新打开、二进制内容、权限、
  符号链接、只读模式、缺失文件与损坏输入。镜像由 `mkapfs` 生成，不含 Apple 数据。
  Windows 编译到调用层时缺少 LKL 的 MinGW 兼容头文件；`7dc02fa` 已修正搜索路径，
  [后续运行 47628050437](https://github.com/Kuddev/sinapis/actions/runs/47628050437)
  尚在验证，Windows APFS 读写未记为通过。

APFS 尚未加入自动组件目录；SSH 恢复盘生成、CFW 准备与 Windows 从零安装到 iOS
首屏/IPA 的验收仍未完成。用户本轮改为只需 push 与成果汇报，不交付新安装包。


## 2026-12-06 实际滑动、IPA 与调试

Instabox：4 个逻辑 CPU、约 8 GiB 内存和 4 GiB swap；VM 为 4 GiB / 32 GiB，
TCG、llvmpipe，393×852、显示模式 120 Hz。使用已有 iOS 26.6.2 bundle 正常启动。

| vCPU | 真实 Settings 操作 | 10 秒内容变化率 | 共享帧发布率 | 输入后首次内容变化 |
| ---: | --- | ---: | ---: | ---: |
| 2 | 上滑 8 秒，尾部继续采集 2 秒 | 9.9984 FPS | 10.3983/s | 512.126 ms |
| 2 | 下滑 8 秒，尾部继续采集 2 秒 | 21.6972 FPS | 21.9972/s | 317.815 ms |
| 4 | 上滑 8 秒，尾部继续采集 2 秒 | 14.6976 FPS | 14.7975/s | 468.518 ms |
| 4 | 下滑 8 秒，尾部继续采集 2 秒 | 18.3969 FPS | 18.8968/s | 227.467 ms |

四轮均无序号缺口或映射重绑；滑动前后截图已查看，Settings 列表确实移动。2 vCPU 下滑时两条
TCG vCPU 线程各占约 93.2% 和 94.0% 单核，四条 llvmpipe 线程合计约 41.3% 单核，
主要瓶颈在客体 CPU 转译。4 vCPU 上滑/下滑的 QEMU 总占用约为 358%/354% 单核，四条
主要 TCG 线程各约 74–77%/70–72%，llvmpipe 线程合计约 29%/38%。增加核心没有稳定
提高整体帧率；这台宿主的 120 FPS 验收未通过。`UIScreen.maximumFramesPerSecond=120`
是显示能力；此前 79.49 次共享帧发布/秒保留为历史传输采样，不作为动态应用帧率。

真实功能与修复：

- Auto-Lock Never 的两项值均为 2147483647，正常重启后仍有效；`ec1c1de` 在完成
  setup 前设置并读回确认。系统报告 `setup_pending=false`。
- Hello IPA 已安装、启动并确认前台；`98ab97b` 的真实 GUI 点击后画面为 `Taps: 3`。
  触屏恢复使用原内置 USB 2.1 端口，避免新增 root hub 被 iOS 判为可移除设备。
- 前次 Hello 冷启动测得 24.9639 秒。随后一次 VM 重启后的首次启动请求在 90 秒超时，
  后续查询确认应用已在前台，PID 382；这轮不能记作 25 秒启动。
- 应用列表、前台查询、截图、崩溃列表和日志五项 CLI 调试已实际返回成功；日志包含
  Hello 进程的真实记录。一次 `ui.tree` 请求在 30 秒超时。
- `3d8d37b` 将首个输入期限设为 7 秒，后续仍为 2 秒，覆盖实测 2.067 秒的首次触屏枚举。
  两个 2.2 秒初始化回归在旧实现失败，修复后 app/apiv1/daemon/uiapi 定向 race 通过。
- `84a9970` 接受真实安装回复的 `registration:"user"`，继续限制为 User/System 两类；
  小写 User/System 回归在旧实现失败，guest/workflow race 通过。原始重装请求耗时
  5.31985 秒、HTTP 200，旧版本错误来自响应校验。
- `028f31a` 固定 Mujica `fb58488`：拖放选择数据改用独立 X11 连接，保留窗口唤醒；
  XdndFinished 的 action 写入正确字段。真实 Xvfb 拖放回归在旧实现失败，修复后
  普通/race 与 Linux platform vet 通过。框架全包仍有 5 项旧基线失败，分别涉及
  剪贴板 NUL、两项字体、图层顺序和窗口图标，原基线日志已逐项对照。
- 部署 `028f31a` 后正常停止 VM 用时 17.208 秒；同一 bundle 重启后，真实桌面拖入
  Hello IPA 完成安装和启动，前台查询返回 `dev.sinapis.hello`、PID 503、`verified=true`。
  从拖入到完成未再施加窗口输入，结果自动出现。首次 GUI 点击得到 `Taps: 1`，随后
  两次点击达到 `Taps: 3`，会话未断开；对应截图均已实际查看。
- 新版 CLI 的应用列表、前台、截图、崩溃列表、停止、重新启动和日志均返回成功。
  停止确认 PID 503 已结束，用时 2.243 秒；重新启动用时 10.434 秒，前台确认新 PID 622，
  GUI 计数重置为 0。5 秒日志采集返回 12 条 Hello 记录；崩溃列表为空。
- GUI 点击文本框后，客体 `input.type` 返回 `unicode_hid`、发送 17 个字符；后续真实
  393×852 截图确认 `hello sinapis 123` 已进入文本框。该验证使用客体文本 RPC，
  原生设备视图的宿主物理键盘透传仍未启用。
- `21eb51b` 修复服务层把显式 `ios launch --timeout 2m` 截短为 30 秒的问题。HTTP
  回归在第 31 秒返回启动确认，旧实现在 30 秒失败，修复后通过；较短的调用方期限仍会
  取消请求。CLI 默认仍为 30 秒，服务层与安装操作统一采用 10 分钟上限。
- 部署该修复前正常关机用时 18.601 秒，随后恢复 2 vCPU 并重启。代理健康响应就绪后，
  首次 Hello 启动仍在 120.007 秒超时，前台查询在 30 秒超时；客体截图确认此时为锁屏。
  解锁 RPC 先返回“锁屏未及时消失”，稍后原生画面已进入主屏。此后 Hello 启动耗时
  12.818 秒，前台查询 2.776 秒，返回 PID 584、`verified=true`。重启后的 IPA 和前台
  调试应从已解锁主屏开始。`6d1d6df` Linux 包中的 GUI 已显示 Hello，重启后的首次
  GUI 点击使计数从 0 变为 1，截图已查看。
- 在 `21eb51b` 上重新运行全量 `go test -mod=vendor -p 1 ./...` 和
  `go vet -mod=vendor -p 1 ./...`，均通过；30 个含测试的包成功，8 个包无测试。

本轮原始证据位于测试机仓库外 `performance-20261206/`，含 `settings-swipe-120-1/`、
`settings-swipe-120-2/`、`cpu4/`、`debug-98ab97b/`、`debug-028f31a/`、`deploy-028f31a/`
与 `deploy-21eb51b/`。
开发机审图和构建验证记录位于 `~/.local/state/sinapis/release-acceptance-20261206/`。

## 2026-12-06 Windows 原生测试包

`bfcaf09` 的 Windows ZIP 改为包含原生 `sinapisctl.exe`。`c10bdb2` 在已有构建门禁之后
声明画面、共享帧和触摸能力；`ios_boot_verified` 仍为 false，Windows 真实客体验收由用户执行。
完整 IPSW 组装和文件系统置备尚未闭环，操作手册使用准备好的 VM bundle。

原生引擎测试包复用 `b766c36` 二进制，复核原包哈希、30 个清单文件和 7 份 Windows
原生验证报告，所有 QEMU/渲染器/DLL 字节保持不变。C 源码的报告哈希按 Windows CRLF
检出形式核对，源码与 `b766c36` 相同。6 项打包/显示门禁 Python 测试通过。

- 文件：`sinapis-engine-ios-windows-amd64-test.zip`，50,752,584 字节。
- SHA-256：`b6990c6a364daa31445228fe4d7b33ed7b64b3b6162f7637fbb8986bd9accbda`。
- 清单附原包哈希、引擎源码提交、能力修订提交和真实 Windows iOS 验收状态。

## 2026-12-05 TSS 响应完整性

截断响应回归在旧构建上失败：正文带 `STATUS=0&MESSAGE=SUCCESS` 时，传输未完成仍
返回有效 plist。修复后先检查 libcurl 传输结果，HTTP 错误和不完整响应立即失败；依赖
构建标记包含覆盖脚本摘要，使已有缓存重新编译 libtatsu。

本机 Linux arm64 与测试机 Linux x64 均重新构建依赖和原生恢复工具，分别执行
`engine/restore/test_tss.py`，五项检查全部通过：正常响应、不可信 TLS 证书、
Content-Length 截断、缺少终止块的 chunked 传输、携带成功正文的 HTTP 503。

本次读取真实恢复记录：Apple SHSH 票据已取得，iBSS 串口记录进入 recovery mode；
延长至约 100 秒的宿主重连等待仍在 14:35 失败。真实系统恢复、首帧和 IPA 运行继续验证。

## 2026-12-05 iBSS 恢复接口认领

真实 Linux x64 重试记录显示设备描述符已变为 `05ac:1281`，随后适配层发出的
`SET_INTERFACE(0,0)` 每次返回 USB STALL。固定上游 `libirecovery` 对接口 0 只执行
宿主端认领，不发送该控制请求；原生虚拟适配层现采用相同语义，非默认 alternate 的
请求与失败处理继续生效。

新增拒绝默认接口请求的回归在修复前失败，探针返回 `IRECV_E_USB_CONFIGURATION`。
修复后 Linux arm64 与 Linux x64 各 11 项虚拟 USB 检查、8 项恢复入口检查通过，覆盖
iBSS 枚举、设备添加通知、恢复接口 alternate 选择及选择被拒绝。真实恢复继续重试。

该修复后的真实重试可识别恢复接口，随后报 `Device did not disconnect`。诊断确认
同一次模式探测连续发布 remove/add，恢复线程重新取得互斥锁时已看不到断开状态。
现在先发布 remove，下次探测再次确认设备后发布 add。新增异步事件消费者回归在旧
实现上复现错过 remove；修复后 Linux arm64/x64 各 12 项 VUSB 检查通过。

后续真实日志确认 `Loaded iBEC`，宿主仍等待断开：iBSS/iBEC 使用相同 USB 产品号，
控制器 reset 发生在传输租约内，下一次事件探测只读取同一产品号，漏掉重连。Go 的
RestoreTransport 现保留 reset，向下一次恢复连接返回 driver-reset 帧，再允许枚举。
新增“相同产品号、跨租约重启”回归修复前失败，修复后通过；iosbuild/nativeios/daemon
三包 race 通过，覆盖模式仲裁、取消、SSH 安装及恢复编排。

真实恢复第七次重试进入 RestoreOS，串口运行 `restored_external`，随后出现
`not implemented @AppleVirtIOUSBDeviceController.cpp:452` panic。宿主 mux 配置在
SET_CONFIGURATION 后发送了多余的 SET_INTERFACE(alt=0)，现删除该请求并保留
描述符校验。新增拒绝多余控制请求的回归修复前失败；修复后 iosbuild/nativeios
两包 race 通过，Linux x64 CLI 交叉编译通过。

第八次真实重试仍在 RestoreOS 崩溃，串口先后记录配置 `0 -> 1` 和 `1 -> 1`，
第二次配置后出现同一控制器 panic。mux 现在先执行 GET_CONFIGURATION，复用已激活的
配置；查询失败或响应不完整时不继续配置。已配置设备回归在旧实现上失败，修复后
未配置、已配置、不同配置、截断响应和 STALL 五种情况通过；iosbuild/nativeios
两包 race 通过。真实恢复另用诊断构建继续定位首次 mux 握手退出的原因。

USB mux 握手专项回归另复现双向等待：客体先准备 IN 回复再确认 OUT 时，串行握手
直到超时仍未发起接收。现并行执行版本收发，并在发送 setup 前启动接收循环；任一
方向失败会取消另一个方向并等待其退出。新增回归及 iosbuild/nativeios race 通过。

第九次真实诊断确认版本握手成功，随后设备登记因序列号末尾的 15 个 UTF-16 NUL
填充被拒绝，触发再次配置。现在只移除序列号的尾部 NUL，内嵌控制字符仍按原规则拒绝。
恢复模式切换集成回归使用同样的填充格式，在旧实现上等待 Attached 超时；修复后
设备事件、恢复流及按 ECID 连接 SSH 端口均通过，iosbuild/nativeios race 通过。

## 2026-12-05 vm3 原生恢复入口

续作增加 SSH/SFTP 安装编排与正常启动：NVRAM/根快照定向 race 通过，Windows iosbuild
测试程序交叉编译通过；`nativeios/daemon/iosbuild/runtimeui/cli/hostapp` 六包 race 通过。
验证覆盖已处理文件的原始哈希检查、读回损坏拒绝、上传中断保留原文件、重试幂等、SSH
输入固定、密码不写入任务、启动等待取消及合成健康/迁移/解锁响应。Windows CLI 构建通过，
真实 ramdisk、CFW 安装和客体画面仍需目标固件与宿主执行。

Linux aarch64、Go 1.27.4；使用本轮独立 Go 缓存、`GOMAXPROCS=2`、`-p 1`。

- `nativeios/daemon/engine/iosbuild/provision/runtimeui/cli/hostapp` 普通测试通过。
  本轮各改动相关的 `nativeios/daemon/iosbuild/provision/runtimeui/cli/hostapp` 竞争检测通过；
  `nativeios/daemon/iosbuild/engine` 的显式 vet 通过。
- 外部测试进程覆盖恢复引擎锁、QMP 退出、取消、提前退出及退出失败；协议测试覆盖 DFU ECID
  与恢复模式切换。任务测试覆盖失败重试、完成恢复不再清盘、预制固件接管与变更拒绝。
- Windows amd64 CLI 交叉编译通过。该产物尚未在目标 Windows 上运行。
- 新增长日志回归在修复前复现失败状态无法保存、磁盘检查点仍为 `running`；限制单条任务日志
  长度后，500 行含控制字符的日志可以保存，任务可重新读取并续跑完成。
- 初次 CLI/hostapp 验证因共享 Go 缓存文件在构建中消失而失败，切换独立缓存后通过。

上述结果来自宿主进程、协议和任务测试。真实 iOS 恢复、SSH ramdisk/CFW 安装、正常启动
和首帧尚未完成；当前可执行入口为 `vm provision`，支持完整固件助手或显式预制恢复树。

## 本轮 UI 与接口验证

| 验证 | 实际结果 |
| --- | --- |
| `go test -mod=vendor ./internal/app` | 通过 |
| `go vet -mod=vendor ./internal/app` | 通过 |
| 16 种页面/弹窗/滚动状态 × 两主题 × 两尺寸 | 64 组合通过控件命名、边界与 Tab 可达检查 |
| 向导键盘操作 | Enter 打开、Tab 留在弹窗、Escape 关闭并恢复焦点，通过 |
| 1000 设备首帧 | 高度提示限制可见行声明，通过 |
| 1000 设备命令搜索 | 结果有界，仍可查询第 1000 台设备，通过 |
| 减少动态效果 | 悬停/导航后停帧，通过 |
| 设置草稿 | 刷新保留草稿，保存响应更新已存设置，通过 |
| 翻译 | 静态 UI 文案覆盖、动态值保留和查询零分配检查通过 |
| 截图 | 12 场景 × light/dark × 1280×800 / 960×700，共 48 张离屏 PNG |

截图使用界面 fixture 显示设备、任务和目录状态，不是客体运行证据。
生成命令：

```sh
SINAPIS_SCREENSHOT_DIR=docs/screenshots go test -mod=vendor ./internal/app -run TestRenderSpecificationScreens -count=1
```

## 性能测量

本机 `BenchmarkLibraryPaint` 在 1000 台设备的预热资料库上测得约 **0.50ms/op、0B/op、
0allocs/op**。它测量当前驱动的绘制路径，原生窗口启动、GPU 提交和 VM 消耗另测。

```sh
go test -mod=vendor ./internal/app -run '^$' -bench BenchmarkLibraryPaint -benchmem -count=1
```

Mujica 按钮绘制为 448ns/op，VisualGroup 为 230.3ns/op，均为 0B/op、0allocs/op；
相关前后尺寸记录见 [Mujica 集成](mujica-ui.md)。

## 已完成的业务验证

下列记录包含先前里程碑的已执行结果；当前发布包的检查仍以其构建清单和 CI 为准。当前集成版本的全量 test/vet 结果由发布验证补充。

- IPA：XML/binary plist、无效包、重复主应用、超大元数据、Simulator 包；模拟 vphoned
  上传、安装/启动顺序、取消、安装失败不得启动及前台未确认提示，通过。
- 下载：Range 续传、服务器忽略 Range 后重下、错误 Content-Range、哈希错误、镜像回退、
  取消保留部分文件、已有缓存复核和活动文件禁止清理，通过。
- 真实上游下载：vphone-cli 2.19.0，46,854,986 bytes，SHA-256 为
  `0a4a7c467e3907e08cb7bb476389598e9e30386568c1ebca4ba4b3fd9070fedb`；
  主动中断后从 31,895,861 bytes 续传并校验完成。
- IPC：真实 Unix socket daemon、健康检查、资料库、重复 daemon 拒绝与关闭，通过。
- 生命周期：用合成外部进程实现 QMP，验证登记、启动、重复启动拒绝、正常断电、退出释放锁、
  日志和继承锁描述符，通过。该组测试的客体是协议 fixture。
- Service/runtime UI：设置原子保存、取消、快照所有权、端点选择、脱敏诊断包、真实下载
  阶段与失败能力标记已纳入测试。

此前统一入口版本通过 Linux arm64/Windows amd64 构建；当时 ZIP 分别为 4,461,268 与
8,507,423 bytes。该数字属于此前构建，当前 `v0.1.0-preview` 包体以 `BUILD.json` 和
SHA-256 清单为准。打包脚本以 40,000,000 bytes 为上限。

## Mujica 与下游兼容

Mujica 直接相关 gfx/components/ui/root/icons 测试、生成器一致性与 `go vet ./...` 通过。
Lyt、Pura 使用临时 module 文件替换依赖，在 Linux arm64 执行 headless 全量测试与构建通过；
最终加入列表高度提示和 VisualTransform 后，两者 headless 测试再次通过。

Mujica 全量测试有 11 项失败，均在未修改的 `3c348b5` 基线复现：

| 包 | 基线失败 |
| --- | --- |
| `app` | 2 项接口字体与系统字体测量差异 |
| `cmd/mujica` | 3 项 vet fixture 构建时获取 VCS 状态失败 |
| `internal/gallery` | markdown-editor 未列入可编辑组件登记表 |
| `internal/platform/linux` | 剪贴板 NUL、2 项字体图像、合成顺序、16px 窗口图标共 5 项 |

## 原生宿主与未完成项

此前 Sinapis `8628415` 的 Windows/macOS/Ubuntu 原生测试与打包已通过。当前集成版本的
三平台结果应以本次 Actions 运行记录为准；macOS GUI 需原生 Apple SDK 与 CGO。

以下验收尚无成功结果：

- 真实 iOS VM 启动、主屏、实际 IPA 安装/启动，Windows UI→WSL→vsock 完整链路。
- Windows/macOS 原生冷启动、空闲内存、GPU 静止帧数、隐藏/遮挡和 120Hz 帧耗时。
- 自动固件准备/恢复/首次启动的完整置备流程，以及 macOS Reims/VZ 生命周期。
- 完整 guest 内存保存与恢复。固定 QEMU `be35519d` 的 `apple-gfx` 显式阻止迁移，
  因而尚不能验证“首次快照后秒开”。
- [UI 实施表](ui-spec.md) 中仍标为未接入的精确动效、画面嵌入和 MCP。

Windows 手工验收步骤见 [windows-test.md](windows-test.md)。

## 2026-12-04 集成修正

初次载入改用 Mujica Effect，在窗口唤醒通道绑定后读取资料库；即时返回的载入重复测试通过。
上传流程在 HTTP 响应返回后停止并等待进度回调，防止请求尾部 drain 在安装完成后回写旧进度；
该问题由 race 检出，修复后的 workflow/service 三次 race 检查通过。

最新页面截图为 12 个场景 × 浅深主题 × 1280×800/960×700，共 48 张。
已逐组查看两尺寸、两主题的合成检查图，操作区域和文本未见遮挡。
所有截图中的设备/进度是明确标记的 UI fixture，不用来证明客体已经运行。

发布集成检查：`go test -mod=vendor ./...` 与 `go vet -mod=vendor ./...` 通过。
Race 按四组主题/尺寸覆盖全部 64 个 UI 场景，另运行其余全部包及其余 UI 用例，均通过。
即时资料库载入、HTTP 上传尾部回调及关闭取消的回归检查通过。
预热绘制（本 Linux arm64 主机）：1000 设备资料库 0.534 ms/帧，任务时间线 0.240 ms/帧，
两项均为 0 B/0 alloc；这是启动器无窗口绘制结果。
客体健康检查要求明确的 `status=ok` 或 `ok=true`；普通 JSON 对象不能表示健康。

## 2026-12-04 基础协议与原生恢复集成

代码提交 `6e68edb92cd228e70b6acd975f5bd0d1416e5206`，开发工具链 Go 1.27.4。
本轮更新已取代上文涉及旧接口和旧目录的状态；逐项能力见 [基础实现表](arch/README.md)。

- 本机全量 `go test -mod=vendor ./...`（26 个有测试的包）与 `go vet` 通过。
  API、事件、审计、VM 迁移、CAS、配方、代理、帧传输、服务和生命周期的直接相关 race 检查通过。
- [三平台原生 CI](https://github.com/Kuddev/sinapis/actions/runs/47318921598) 通过：
  Linux/macOS/Windows 原生测试、打包和程序级 CLI/IPC 检查。Windows 子进程验证了
  Administrators deny-only 和特权移除；测试检查实际权限内容。
- [Windows 原生引擎](https://github.com/Kuddev/sinapis/actions/runs/47314179709) 通过：
  vresearch101、共享节内存、QMP 暂停/继续、三个 virtqueue、双向传输、16 MiB 背压、
  非法包断开、复位和 CID 拒绝。测试使用自编 A64 小客体。
- [Windows 完整恢复核心及打包](https://github.com/Kuddev/sinapis/actions/runs/47318921406) 通过。
  Linux arm64 同一核心编译/链接通过；7 项参数/源验证、7 项虚拟 USB 协议检查和
  3 项下载成功/HTTP 错误/响应截断检查通过。产物包含 DLL、校验清单及对应源码。
- 帧通道使用独立 C 写进程与 Go mmap 读进程验证三缓冲、读取期间不覆写、无订阅不工作、
  释放复用和关闭时的租约检查；这些像素为协议 fixture。
- 真实 IPA 归档检查：iSH 494（`app.ish.iSH`，1.3.2）与 UTM Remote 5.0.9
  （`com.utmapp.UTM-Remote`）通过。尚未在 iOS 客体内安装或运行。
- Windows 启动器预览包 14,059,582 字节；内含文件逐项核对 BUILD.json 的大小及 SHA-256。
  ZIP SHA-256 为 `5c951264c78a80963e4a325f5fc6da022ee3efd4b89be690345b70a71e574571`。
  [v0.1.1-preview](https://github.com/Kuddev/sinapis/releases/tag/v0.1.1-preview) 已在私有仓库上传，
  GitHub 返回的文件大小与 digest 和本地产物一致。

iOS 主屏仍未跑通。完整固件补丁/客体安装与 Windows PV 图形适配尚待完成。
Windows 渲染器独立分支 `sinapis/native-renderer` 的
[移植检查](https://github.com/Kuddev/sinapis/actions/runs/47318191294) 失败于 POSIX
内存/通知与窗口接口，已记录具体移植缺口；运行时 `graphics=false`、`ios_boot_verified=false`。
本机 Rust 编译被终止后，受控构建调度器报告共享内存池没有可分配余量；磁盘剩余约 13 GB。

## 2026-12-05 Windows Apple-PV 引擎集成

引擎代码 `b766c360ccfa9e6fef86c9c02937b097b1b4d4bb` 已推送私有分支
`sinapis/native-renderer`。Windows 引擎链接固定的 Apple-PV DLL，启用 TCG 下的
图形设备，并通过独立 Windows section 共享客体内存。渲染器复用
[已验证产物](https://github.com/Kuddev/sinapis/actions/runs/47347702459)，
对应源码随引擎产物提供。

- [Windows 引擎 CI](https://github.com/Kuddev/sinapis/actions/runs/47448788553)
  全部通过：原生编译、真实 Vulkan/Apple-PV 设备初始化、共享节内存、QMP 暂停/继续、
  C 共享帧 publisher、vsock 双向传输/背压/畸形包/复位，以及便携目录中的再次运行。
  便携检查的 PATH 仅保留 Windows System32；包内包含 DLL 依赖和 Vulkan loader。
- [Linux 引擎 CI](https://github.com/Kuddev/sinapis/actions/runs/47448788517)
  全部通过：编译、C publisher、QMP、vsock、依赖与源码打包，以及移动目录后的
  Apple-PV 初始化。
- [三平台启动器 CI](https://github.com/Kuddev/sinapis/actions/runs/47448788442)
  全部通过：Go 测试、vet、race、Windows/Linux/macOS 原生打包与 CLI/IPC 检查。
- 本机 6 项 Python 回归、原生 QEMU 自编 A64 客体暂停/继续、C publisher 检查通过。
  新回归用例复现了渲染器大量输出导致未读取管道阻塞、QMP 握手超时的问题；
  检查程序现将输出写入临时文件，失败时保留日志尾部，并删除旧成功报告。
  Vulkan 冷初始化响应限时为 120 秒，初始化后 QMP 响应限时仍为 10 秒。

下载产物后，Windows 的 3 份归档 SHA-256、29 个清单文件、28 个源码文件全部核对通过；
Linux 的 5 份归档 SHA-256、28 个清单文件、6 个引擎覆盖源码文件全部核对通过。
共享帧报告中的哈希匹配归档内的原始源码；Windows CRLF 源码与 Git 源码按统一换行核对。

| 运行包 | 大小（字节） | SHA-256 |
| --- | ---: | --- |
| `sinapis-engine-ios-windows-amd64-graphics.zip` | 50,512,303 | `d8bb155104d8851dde9158ea1e6f77af6af51072830cc42cb002630fb2a4e6cf` |
| `sinapis-ios-engine-linux-amd64.tar.gz` | 111,089,394 | `78d2ae78ff286cefc0d537a92d86d5d296495cc4e03d351e45bcbdbc767da9b0` |

Windows CI 使用固定的 Mesa lavapipe 26.3.1 CPU 驱动。提升权限的 CI 进程通过临时
Vulkan ICD 注册找到驱动，作业结束时已清除注册；运行包使用用户的宿主 Vulkan 驱动。

以上客体均为自编 A64 测试程序，帧 publisher 的像素为测试数据。Apple-PV 报告中的
显示模式为 `0×0`，Windows 清单记录 `apple_pv_device_verified=true`、
`graphics=false`、`ios_boot_verified=false`。真实 iOS 主屏、输入、IPA 安装启动与前台
验证仍待原生固件置备/恢复链路和真实客体测试。产物已上传私有 Actions，尚未发布 Release。

## 2026-12-05 原生固件组件与恢复入口续接

固件组件代码 `3d6f0fc` 在本机 Linux aarch64 使用 Swift 6.4.1 编译，实际运行二进制的
118 项检查全部通过，覆盖 IM4P 压缩往返、TXM 指令补丁、PAYP/扩展字段保留、iBSS
重新压缩、异常容器/内核范围及输入输出保护。测试使用合成数据。二进制 SHA-256：
`00fc85c8c3c454d8216e8a5195cb5ec67825e36dc1a505a044b487e11ca96ce4`。

- `4455577` 修复 Windows Swift 构建参数。上轮
  [固件 CI](https://github.com/Kuddev/sinapis/actions/runs/47465022205) 的 Linux 作业通过，
  Windows 作业在 `swift build` 收到未转发的 `-L` 时失败；本轮 PowerShell 语法检查通过，
  修复后的 Windows 原生构建尚未运行。
- 首次组件检查为 95 通过、2 失败；两项 LZSS 测试均复现首字节回溯区间 `1...0`
  导致的进程崩溃。`61f3df6` 修复初始化并补入短输入检查，100 项通过；`3d6f0fc`
  增加 `im4p-repack` 后 118 项通过。
- 整模块编译曾被宿主内存压力终止；成功构建使用 SwiftPM native 构建器、单并发、
  `-Onone -no-whole-module-optimization -disable-batch-mode -num-threads 1`。
  此结果用于组件功能验证，发行构建的优化和 Windows DLL 打包仍由专用 CI 验证。
- `9eef11c` 修复同一 Windows 用户的不同数据目录共用 gRPC 管道，避免 CLI 接入其他
  资料库。apiv1/cli/hostapp 测试、race、vet 和 Windows 测试包交叉编译通过；Windows
  原生运行待复测。
- `fade694`、`e51a2da`、`3ecfab7`、`57eecac`、`6ad88ed` 接通可续跑置备、预制恢复树、
  daemon 独占恢复引擎、DFU ECID 检查、恢复模式切换、成功凭据及有界日志。合入后
  nativeios/daemon/engine/iosbuild/provision/runtimeui/cli/hostapp/apiv1 九个包测试通过。

当前恢复入口可消费准备好的固件树；Windows 组件助手仍缺完整固件树处理。
恢复后的 SSH ramdisk/CFW 安装、正常启动就绪、真实画面和 IPA 前台验证继续开发。
本轮提交保存在服务器开发分支，尚未推送，也没有目标 Windows 同步结果。

## 2026-12-05 IPA 安装预检与基础调试

- `49be904`：CLI 提供应用列表、前台查询、停止、日志采集、崩溃列表/内容和 JPEG 截图。
  guest/cli 两包 race 与 vet 通过；日志时长、超时、截断与截图内容校验使用协议测试。
- `99bc834`：IPA 上传前通过 `device.info` 核对真实客体版本。版本不足、缺失或异常的
  七种场景在旧实现均继续上传；修复后 workflow/service/cli 三包 race、
  workflow/service vet 通过。UI 与 CLI 使用同一安装工作流。
- `2ef9828`：检查与安装将相对 IPA 路径按客户端工作目录解析。真实本机 gRPC 回归的
  三个相对路径场景在修复前失败，修复后 cli 全包 race、vet 通过。
- `2d2410e`：MIT 许可的原生 arm64 UIKit 样例，Bundle ID `dev.sinapis.hello`，最低
  iOS 15.0；采用 Linux Clang/LLD 构建。源代码和构建方法见 `samples/hello/`。

`2ef9828` 的 Linux/Windows amd64 CLI 与 Linux amd64 桌面程序均构建成功。
两个 Linux 程序上传 Instabox 后 SHA-256 与本机构建一致；桌面程序的 CLI 帮助退出 0。
主机上的隔离 daemon 以 `/` 为工作目录，CLI 在样例目录执行
`ipa inspect SinapisHello.ipa`，退出 0，返回正确的 Bundle ID、最低版本和 9,623 字节大小。
该次检查完成后测试 daemon 正常退出。

| 产物 | SHA-256 |
| --- | --- |
| `SinapisHello.ipa` | `9db55303eeb190db3520370a2054722674afe013dc204a2c1e5b06cd33264432` |
| Linux amd64 CLI | `36beb435bdb31e4bc64405759915cb6ca551a8fe00105dd9ad0394d988245724` |
| Windows amd64 CLI | `eb91d8502f061a95c3423b9ed598d15ee1ba3b25079e77646f553c4ce0ac0145` |
| Linux amd64 桌面 | `8a59963f68e37aa285473e0236daa37c1e6a1b95146b5113519b7631dcf625e4` |

当次真实 iOS 客体仍在安装系统组件。IPA 安装/前台运行、桌面拖拽、客体日志与截图、
真实帧率尚待正常图形首启后验收。上述构建与主机检查保存在开发环境，未推送或发布。

2026-12-06，`2489e7a` 修复原生客体 HTTP 桥接的日志采集：独立 transport 等待最长
60 秒的日志响应，同时保留连接处理应用控制。两个真实 HTTP 桥接回归在旧代码上分别
得到 502 和控制请求超时；修复后 guest/cli/daemon 三包 race 与 vet 通过。
Linux/Windows amd64 CLI、Linux amd64 桌面构建通过；两份 Linux 产物上传 Instabox
后 SHA-256 一致，新 CLI 的 `ios logs --help` 退出 0。此时 CFW 仍在执行，客体调试实测
继续等待正常首启。

## 2026-12-06 原生 Linux 正常首启与显示缩放

截至北京时间 02:10，Instabox Linux amd64 上的完整 iOS 客体已正常启动到用户态，
vphoned 返回 `iPhone OS 26.6.2`、`status: ok`、`setup_pending: true`。
客体配置为 2 vCPU、4 GiB 内存、393×852 像素，使用原生 QEMU TCG 与 llvmpipe。
CFW 安装退出 0；正常启动前的根快照切换、auto-boot 设置与 qcow2 检查通过。

- `b306678` 将 `wait=off` 限定于 QEMU socket 监听端。旧客户端参数在真实 QEMU
  10.2.2 的无客体磁盘探针中退出 1；修复后的连接端与监听端均完成 QMP 握手、退出 0。
  engine/daemon 两包 race、vet 和 Linux/Windows amd64 CLI 构建通过。
- `674364d` 在正常启动前将 iOS 26 的 LLB 显示缩放设置为所选 `scale`。实际
  33,570,816 字节 NVRAM 的独立副本在 1、2、3 倍下均与固定上游工具逐字节一致；
  1、2 倍仅改变 `0x2fa08` 处的 4 字节指令，3 倍保持原内容。此项对照没有修改运行
  VM 的 NVRAM。旧正常启动回归失败，修复后通过；iosbuild/nativeios race、vet、
  Linux amd64 副本检查工具和 Windows amd64 CLI 构建通过。
- 全包 race 最初暴露 USB 测试 peer 未遵守接收窗口，10 次重复中 2 次溢出。
  独立提交 `fd1698f` 修正 peer 的分片与等待窗口重开，保留原断言；大包回归连续
  20 次及随后 iosbuild/nativeios 全包 race 通过。

原生桌面已完成首次引导，实际列出同一 daemon 管理的运行设备。真实客体调试命令中，
应用列表返回总数 246、首批 100 项和下一页游标；前台查询返回 `verified: false`、
`pid: 0`、`source: unavailable`。三秒日志请求成功但返回 0 条。

此时首次数据迁移仍未结束，QMP 截图与已读取的共享帧均为纯黑；当前有效帧率尚未
测得，Hello IPA 尚未安装。首帧、动态输入、桌面拖拽安装、前台确认及带应用操作的
日志/截图/终止重启继续验收。运行凭据和客体数据保存在仓库之外。

## 2026-12-06 原生 Linux 真实首帧与迁移完成

Instabox Linux amd64，固定引擎 `b766c36`，2 vCPU / 4 GiB / 32 GiB，QEMU TCG、
llvmpipe，393×852 像素。同一磁盘完成 CFW 审核、快照准备后正常启动；以下时间为北京时间。

- `75a7f8a` 将正常启动串口接入已有引擎日志。旧参数回归失败，修复后 engine/daemon
  race、vet 和 Linux/Windows amd64 CLI 构建通过；固定 QEMU 无盘探针确认 `serial0=stdio`。
- `51c6ea1` 使用带尺寸封印的匿名 memfd，经继承文件描述符交给
  `memory-backend-file,align=2M`。实际 4 GiB 映射满足 2 MiB 对齐；GPU 任务线程和
  Metal 绘制调用出现。旧 4 KiB 对齐地址不满足渲染器 `whole_pages` 的 16 KiB 条件。
  子进程共享写回、禁止缩放、engine/daemon race、vet 与 Linux CLI 构建通过。
  Windows CLI 首次并行链接被终止，降低并发后构建通过。
- 02:29:41 通过原生 QMP 共享帧取得 Apple 标志与迁移进度条；02:36:57 取得锁屏，
  两张 PNG 均已实际查看。前一张 SHA-256 为
  `4ab96d169585fc3986a3728a80938a26d61d4933f81a5579feaa01c3bec352c8`，
  后一张为 `b79211704665b540db718b3a4b4678a9490c00273fcc55088475c5a9ed20165c`。
- 首次 10.0007 秒采样收到 796 帧、795 次后续发布，79.494 次发布/秒，序号无缺口。
  采集器记录的是共享帧发布频率；动态应用渲染帧率尚待变化画面实测。
- `setup.status` 确认 `data_migration_done=true`。设置请求返回 502 后，读回确认
  `setup_done=true`、`pending=false`、版本 11。首次解锁返回锁屏未及时消失，未计通过。

锁屏曾以 3 倍缩放显示为 131×284 点，元素明显溢出。NVRAM 指令与运行客体
`IODeviceTree:/chosen/display-scale` 均已确认是 1；上游 MobileGestalt 缓存机制会保留
首次启动时的值。已读回并保留 10,049 字节旧缓存，再将客体缓存改名备份；正常关机
日志确认 APFS 全卷卸载及 `ApplePSCI - system off`，随后复用同一 daemon/VM 重启。
缓存刷新后的尺寸、解锁、动态输入、Hello IPA 与调试验收继续执行。

原始截图、采样 JSON、响应和日志保存在仓库外的 `evidence/normal-first-boot`。
缓存机制依据固定上游
[GuestMobileGestaltCache.swift](https://github.com/Lakr233/vphone-cli/blob/1316940501398ea279f960ee7d838f93885730d4/VPhoneDaemon/Daemon/GuestMobileGestaltCache.swift)。
