# Windows 安装与验收

目标是用 Windows 原生 Sinapis 窗口管理 WSL2 中的已有 iOS VM，并把 Windows 上的 IPA
安装到客体。当前自动下载固件并创建完整 iOS 系统尚未接通，需要先按上游准备 VM。

## 打开便携包

从私有 Release 取得 Windows amd64 ZIP 与同名 SHA-256 文件，完整解压到可写目录，例如
`D:\Apps\Sinapis`。目录中应包含 `sinapis.exe`、`wsl\sinapis`、`BUILD.json` 和许可文件。
保留 `wsl` 子目录。

双击 `sinapis.exe`，完成欢迎、环境检测与数据目录选择。该数据目录是 Windows 本机目录，
用于启动器数据和缓存；iOS VM 放在 WSL 的 Linux 文件系统。开发包当前未签名。

可在解压目录的 PowerShell 中运行：

```powershell
Get-FileHash .\sinapis-0.1.0-preview-windows-amd64.zip -Algorithm SHA256
.\sinapis.exe doctor | Out-Host
```

校验时使用实际 ZIP 路径，输出应与 SHA-256 文件一致。Doctor 展示当前检测结果和修复建议，
不会自动调整 Windows 的虚拟化或安全设置。磁盘检测目前读取主目录所在分区；
如果数据目录放在其他盘，请同时确认该盘空间。

## 准备 WSL 里的 iOS VM

按 [vphone-linux 的 WSL 文档](https://github.com/YahiaAngelo/vphone-linux/blob/main/docs/WSL.md)
和 [创建流程](https://github.com/YahiaAngelo/vphone-linux/blob/main/docs/CREATE-ON-LINUX.md)
完成运行时构建与 VM 置备。使用上游明确支持的发行版与版本；已有可运行 VM 可以直接复用。

记下两条绝对路径：

| 内容 | 示例 |
| --- | --- |
| vphone-linux 运行时目录，包含 `run-vphone.sh` | `/home/yourname/vphone-linux` |
| VM bundle，包含 `Disk.img`、`nvram.bin`、`ecid` | `/home/yourname/vphone-linux/vms/YourPhone` |

首次准备会下载大体积固件。x86 主机执行 ARM iOS 使用 TCG，启动与冷启动应用需要等待；
运行时的实际日志会持续显示进度。

## 配置 helper 与登记设备

在 WSL 终端中，将便携包 helper 复制到 Linux 目录。以下路径对应前面的解压位置：

```sh
mkdir -p "$HOME/.local/bin"
cp /mnt/d/Apps/Sinapis/wsl/sinapis "$HOME/.local/bin/sinapis"
chmod +x "$HOME/.local/bin/sinapis"
"$HOME/.local/bin/sinapis" doctor
```

在 Windows Sinapis 的“设置 → 网络”填写：

- WSL 发行版：实际发行版名称，留空使用默认发行版。PowerShell 的 `wsl --list --verbose`
  可以查看名称与是否为 WSL2。
- WSL helper 路径：例如 `/home/yourname/.local/bin/sinapis`。

保存设置后，在资料库选择“连接已有设备”，填写设备名称、上面两条 Linux 路径。
首台设备使用客体 CID 3，Windows 客体代理填写 `http://127.0.0.1:1339`。
加入资料库后点击“刷新”，再点击“启动”。

如需在 WSL 中用 CLI 登记，同一操作为：

```sh
"$HOME/.local/bin/sinapis" vm create --name myphone --directory /home/yourname/vphone-linux/vms/YourPhone --runtime /home/yourname/vphone-linux --cid 3 --endpoint http://127.0.0.1:1339
"$HOME/.local/bin/sinapis" vm list
```

替换示例路径。`vm create` 在这里登记已有文件。不要同时用上游脚本启动同一磁盘。

## 连接客体并安装 IPA

设备启动后，在 WSL 终端检查 vphoned：

```sh
"$HOME/.local/bin/sinapis" ios health --endpoint vsock://3:1339
```

返回健康响应后，保持以下进程运行：

```sh
"$HOME/.local/bin/sinapis" ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

在 Windows 设备的连接检查中使用 `http://127.0.0.1:1339`。然后打开设备详情的“概览”：

1. 点击“选择 IPA”，选 Windows 本机文件。
2. 点击“检查应用”，查看归档检查结果。
3. 选择是否安装后启动，点击“安装 IPA”。上传进度来自实际传输字节。
4. 在引擎的独立窗口查看应用。反馈区分别显示安装成功、进程启动、前台显示确认或具体错误。

本流程需要可由当前客体安装的 IPA。安装包不提供 App Store 解密或账户服务。

## 遇到问题

| 现象 | 下一步 |
| --- | --- |
| 找不到 WSL helper | 确认设置中的 Linux 绝对路径存在且可执行 |
| 运行时或 VM 文件不完整 | 检查 `run-vphone.sh`、QEMU 构建产物和 VM bundle 路径 |
| `vsock` 健康检查失败 | 确认 iOS 已启动、vphoned 已就绪、CID 与运行时一致 |
| WSL 内健康正常，Windows 连接失败 | 确认 bridge 仍运行及 WSL localhost 转发可用；检查端口冲突 |
| 设备显示需要处理且拒绝启动 | 查看引擎日志，确认旧实例是否仍持有该 VM；不要重复启动同一磁盘 |
| 已安装但应用未出现在前台 | 查看启动结果中的 warning，在独立控制台确认应用状态 |
| 下载中断 | 在运行时页继续下载，或重新执行相同 `runtime fetch` 命令 |

“高级 → 查看日志”可读取引擎日志；日志抽屉的“导出诊断包”保存脱敏的配置和状态摘要。

## 验收记录

逐项记录 Windows 版本、CPU/GPU、WSL 发行版、运行时提交、客体版本及 IPA 名称/版本：

- 两种窗口尺寸与浅深主题下可以导航、选择文件、修改设置；Tab 可操作，Escape 关闭弹窗。
- 下载取消后能够续传并通过 SHA-256 校验，错误原因在界面可见。
- 同一 VM 重复启动被拒绝；关闭 Sinapis 窗口后引擎继续运行，重新打开可刷新状态。
- 真实 IPA 安装和前台启动分别记录结果。
- 原生首帧 ≤200ms、可交互 ≤1s、空闲内存 ≤80MB、静止/遮挡零帧和 120Hz 帧时间单独测量；
  这些数值只计启动器，不包含 QEMU、WSL 和客体。

本开发主机已经完成的测试见 [validation.md](validation.md)。
