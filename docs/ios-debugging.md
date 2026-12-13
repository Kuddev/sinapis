# iOS 应用安装与基础调试

启动完整 iOS VM 并等待 vphoned 就绪后，可通过原生 CLI 安装、启动、停止应用，
查看进程与前台状态，采集日志、读取崩溃报告并保存客体截图。
原生 Windows/Linux VM 使用 daemon 分配的回环 HTTP 端点。运行 `sinapis vm list`，
从目标设备的 `endpoint` 字段取得地址，并为调试命令指定 `--endpoint`。
使用自定义资料库时，设置与桌面相同的 `SINAPIS_DATA_DIR`。
以下 shell 示例中的 `GUEST_ENDPOINT` 填写该设备的实际地址；标志写在位置参数之前。
安装前按 IPA 的 `MinimumOSVersion` 核对运行中客体的实际版本；版本过低或无法确认时，
在上传前返回原因。桌面拖入安装与 CLI 共用这项检查。

```sh
GUEST_ENDPOINT=http://127.0.0.1:PORT
sinapis ios health --endpoint "$GUEST_ENDPOINT"
sinapis ipa inspect SinapisHello.ipa
sinapis ipa inspect --plan --ios-version 26.6 --device-family 1 --capability gps=false SinapisHello.ipa
sinapis ipa prepare --output Prepared.ipa --strip-incompatible --ios-version 26.6 --capability gps=false SinapisHello.ipa
sinapis ios install --endpoint "$GUEST_ENDPOINT" --launch SinapisHello.ipa
sinapis ios apps --endpoint "$GUEST_ENDPOINT" --filter running
sinapis ios foreground --endpoint "$GUEST_ENDPOINT"
sinapis ios logs --endpoint "$GUEST_ENDPOINT" --process SinapisHello --seconds 10 --max-lines 500
sinapis ios crashes --endpoint "$GUEST_ENDPOINT" --bundle-id dev.sinapis.hello --limit 100
sinapis ios crash --endpoint "$GUEST_ENDPOINT" /var/mobile/Library/Logs/CrashReporter/REPORT.ips
sinapis ios crash --endpoint "$GUEST_ENDPOINT" --summary /var/mobile/Library/Logs/CrashReporter/REPORT.ips
sinapis ios crash --vm VM_ID /var/mobile/Library/Logs/CrashReporter/REPORT.ips
sinapis ios crash --file ./REPORT.ips
sinapis ios screenshot --endpoint "$GUEST_ENDPOINT" --output screen.jpg
sinapis ios terminate --endpoint "$GUEST_ENDPOINT" dev.sinapis.hello
sinapis ios launch --endpoint "$GUEST_ENDPOINT" dev.sinapis.hello
```

PowerShell 使用 `$env:GUEST_ENDPOINT = 'http://127.0.0.1:PORT'` 设置地址，
并将示例中的 `"$GUEST_ENDPOINT"` 替换为 `$env:GUEST_ENDPOINT`。
Linux 的旧 vphone 适配器可显式使用 `--endpoint vsock://3:1339`。

在 `ios launch` 或 `ios install --launch` 后加 `--timings`，标准错误会输出 JSON Lines，
标准输出仍为命令结果。末行 `elapsed_ms` 是客户端总耗时。新版 daemon 的 `launch.rpc_us`
包含从发起请求到完成写入的 `send_us`、等待首字节的 `wait_first_byte_us` 和接收解析的
`receive_us`。经回环桥接时，等待首字节也包含桥接与客体处理时间。
新版回环桥额外在 `launch.bridge` 中记录建立客体连接的 `connect_us`、写入传输通道的
`send_us` 和等待客体首字节的 `wait_first_byte_us`，各层耗时有重叠。
支持分段计时的 vphoned 额外返回 `launch.guest` 下的 `preflight_us`、`launch_app_us`
与 `foreground_us`，三项已含在 RPC 内。只有启动回执未确认进程或前台时才会补查一次，
用时单列为 `launch.foreground_rpc_us`。未取得的计时字段省略。

日志命令采集执行期间的日志，可同时在应用内操作；`--subsystem`、`--category`、
`--level` 和 `--contains` 在客体过滤后再应用行数限制。每次采集 0.1–60 秒，
最多 5000 条，默认总超时 90 秒。命令输出保留 `truncated` 和分页游标，
应用与崩溃列表可用 `--cursor` 继续下一页。

