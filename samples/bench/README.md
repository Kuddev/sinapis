# 芥子性能测试

SinapisBench 在前台自动轮测 22 个场景，另有 3 项原生触控专项测试。使用 iOS 15 及以上的 arm64 iPhone 测试虚拟机。应用使用公开系统接口，离线资源随包生成，联网场景需要可达的测试端点。构建使用 Linux、Python 3.10+、Clang、LLD 的 ld64.lld 和带 libx264 的 FFmpeg。检查脚本还需要 cc 和 ffprobe。

在仓库根目录运行以下命令，构建产物保存在仓库之外。

```sh
out="$HOME/.local/state/sinapis/bench"
python3 samples/bench/build.py --out "$out"
python3 -B samples/bench/check.py "$out/SinapisBench.ipa"
```

可以直接用 Sinapis 安装并打开 IPA，也可以用[自动采集脚本](../../scripts/ios-engine/tests/ios-bench.md)在 Linux 或 Windows 启动、取回 JSON、复测并比较。完成后应用按回调间隔 p95 排序，支持复制 JSON 和重新测试。停止或退到后台会保存中断状态。

| 场景 | 负载 |
| --- | --- |
| 基础动画、设置列表、桌面横滑 | 单图层运动、1200 行可复用原生列表、五页图标双向翻动 |
| 相册、解码、图层 | 36 格图片流、反复解码 720 × 720 JPEG 并显示、48 个半透明图层 |
| 网页、视频、混合 | WKWebView 加载并滚动 160 张图文卡片、AVPlayer 播放 720p/30 H.264、视频与列表同时运行 |
| 整数、指针、复制、文件 | 每次 65536 轮 xorshift、4 MiB 随机依赖链、复制 1 MiB、写入并读回校验 64 KiB 临时文件 |
| 甩动、翻页、卡片、模拟解锁 | 加速后按指数减速滚动五屏、双向逐页吸附、16 层卡片沿曲线拖移、上滑揭开图标页 |
| 联网页面、串行与并发 | WebKit 读取远程文档并滚动，临时 URL 会话各发 4 次 GET |
| 前后摄像头 | 分别打开广角设备，统计视频采样与丢帧 |

## 播放与滚动

1.5 的 `--daily` 包依次运行单独播放、播放并滚动相册、播放并滚动离线网页。通过 `--assets-ipa` 可复用本地可信测试包的 6 张 JPEG、离线网页和视频，代码和元数据重新构建。测试信号为 48 kHz 双声道 PCM，左右声道分别为 997 Hz 和 1501 Hz，峰值 1024。只播放，不录音。

`extra.audio` 记录输出端口、采样率、设备时钟、播放位置和两者的推进差。未建立输出、播放提前结束或时间推进不足时，音频项失败，滚动仍采集回调。`gmt_offset_seconds` 是 iOS 当时的 UTC 偏移秒数。页面指标覆盖应用内部，系统桌面、通知中心和 Safari 必须在宿主另采真实输入及完成信号。

在使用 FastQVM DirectSound 后端的隔离机启动前设 `FASTQVM_AUDIO_CHECK=1`，可在引擎日志中按秒查 `fastqvm-audio` 统计。`gaps5ms` 是夹在非静音样本之间的双声道近零段次数，`jumps` 按左声道参考音的峰值统计突变，`resync` 是播放过程中重新定位写游标的次数。这些指标只用于该参考音。没有宿主样本时不能推断音质，写入音频缓冲也不代表物理扬声器已验证。

## 原生打字测试

1.6 的 `--typing` 包使用 UIKit 文本框接收真实按键。先确认前台和 `measuring=true`，再输入 `fastx`、退格、`qvm` 和回车。采集器在一个轮次内只发送一次。应用逐步核对变化并保存 `extra.typing` 的编辑次数、顺序错误次数、提交状态和计时。报告不包含输入内容。首个编辑时间从测量开始计算，包含宿主等待前台的时间。测试包共享同一个应用标识，切换前先保存上一轮的完整报告。

```sh
python3 samples/bench/build.py --typing --out "$out/typing"
python3 scripts/ios-engine/tests/ios-bench.py --tcp "$GUEST" --typing-qmp "$QMP" --ipa "$out/typing/SinapisBench.ipa" --launch --out "$out/typing-result.json"
```

`GUEST` 与 `QMP` 均使用当前隔离机的 `127.0.0.1:端口`，分别对应客体 HTTP 桥接端口和生命周期控制端口。

## 原生触控专项

1.4 提供单独的触控安装包，两种构建共用应用标识。切换前先保存上一轮报告。

