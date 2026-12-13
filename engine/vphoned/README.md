# iOS 客体单应用查询与启动计时

补丁对应 [vphone-cli 2.17.1](https://github.com/Lakr233/vphone-cli/tree/1316940501398ea279f960ee7d838f93885730d4)
和该版本锁定的 [icli](https://github.com/owngoal-dev/icli/tree/bd25a1d08ce951e10ac4ee572f432550525bd353)。
在两个独立的源码副本上，先核对输入，再同时应用两份补丁。把 Xcode 工程的 icli 依赖指向修补后的本地包，按上游流程构建 vphoned。两个项目的 MIT 许可证随补丁保留。

```sh
patches="$PWD/engine/vphoned"
(cd "$ICLI" && shasum -a 256 -c "$patches/icli.sha256")
(cd "$VPHONE" && shasum -a 256 -c "$patches/vphone.sha256")
git -C "$ICLI" apply --check --whitespace=error-all "$patches/icli-launch.patch"
git -C "$VPHONE" apply --check --whitespace=error-all "$patches/vphone-launch.patch"
git -C "$ICLI" apply "$patches/icli-launch.patch"
git -C "$VPHONE" apply "$patches/vphone-launch.patch"
```

`apps.launch` 和 `apps.terminate` 按 bundle ID 查询 `LSApplicationProxy` 和 RunningBoard。
已经停止的应用直接返回 `already_stopped`。仅在 RunningBoard 单点查询不可用时查运行进程，
必要时精确匹配应用的可执行路径。三个操作都跳过安装目录枚举与签名读取。

`apps.foreground` 保留上游焦点判定，包括多窗口进程检查，随后按 ID 查询名称和 PID。
前台回执复用同一次启动的已验证焦点，弱匹配或超时再查。
超时时保留对启动前已运行进程的检查，设备锁定和系统拒绝仍沿原错误路径返回。

`apps.launch` 普通启动回执增加可选 `sinapis_timing`。三个微秒字段按客体单调时钟划分。
`preflight_us` 到提交系统请求为止，`launch_app_us` 计系统接受请求的耗时，
`foreground_us` 含等待前台与 PID 取证。用 `sinapisctl ios launch --timings` 查看结果。
URL 启动不报告前台成功。原版发布包的哈希和安装准入保持不变，客体补丁只随重新构建和验证的版本生效。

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
