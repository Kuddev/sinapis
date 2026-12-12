# Linux 开发工作盘

对已停机的 Sinapis 原始盘做隔离读写测试。QEMU 只读打开源 `Disk.img`，
把写入保存在工作目录的 `changes.qcow2`。工作目录拥有独立的 NVRAM、SEP
和启动文件，不复制安装任务或恢复回执。挂载成功仅表示原始盘视图可用。

需要可访问的 `/dev/fuse`、`fusermount3`、`qemu-img` 和支持 FUSE 导出的
`qemu-storage-daemon`。工作目录必须是源 VM 外的新路径，父目录需已存在。
按预计新增数据、写层元数据和临时文件预留空间。只使用自己创建的可信工作目录。

```sh
go run -mod=vendor ./scripts/ios-engine/workdisk --vm /data/source-vm --work /scratch/trial
```

等待标准输出 `{"disk":"/scratch/trial/vm/Disk.img"}`，保持进程运行。
同一用户可按原始盘访问这个路径。源 VM 全程加锁。先停止工作 VM、关闭读写程序，
再按 Ctrl-C。工具等待工作 VM 释放 `.sinapis-owner.lock` 后卸载；
直接打开文件的其他程序须自行关闭。再次使用相同参数并追加 `--resume` 恢复写层。
源盘被修改、写层指向其他基盘、状态文件共享或挂载点已有文件时会拒绝继续。

使用合成盘测试挂载、写入、重挂和占用保护（还需 `qemu-io`）：

```sh
SINAPIS_WORKDISK_TEST=1 go test -mod=vendor -race -count=1 ./scripts/ios-engine/workdisk
```