```sh
python3 samples/bench/build.py --touch --out "$out/touch"
python3 -B samples/bench/check.py "$out/touch/SinapisBench.ipa"
```

触控包依次运行以下三项，每项就绪后采集 12 秒。看到「采集中」后在画布内操作，也可以由宿主根据 `active` 和 `measuring` 注入手势。以屏幕左上角为原点，在 393 × 852 点屏幕上可用 x 为 0.18–0.82、y 为 0.31–0.72 的归一化范围。

| 场景 | 操作 |
| --- | --- |
| `touch-list` | 上甩原生列表，让它自行滑行，再向下拖动和反向甩动 |
| `touch-pages` | 左滑切换图标页，再右滑返回，观察系统分页吸附 |
| `touch-drag` | 从屏幕中心拖动卡片，可抬手后在画布内任意位置继续拖动 |

`extra.touch` 记录手势识别次数、累计位移（点）、观察到位置变化的回调数、减速期回调数及主方向反转次数。未识别手势、移动不足 24 点或位置变化少于 3 次均标为失败。`first_move_ms` 从场景采集开始计时，包含等待操作的时间。`event_lag_p95_ms` 和 `event_lag_max_ms` 统计触控事件时间戳到应用窗口收到事件的延迟。屏幕变化需另用 F7 采集。自动版按固定轨迹驱动，模拟解锁只覆盖应用内部图层动画，系统解锁需单测。

## 网络、相机与指标

默认在联网网页场景载入 W3C CSS Color 3 规范，网络请求访问 https://example.com/ 。这两项可能产生外部流量。通过构建参数 `--web-url` 和 `--probe-url` 指定无需认证的 HTTPS 测试地址。网络受限的测试 VM 可以给两个参数传入 `http://10.0.2.100/`，前提是已配置提供长文档的 usernet guestfwd 服务。此时测得的是本地链路性能。两个端点均禁止内嵌凭据和查询字符串。

每个网络场景的 `extra.network.requests` 按完成顺序记录状态码、错误码、响应字节数和耗时。串行、并发各要求 4 次非空 2xx 响应，18 秒内未完成标记为失败。远程网页另检查主文档状态码和页面高度。`web_load_ms` 取自 WebKit 导航完成回调。

相机场景使用系统授权流程，只统计样本到达时间。应用不保存或上传摄像头图像。设备缺失、授权失败、启动失败、30 秒内没有首帧或采集停滞都会单独记录。`extra.camera` 给出授权状态、首帧耗时、回调间隔 p95 和丢帧计数。相机样本数取自 `units`。

场景就绪后通常采集 6 秒，少于 32 个间隔时延长至最多 18 秒。载入超时为 90 秒。每个场景结束后原子更新应用容器内的 `Documents/SinapisBench.json`。用 `run_id` 区分轮次。判断结果要同时检查整轮的 `complete` 和每项的 `status`。不足 20 个间隔、视频时钟停滞、资源加载失败或中断会单列。

`p50_ms`、`p95_ms`、`max_ms` 统计 CADisplayLink 回调之间的单调时间。结合 F7 变化帧与真实应用操作核对最终画面。先看基础动画是否也有长停顿，再检查各项的 `work_p95_ms` 与 16.67 ms 帧预算。它只统计回调内的同步工作，异步合成、解码和 WebKit 子进程要结合宿主数据定位。`setup_ms` 含至少 400 ms 预热，`media_ms` 记录播放时钟推进，`rss_peak_mib` 是本应用进程的采样峰值。临时文件读写包含系统缓存。

1.1 的 `extra` 增加场景采集期间的客体主线程和进程 CPU 毫秒数（`main_cpu_ms`、`process_cpu_ms`）。进程包含后台线程，合计可超过墙钟时间。用 `callback_lag_p95_ms` 查看显示时间戳到回调入口的延迟。客体 CPU 计时与宿主线程调度统计分别采样。

视频项的 `extra.player` 记录从准备开始到首次观察到资源就绪、图层可显示及播放时钟前进的时间（`item_ready_ms`、`display_ready_ms`、`clock_start_ms`），以及结束时的播放器状态和等待原因。未取得的 CPU 时间和就绪时间记为 -1。90 秒超时仍判为失败。

1.2 在场景资源就绪后将 `measuring` 设为 `true`，在准备下一场景、停止或结束时设为 `false`。就绪报告写入后才开始统计 CPU、视频时钟和回调间隔。宿主采集器可用这个标记在同一场景内抽样 F7 画面。
