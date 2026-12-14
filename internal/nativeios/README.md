# 原生 iOS 准备驱动

daemon 将 `provision` 请求交给本驱动，顺序建立 VM bundle、取得固件、校验机型、
合并 iPhone/cloudOS 恢复树，并调用固定版本的原生固件助手。任务和输入清单持久化，
重试沿用首次选定的输入。提供 `restore_helper` 后，驱动启动独立原生恢复引擎，
通过 VUSB/usbmux 执行系统恢复。提供 `guest_install` 后继续启动已准备的 SSH ramdisk、
安装已处理的 CFW 文件、准备根快照/NVRAM，正常启动后等待代理、数据迁移和解锁响应。
正常启动前会将 iOS 26 的 LLB 缩放设为输入清单中的 `scale`，使 `gfx-res` 的像素尺寸
对应完整的 393×852 点屏幕。

使用内置版本创建时，Linux amd64 优先复用现有引擎。默认引擎缺失时，
驱动把固定版本的引擎和引导 ROM 清单写入任务的 `host-components.json`，
从已校验缓存或组件源安装，重试沿用该清单。启动 daemon 前可设置
`SINAPIS_RELEASE_BASE_URL` 指向托管相同引擎归档的 HTTPS 镜像；
文件大小与 SHA-256 仍须符合内置清单。Linux 固件助手和恢复工具需独立提供。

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
- `url`：Apple 固件地址。无整包固定摘要且不限速时，支持 Range 的源可直接解包；
  iPhone 使用强 ETag 续传大块未压缩文件并保留完整恢复树，cloudOS 仅提取合并项。
  已有整包下载记录、配置限速或指定 `sha256` 时走整包缓存。
- `object`：`store.Artifact` 描述的固定哈希下载，使用现有下载缓存和代理。
- `directory`：专门用于本任务的预解包目录。驱动校验后将整个目录移入任务工作区，
  因此必须与工作区位于同一文件系统，原路径随后消失。此形式不接受归档的 `sha256`。

本地及缓存的 IPSW 仍检查整包摘要和归档结构。准备恢复树时只解包合并所需的
cloudOS 组件，不展开无关的 cloudOS 根盘。iPhone 恢复树完整保留，包括全部 Cryptex。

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

## 从已有设备快速置备

使用已安装完成、能正常启动并响应代理的本机设备。先退出个人账号并停机；
模板保留原设备身份、所有文件和应用数据，仅用于同一用户的私有环境。
模板、源设备和新设备目录须在同一支持硬链接的文件系统上。以下示例使用
iOS 26.6.2；按源设备填写实际版本，选择未占用的 CID。

```sh
sinapis vm snapshot create --directory SOURCE --runtime ENGINE --name ready
sinapis vm snapshot pack --directory SOURCE --runtime ENGINE --name ready --target TEMPLATE
sinapis vm provision --template TEMPLATE --runtime ENGINE --directory NEW_BUNDLE \
  --version 26.6.2 --cid 42 --memory-gib 3 --wait 1h
```

前两步只需执行一次，默认使用 zstd，详见[模板格式](../../docs/arch/F9-snapshot-restore.md)。
按模板原容量创建独立写层，不能用 `--disk-gib` 调整容量。任务依次执行
克隆、启动和设置，等待真实代理、数据迁移及解锁响应。启动失败可使用
`sinapis task retry --wait 1h TASK_ID`；中断后使用 `task resume`。保留新设备的
`clean` 快照直至任务完成，重试不需要重新下载固件或重做恢复。

完整恢复的预检按来源和实际分区计算。iPhone17,3 的 26.6.2 (23G90) 与
cloudOS 26.4 (23E5207q) 组合，设备分区预留 20 GiB，包含系统恢复、客体
安装和首次启动余量。数据分区预留 4 GiB 工作空间，再加下列新增量。
两者同分区时相加：

