# 芥子性能测试

SinapisBench 在前台自动轮测 13 个场景。使用 iOS 15 及以上的 arm64 iPhone 测试虚拟机。应用使用公开系统接口，资源随包生成，运行无需联网。构建使用 Linux、Python 3.10+、Clang、LLD 的 ld64.lld 和带 libx264 的 FFmpeg。检查脚本还需要 cc 和 ffprobe。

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

场景就绪后通常采集 6 秒，少于 32 个间隔时延长至最多 18 秒。载入超时为 90 秒。每个场景结束后原子更新应用容器内的 `Documents/SinapisBench.json`。用 `run_id` 区分轮次。判断结果要同时检查整轮的 `complete` 和每项的 `status`。不足 20 个间隔、视频时钟停滞、资源加载失败或中断会单列。

`p50_ms`、`p95_ms`、`max_ms` 统计 CADisplayLink 回调之间的单调时间。结合 F7 变化帧与真实应用操作核对最终画面。先看基础动画是否也有长停顿，再检查各项的 `work_p95_ms` 与 16.67 ms 帧预算。它只统计回调内的同步工作，异步合成、解码和 WebKit 子进程要结合宿主数据定位。`setup_ms` 含至少 400 ms 预热，`media_ms` 记录播放时钟推进，`rss_peak_mib` 是本应用进程的采样峰值。临时文件读写包含系统缓存。

1.1 的 `extra` 增加场景采集期间的客体主线程和进程 CPU 毫秒数（`main_cpu_ms`、`process_cpu_ms`）。进程包含后台线程，合计可超过墙钟时间。用 `callback_lag_p95_ms` 查看显示时间戳到回调入口的延迟。客体 CPU 计时与宿主线程调度统计分别采样。

视频项的 `extra.player` 记录从准备开始到首次观察到资源就绪、图层可显示及播放时钟前进的时间（`item_ready_ms`、`display_ready_ms`、`clock_start_ms`），以及结束时的播放器状态和等待原因。未取得的 CPU 时间和就绪时间记为 -1。90 秒超时仍判为失败。

1.2 在场景资源就绪后将 `measuring` 设为 `true`，在准备下一场景、停止或结束时设为 `false`。就绪报告写入后才开始统计 CPU、视频时钟和回调间隔。宿主采集器可用这个标记在同一场景内抽样 F7 画面。
