# 原生 iOS 准备驱动

daemon 将 `provision` 请求交给本驱动，顺序建立 VM bundle、取得固件、校验机型、
合并 iPhone/cloudOS 恢复树，并调用固定版本的原生固件助手。任务和输入清单持久化，
重试沿用首次选定的输入。提供 `restore_helper` 后，驱动启动独立原生恢复引擎，
通过 VUSB/usbmux 执行系统恢复。提供 `guest_install` 后继续启动已准备的 SSH ramdisk、
安装已处理的 CFW 文件、准备根快照/NVRAM，正常启动后等待代理、数据迁移和解锁响应。
正常启动前会将 iOS 26 的 LLB 缩放设为输入清单中的 `scale`，使 `gfx-res` 的像素尺寸
对应完整的 393×852 点屏幕。

在已安装原生引擎和 Linux 固件助手的宿主上运行：

```sh
sinapis vm provision --data-dir /data/sinapis \
  --inputs /data/sinapis/inputs.json \
  --directory /data/sinapis/iphone16 --version 26.6.2 --scale 2
```

`--scale` 可选 1、2 或 3；省略或设为 0 时保留输入清单中的 `scale`。

输入清单示例，路径换成宿主上的实际文件：

```json
{
  "schema": 1,
  "version": "26.6.2",
  "model": "iPhone17,3",
  "runtime": "/data/engine",
  "firmware_helper": "/data/firmware/sinapis-firmware",
  "restore_helper": "/data/restore/sinapis-restore-core",
  "open_avb": "/data/roms/OpenAVB.bin",
  "open_sep": "/data/roms/OpenSEP.bin",
  "iphone": {"path": "/data/downloads/iphone.ipsw"},
  "cloudos": {"path": "/data/downloads/cloudos.ipsw"},
  "scale": 1,
  "display_hz": 120
}
```

每个固件输入选择一种形式：

- `path`：本地 IPSW。可附 `sha256`；没有预期哈希时，只记录观察到的哈希。
- `object`：`store.Artifact` 描述的固定哈希下载，使用现有下载缓存和代理。
- `directory`：专门用于本任务的预解包目录。驱动校验后将整个目录移入任务工作区，
  因此必须与工作区位于同一文件系统，原路径随后消失。此形式不接受归档的 `sha256`。

首次运行将清单保存为 `preparation/<task-id>/inputs.json`；更改原清单不影响重试。
VM 的 `sinapis-bundle.json` 记录所属任务，其他任务不能接管已有 VM。
固件步骤在 `firmware.partial` 中执行，成功后原子发布为 `firmware`。
ZIP 输入重试时重新解包；预解包目录重试时保留补丁器的原始组件和工作文件。
`sinapis task resume|retry|cancel --data-dir /data/sinapis TASK_ID` 通过 daemon API
操作持久化任务，`TASK_ID` 来自准备命令返回的任务结果。