`foreground` 输出客体的 `verified`、`source` 和进程编号；`verified: false`
表示尚未确认前台。安装、进程启动与前台确认分别以各自返回的结果为准。

`ipa inspect --plan`（配合 `--ios-version`、`--device-family`、`--capability`、
`--strip-watch`、`--require-bundle`）在只读模式下预演兼容性修复与阻断原因，不修改原文件；
传入 `--plan=false` 时仅输出基础元数据。`ios crash` 支持三种读取路径：
`--file` 离线诊断本地最大 16 MiB 的 `.ips` 文件；`--vm ID` 经 daemon 仅返回结构化诊断摘要；
直连 `--endpoint` 默认保留原始字段并追加 `diagnosis`，加 `--summary` 时仅输出摘要。

截图从 `vphoned screen.screenshot` 获取，默认最长边 1920 像素，
可通过 `--max-dimension` 指定 1–4096。保存前检查 JPEG 内容、字节数和分辨率；
目标文件须不存在，写入失败会移除未完成文件。截图响应不用于计算实时帧率；
帧率由原生显示帧流的更新序号采集。

## 首次下载到主屏

选用未创建的数据目录、VM 目录和证据目录。26.6.2 内置源同分区预检为 47 GiB；
分区或来源不同，按[置备磁盘预算](../internal/nativeios/README.md#从已有设备快速置备)预留。
已有宿主工具时可用 `--inputs /path/to/inputs.json` 指定准备清单，iPhone 和 CloudOS 必须从网络下载。
未指定清单时沿用创建向导的组件与固件来源。

```sh
python3 scripts/accept_native.py cold --cli /path/to/sinapisctl \
  --control-dir /path/to/new-data --vm-directory /path/to/new-vm \
  --version 26.6.2 --evidence /path/to/new-evidence
```

`provision.json` 记录准备任务的各步状态、字节和耗时。总耗时从发起 CLI 调用开始，
`acceptance.json` 分别记录准备完成、解锁和截图后独立确认 SpringBoard 前台的时间。
核对 `home.jpg` 是否为可用主屏。未完成的任务保留在新数据目录内，续跑单独计时。

`vm provision`、`task resume` 和 `task retry` 可加 `--wait 4h` 等待后台任务并输出计时 JSON。
只统计观察到起止事件的步骤。任务等待输入、暂停、失败或取消时退出非零；等待超时不取消后台任务。

## 无头采样与 IPA 验收

VM 运行期间先关闭桌面设备画面，保持 daemon 和 VM 运行。显示通道为独占订阅。
仅测帧流可执行 `sinapisctl vm display-stats --data-dir "$SINAPIS_DATA_DIR" --seconds 30 VM_ID`。
该命令使用设备当前刷新率和原始分辨率，从连接开始计首帧延迟，首帧后采样 1–300 秒。
`delivered_fps` 为后续到达帧数除以采样秒数；只有初始静态帧时为 0。
间隔分位数按客户端收到帧的时间计算，最长静默包含末帧至采样结束的空窗。
`skipped_sequences` 只统计同一映射内跳过的序号；`shared_texture_descriptors` 统计带共享纹理标识的帧。
`publish_to_client` 给出 F7 发布到无头客户端接收的样本数及 P50、P95、P99 毫秒数。
采样使用与 QEMU 相同的宿主时钟（Windows QPC、Linux CLOCK_MONOTONIC），排除每个映射
首帧和时间戳落在采样窗口外的帧；没有有效样本时省略该字段。
这些数据衡量共享帧传输，不包含桌面呈现或应用内部绘制时间。

完整安装验收使用仓库外的新证据目录，每个应用单独运行：

```sh
python3 scripts/accept_native.py verify --cli /path/to/sinapisctl \
  --control-dir "$SINAPIS_DATA_DIR" --vm-directory /path/to/VM \
  --ipa /path/to/App.ipa --bundle-id com.example.app \
  --sample-seconds 60 --evidence /path/to/new-evidence
```

`acceptance.json` 记录从发起安装到确认前台的耗时、帧流数据、采样前后的前台 PID 和新增崩溃数。
采样启用时要求两次均确认同一前台进程、崩溃列表完整且无新增报告。
日志按 IPA 的 `CFBundleExecutable` 筛选。静止界面和持续运动场景应分开测量。

接口依据固定上游 vphone-cli `1316940501398ea279f960ee7d838f93885730d4`
的 `GuestAPILogMethods.swift` 和 `GuestAPICoreMethods.swift`。
