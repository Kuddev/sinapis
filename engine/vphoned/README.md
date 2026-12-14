# iOS 客体单应用查询与启动计时

补丁对应 [vphone-cli 2.17.1](https://github.com/Lakr233/vphone-cli/tree/1316940501398ea279f960ee7d838f93885730d4)
和该版本锁定的 [icli](https://github.com/owngoal-dev/icli/tree/bd25a1d08ce951e10ac4ee572f432550525bd353)。

## 部署到 23G90 开发机

[签名程序与校验清单](https://github.com/Kuddev/sinapis/releases/tag/guest-ios-arm64-409bcc6)
来自 [Xcode 26.6 构建](https://github.com/Kuddev/sinapis/actions/runs/49067877106)。
`vphoned` 是客体服务，已静态链接修补后的 icli 库。独立的 `icli` 是可选客体命令行工具。

已安装 2.17.1 的设备可直接通过该设备的回环端点或 vsock 更新。解压签名包后，
在仓库根目录执行以下命令。省略 `-apply` 只核验当前服务。加上 `-launch BUNDLE_ID`
会在核验通过后启动该应用一次，并输出 JSON 计时和前台证据。

```sh
go build -mod=vendor -o /tmp/sinapis-guest-update ./engine/vphoned/update
/tmp/sinapis-guest-update -endpoint "$GUEST_ENDPOINT" -apply "$GUEST_DIR/vphoned"
/tmp/sinapis-guest-update -endpoint "$GUEST_ENDPOINT" -launch "$BUNDLE_ID"
```

更新器核对本机文件的长度和固定 SHA-256，只对已识别的原版代理提交
`agent.apply_update`。客体将签名文件写入自己的缓存并重启服务，原系统程序保留为回退。
更新成功需要新的进程实例、匹配的 `binary_hash` 与设备信息。重复执行会直接核验已更新的实例。
确认新版正常后重建热快照，恢复旧快照会带回旧进程。

解锁设备后再使用 `-launch`。若客体只确认了 PID，更新器最多再用 60 秒只读查询前台，
要求 bundle ID、PID 和代理实例一致。`host_foreground_ms` 从宿主发出启动请求计至取得前台证据，
包括采样间隔。原始客体回执和 `timing.guest.stages_ms` 保持原值。

新盘沿用 `ios stage-agent` 的原版归档、服务配置和 Swift 兼容库，程序改用固定摘要的
Sinapis 版本。首次制备从 GitHub 下载，离线制备时指定 `SINAPIS_IOS_GUEST_DIR`
为解压后的绝对目录。源码重建在 macOS 的全新目录运行
`bash engine/vphoned/build.sh "$OUTPUT_DIR"`，输出目录须为尚不存在的绝对路径。
新构建产物需要独立核验后更新固定摘要。

Windows 的 `ios stage-agent` 在准备 23G90 新机安装清单时一并校验并加入 VPhone 2.17.1 的 `VPhoneVirtIOSound.driver`、`Info.plist` 和 `_CodeSignature/CodeResources`。客体文件仍由既有的安装和读回校验流程处理。旧虚拟机不会因替换启动器而自动安装 HAL。Windows 引擎清单中 `virtio_sound` 只表示可挂载 VirtIO 声卡，音频输出需在 iOS 中另行确认。

## 启动分段

`apps.launch` 和 `apps.terminate` 按 bundle ID 查询 `LSApplicationProxy` 和 RunningBoard。
已经停止的应用直接返回 `already_stopped`。仅在 RunningBoard 单点查询不可用时查运行进程，
必要时精确匹配应用的可执行路径。三个操作都跳过安装目录枚举与签名读取。

`apps.foreground` 保留上游焦点判定，包括多窗口进程检查，随后按 ID 查询名称和 PID。
前台回执复用同一次启动的已验证焦点，弱匹配或超时再查。
超时时保留对启动前已运行进程的检查，设备锁定和系统拒绝仍沿原错误路径返回。

`apps.launch` 普通启动回执增加可选 `sinapis_timing`。三个微秒字段按客体单调时钟划分。
`preflight_us` 到提交系统请求为止，`launch_app_us` 计系统接受请求的耗时，
`foreground_us` 含等待前台与 PID 取证。用 `sinapisctl ios launch --timings` 查看结果。
URL 启动不报告前台成功。

`stages_ms` 报告 `ls_query`、`rbs_before`、`spawn`、`pid_queries` 和 `total`。
`pid_ready` 与 `foreground_confirm` 都从系统接受启动请求起算，可与查询耗时重叠，
只有取得对应证据才返回。

## 设备查询

Sinapis 从当前 `/v1/health` 的 `sinapis_device` 读取系统版本和产品型号。
原版 2.17.1 通过已锁定的可执行文件摘要识别，直接使用该次健康响应的 `ios`。
其他版本若未提供扩展，安装预检仍查询 `device.info`，以保留设备族和能力约束。
`device.screen` 每次查询当前方向下的屏幕尺寸。宿主的安装预检和分辨率查询各有
20 秒总时限，包含旧代理回退和读取响应体。调用者指定更短时限时按其期限结束。

完整的 HTTP `device.info` 诊断仍按原格式返回。屏幕与方向共享同一次有效显示布局。
无参数的并发调用只共享尚未结束的采集，各自保留 RPC ID。每次最多接纳 8 个请求，
15 秒仍未返回时报告 `device_info_timeout`。底层服务仍阻塞时后续请求收到
`device_info_busy`。常规健康检查有独立的执行队列和期限。

## 定向测试

在应用补丁之前，用原始源码运行 Swift 用例。脚本在临时目录验证摘要并应用补丁，
从结果提取要测试的函数，使用模拟系统服务、信号和时钟。可用 `--frontend` 指定 Swift 前端。

```sh
python3 engine/vphoned/tests/check.py "$ICLI" "$VPHONE"
```

使用已打补丁的 icli 副本在 macOS 上执行 Objective-C 桥接测试。

```sh
src="$ICLI/Sources/IcliSystemPrivate"
sandbox=$(mktemp -d)
clang -fobjc-arc -framework Foundation -I "$src/include" -I "$src" \
  engine/vphoned/tests/target-application.m -o "$sandbox/check"
"$sandbox/check"
rm "$sandbox/check"
rmdir "$sandbox"
```
