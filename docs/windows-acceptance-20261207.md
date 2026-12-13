# Windows 原生续装与验收 · 2026-12-07

本次使用已经恢复完成的 `E:\Sinapis\VMs\iPhone16`，任务
`71ba9740ed0ba27b166bc7a337321dde`。恢复回执和磁盘继续保留。
本轮新增了 CFW 准备入口、任务输入绑定、SFTP 并行读回与权限更新；服务器验证记录见
[validation.md](validation.md)。Windows 实际续装、首帧、触摸和帧率在此次验收记录。

## 更新程序与组件

将本次验收 ZIP 完整解压到新目录。包内包含 GUI、CLI、原生帧采集器和 Python 验收脚本，
源码提交及逐文件摘要见 `BUILD.json`。脚本需要 Python 3.11 或更新版本。
确认旧准备任务与 QEMU 均已停止，关闭旧 UI 及空闲 daemon；后续从此目录运行新版 CLI。
第一次调用可自动启动新版 daemon，控制目录继续使用 `$env:APPDATA\sinapis`，由其设置
读取 E 盘数据目录。

固件助手使用 [eeb4bf4 构建](https://github.com/Kuddev/sinapis/actions/runs/47657919596) 的
Windows 产物；下载后先核对同次构建的 `SHA256SUMS`，完整保留 DLL 和许可证。
助手帮助应包含 `patch-preboot` 与 `patch-guest-executable`。已有 GUI/CLI 包中的
引擎继续按任务固定路径加载；[新引擎构建](https://github.com/Kuddev/sinapis/actions/runs/47659242549)
包含 GEXIT 优化，替换时记录实际引擎来源和归档哈希。

## 准备最后四项组件

在解压目录执行，助手和 donor 路径按现场位置替换：

```powershell
.\sinapisctl.exe ios prepare-guest `
  --payload 'E:\Sinapis\guest-preparation\cfw\bulk-payload.json' `
  --originals 'E:\Sinapis\guest-preparation\guest-original' `
  --firmware-helper 'E:\Sinapis\firmware\sinapis-firmware.exe' `
  --donor 'E:\Sinapis\firmware-stage\DeviceTree.d47ap.im4p' `
  --output 'E:\Sinapis\guest-preparation\cfw\payload.json'
```

成功后保留 `payload.json` 和同目录生成的 `guest-prepared-*`。已经生成的清单不能覆盖；
查看命令返回的记录路径及四个原件摘要。多个 Preboot 候选、版本或哈希不符时先处理错误。

## 绑定并续跑

以下公钥、密码文件路径替换为本次 SSH ramdisk 制备时保存的实际文件。脚本只把路径
写入新输入文件，调用 `task attach-install` 再调用 `task resume`。

```powershell
python .\scripts\accept_native.py resume `
  --cli .\sinapisctl.exe --control-dir "$env:APPDATA\sinapis" `
  --task 71ba9740ed0ba27b166bc7a337321dde `
  --restore-directory 'E:\Sinapis\guest-preparation\SSH_Restore' `
  --host-key-file 'E:\SinapisSecrets\ramdisk-host.pub' `
  --password-file 'E:\SinapisSecrets\ramdisk-password' `
  --payload-manifest 'E:\Sinapis\guest-preparation\cfw\payload.json' `
  --evidence 'E:\Sinapis\restore-debug\acceptance-20261207\resume-01'
```

证据目录必须为新目录。`acceptance.json` 保存各命令耗时和退出状态，标准输出和错误
分别保存。任务仍为 waiting/failed、安装或首次启动步骤未完成时，脚本退出 1 并保留记录。
绑定只修改输入，原输入备份位于 `preparation/TASK_ID/inputs.before-guest-install.json`；
恢复步骤仍应为 completed，恢复成功回执的内容应保持不变。

绑定完成后，无论中断发生在上传、首次启动还是完成设置，均使用 `--resume-only` 接续。
它直接读取任务保存的输入，继续记录验收证据；安装器沿用已校验文件，已完成的恢复和安装
步骤不重复执行。每次选新的证据目录：

```powershell
python .\scripts\accept_native.py resume --resume-only `
  --cli .\sinapisctl.exe --control-dir "$env:APPDATA\sinapis" `
  --task 71ba9740ed0ba27b166bc7a337321dde `
  --evidence 'E:\Sinapis\restore-debug\acceptance-20261207\resume-02'
```

也可直接使用 CLI：

```powershell
.\sinapisctl.exe task resume --data-dir "$env:APPDATA\sinapis" 71ba9740ed0ba27b166bc7a337321dde
```

## 应用与真实画面

使用项目自编的 Hello IPA，路径按现有文件位置替换：

```powershell
python .\scripts\accept_native.py verify `
  --cli .\sinapisctl.exe --control-dir "$env:APPDATA\sinapis" `
  --vm-directory 'E:\Sinapis\VMs\iPhone16' `
  --ipa 'E:\Sinapis\samples\SinapisHello.ipa' `
  --evidence 'E:\Sinapis\restore-debug\acceptance-20261207\verify-01'
```

脚本按 VM 目录选择唯一设备，查询健康状态并等待客体确认解锁，核对 IPA 身份，分别检查 Installed、Launched、
Frontmost，再独立查询前台、保存小于 1 MiB 的 `hello.jpg` 和五秒应用日志。进程启动成功
但前台未确认时仍记为失败，已取得的部分结果保留。

重启后停在锁屏时，也可单独运行 `sinapisctl.exe ios unlock --endpoint ENDPOINT`。
该命令最多等待五分钟，只有客体明确返回 `locked: false` 才成功；`--timeout` 可缩短等待。
JSON 命令的进度写入标准错误，验收脚本保存至对应的 `*.stderr.log`，续装期间可查看
`resume.stderr.log` 中的文件序号、上传与读回字节进度。

随后打开新版 `sinapis.exe` 的设备视图，确认实际 Hello 界面，点击三次看到 `Taps: 3`。
记录重启后的首次启动、热启动、Settings 上下滑动及点击到画面变化的延迟。
本轮 16 请求读取的协议基准约为串行策略的十一倍；实机 CFW 读回和动态帧率分别记录。

需要测量共享帧变化率和输入延迟时，关闭设备视图后使用包内 `sinapis-frame-capture.exe`，
指定该 QEMU 进程的本机 QMP 地址、现有 bundle 和新的证据目录。
[采集命令及统计口径](../scripts/ios-engine/README.md#capture-a-running-guest-frame) 已随包提供。
检查截图是实际目标界面；120 Hz 声明、帧发布率和内容变化率分别报告。
