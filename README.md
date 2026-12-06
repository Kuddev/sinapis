# Sinapis · 芥子

[English](README.en.md)

Sinapis 是 Go + Mujica 原生虚拟机启动器，取“芥子纳须弥”：安装包保持轻巧，运行时与系统镜像
按需准备。`v0.1.0-preview` 面向 Windows x64，兼顾 Linux 与 macOS Apple Silicon。
仓库及预览版保持私有。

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
macOS Reims/VZ 生命周期、完整 VM 保存状态、嵌入画面和 MCP 仍未实现。
已接入的 VM/IPA 路径通过协议与进程测试，真实 iOS 运行待目标宿主验收。

## Windows 使用

便携包包含 `sinapis.exe` 和 `wsl/sinapis`。Windows 窗口使用原生 Win32/Direct3D/DirectWrite，
vphone-linux 在 WSL2 内运行。VM 目录与运行时路径填写 WSL 的 Linux 路径。

1. 按 [vphone-linux WSL 指引](https://github.com/YahiaAngelo/vphone-linux/blob/main/docs/WSL.md)
   准备 WSL2、运行时和完整 iOS VM。
2. 将随包 `wsl/sinapis` 复制到 WSL 文件系统并赋予执行权限，在设置中填入 helper 的 Linux 路径。
3. 在资料库选择“连接已有设备”，填写 VM 目录、运行时路径与客体代理地址，登记后刷新资料库。
4. 启动设备。vphoned 就绪后，在 WSL 保持下列桥接进程运行：

```sh
sinapis ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

Windows 设备的客体代理填写 `http://127.0.0.1:1339`。WSL localhost 转发可达后，在设备详情
选择本机 IPA，点击“检查应用”和“安装 IPA”。完整路径与故障定位见 [操作说明](docs/windows-test.md)。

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
发布包的下载地址、目标架构和校验值以私有 Release 的实际附件为准。

Mujica 固定 `sinapis-polish` 提交 `412bbbb` 并 vendor 源码，构建不需要私有依赖令牌。
Lyt/Pura 兼容验证与本机性能结果见 [验证记录](docs/validation.md)。1000 设备资料库的本机
预热绘制约 0.50ms、零堆分配；原生宿主启动、内存和 GPU 指标另行验收。

- [架构](docs/architecture.md) · [UI 标准实施表](docs/ui-spec.md) · [Mujica 集成](docs/mujica-ui.md)
- [AI 接口契约草案](docs/ai-api.md) · [上游记录](docs/upstream.md) · [第三方声明](THIRD_PARTY_NOTICES.md)

Sinapis 源码采用 Apache-2.0。运行时按各自许可处理；安装包不包含 guest 系统镜像。
