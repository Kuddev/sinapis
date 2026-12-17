# Windows 上的 iOS 应用开发验证

用自有测试应用验证构建、安装、更新和交互。开始前准备独立的测试设备，确认该设备由当前资料库管理。保留原机和只读镜像。不要将多个运行实例指向同一写层。

## 构建和检查

按 [Sinapis Hello 构建说明](../samples/hello/README.md) 准备 Clang 和 Mach-O 链接器。示例使用最小公开 ABI 声明，完整应用还需要与项目匹配的 SDK 和构建工具。以下 PowerShell 命令在仓库根目录运行。`$env:SINAPIS_BIN` 指向解压后的程序目录。

```powershell
$ctl = Join-Path $env:SINAPIS_BIN 'sinapisctl.exe'
$out = Join-Path $env:TEMP 'SinapisHello-v1'
python samples/hello/build.py --out $out
$ipa = Join-Path $out 'SinapisHello.ipa'
& $ctl ipa inspect --plan $ipa
Get-FileHash -Algorithm SHA256 $ipa
```

检查 Bundle ID、构建号、arm64 架构和最低系统版本。对同一源码和工具链，在两个新的输出目录分别构建，比较 SHA-256。修改应用版本后，记录新构建号和产物哈希。

## 安装、运行和更新

先核对测试机的资料库、设备 ID、运行目录、写层和当前进程身份。只使用本次启动实际返回的本机端点。设备暂停、未就绪、端点变更或身份不确定时停止操作。

```powershell
& $ctl vm status --no-start --data-dir $env:SINAPIS_DATA_DIR $env:SINAPIS_VM_ID
$ep = $env:SINAPIS_HELLO_ENDPOINT
if ($ep -notmatch '^http://127\.0\.0\.1:[0-9]+$') { throw '请核对当前测试机端点' }
& $ctl ios install --endpoint $ep --launch --timings $ipa
& $ctl ios foreground --endpoint $ep
& $ctl ios apps --endpoint $ep --filter running
```

1. 分别记录检查、上传、安装和启动的耗时。安装成功后如果启动失败，先核对运行状态，避免重复安装。
2. 确认前台应用是 `dev.sinapis.hello`，且客体返回明确的前台确认及有效 PID。
3. 在测试窗口点击三次按钮，核对该进程日志中的三个计数。再输入预设短文本并提交，核对日志里的长度。只保留测试应用的预期回执。
4. 使用同一 Bundle ID 和新构建号覆盖安装。核对客体应用列表中的构建号、前台进程与本轮操作日志，分别记录首次安装和覆盖更新的耗时。
5. 保留失败、超时和缺失回执。测试后正常关机，核对进程退出和写层锁释放。

## 判断体验

分别记录冷启动、暂停恢复、首次操作和预热后的表现。记录宿主内存、客体内存、vCPU 数量、翻译缓存容量和显示刷新率。比较相同操作时，保持其余配置一致。客体绘制、窗口交付和应用响应分别计时。只有点击计数或输入提交等真实回执可以确认操作生效。
