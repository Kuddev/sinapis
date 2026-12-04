# Sinapis · 芥子

Go + Mujica 原生虚拟机启动器的独立项目，取“芥子纳须弥”。当前为 **v0.1 开发预览**，
仓库保持 private。先完成 UI 架构与完整 iOS VM 的应用安装路径，再扩展自动置备。

## 当前可用

- 原生设备、应用、环境、设置四页；芥绿浅 / 深色、Classic 与减少动态效果。
- 读取 IPA 的 XML / binary Info.plist，显示应用信息，拒绝无效归档与模拟器包。
- 通过 vphoned 流式上传 IPA、在 iOS 客体安装，并可选择立即启动。
- Linux / WSL 的直接 vsock 客户端，以及 Windows UI 使用的回环 HTTP 桥接。
- CLI、可取消后台任务、真实上传进度、明确的错误和部分成功反馈。

**这个版本接入已经置备并启动的完整 iOS VM。** 尚未实现自动固件下载 / VM 创建向导、
VM 磁盘所有权与进程管理、保存运行状态、画面嵌入、MCP 或自研 CPU 转译。
不能把本项目安装成功与“任意 IPA 已经能运行”等同；真实兼容性需要客体验证。

## 架构与 UI

先读 [架构](docs/architecture.md) 和 [UI 规范](docs/ui-spec.md)。
输入依据为用户提供的方案摘要；三份完整交接文档暂时没有当前账号的读取权限，
未从摘要得到的细节在规范中标为本项目的初始值。

```text
cmd/sinapis       原生窗口
cmd/sinapisctl    CLI / WSL 桥接
internal/desktop UI 状态、页面与后台事件
internal/design  项目独立主题、动效 token、Lucide 图标
internal/ipa     只读归档与应用信息
internal/guest   vphoned HTTP / Linux vsock
internal/workflow UI 与 CLI 共用安装流程
internal/host    环境检查
```

Mujica 固定于 `3c348b5`，不修改 Lyt、Pura 或共享框架目录。
源依赖随本项目 vendor，构建不需要额外授予 CI 读取私有 Mujica 仓库的令牌。

以下为 Linux arm64 离屏渲染的真实启动器界面，未伪造 iOS 运行画面：

![芥绿浅色设备页](docs/previews/devices-light.png)
![芥绿深色应用页](docs/previews/apps-dark.png)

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

Windows 包同时包含本机 `Sinapis.exe`、`sinapisctl.exe` 和 `wsl/sinapisctl`。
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
sinapisctl doctor
sinapisctl ios health --endpoint vsock://3:1339
sinapisctl ipa inspect ./Example.ipa
sinapisctl ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapisctl ios launch --endpoint vsock://3:1339 dev.example.app
```

标志放在文件或 bundle ID 参数之前。CLI 正常结果写 stdout，阶段与错误写 stderr；
取消、超时、HTTP / RPC 失败会返回非零退出码。安装已完成但启动失败时，
JSON 结果仍明确保留 `installed: true, launched: false`。

### Windows UI → WSL2 → iOS

1. 按上游文档在 WSL2 中置备并启动 vphone-linux。
2. 将便携包 `wsl/sinapisctl` 复制到 WSL 的 Linux 文件系统，赋予执行权限。
3. 在 WSL 中运行并保持桥接：

```sh
chmod +x ./sinapisctl
./sinapisctl ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

4. 确保 WSL 的 localhost 转发可用；在 Windows 打开 Sinapis，设备页保持
   `http://127.0.0.1:1339` 并执行连接检查。
5. 在应用页选择 Windows 上的 IPA 文件，检查后安装。文件从原生 UI 流式上传，
   不需要把 IPA 手动复制到 WSL。

若连接检查失败，先确认客体已启动、桥接进程在运行、CID 正确以及 WSL 的端口转发可达。
Windows 原生界面与真实 WSL VM 的联调尚未在本开发环境验证。

macOS 可在按上游方式建立显式回环代理之后使用相同 HTTP 地址；
当前版本不假设 vphone-cli 自动向宿主暴露 TCP 1339。

## 验证与范围

见 [验证记录](docs/validation.md)。协议测试使用合成 IPA 和模拟 vphoned；
它们验证代码与协议顺序，不能代替真实 iOS 应用运行测试。
便携包 ≤40 MB、冷启动 ≤1 s、空闲内存 ≤80 MB、静止零帧是独立验收项，
没有测试证据时不标记通过。VM 自身的资源消耗单独计量。
