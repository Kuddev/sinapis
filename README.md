# Sinapis · 芥子

Go + Mujica 原生虚拟机启动器的独立项目，取“芥子纳须弥”。当前为 **v0.1 开发预览**，
仓库保持 private。先完成 UI 架构与完整 iOS VM 的应用安装路径，再扩展自动置备。

## 当前可用

- 原生设备资料库、应用、引擎与运行时、环境、设置；按交接规范实现芥绿浅 / 深色、Classic 与减少动态效果。
- 读取 IPA 的 XML / binary Info.plist，显示应用信息，拒绝无效归档与模拟器包。
- 通过 vphoned 流式上传 IPA、在 iOS 客体安装，并可选择立即启动。
- Linux / WSL 的直接 vsock 客户端，以及 Windows UI 使用的回环 HTTP 桥接。
- CLI、可取消后台任务、真实上传进度、明确的错误和部分成功反馈。
- 独立 daemon：Windows 命名管道、Linux / macOS Unix socket；登记已有完整 VM、启动、正常关机、读取日志。
- Windows 界面通过随包附带的 WSL CLI 管理 Linux VM；关闭界面不关闭 daemon 中的引擎。
- TOML 下载配方、SHA-256 内容寻址缓存、Range 续传、镜像源、HTTP(S) / SOCKS5 代理和按条目清理。
- Doctor 检查内存、磁盘、Linux KVM / Vulkan ICD、Windows WHP 能力及 macOS hypervisor 支持。

**这个版本接入已经置备的完整 iOS VM。** VM 注册和启动已实现；自动固件置备 / 新建向导、
内存保存状态、画面嵌入、MCP 与 CPU 转译仍在后续范围。macOS Reims 配方目前只负责下载并校验运行时，尚未接通 macOS 创建和启动。
不能把本项目安装成功与“任意 IPA 已经能运行”等同；真实兼容性需要客体验证。

## 架构与 UI

先读 [架构](docs/architecture.md) 和 [UI 规范](docs/ui-spec.md)。
完整交接文档现已读取并归档到 [docs/spec](docs/spec/)。架构与设计参数以原文为依据，
当前阶段和原定 v0.1 全部目标之间的差距在验证记录中明确列出。

```text
cmd/sinapis       单个程序：原生窗口 / daemon / CLI
cmd/sinapisctl    精简 CLI 构建入口（Windows 包中的 WSL helper 也叫 sinapis）
internal/desktop UI 状态、页面与后台事件
internal/design  项目独立主题、动效 token、Lucide 图标
internal/ipa     只读归档与应用信息
internal/guest   vphoned HTTP / Linux vsock
internal/workflow UI 与 CLI 共用安装流程
internal/host    环境检查
internal/daemon 本地 IPC、独立后台进程
internal/vm     设备定义、状态与资料库
internal/engine 外部 vphone 引擎 / QMP
internal/store  校验与续传下载缓存
recipes         内置 TOML 版本配方
```

Mujica 固定于 `3c348b5`，不修改 Lyt、Pura 或共享框架目录。
源依赖随本项目 vendor，构建不需要额外授予 CI 读取私有 Mujica 仓库的令牌。

以下为 Linux arm64 离屏渲染的真实启动器界面，未伪造 iOS 运行画面：

![芥绿浅色设备页](docs/screenshots/1280x800-devices-light.png)
![芥绿深色应用页](docs/screenshots/1280x800-apps-dark.png)

## 构建

需要 Go 1.26+。打包脚本另外需要 Python 3。原生 Linux UI 需要 X11 / XCB、Vulkan、
Pango / Cairo；macOS UI 需要在 Mac 上使用 Xcode command-line tools 和 CGO 构建。
Windows UI 使用系统 Win32 / Direct3D / DirectWrite。

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

Windows 包包含本机 `sinapis.exe` 和 Linux CLI helper `wsl/sinapis`。
打包脚本为每个 archive 输出 SHA-256；超过 40 MB 直接报错。
macOS 包中的 `.app` 是开发构建，当前没有 Developer ID 签名或公证。
`.github/workflows/build.yml` 在三种原生 runner 上验证和打包，上传 Actions artifacts，
不会自动公开仓库或发布 release。