| 来源 | 数据目录新增预算（含工作空间） | 与设备同分区时合计 |
| --- | ---: | ---: |
| 内置下载源，含不支持 Range 时的两份整包 | 27 GiB | 47 GiB |
| 本地 IPSW，按完整 iPhone 和两份选中 cloudOS 条目的展开大小向上取整 | 约 16 GiB | 约 36 GiB |
| 两份预解包目录，原地接管，仅另留合并空间 | 5 GiB | 25 GiB |
| 已合并的 `prepared_restore` 目录 | 4 GiB | 24 GiB |

其它版本与未核算的下载来源仍按数据目录 60 GiB、设备目录 25 GiB 检查。
以上为预检预算，非完整安装实测峰值。新建向导还要求数据位置至少有 30 GiB。
模板模式只检查数据位置
16 MiB、设备位置 16 MiB 元数据和 512 MiB 初始写入余量，再加私有 ROM、
设备标识、启动状态及重置副本的文件长度，不重复计算共享基盘。余量不是
写入上限；安装应用和保存热快照前需另留空间。

## 已准备的 SSH ramdisk 与 CFW 文件

安装前会核对恢复任务 ID、设备目录、ECID、固件完成清单和安装输入摘要。`nvram.bin`
和 `SEPStorage` 必须是独立的常规文件。独立原始盘可使用离线 APFS 安装。以只读
`Disk.img` 为基盘的设备可以使用经过验证的私有 `Disk.qcow2` 写层，安装器通过
SSH ramdisk 访问合并后的块设备，并在关机后对写层切换根快照。克隆设备仍须有匹配
的恢复任务，不能直接复用其他目录的 `restore.json`。

在输入清单加入下列字段。SSH 恢复目录须已包含 ramdisk、对应 trust cache、research
restore kernel 和 TXM 补丁，且与完整恢复目录分开保存。SSH 公钥必须来自该 ramdisk
制备过程；密码文件放在工作区外，任务记录只保存路径和公钥指纹。

绑定和续装分别核对两套版本：安装清单须匹配任务的 `iPhone-BuildManifest.plist`
（本组合为 26.6.2 / 23G90），SSH 恢复环境须匹配任务的混合 `BuildManifest.plist`
（26.4 / 23E5207q）。恢复清单须为目标板指定唯一的 `RestoreRamDisk` 文件。
直接指定普通系统恢复目录或复制同一份 ramdisk 都会被拒绝；SSH 可用性在启动后验证。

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

### 恢复 iOS 26.6.2 的 Cryptex 输入

准备客体文件时，如果已保留 iPhone 解包目录或合并后的 `iPhone_Restore`，
将 `--directory` 指向该目录即可离线核对。若原始恢复树已清理，请指定
一个不存在的目录，只从 Apple 取回两份原始镜像及原始清单：

```sh
sinapis ios fetch-cryptex --version 26.6.2 --directory /data/work/23G90-cryptex
```

输出 JSON 包含 `system_os`、`app_os`、`manifest` 的路径、字节数和 SHA-256。
已有目录只读，缺少或损坏文件时使用另一个新目录。新下载按剩余内容加 16 MiB
预检，需要支持 Range 和强 ETag 的 Apple 源。中断后使用同一命令续传；
保留同级的 `.cryptex.ranges` 目录。三份文件全部通过校验后才发布目标目录。