恢复会持有 `.sinapis-owner.lock`，拒绝同时启动另一台使用此 bundle 的引擎。
失败后重试恢复会清空此任务的 `Disk.img`、`nvram.bin` 和 `SEPStorage`，保留大小，
从 DFU 重新恢复。已有磁盘 overlay 的 bundle 拒绝重置。
恢复工具成功且引擎完成 QMP 退出后写入 `preparation/<task-id>/restore.json`；
续跑复核任务、ECID 和固件凭据，成功的恢复不重复执行。
`recovery-engine.log` 保存最多 8 MiB 串口/引擎诊断，工具进度保存在任务日志。
恢复默认最多两小时；`restore_timeout_seconds` 可设置为 1–86400 秒。
取消会终止本次恢复工具和引擎，任务保存为可续跑状态。
空盘重试和恢复前等待 DFU 沿用
[vphone-linux 5c4e0ec 的创建流程](https://github.com/YahiaAngelo/vphone-linux/blob/5c4e0ec33c0189ee10d484d965848b3b9d37e39f/setup/create-vm.sh)，
磁盘与进程所有权由 Go daemon 管理。

Windows 使用同一命令和输入格式，路径改为本机绝对路径，工具名带 `.exe`。
恢复阶段使用 headless 引擎，因此不会把恢复过程标成图形桌面已就绪。

固件助手必须支持 `patch-firmware` 和所选版本的完整补丁流程。Windows 的组件助手
仅提供单个组件命令，尚不能执行这一完整步骤。真实固件处理还需要对应助手的宿主工具。

## 已准备的 SSH ramdisk 与 CFW 文件

在输入清单加入下列字段。SSH 恢复目录须已包含 ramdisk、对应 trust cache、research
restore kernel 和 TXM 补丁，且与完整恢复目录分开保存。SSH 公钥必须来自该 ramdisk
制备过程；密码文件放在工作区外，任务记录只保存路径和公钥指纹。

```json
"guest_install": {
  "restore_directory": "E:\\Sinapis\\staging\\SSH_Restore",
  "host_key_file": "E:\\SinapisSecrets\\ramdisk-host.pub",
  "password_file": "E:\\SinapisSecrets\\ramdisk-password",
  "payload_manifest": "E:\\Sinapis\\staging\\cfw\\payload.json"
}
```

`payload.json` 使用 `schema: 1`，包含与已恢复 iPhone 一致的 `model`、`version`、`build`，
以及 `files`。每个文件声明相对清单目录的 `source`、客体挂载卷上的绝对 `target`、
字节数 `bytes`、小写 SHA-256 `sha256`、十进制权限 `mode`（0755 写为 493）。
替换已有文件必须提供其原始 `previous_sha256`；新文件省略此字段。
目标只允许位于 System `/mnt1`、Data `/mnt2`、Preboot `/mnt6`、xART `/mnt7`。

CFW 文件集必须事先完成补丁和签名，包括 launchd、vphoned、其 LaunchDaemon 与 launchd
缓存、完整 AppleParavirtGPUMetalIOGPUFamily bundle、Preboot 组件，以及对应版本所需的
Cryptex、共享缓存和 guest dylibs。上传器不生成这些内容。下面展示单项格式；实际清单须列出完整文件集，哈希和大小须由文件生成：

```json
{
  "schema": 1,
  "model": "iPhone17,3",
  "version": "26.6.2",
  "build": "23G90",
  "files": [
    {"source": "system/usr/bin/vphoned", "target": "/mnt1/usr/bin/vphoned",
     "sha256": "实际文件的64位十六进制摘要", "bytes": 1234, "mode": 493}
  ],
  "directories": [
    {"path": "/mnt1/System/Cryptexes/OS", "replace_symlink_target": "恢复后该链接的实际目标"}
  ],
  "aliases": [
    {"path": "/mnt1/vh", "target": "/usr/lib/launchdhook-vphone.dylib"}
  ]
}
```

目录声明按父目录先于子目录排序。`replace_symlink_target` 仅允许替换匹配的原始链接。
`aliases` 可为绝对或相对 System 路径；替换已有别名需声明 `previous_target`，目标必须由
文件集提供。每个文件上传后读回并核对哈希，再原子替换；重试跳过已经匹配的文件。
权限设置或替换失败后留下的完整暂存文件会先读回校验，通过后继续提交，避免重复上传
大文件。上传与读回日志包含文件序号、客体路径及已处理字节数。

### 补齐已提取的 iOS 26.6.2 文件集

`ios prepare-guest` 为 iPhone17,3 / 26.6.2 / 23G90 的基础 CFW 清单补入 Preboot、
seputil、launchd_cache_loader 和 mobileactivationd。基础清单须已包含处理和签名完成的
launchd、vphoned、LaunchDaemon/launchd 缓存、GPU bundle，以及所需的 Cryptex 和 dylib。
这四个待处理文件不应预先出现在基础清单中。

`--originals` 目录保存从同一已恢复客体读取的原件，保留 `mnt1/…`、`mnt6/…` 路径，
包括 SystemVersion.plist。程序从 `mnt6/*/usr/standalone/firmware/devicetree.img4`
选择唯一原件；多份候选需先整理成该客体的独立原件目录。
`--donor` 指向原始 iPhone17,3 DeviceTree IM4P，固件助手须支持 `patch-preboot`
和 `patch-guest-executable`。

```powershell
.\sinapisctl.exe ios prepare-guest `
  --payload 'E:\Sinapis\guest-preparation\cfw\bulk-payload.json' `
  --originals 'E:\Sinapis\guest-preparation\guest-original' `
  --firmware-helper 'E:\Sinapis\firmware\sinapis-firmware.exe' `
  --donor 'E:\Sinapis\firmware-stage\DeviceTree.d47ap.im4p' `
  --output 'E:\Sinapis\guest-preparation\cfw\payload.json'
```

路径按实际组件位置替换。输出必须是与基础清单同目录的新文件；目录所在文件系统须支持
硬链接（Windows NTFS 支持）。该命令在本机处理文件，无需运行 daemon 或 VM。
基础文件沿用相对路径；新文件、原件副本和 `preparation.json` 保存在同目录下新建的
`guest-prepared-*` 目录。该目录须随最终清单保留。

成功时标准输出返回清单路径、记录路径、实际 Preboot 目标、总文件数和总字节数；
助手日志写入标准错误。四项替换的 `previous_sha256` 来自原件副本，最终清单通过安装器
共用的完整性校验后才发布。处理失败或取消时清理本次生成目录，已有清单继续保留。
将返回的清单路径作为下方安装输入中的 `payload_manifest`。

### 绑定输入并续跑既有任务

系统恢复已完成、任务停在 `install` 时，把上文 `guest_install` 的四个字段保存为
单独的 UTF-8 JSON 文件（对象本身，不带外层 `guest_install`）。通过 daemon 绑定：

```powershell
.\sinapisctl.exe task attach-install --data-dir "$env:APPDATA\sinapis" `
  --inputs 'E:\Sinapis\guest-preparation\install.json' TASK_ID
.\sinapisctl.exe task resume --data-dir "$env:APPDATA\sinapis" TASK_ID
```

`--data-dir` 指向该桌面实例的 daemon 控制目录；准备数据目录由其设置读取。GUI、CLI 和
daemon 应使用包含 `attach-install` 的同一版程序。绑定本身保存输入并返回 waiting，
`resume` 才开始安装。

绑定同时持有任务锁和 VM 锁，复核已完成步骤、VM/ECID、恢复回执、固件凭据、SSH 恢复树、
公钥和 CFW 全部文件。原输入保存在 `preparation/TASK_ID/inputs.before-guest-install.json`；
新输入与三项内容摘要在 `inputs.json` 中一起原子保存，密码仅保存文件路径。
重复绑定同一输入可重试；不同路径或内容被拒绝。安装启动后再次核对恢复回执和绑定摘要，
复用已完成恢复，继续已有的逐文件校验及重试。其余操作见
[Windows 交接](../../docs/handoff-20261206-native-ios.md#5-下次按此顺序推进到真实画面)。

已完成 CFW 的原生 VM 可直接走已有登记/启动入口：

```sh
sinapis vm create --data-dir DATA --engine sinapis-ios --directory BUNDLE --runtime ENGINE --memory-gib 4 --cpus 4 --cid 3
sinapis vm start --data-dir DATA VM_ID
sinapis vm list --data-dir DATA
```

登记不会重做恢复或清空磁盘。daemon 将进程创建显示为 starting，客体健康检查成功后转为
running 并开放 IPA 安装能力，首次健康等待最多四十五分钟；运行中设备的 Endpoint 可用于
`sinapis ios install --endpoint ENDPOINT --launch APP.ipa`。Windows/Linux 的默认引擎为
`sinapis-ios`，登记参数会保留指定的 CID、CPU 和内存。

安装总时限两小时，SSH 就绪最多等待三十分钟；正常首启和数据迁移各最多四十五分钟。
`install.json` 分别记录文件校验与磁盘启动准备，`boot.json` 分别记录 guest-ready、迁移和
解锁。只有客体 `/v1/health` 明确成功才确认 guest-ready；画面由已有共享帧链路发布。

安装器确认卷已卸载且 ramdisk 引擎正常退出后，在 `install.json` 写入 `RamdiskStopped`，
然后离线切换根快照和设置 NVRAM。这两项操作中断后，续跑持有 VM 磁盘锁重放快照日志并
完成 NVRAM，保持磁盘离线，避免重新挂载改变日志所绑定的 APFS 元数据。

收尾按固定上游同步后卸载 Data、Preboot、System；xART 仍由 SEP 使用，保留到引擎正常退出。
2026-12-07 Windows 实测中，额外卸载 xART 会在其余三卷卸载成功后返回错误，阻止正常启动准备。
`GuestFilesVerified` 已绑定任务、ECID 与输入摘要，且文件安装器在写回执前已经成功执行 sync；
因此该回执存在时，续跑保留文件阶段，重新检查客体版本并处理目录、别名和 gigalocker，随后
继续同步、卸载与引擎退出。只有 `RamdiskStopped` 才允许直接进入离线快照准备。

本路径的宿主进程、协议、文件校验和任务测试已通过，真实 SSH/CFW 安装和 iOS 首帧待目标宿主验证。

已有混合、补丁完成的恢复树时，将 `firmware_helper`、`iphone`、`cloudos` 三项替换为
`prepared_restore`，其余引擎、ROM、恢复工具和机型/版本字段保持上面的格式。例如：

```json
{
  "schema": 1,
  "version": "26.6.2",
  "model": "iPhone17,3",
  "runtime": "E:\\Sinapis\\engine",
  "restore_helper": "E:\\Sinapis\\restore\\sinapis-restore-core.exe",
  "open_avb": "E:\\Sinapis\\roms\\OpenAVB.bin",
  "open_sep": "E:\\Sinapis\\roms\\OpenSEP.bin",
  "prepared_restore": "E:\\Sinapis\\staging\\iPhone_Restore"
}
```

该目录包含混合 `BuildManifest.plist`、`Restore.plist`、所有已处理的固件文件和
原始 `iPhone-BuildManifest.plist`。驱动用原始清单验证 iPhone 机型和用户选择的 iOS 版本，
用混合清单验证虚拟客体机型；混合清单自身的版本来自 cloudOS。
输入目录必须专供本任务、与数据目录同盘，且在 VM/任务目录之外。
驱动会将其移入任务工作区，保存观察到的全树 SHA-256，再执行恢复。后续续跑校验整个目录，
拒绝文件变更，已经移动但尚未保存完成记录的输入可以续跑。
