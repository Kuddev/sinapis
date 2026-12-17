# SinapisBench 自动采集

在本目录运行 `ios-bench.py`，仅依赖 Python 3.10 及以上的标准库。使用已解锁的测试 VM，保持测试应用在前台。把真实测试文件和报告保存在仓库外。

## 启动与复测

Linux 直连 vphoned 的 Unix HTTP 套接字。将示例路径替换为本机的套接字、IPA 和新报告路径。

```sh
python3 ios-bench.py --unix /tmp/lab/guest --ipa /tmp/SinapisBench.ipa --launch --out /tmp/before.json
python3 ios-bench.py --unix /tmp/lab/guest --restart --out /tmp/after.json --baseline /tmp/before.json
```

Windows 可使用本机 vphoned HTTP 桥接的实际端口。下面的端口仅作示例。

```powershell
python ios-bench.py --tcp 127.0.0.1:1339 --ipa D:\Lab\SinapisBench.ipa --launch --out D:\Lab\before.json
python ios-bench.py --tcp 127.0.0.1:1339 --restart --out D:\Lab\after.json --baseline D:\Lab\before.json
```

- `--ipa` 上传、安装并检查包名 `dev.sinapis.bench`，从安装回执取数据容器。已安装时省略，脚本改用 `apps.data_dir`，也可以用 `--data-container` 指定安装回执中的路径。
- `--launch` 发送一次启动请求。复测用 `--restart` 先停止 SinapisBench。两者都先读取上次的 `run_id`，只采集新一轮结果。省略这两项可直接读取已有报告或继续观察当前进度。
- 采集仅访问数据容器中的 `Documents/SinapisBench.json`。Unix 直连使用 HTTP GET，TCP 桥接使用 `files.read`。每次更新原子写入 `--out`，已有同名文件时拒绝覆盖。轮询间隔默认 5 秒，超时默认 900 秒，可用 `--interval` 和 `--timeout` 调整。中断或超时会保留已收到的报告。

## Windows 宿主计数器

在启动测试应用前，另开 PowerShell 运行下列命令。把示例 PID 换成本轮 FastQVM 进程号，
把报告路径设为本轮 `--out` 的实际路径。主机采样器只读 JSON 和系统计数器，全程无需截图。

```powershell
.\host-observe-windows.ps1 -EnginePid 1234 -Report @('D:\Lab\touch.json','D:\Lab\auto.json') -OutFile D:\Lab\host.jsonl -Seconds 900
python ios-bench.py --report D:\Lab\auto.json --host-samples D:\Lab\host.jsonl --baseline D:\Lab\before.json
```

采样器每秒记录进程 CPU、工作集、私有提交量，以及每个适配器的 3D、Copy、
Compute 和显存计数器。仅当相邻两次读到同一轮次、同一场景、同一版测量中报告时，
才给该区间标记场景。标记依据是宿主收到的状态，客体报告传输慢时会有滞后。
未标记区间保留在 JSONL，便于单独检查启动与空闲状态。
若报告写入中断后采样器仍停在同一场景，末段没有结束标记且采样时间超过 IPA
记录的场景时长，汇总时会丢弃该段宿主数据。此时可省略 `--launch`、`--restart` 和
`--ipa`，指定新的 `--out` 路径取回客体报告。核对运行编号与已有场景一致后再做对照。

离线汇总按 `run_id` 和场景 ID 关联，跳过失败与弱样本。CPU 按采样时长加权，
100% 表示一个逻辑核。工作集与私有提交量的统计范围重叠，不能相加。
同一适配器的同类队列取最高利用率。缺失的 GPU 计数器不会按零处理。
IPA 同步输出每秒工作量、应用 CPU 时间、回调延迟，以及触控有效时的事件延迟和位移。

### 定位 vCPU 与翻译开销

对使用 Windows 多线程 TCG 的 FastQVM，在启动专用 daemon 前设置
`$env:FASTQVM_CPU_PROFILE='1'`。保留该进程的 `engine.log` 和同一次测量的宿主 JSONL。
采集结束后按实际路径执行以下命令。

实时采集时同时指定 `--host-samples` 和 `--launch` 或 `--restart`，脚本会在等待
启动回执期间通过独立连接读取进度。仍只发送一次启动请求，只采纳新 `run_id` 的
报告。客体如果串行处理所有请求，早期场景仍可能缺少宿主数据。

```powershell
python ios-bench.py --report D:\Lab\auto.json --host-samples D:\Lab\host.jsonl --cpu-log D:\Lab\engine.log
```