这一步提供 SystemOS 的原始 AEA 容器和 AppOS 的 APFS 镜像，供后续解包及
构建基础清单使用。不要将其作为 `prepared_restore` 或 `guest_install` 输入。
版本和摘要来源见[客体准备](../../docs/arch/native-guest-preparation.md#recovering-cryptex-inputs)。

### 只读采集 23G90 客体原件

停止已完成恢复的设备，指定含原始 `Disk.img` 的设备目录和设备外的已有输出父目录：

```sh
sinapis ios capture-originals --vm /data/vms/iphone16 --directory /data/work \
  --apfs-helper /opt/sinapis/sinapis-apfs
```

命令取得设备锁，只读查找 26.6.2 / 23G90 的 System 和 Preboot 卷，按 Preboot
的 `active` 选择设备树。新建的 `guest-originals-*` 子目录含设备树、SystemVersion.plist、
launchd、launchd.plist 和三个系统服务。输出的 `originals` 可直接传给下文
`ios prepare-guest --originals`；`capture.json` 记录七份原件的 SHA-256 和
两条实际链接，可按 `cryptex_links.App`、`cryptex_links.OS` 传入 `--replace-link`。
原件采集无需启动 SSH ramdisk。密封 System 卷仍需通过恢复环境安装。

### 提取 23G90 的 Cryptex 文件

使用支持目录读取的 `sinapis-apfs`。输出所在目录须已存在并支持硬链接。
AppOS 可直接使用上一步取得的文件。SystemOS 需要先取得已解包的原始 APFS。
两种镜像均核对内置 SHA-256，不能用 AEA 容器代替原始 APFS。

```sh
sinapis ios extract-cryptex --kind app --image /data/work/23G90-cryptex/094-96441-094.dmg \
  --apfs-helper /opt/sinapis/sinapis-apfs --output /data/work/cfw/app.json
sinapis ios extract-cryptex --kind system --stream --image /data/work/system.apfs \
  --apfs-helper /opt/sinapis/sinapis-apfs --payload /data/work/cfw/app.json --output /data/work/cfw/both.json
```

`--payload` 可指定同目录已有的基础清单，合并时复用已有文件。若恢复盘上
`/System/Cryptexes/App` 或 `/System/Cryptexes/OS` 是符号链接，对应命令还须传
`--replace-link` 和从该设备读出的原目标，否则安装器拒绝替换该链接。
提取时保留文件权限、空文件和客体别名，原目录权限见输出的 `record` 文件。
保留清单旁的 `cryptex-*` 目录。只有两份 Cryptex 的清单还缺下文要求的签名组件。

`--stream` 将原始镜像硬链接至清单旁的 `cryptex-*/volume.apfs`，逐文件读取并记录
摘要。原始镜像与清单须同分区，提取阶段预留 16 MiB，无须再展开 6,372,213,920 字节的
SystemOS 文件。请勿原地改写镜像或硬链接。跨分区时可省略此选项展开该卷，另一卷仍可流式读取。
流式清单在 `ios prepare-guest` 时还须提供 `--apfs-helper`，安装任务的 `apfs_helper`
也须指向含大卷解压修复的助手。客体盘仍需容纳全部文件。

要减少长期占用，可把上例中的 `--stream` 换成 `--zstd`，AppOS 也可用此选项。
两者互斥。压缩模式允许输出到另一分区，直接从 APFS 读取并逐文件压缩，不生成
完整的展开副本。提取期间仍需要原始 APFS 和输出空间。成功后保留清单及其引用的
`cryptex-*` 目录；压缩文件独立于原卷，安装时边解压边校验。只有清单中仍含
`apfs_path` 的来源才需要继续保留镜像和助手。

输出中的 `bytes` 是安装到客体的字节数，`stored_bytes` 是本次压缩模式写入的
文件内容总量，不含目录、分配块和清单开销。23G90 两卷实测合计 6,384,389,539 字节，
压缩后 1,948,082,505 字节。压缩模式首次提取较慢，适合多次复用；只需快速进行
一次提取且可保留原卷时可选 `--stream`。

### 准备本地图形驱动

对配套 cloudOS 26.4 / 23E5207q，将官方固件的 `094-39278-029.dmg.aea` 解包为原始
APFS 卷。指定本地 VPhone 2.17.1 发布归档和已有工作目录，无需另行恢复 cloudOS：

```sh
sinapis ios stage-graphics --image /data/work/094-39278-029.dmg \
  --resources /data/work/VPhone-2.17.1.zip --apfs-helper /opt/sinapis/sinapis-apfs \
  --directory /data/work
```

命令检查两份来源的长度、SHA-256 和四个指定文件的内容，在新建的 `graphics-*`
目录中输出驱动包和 `graphics.json`。插件已放入包根目录，加入插件后仍需本地签名。
来源摘要见[图形驱动](../../docs/arch/native-guest-preparation.md#staging-the-graphics-driver)。

加上 `--signer /opt/sinapis/rcodesign` 使用 rcodesign 0.29.0 生成独立的 ad-hoc
开发签名副本及基础清单。可同时加 `--payload /data/work/cfw/both.json` 合并已有
Cryptex；此时 `--directory` 须为该清单的父目录。返回的 `manifest` 保留原文件
引用，新增四份签名包文件。后续仍需加入其它已准备的启动组件。

### 准备本地开发代理

将下例中的原件目录和基础清单替换为 `capture-originals` 与 `stage-graphics` 返回的路径：

```sh
sinapis ios stage-agent --resources /data/work/VPhone-2.17.1.zip \
  --originals /data/work/guest-originals-123 --payload /data/work/cfw/graphics-456.json \
  --apfs-helper /opt/sinapis/sinapis-apfs --output /data/work/cfw/agent.json
```

命令只读校验发布归档和 23G90 原始服务缓存，在缓存副本中追加服务。省略 `--payload`
时生成七项文件清单，包含固定版本的签名 Sinapis `vphoned`、服务配置、服务缓存、
Swift 兼容库和 `VPhoneVirtIOSound.driver` 的三个原始成员。新清单与 `guest-agent-*`
目录须一起保留。只有流式镜像来源需要 `--apfs-helper`。准备安装清单不会更改在用设备，
服务启动和声音输出都需在安装后分别验证。

### 跨主机只传新增文件

接收端已有两卷普通或 Zstd 来源时，只将 `both.json` 原样复制给可信的发送端。
发送端的 `bulk-payload.json` 须覆盖这两卷，已有文件的客体路径、长度、权限、
SHA-256 和替换前摘要必须相同。两边的宿主路径和压缩方式可以不同。
发送端只需要新增文件的实际内容，合计上限 256 MiB。

```powershell
.\sinapisctl.exe ios export-delta --base .\both.json `
  --payload 'E:\Sinapis\guest-preparation\cfw\bulk-payload.json' --directory .
```

将结果中 `directory` 对应的整个目录放到接收端的 `both.json` 旁边。
通过可信渠道取得导出结果中的 `delta_sha256`，用它校验增量清单：

```sh
sinapisctl ios apply-delta --base /data/work/cfw/both.json \
  --directory /data/work/cfw/payload-delta-123 --sha256 "$DELTA_SHA256" \
  --output /data/work/cfw/combined.json
```

接收端先验证新增文件，再逐项检查本地来源，全部通过后发布新清单。
已有内容不会被覆盖。保留增量目录和原两卷来源；`combined.json` 可作为
`prepare-guest` 的基础清单，仍须满足下节的组件要求。

### 补齐已提取的 iOS 26.6.2 文件集

`ios prepare-guest` 为 iPhone17,3 / 26.6.2 / 23G90 的基础 CFW 清单补入 Preboot、
seputil、launchd_cache_loader 和 mobileactivationd。基础清单须已包含处理和签名完成的
launchd、vphoned、LaunchDaemon/launchd 缓存、GPU bundle，以及所需的 Cryptex 和 dylib。
这四个待处理文件不应预先出现在基础清单中。

`--originals` 目录保存从同一已恢复客体读取的原件，保留 `mnt1/…`、`mnt6/…` 路径，
包括 SystemVersion.plist。程序从 `mnt6/*/usr/standalone/firmware/devicetree.img4`
选择唯一原件；多份候选需先整理成该客体的独立原件目录。
`--donor` 指向原始 iPhone17,3 DeviceTree IM4P，固件助手须支持 `patch-preboot`
和 `patch-guest-executable`。Linux 双助手包中此步骤使用
`sinapis-firmware-components`，恢复阶段仍使用 `sinapis-firmware`。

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

### 只读核对安装材料

`sinapisctl ios verify-artifacts --task-dir DIR --payload FILE --restore-directory DIR`
从任务目录的 `firmware` 子目录读取版本信息，校验清单、来源文件和独立恢复目录，
返回文件数、未压缩字节数与两份 SHA-256。流式镜像另需显式提供 `--apfs-helper`。
此命令不读取连接配置、不绑定任务、不启动 VM。正式安装仍会重新校验。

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
