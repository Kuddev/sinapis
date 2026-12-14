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

## 离线诊断

```sh
python3 ios-bench.py --report /tmp/after.json --baseline /tmp/before.json
python3 -B test_ios_bench.py
```

报告按各场景的 CADisplayLink 回调间隔 p95 从高到低排序，同时显示中位数、最大值及严格超过 33 和 100 ms 的次数。另列主线程工作时间 p95、测试应用进程的 RSS 采样峰值和内存警告次数。宿主 QEMU 进程的内存需要单独采集。A/B 差值使用当前值减基线值，p95 单位为毫秒，应用 RSS 单位为 MiB，长间隔占比差值单位为百分点。负数表示改善。保持两次运行的应用版本、测试条件和目标刷新率一致。判断实际滚动流畅度还需结合 F7 可见画面变化和真实应用操作。

少于 20 个间隔时，按最近秩计算的 p95 等于最大值，标为 `weak`。弱样本及失败、中断、缺失场景跳过比较。报告未完成、时间戳无效、刷新率不同或 `run_id` 相同时，整轮跳过 A/B 差值。

退出码 0 表示采集数据完整可用，1 表示报告不完整、场景不可用或比较条件不匹配，2 表示参数、传输或报告格式错误，130 表示用户中断。退出码不判定帧率是否达标。
