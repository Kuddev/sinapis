# 原生 iOS 准备驱动

daemon 将 `provision` 请求交给本驱动，顺序建立 VM bundle、取得固件、校验机型、
合并 iPhone/cloudOS 恢复树，并调用固定版本的原生固件助手。任务和输入清单持久化，
重试沿用首次选定的输入。提供 `restore_helper` 后，驱动启动独立原生恢复引擎，
通过 VUSB/usbmux 执行系统恢复；客体组件安装和首次启动当前停在具体等待原因。

在已安装原生引擎和 Linux 固件助手的宿主上运行：

```sh
sinapis vm provision --data-dir /data/sinapis \
  --inputs /data/sinapis/inputs.json \
  --directory /data/sinapis/iphone16 --version 26.6.2
```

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
