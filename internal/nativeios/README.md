# 原生 iOS 准备驱动

daemon 将 `provision` 请求交给本驱动，顺序建立 VM bundle、取得固件、校验机型、
合并 iPhone/cloudOS 恢复树，并调用固定版本的原生固件助手。任务和输入清单持久化，
重试沿用首次选定的输入。当前执行到固件补丁；恢复、客体安装和首次启动步骤保留等待状态。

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

固件助手必须支持 `patch-firmware` 和所选版本的完整补丁流程。Windows 的组件助手
仅提供单个组件命令，尚不能执行这一完整步骤。真实固件处理还需要对应助手的宿主工具。