汇总先根据 IPA 的轮次和场景选择宿主时间段，再按宿主进程号和时间戳匹配 `fqcpu`。
`tlb_flushes` 按虚拟核分别对相邻样本求差，再在同一场景内求和。`full` 表示全量清理次数，
`partial` 表示局部清理涉及的 MMU 索引数，`elided` 表示无需清理而跳过的索引数。
旧日志缺少这些列时返回 `null`。这些计数与全局翻译块清空次数 `tb_flushes` 分开统计。
只有启用引擎的 CPU 采样才会记录这些字段。
只在同一连续窗口内求差值，忽略其他进程、时间段之间的空档及不完整行。
对每个核分别计算线程 CPU 毫秒数和翻译增量，全局清空与失效只计一次。
首末样本之外的活动不会进入差值，短场景尤其需要核对样本量。

- `translations` 统计完成的翻译调用，`code_bytes` 统计对应的宿主代码量。
  同一段客体代码被重复翻译会反复计入，不能当作缓存驻留量。
- `translation_kinds` 区分并发重复插入 `duplicates`、本代内相同键局部失效后的重建
  `rebuilt`、一次性翻译 `temporary` 和本代新增键 `new_in_epoch`。四者之和等于
  `translations`。全量清空后重新开始匹配历史，不能用新增键数推断整个进程的唯一指令数。
  旧版引擎没有分类计数时显示 `null`。
- `translation_wall_ms` 是所有核翻译调用的墙钟耗时之和，包含等待时间。
  各核可以并行执行，不能直接除以场景时长当成 CPU 占比。
- `hot_16k_pages` 按客体虚拟地址的 16 KiB 区间列出安全点样本数最多的五项。
  这些样本覆盖整台客体，不能单独确定函数名、应用归属或每条指令的执行耗时。

诊断日志含客体地址，保存在仓库外。采样会增加退出次数，正式性能对比请关闭开关。

## 连续键入与退格

使用 `samples/bench/build.py --typing` 构建专用包。第一轮用 `--typing-qmp` 正常键入，
第二轮对同一台已解锁的测试机加 `--typing-burst`。两轮使用不同的报告文件。

```sh
python3 ios-bench.py --tcp "$GUEST" --typing-qmp "$QMP" --ipa "$IPA" --launch --out paced.json
python3 ios-bench.py --tcp "$GUEST" --typing-qmp "$QMP" --typing-burst --restart --out burst.json
```

正常键入在按下后等待 35 毫秒，释放后等待 115 毫秒。突发模式去掉这两段等待，
仍逐个等待 QMP 回执。两轮均须确认应用在前台且文本框进入测量阶段，按固定顺序输入
`fastx`、退格、`qvm` 和回车，每轮只发送一次。核对日志中的发送耗时、20 个 QMP 回执
和应用报告的 `extra.typing`，其中应有 9 次编辑、0 次顺序错误并成功提交。
这项测试覆盖 UIKit 文本框。Safari 网页和地址栏需分别验证。

## 原生手势压力测试

使用 SinapisBench 1.4 的 `--touch` 构建。将 `--touch-qmp` 指向同一台 VM 的控制套接字，保持设备解锁，测试期间不要手动操作。

Windows 对照测试先连续运行两轮 Touch，第二轮只用 `--restart`，再安装 Auto。
每轮都用不同的输出文件，在切换安装包前确认上一轮 `complete=true` 并保存报告。
两个包共用应用标识。在运行过相机测试的客体中，曾出现 QMP 手势发送成功而
应用记录为零事件的情况。报告同时列出事件数、移动帧和首次移动时间，便于判断
测量窗口内真正发生滚动的时间。无事件时不能把零延迟当成有效结果。

```sh
python3 ../../../samples/bench/build.py --touch --out /tmp/bench-touch
python3 ios-bench.py --unix /tmp/lab/guest --touch-qmp /tmp/lab/ctl \
  --ipa /tmp/bench-touch/SinapisBench.ipa --launch --out /tmp/touch.json
```

Windows 可用本机 TCP 端口。复测已安装的手势版时执行以下命令。

```powershell
python ios-bench.py --tcp 127.0.0.1:1339 --touch-qmp 127.0.0.1:4445 --restart --out D:\Lab\touch.json
```

每项测量 12 秒。列表先上滑，分页先左滑，随后交替反向，慢拖与快速甩动轮换。卡片沿双环路径拖动。脚本在手势之间默认等待 0.35 秒，每次按下前重新检查报告的当前场景、测量状态与 `apps.foreground` 确认的前台应用。中断时尝试在当前位置抬手。启用下方的 F7 同步抽样时，`--qmp` 和 `--touch-qmp` 使用各自独立的 QMP 端口。

前台查询最长等待 10 秒。如果最初的场景报告已经超过 2 秒，脚本会在按下前重读报告，
再次确认轮次和当前测量场景。场景发生切换时跳过本次手势。

`sent` 统计 QMP 完成的手势。应用端的 `extra.touch` 记录实际识别的手势数、移动距离、移动与惯性帧数、反向次数和触控事件延迟。任一项缺少输入或实际位移，本轮返回 1。首移动时间 `first_move_ms` 从场景开始计时，包含宿主轮询和确认前台所用时间。

