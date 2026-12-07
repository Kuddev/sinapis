# Windows 原生 iOS 接续记录 · 2026-12-06

## 2026-12-07 续装可靠性补充

当前分支为 `fix/windows-guest-preparation-20261206`，最新实现 `002fcfa`。
原现场首次绑定后，中途失败使用验收脚本的 `resume --resume-only`，不再重复绑定。
上传和读回进度保存在 `resume.stderr.log`；完整暂存文件复核后复用。
根快照/NVRAM 中断可从已停止的 ramdisk 检查点继续，不重新挂载磁盘。
应用验收先等待明确解锁；独立入口为 `ios unlock --endpoint ENDPOINT`。
具体命令见 [验收说明](windows-acceptance-20261207.md)，测试证据见
[验证记录](validation.md#2026-12-07续装中断恢复与应用验收衔接)。
原 Windows 任务与已恢复磁盘仍为本次实机测试入口。

## 服务器晚间续作：2026-12-07 验收入口

本地分支 `fix/windows-guest-preparation-20261206` 已补齐 `prepare-guest → task attach-install →
task resume`，并准备 [Windows 续装与验收说明](windows-acceptance-20261207.md)。
`attach-install` 通过现有 daemon 控制目录操作配置中的 E 盘任务，备份原输入并保留完成的恢复。
因此下方第 5 节的输入绑定改为使用正式命令，不再手工修改 `inputs.json`。

性能改动包括 SFTP 16 请求窗口读回、短读取/乱序处理及 SFTP 所有者/权限设置。5 ms 延迟
的 2 MiB 协议基准由串行约 344–352 ms 降至约 31 ms；真实 Windows 上传、首启和帧率
由明天验收记录。已修复 Windows 图标工具 vendor 缺失和 Hello 构建器链接器名称问题。

Linux arm64 整仓 test/vet/race 通过，Windows amd64 整仓测试程序交叉编译通过；
验收与打包冒烟脚本共 8 项测试通过，真实 Linux daemon/doctor/IPA 检查通过。
Windows 验收 ZIP 已构建并核对 CRC、文件摘要及三个 x64 PE；Hello IPA 重建摘要与原验证版本相同。
原 Windows 现场仍在 `E:\Sinapis`，服务器未执行真实续装、首帧或 IPA 前台验收。
该轮结束时开发提交保存在服务器本地分支，尚未 push。

更新时间：2026-12-06 22:15，Asia/Shanghai。用户明确选择“先保存现场，完成代码推送，开机后续跑”。安装现场与本轮 UI/性能工作在关机前合并；服务器迁移说明保留供后续使用。

服务器接续补充：已在 `/home/dev/projects/sinapis-windows-iteration-20261206` 拉取
`9134d50`，于本地分支 `fix/windows-guest-preparation-20261206` 完成 `555c69a` / `8eec066`。
新增 `ios prepare-guest` 可完成第 5 节的四项处理及最终清单生成，命令用法见
[准备驱动说明](../internal/nativeios/README.md#补齐已提取的-ios-2662-文件集)。
三个相关包 test/race/vet、Windows GUI/CLI 交叉编译通过；真实 Windows 现场尚未转入服务器，
新提交尚未 push。[验证范围](validation.md#2026-12-06-windows-客体准备入口服务器接续)。

**当前结论：系统恢复已经完成，可以复用；客体组件尚未安装，正常启动、第一帧与 IPA 尚未验收。** 本次停止时没有 QEMU、恢复工具、固件处理器或 APFS 助手进程运行。不要把已经完成的恢复重新做一遍。

## 1. 接续入口

- 仓库：`Kuddev/sinapis`，分支 `fix/windows-component-install`。
- 安装代码提交：`eeb4bf41974521fe5e4965426cf679dd9cf6af9c`；已合入 UI `43b760e` / `55baec5` 与性能 `ebee2e1`。以分支最新 HEAD 为接续入口。
- 本机源码：`D:\temp_build\sinapis`。
- 任务 ID：`71ba9740ed0ba27b166bc7a337321dde`。
- 本机数据根目录：`E:\Sinapis\data`；VM：`E:\Sinapis\VMs\iPhone16`。
- 当前桌面 daemon 的控制目录：`%APPDATA%\sinapis`，其设置指向上述 E 盘数据目录。**CLI 的 `--data-dir` 必须区分控制目录与任务存储目录。**
- 对应客体：iPhone17,3 / iOS 26.6.2 / 23G90；研究组件为 cloudOS 26.4 / 23E5207q；4 vCPU、4 GiB RAM、32 GiB 稀疏磁盘、scale 1、CID 3。

先阅读本文件、`AGENTS.md`、`docs/architecture.md`、`internal/nativeios/README.md`。本机原始交接材料位于 `E:\Sinapis\restore-debug`，不在 Git 中。

关机前的少量元数据备份及临时工具源码已保存至：

```text
E:\Sinapis\restore-debug\shutdown-20261206\
  metadata-manifest.json
  inputs.json
  restore.json
  task.json
  sinapis-bundle.json
  nvram.bin
  bulk-payload.json
  system-entries.json / system-extracted.json
  app-entries.json / app-extracted.json
  local-tools\*.go
```

这只是接续元数据，**不包含 VM 磁盘，也不包含 SSH 凭据**。完整现场转移见第 6 节。

## 2. 已证实的运行状态

### 系统恢复成功

`data/preparation/<TASK_ID>/restore.json` 记录恢复完成时间 `2026-12-06T12:17:58.1156946Z`，即北京时间 20:17:58。

该文件停止时的 SHA-256：

```text
78fe042950d0950d31a29247356a75d19177d101e6b7f8f474ee103a86280965
```

任务的前六步均为 completed，`install` 为 waiting。恢复回执绑定 TaskID、VM 目录、ECID 和 `firmware/completion.json` 的摘要。不要删除回执、重建同名 VM、重置 Disk.img，或改写恢复成功标志来跳过校验。

### SSH ramdisk 已实机通过

本轮多次用原生 Windows 引擎启动已准备的 SSH ramdisk，验证固定主机公钥并认证成功。使用 `mount_filesystems` 后实际挂载为：

| 角色 | 挂载点 | 本次实际设备 |
|---|---|---|
| System | `/mnt1` | `/dev/disk1s1` |
| Data | `/mnt2` | `/dev/disk1s2` |
| Preboot | `/mnt6` | `/dev/disk1s5` |
| xART | `/mnt7` | `/dev/disk1s3` |

设备号只描述当前现场，生产安装仍按角色发现。已读取的原件保存于 `guest-preparation/guest-original`，保留挂载点相对路径：

- `mnt1/sbin/launchd`：620,432 bytes。
- `mnt1/System/Library/xpc/launchd.plist`：2,278,994 bytes。
- `mnt1/System/Library/CoreServices/SystemVersion.plist`。
- `mnt1/usr/libexec/seputil`：204,096 bytes。
- `mnt1/usr/libexec/launchd_cache_loader`：72,368 bytes。
- `mnt1/usr/libexec/mobileactivationd`：4,463,712 bytes。
- `mnt1/usr/libexec/watchdogd`：210,848 bytes；没有对它应用 EXP 补丁。
- `mnt6/<实际顶层目录>/usr/standalone/firmware/devicetree.img4`：79,241 bytes。

每次读取结束均执行 sync、卸载卷并退出 QEMU。**没有上传 CFW 文件，没有执行根快照切换，没有正常启动。** 读取流程会把 NVRAM 的自动启动标志设为 false，并由 ramdisk 挂载及初始化 xART；后续正式安装成功时由现有安装器设置正常启动 NVRAM。

### 上一轮停滞的具体原因

恢复后的 `/mnt6/Cryptexes/OS` 和 `/mnt6/Cryptexes/App` 均为空，System 中相应位置只是指向 Preboot 的符号链接。原始共享缓存应来自固件的 `Cryptex1,SystemOS`，不能在尚未安装的 Cryptex 目录中继续寻找。

另一处错误是版本适用性：之前的 `patch-dyld` 无条件执行六项补丁。固定上游中，ForceKern、MaxSlide、LSD、XPC、Lockdown 五项适用于 27；SwapEnd 适用于 26.0、18、17、16。26.6.2 不需要这六项启动/帧缓冲补丁。此结论不表示所有其他 GPU、GLES、MIS 补丁都不需要。

## 3. 本轮代码改动和验证

| 提交 | 内容 | 验证状态 |
|---|---|---|
| `a0c192a` | 修改前独立检查点 | 已提交并 push |
| `af9cc8d` | `patch-dyld` 必须传 `--target-os`，按版本选择已有补丁 | Windows/Linux CI 均成功 |
| `b34d430` | 新增 `patch-preboot`，复用固定上游的身份、iPhone 产品、DriverKit、haptics、显示节点、麦克风声明处理 | Windows/Linux CI 均成功；尚未处理本机真实 Preboot 原件 |
| `31116d4` | SFTP 写入最多 16 个 32 KiB 请求并行在途，按 ID 处理乱序确认 | iosbuild/nativeios 包测试成功；真实大文件传输尚未测量 |
| `eeb4bf4` | 新增 `patch-guest-executable`，接入 seputil、launchd cache loader、mobileactivationd 的固定原生算法 | Linux CI 成功；Windows 最后检查仍在构建依赖 |

SFTP 保留独占创建、32 KiB 协议包、512 KiB 在途窗口、取消/超时、逐个确认、上传后哈希读回和原子替换。确认失败或编号异常会关闭通道，避免残留响应污染下一次调用。**读取仍然是串行请求**；不要宣称上传及读回全链路已经加速。

实际执行：

```text
go test -mod=vendor ./internal/iosbuild -run SFTP -count=1
go test -mod=vendor ./internal/iosbuild ./internal/nativeios -count=1
git diff --check
Go Windows GUI / CLI 构建
prepare-portable.py、test_portable.py 的 Python 语法解析
```

测试修改在现有测试文件中，包含批量发送、反序确认、重复响应 ID、服务端错误和版本选择。未运行全仓测试；未验收真实安装、首帧或 IPA。

构建链接：

- 已有助手 `10aa317`：[47651240216](https://github.com/Kuddev/sinapis/actions/runs/47651240216)，Windows/Linux 成功。
- 版本选择 `af9cc8d`：[47656506943](https://github.com/Kuddev/sinapis/actions/runs/47656506943)，Windows/Linux 成功。
- Preboot `b34d430`：[47657220917](https://github.com/Kuddev/sinapis/actions/runs/47657220917)，Windows/Linux 成功。
- 系统服务 `eeb4bf4`：[47657919596](https://github.com/Kuddev/sinapis/actions/runs/47657919596)，服务器接续查询确认 Windows/Linux 均成功。

CI artifact retention 为 7 天。下载运行时归档后必须与同次构建的 SHA256SUMS 核对，避免将旧助手误当成具有新子命令的产物。

## 4. 已完成的本机组件准备

### Cryptex 已原生解包并提取

由原始 `iPhone-BuildManifest.plist` 确认：

| 组件 | 固件文件 |
|---|---|
| Cryptex1,SystemOS | `094-95368-092.dmg.aea`，输入 2,013,265,920 bytes |
| Cryptex1,AppOS | `094-96441-094.dmg`，输入 14,680,064 bytes |

使用校验过公开 SHA256SUMS 的 `blacktop/ipsw v3.1.758` Windows 工具，在本机解包 SystemOS；输出原始 APFS 镜像 5,253,365,760 bytes。使用现有 `sinapis-apfs` 原生助手读取，不启动 QEMU、不挂载宿主系统卷。

实测提取并计算文件 SHA-256：

| 镜像 | 普通文件数 | 读取内容字节 | 耗时 |
|---|---:|---:|---:|
| SystemOS | 2,100 | 6,372,213,920 | 50.75 秒 |
| AppOS | 1,097 | 12,175,619 | 1.36 秒 |

这些是本次文件提取耗时，不是完整恢复、正常启动或 UI 帧率数据。

完整目录已移至：

```text
E:\Sinapis\guest-preparation\cfw\system\System\Cryptexes\OS
E:\Sinapis\guest-preparation\cfw\system\System\Cryptexes\App
```

文件记录、目录模式和符号链接元数据在 `guest-preparation/cryptex/*-entries.json`、`*-extracted.json` 中。Windows 没有创建镜像中的宿主符号链接；由安装清单在客体中建立。提取脚本现处于 ignored 的 `build/extract-cryptex/main.go`，已另存到关机检查点的 `local-tools`，不是生产公开入口。

### CFW 工作目录

`guest-preparation/cfw` 已包含：

- 成功原生处理的 `system/sbin/launchd`；原件仍在 `guest-original`，另有 `.bak`。
- vphoned、其 LaunchDaemon 和更新后的 binary `launchd.plist` 缓存。
- 固定版本的环境 dylibs、`libmisfix.plist`、Swift compatibility dylib。
- 从已恢复 cloudOS 中提取的 AppleParavirtGPU bundle，加入固定资源包的 compiler plugin，并执行本机 bundle 签名。
- vphoned 保留原 279 项合并后的 entitlement 集合，本机 rcodesign 成功签名；真实加载尚未验证。
- `bulk-payload.json`：3,218 个文件、6,401,589,852 bytes、995 个目录、5 个别名。

**`bulk-payload.json` 不是最终可安装清单。** 它还缺处理后的 Preboot、seputil、launchd_cache_loader、mobileactivationd，尚未通过 `nativeios.loadInstall` 的完整准入，也尚未上传。

rcodesign 0.29.0 对某些带 scope 的参数把 Windows `E:` 当成 scope 分隔符；传 `--entitlements-xml-file` 时在工作目录中用相对路径即可。本轮已成功执行，不需要换签名工具。

## 5. 下次按此顺序推进到真实画面

1. **确认所有权及停止状态。** 检查是否有其他窗口或接力线程已接管，确认只有一个安装任务操作 VM；保留 restore.json 和现有磁盘。
2. **取最新固件助手。** `47657919596` 已确认成功；下载对应宿主产物、校验 SHA256SUMS，再确认帮助中包含 `patch-preboot` 和 `patch-guest-executable`。
3. **完成本机准备。** 用真实原件和 iPhone DeviceTree donor 运行 `patch-preboot --target-os 26.6.2`；对 seputil、launchd-cache-loader、mobileactivationd 分别运行 `patch-guest-executable --target-os 26.6.2`。各命令接受 `--input`、`--output`，输出必须是新文件。保留签名页重算结果和原件。
4. **生成最终 payload。** 在 bulk 清单上补齐上述文件、对应客体目标和 `previous_sha256`。Preboot 目标从本次已读取的实际路径取得，不能写死成测试里的 `/mnt6/uuid/boot/DeviceTree.img4`。检查权限、目录顺序及所有别名的最终目标。

   服务器新增的 `ios prepare-guest` 将第 3、4 步作为一次本机操作执行。输入原始 bulk 清单、
   `guest-original`、核验后的助手和 DeviceTree donor；输出为与 bulk 同目录的新 `payload.json`。
   新清单与其 `guest-prepared-*` 目录一起保留。成功输出的文件数和字节数表示准备完成；
   实际客体安装从下一步开始。

5. **接入既有任务。** 将已准备 SSH restore tree、固定公钥文件、密码文件路径和最终 payload 路径保存为单独安装输入，通过新版 `task attach-install --inputs INSTALL.json TASK_ID` 绑定。该命令备份原输入并固定内容摘要，保留已完成恢复的磁盘和凭据。具体命令见顶部验收入口。
6. **更新实际运行副本。** `E:/Sinapis/bin/sinapis-ui-v4-integrated.exe` 已包含安装修复及 Mujica v4，Windows 构建通过；正式启动前仍应按最新 HEAD 构建 GUI/CLI。未复制到桌面安装目录，也未重启旧 daemon。旧桌面进程是 18:09 的版本。停止无任务的旧 UI/daemon、保留安装文件备份、更新后重新启动，确认加载恢复/ramdisk 转译参数及 SFTP 修改。引擎的 GEXIT 优化是独立产物，另查 CI 后安装。
7. **只续跑安装。** 使用既有 `task retry/resume` 入口；检查日志确实沿用完成的恢复，然后完成 SSH 上传、读回、原子替换、根快照和 NVRAM 准备。以 `install.json` 中 `GuestFilesVerified`、`BootPrepared` 为证据，不手写成功状态。
8. **正常启动和首帧。** 用生产 daemon 正常图形路径，记录实际 GPU/renderer 日志。等待 vphoned 健康响应、数据迁移、解锁；通过现有 framebus/capture 路径取真实帧。截图先保存，确认每张低于 1,048,576 bytes 后再读取，默认处理目标不超过 1,000,000 bytes。
9. **IPA 验收。** 使用 Sinapis Hello 等项目样本，分别记录 Installed、Launched、FrontmostVerified，不把安装响应或进程创建当成前台可用。

第一帧仍未完成。最后给用户的 30–60 分钟只是停止前对剩余流程的粗估，没有实际安装/首启耗时依据，不作为交接验收指标。

## 6. 转服务器需要带走什么

仅 clone Git 仓库不足以续用已经恢复的系统。下列现场在本机，需通过用户选择的私有传输渠道另行转移：

| 本机目录/文件 | 用途 |
|---|---|
| `E:\Sinapis\VMs\iPhone16` 整个 bundle | 已恢复磁盘、SEP、NVRAM、ROM、ECID/config 和任务归属；整体转移 |
| `E:\Sinapis\data\preparation\<TASK_ID>` | restore.json、inputs、固件完成凭据、已处理 restore tree、恢复缓存 |
| `E:\Sinapis\data\tasks\<TASK_ID>.json` | 原任务步骤状态和日志 |
| `E:\Sinapis\guest-preparation` | SSH_Restore、原始服务文件、Cryptex 原件/元数据、CFW 工作目录、GPU/guest resources |
| `E:\Sinapis\restore-debug\shutdown-20261206` | 小型接续检查点及 ignored 工具源码 |
| `E:\Sinapis\firmware-stage` | 固定上游源码与本地 staging；可重新按 source pins 获取 |
| 已固定的 host component 产物/receipt | 同宿主可复用；换 Linux 时换成相同来源的 Linux 构建 |
| 输入引用的 SSH 公钥和密码文件 | 通过私有渠道单独迁移；不写入仓库或此文档 |

推荐保留整个 `E:\Sinapis` 现场，磁盘使用支持 sparse 的复制方式。Windows 下 Disk.img 的逻辑长度为 32 GiB，普通复制可能展开稀疏区。停止时没有生成包含磁盘的大归档，也没有向任何服务器传输数据。

### 宿主变化的处理

- Windows amd64 服务器：可以复用对应 Windows 引擎及助手；如果继续映射为 `E:\Sinapis`，路径迁移工作最少。仍需设置服务器自己的 daemon 控制目录。
- Linux x86_64 服务器：使用同一固定来源的 Linux native engine/renderer/helpers；Windows `.exe` 不是 Linux 运行时。无 GPU 服务器可以做组件与启动调试，但软件 Vulkan 出图不代表用户 NVIDIA 硬件验收成功。
- ARM64 服务器：先核验该平台的引擎、机器模型及图形产物。不要直接把 x86_64 构建或 WHPX 参数搬过去。

**目前没有现成的跨宿主检查点迁移命令。** 更换目录不只是改一个 inputs 字段：`task.request.Directory`、`sinapis-bundle.json.Directory`、`restore.json.directory`、输入路径、firmware completion 元数据以及已有 VM 注册都可能带绝对路径。迁移应先复制并核对文件，再按这些约束做一致的路径迁移；不得为了通过校验删除 restore.json，否则会重新进入清盘恢复。

特别注意：restore.json 的 `firmware_sha256` 是 **firmware/completion.json 文件字节的摘要**。如果迁移修改了 completion.json 的绝对路径，必须先验证同一固件文件集合未变，再关联更新该摘要并保存迁移记录；直接字符串替换整个目录不是已验证迁移流程。

服务器上的源码接续命令：

```sh
git clone --branch fix/windows-component-install https://github.com/Kuddev/sinapis.git
cd sinapis
git status --short
git log -6 --oneline
go test -mod=vendor ./internal/iosbuild ./internal/nativeios
gh run view 47657919596 --repo Kuddev/sinapis
```

仓库为私有，使用服务器现有凭据认证；不要复制本机 Codex 或 GitHub 令牌进入项目。

## 7. 已合并的 UI 与性能工作

- 已接入 QEMU Apple-PV → reims-vgpu → metal2vulkan。本轮自编 ROM 的真实图形初始化日志明确选择 NVIDIA RTX 5060 Laptop，section memory、Apple-PV 和 QMP pause/resume 通过。真实 iOS 第一帧仍待验证。
- 恢复及 ramdisk 五项转译参数已由旧提交 `b000c75` 修正；本轮 Go 临时工具使用新源码，旧桌面 daemon 没有加载新代码。
- 固定引擎已有 FP/Neon native codegen、DC ZVA 内联清零、AES-NI 路径；不能重复认领为本轮新功能。
- 固定源码已有 GXF MMU index 区分、SPRR 同值免刷、x86 fence 策略。已核实 apple-gxf 默认 pauth-noop=true，PAUTH_ACTIVE 不开启，大部分 PAC/AUT 跳过 helper；PACGA 仍执行。未新增认证放宽，也不把默认 NOOP 计为本轮提速。
- 本轮确实减少了模拟客体工作：SystemOS AEA 解包、APFS 文件读取、launchd 和签名都在 Windows 本机完成；没有重写 JIT/DBT，没有加入新的 Rust CPU translator。
- SFTP 写入流水线已有针对性测试，真实 6.4 GB 上传及串行读回的耗时尚缺；CPU/GPU/PAC/TLB 的收益倍数均未本机测量。
- 下一轮首帧之前不扩展 HLE、内存屏障或 GPU 桥架构。首帧之后再按实际热点比较 shader cache、GPU readback、内存压力、TB cache 和磁盘 I/O。

本轮提交与验证：

| 工作树 | 本轮核验到的状态 |
|---|---|
| `D:\temp_build\sinapis-performance-20261206` / `perf/native-hotpaths-20261206` | `ebee2e1` 已推送并合入：关闭 GXF 诊断时跳过客体文本读取；hardware Vulkan 核验模式；保留真实 renderer 日志 |
| `D:\temp_build\mujica-ui` / `sinapis-polish` | `22fcf4b` 已推送；七个相关包测试及 vet 通过，临时测试构建使用 `-buildvcs=false` |
| `D:\temp_build\sinapis-mujica-v4` / `sinapis/mujica-v4` | `43b760e` / `55baec5` 已推送：正式 vendor、Choice/Reveal/HoverWithin、主题及架构文档；与安装代码合并后全仓 `go test -mod=vendor ./...` 通过，Windows GUI 构建通过 |

Mujica v4 浅深 150% 原生离屏图已检查，位于 `E:/Sinapis/restore-debug/ui-v4-20261206`；
连续六帧操作矩形、菜单保持和跨页侧栏由已有测试验证。完整宿主窗口与真实客体图形验收未执行。

性能补丁通过固定上游 `git apply --check`，硬件 probe 和现有 smoke harness 测试通过。
包含 GEXIT 修改的新 Windows 引擎 CI [47659242549](https://github.com/Kuddev/sinapis/actions/runs/47659242549)
关机收尾时仍在运行；服务器接续已确认最终成功。替换旧引擎前仍需下载并核对归档哈希。
本机 GPU 验证用的是已部署旧引擎，因此不算新 GEXIT 补丁的运行验证。
GPU 报告与选卡日志在 `E:/Sinapis/restore-debug/performance-20261206`，未测量端到端提速倍数。
