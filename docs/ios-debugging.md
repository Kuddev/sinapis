# iOS 应用安装与基础调试

启动完整 iOS VM 并等待 vphoned 就绪后，可通过原生 CLI 安装、启动、停止应用，
查看进程与前台状态，采集日志、读取崩溃报告并保存客体截图。
Linux 默认连接 `vsock://3:1339`；Windows 使用当前 VM 提供的回环端点，
为以下命令加 `--endpoint http://127.0.0.1:PORT`。标志写在位置参数之前。
安装前按 IPA 的 `MinimumOSVersion` 核对运行中客体的实际版本；版本过低或无法确认时，
在上传前返回原因。桌面拖入安装与 CLI 共用这项检查。

```sh
sinapis ios health
sinapis ipa inspect SinapisHello.ipa
sinapis ios install --launch SinapisHello.ipa
sinapis ios apps --filter running
sinapis ios foreground
sinapis ios logs --process SinapisHello --seconds 10 --max-lines 500
sinapis ios crashes --bundle-id dev.sinapis.hello --limit 100
sinapis ios crash /var/mobile/Library/Logs/CrashReporter/REPORT.ips
sinapis ios screenshot --output screen.jpg
sinapis ios terminate dev.sinapis.hello
sinapis ios launch dev.sinapis.hello
```

日志命令采集执行期间的日志，可同时在应用内操作；`--subsystem`、`--category`、
`--level` 和 `--contains` 在客体过滤后再应用行数限制。每次采集 0.1–60 秒，
最多 5000 条，默认总超时 90 秒。命令输出保留 `truncated` 和分页游标，
应用与崩溃列表可用 `--cursor` 继续下一页。

`foreground` 输出客体的 `verified`、`source` 和进程编号；`verified: false`
表示尚未确认前台。安装、进程启动与前台确认分别以各自返回的结果为准。

截图从 `vphoned screen.screenshot` 获取，默认最长边 1920 像素，
可通过 `--max-dimension` 指定 1–4096。保存前检查 JPEG 内容、字节数和分辨率；
目标文件须不存在，写入失败会移除未完成文件。截图响应不用于计算实时帧率；
帧率由原生显示帧流的更新序号采集。

接口依据固定上游 vphone-cli `1316940501398ea279f960ee7d838f93885730d4`
的 `GuestAPILogMethods.swift` 和 `GuestAPICoreMethods.swift`。