需要定位触控事件丢失时，在专用测试机启动前设置 `VPHONE_TOUCH_TRACE=1`。
Windows 上可用采集日志中的 `start_ns`、`end_ns` 与引擎日志的 `touchrep` 时间对照。
`foreground_ms` 是前台确认耗时，`qmp_events` 统计已应答的输入批次。USB 可以合并移动事件，
最后一次抬手也可能稍晚才被客体读取。按按下和释放配对核对，应用是否接受手势以 IPA 报告为准。
诊断日志包含触点坐标，常规性能测量保持关闭。

## 同步抽样 F7 画面

SinapisBench 1.2 起可以对照应用回调和宿主收到的画面。在运行引擎的主机执行，选用同一台 VM 的 vphoned、QMP 和设备目录。关闭该设备的显示窗口，保持 VM 运行。采集器遵守显示锁，窗口已占用显示时会报告采集失败。

```sh
python3 ios-bench.py --tcp 127.0.0.1:1339 --restart --out /tmp/run.json \
  --capture /opt/sinapis/sinapis-frame-capture --qmp tcp://127.0.0.1:4444 --bundle /tmp/lab/iPhone16
```

Windows 使用相同参数，将 `--capture` 指向 `sinapis-frame-capture.exe`。启用后默认每 0.65 秒读取一次进度。场景进入测量期时，工具按 60 Hz 上限抽样 2 秒，在采样前后核对轮次、已完成项数和测量状态。临时截图随采样结束清理。应用报告仍写入 `--out`，另存 `run.json.f7.json`。抽样会启用实际显示输出并增加宿主负载，比较两轮时应使用相同配置。

- `rgb_changes_per_s` 统计采样期间整屏 RGB 发生变化的次数，包含计时文字和进度条。视频的新画面数不能直接从这个指标推算。
- `p95_ms` 取自 F7 发布时钟，`callback_p95_ms` 是应用整段测量期的回调间隔。序列有缺帧时，工具跳过跨缺口的间隔，`gaps` 给出缺帧数。
- 采样跨场景时标为 `crossed_boundary`。采集失败、未确认和错过场景分别为 `capture_failed`、`unconfirmed` 和 `missed`。这些结果不参与画面统计，进程返回 1 并保留应用报告。

## 自动导出日用场景数值

在原有的实时采集命令或离线报告命令中加入 `--metrics-out`，指定新的 JSON 路径。已有 IPA 和已保存的报告都能使用。

```sh
python3 ios-bench.py --report /tmp/after.json --metrics-out /tmp/after-metrics.json
```

`scenes` 按原顺序保留各项状态、应用回调间隔、每秒回调数、主线程工作耗时和长间隔占比。
同时提供 `--host-samples` 时，`host` 包含有效采样时长、进程 CPU、内存和分显卡峰值。
提供 `--cpu-log` 时，`vcpu` 包含翻译次数、生成代码字节数、翻译块与 TLB 失效增量。
缺少有效采样窗口时省略对应字段。地址采样只在本地控制台显示。
`by_stall_rate` 按超过 100 ms、超过 33 ms 的比例和 p95 依次排序。`excluded` 列出失败、样本不足、
未发生有效移动等无法排名的场景。有效触控另记事件延迟、手势数和移动距离。部分报告仍会导出，
请检查 `complete` 和 `active`。回调速率只覆盖测试应用，桌面、控制中心和 Safari 需要分别验证。

## 离线诊断

```sh
python3 ios-bench.py --report /tmp/after.json --baseline /tmp/before.json
python3 -B test_ios_bench.py
```

报告按 CADisplayLink 回调间隔 p95 从高到低排序，同时显示中位数、最大值、严格超过 33 和 100 ms 的次数、主线程工作时间 p95、应用 RSS 采样峰值和内存警告次数。宿主 FastQVM 的内存由宿主计数器记录。应用回调频率不能直接视作屏幕呈现帧率。

保持两次运行的应用版本、测试条件和目标刷新率一致。回调 p95、主线程工作 p95 和应用 RSS 的差值为当前值减基线值，单位分别为毫秒、毫秒和 MiB。长间隔占比差值以百分点表示。上述指标下降表示改善。

同一场景的工作单位一致且基线工作量大于零时，先按实际采集时长换算每秒工作量，再计算相对基线的百分比变化。正值表示吞吐增加。触控场景若手势数不一致或缺失，跳过移动帧速率对比。即使手势数相同，也应检查位移、移动帧和首移动时间，避免比较负载差别过大的两轮。

少于 20 个间隔时，按最近秩计算的 p95 等于最大值，标为 `weak`。弱样本及失败、中断、缺失场景跳过比较。报告未完成、时间戳无效、刷新率不同或 `run_id` 相同时，整轮跳过 A/B 差值。

退出码 0 表示采集数据完整可用，1 表示报告不完整、场景不可用或比较条件不匹配，2 表示参数、传输或报告格式错误，130 表示用户中断。退出码不判定帧率是否达标。
