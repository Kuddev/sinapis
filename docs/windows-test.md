# Windows 原生运行与验收

Windows 启动器、daemon、QEMU 和 Apple-PV 渲染器均运行在本机。控制使用命名管道和
回环 QMP，画面使用共享内存，IPA 经本机转发的客体通道安装。默认流程不需要 WSL。
Windows 实机验收由用户执行；Linux 的实际帧率记录见 [validation.md](validation.md)。

## 解压开发包

启动器 ZIP 包含 `sinapis.exe`、终端入口 `sinapisctl.exe`、`BUILD.json` 和许可证。
完整解压到可写目录，例如 `D:\Apps\Sinapis`。另将同批原生引擎解压到
`D:\Apps\Sinapis\engine`，保留其 DLL、`manifest.json`、来源及许可证。
引擎目录包含 `qemu-system-aarch64.exe`、`qemu-img.exe`、`reims_vgpu_c.dll` 和 Vulkan loader；
显卡的 Vulkan 驱动由宿主提供。

在 PowerShell 中核对 ZIP 与随包 SHA-256 清单，再运行环境检查：

```powershell
Get-FileHash .\sinapis-0.1.1-preview-windows-amd64.zip -Algorithm SHA256
Set-Location D:\Apps\Sinapis
$env:SINAPIS_DATA_DIR = 'D:\SinapisData'
.\sinapisctl.exe doctor
.\sinapis.exe
```

两个入口使用同一个数据目录。程序关闭窗口后保留 daemon 与正在运行的 VM。
开发包未签名，版本和源提交以各自的 `BUILD.json`、引擎清单为准。

## 登记准备好的 VM

当前 Windows 固件助手提供原生组件补丁命令，完整 IPSW 组装和文件系统置备尚未闭环。
本轮原生画面与 IPA 验收使用准备好的 iOS VM bundle。系统镜像不随启动器分发。

把 bundle 放在本机可写目录，例如 `D:\SinapisVMs\iPhone16`。从其他系统转移时，须带齐
引导固件、NVRAM、ECID、磁盘及 backing 文件，并消除 Linux 符号链接和绝对 backing 路径。
使用引擎自带的 `qemu-img.exe info --backing-chain` 检查实际磁盘链。

```powershell
.\sinapisctl.exe vm create --engine sinapis-ios --name 'iPhone 16' `
  --directory 'D:\SinapisVMs\iPhone16' --runtime 'D:\Apps\Sinapis\engine' `
  --cpus 6 --memory-gib 4 --disk-gib 32 --cid 3
.\sinapisctl.exe vm list
```

资源值须与实际 bundle 相符。把返回的设备 ID 保存为 `$vmId`，然后启动：

```powershell
$vmId = '替换为返回的设备 ID'
.\sinapisctl.exe vm start $vmId
.\sinapisctl.exe vm list
.\sinapisctl.exe vm log $vmId
```

`starting` 表示引擎已启动，`running` 和“客体代理已确认就绪”来自实际客体响应。
`vm list` 中的 `endpoint` 是本次启动的本机地址；重启后重新读取。不要同时通过其他
脚本打开同一磁盘。桌面资料库中的设备进入运行状态后，打开设备视图检查真实画面。
重启后若显示锁屏，先从客体屏幕底部上滑解锁，确认出现主屏，再安装或启动应用。
锁屏期间的启动和前台查询可能超时；客体健康响应确认的是代理可访问。

## IPA 和调试

将 `vm list` 返回的地址赋给 `$endpoint`。以下命令使用随仓库构建的 Hello 样例，
实际应用替换 IPA 路径和 bundle ID。

```powershell
$endpoint = '替换为本次启动的 endpoint'
.\sinapisctl.exe ios health --endpoint $endpoint
.\sinapisctl.exe ipa inspect .\SinapisHello.ipa
.\sinapisctl.exe ios install --endpoint $endpoint --launch --timeout 10m .\SinapisHello.ipa
.\sinapisctl.exe ios foreground --endpoint $endpoint
.\sinapisctl.exe ios apps --endpoint $endpoint --filter running
.\sinapisctl.exe ios screenshot --endpoint $endpoint --output .\hello.jpg
.\sinapisctl.exe ios logs --endpoint $endpoint --process SinapisHello --seconds 10
.\sinapisctl.exe ios crashes --endpoint $endpoint --bundle-id dev.sinapis.hello
.\sinapisctl.exe ios terminate --endpoint $endpoint dev.sinapis.hello
.\sinapisctl.exe ios launch --endpoint $endpoint --timeout 2m dev.sinapis.hello
```

截图输出需为新文件。也可把 IPA 拖到运行中的设备卡片或设备视图，安装卡分别显示上传、
安装和启动结果。安装成功、进程启动、前台确认分别核对；前台确认需要客体的实际响应。

## 实机验收记录

记录 Windows 版本、CPU/GPU、Vulkan 驱动、启动器和引擎提交、客体版本及 IPA 版本。

- 打开桌面后不移动鼠标，设备列表正常出现；打开设备视图可以看到真实 iOS。
- Hello 点击三次，计数从 0 变成 3；设置页上滑、下滑均改变实际画面。
- IPA 拖入后完成上传、安装、启动；命令行可查询前台、停止应用、重新启动及导出截图和日志。
- 关闭窗口后 VM 继续运行，重新打开能连接同一设备；正常停止后可再次启动。
- 分别记录冷启动、热启动、输入到首个可见变化的延迟，以及持续滑动的实际内容变化率。
- 分开记录启动器和 QEMU 的 CPU、内存；静止画面、最小化后的呈现和订阅行为另测。

显示器声明 120 Hz、订阅上限 120 FPS 与真实应用达到 120 FPS 是三个不同的测量项。
帧采集工具及统计口径见 [原生引擎说明](../scripts/ios-engine/README.md#capture-a-running-guest-frame)。

## 故障定位

| 现象 | 检查 |
| --- | --- |
| 原生引擎显示组件尚未就绪 | 核对是否使用同批引擎及其完整 capability 清单 |
| 缺少 DLL 或 Vulkan 初始化失败 | 保留引擎全部文件，核对宿主显卡驱动；查看引擎日志 |
| 有画面但点击无效 | 查看客体触屏枚举与重连错误；启动器会恢复原内置 USB 端口 |
| 启动后仍为 starting | 查看串口/引擎日志和客体健康响应，确认不是磁盘写满 |
| 安装完成但启动未确认 | 单独查询前台，再使用 launch 重试，保留安装成功状态 |
| 设备被占用 | 确认旧引擎是否仍在运行，避免同一磁盘被重复打开 |

“高级 → 查看日志”读取引擎日志；日志抽屉可导出诊断包。