## 使用已有 iOS VM

运行时来源和核对提交见 [上游记录](docs/upstream.md)。
先按 vphone-linux / vphone-cli 自己的文档完成 VM 置备并启动；启动器不携带系统镜像。

### Linux / WSL

在完整 iOS VM 已启动、vphoned 使用 CID 3 / 端口 1339 时：

```sh
sinapis doctor
sinapis ios health --endpoint vsock://3:1339
sinapis ipa inspect ./Example.ipa
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis ios launch --endpoint vsock://3:1339 dev.example.app
```

标志放在文件或 bundle ID 参数之前。CLI 正常结果写 stdout，阶段与错误写 stderr；
取消、超时、HTTP / RPC 失败会返回非零退出码。安装已完成但启动失败时，
JSON 结果仍明确保留 `installed: true, launched: false`。

### Windows UI → WSL2 → iOS

1. 按上游文档在 WSL2 中置备并启动 vphone-linux。
2. 将便携包 `wsl/sinapis` 复制到 WSL 的 Linux 文件系统，赋予执行权限。
3. 在 WSL 中运行并保持桥接：

```sh
chmod +x ./sinapis
./sinapis ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

4. 确保 WSL 的 localhost 转发可用；在 Windows 打开 Sinapis，设备页保持
   `http://127.0.0.1:1339` 并执行连接检查。
5. 在应用页选择 Windows 上的 IPA 文件，检查后安装。文件从原生 UI 流式上传，
   不需要把 IPA 手动复制到 WSL。

若连接检查失败，先确认客体已启动、桥接进程在运行、CID 正确以及 WSL 的端口转发可达。
Windows 原生界面与真实 WSL VM 的联调尚未在本开发环境验证。

macOS 可在按上游方式建立显式回环代理之后使用相同 HTTP 地址；
当前版本不假设 vphone-cli 自动向宿主暴露 TCP 1339。

## 资料库与独立后台进程

在 Linux / WSL 中，先登记已有 VM，再按返回的 id 启动：

```sh
sinapis vm create --name myphone --directory /absolute/path/to/vm --runtime /absolute/path/to/vphone-linux --cid 3
sinapis vm list
sinapis vm start VM_ID
sinapis vm log VM_ID
sinapis vm stop VM_ID
```

`vm create` 当前只登记已有 bundle。daemon 按需启动；VM 进程继承独占锁描述符。
进程已创建不等于 iOS 已就绪，状态不会因此自动标为运行成功。
关机先调用 vphoned，Linux 失败后尝试 QMP 正常断电请求；不使用全局进程搜索或强杀。
daemon 异常退出后若原引擎仍占用锁，重启的 daemon 显示需要处理并拒绝重复启动。
这个锁用于防止 Sinapis 的重复启动；不能保护绕过 Sinapis 直接启动的外部实例。

macOS 使用 `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`，
已有 bundle 仍需按照上游工具准备。Windows 的设备页使用 WSL 内的路径；
在引擎与运行时页选择发行版或 helper，留空时尝试使用默认发行版和随包 helper。

## 下载、代理与缓存

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis runtime fetch macos-reims-windows
sinapis runtime fetch --recipe ./custom.toml --mirror https://mirror.example.com/runtime.zip
sinapis cache list
sinapis cache remove SHA256
```

不提供 `--proxy` 时读取 `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY`。
显式代理另支持 `socks5://` 与 `socks5h://`。镜像源仍使用原配方的哈希。
`--cache DIR` 可选择独立缓存。中断后重跑相同命令即可续传；服务器不支持 Range 时重新下载，
错误区间不追加内容。下载和 SHA-256 校验分阶段显示；完成下载不等于运行时已经安装。
`cache remove` 只删除指定哈希，活动下载持有锁时拒绝清理。

## 验证与范围

见 [验证记录](docs/validation.md)。协议测试使用合成 IPA 和模拟 vphoned；
它们验证代码与协议顺序，不能代替真实 iOS 应用运行测试。
便携包 ≤40 MB、冷启动 ≤1 s、空闲内存 ≤80 MB、静止零帧是独立验收项，
没有测试证据时不标记通过。VM 自身的资源消耗单独计量。
