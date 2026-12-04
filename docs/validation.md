# 验证记录

日期：2026-12-04。开发主机为 Linux arm64，没有完整 iOS VM。

## 当前阶段已执行

- `go test -mod=vendor ./...` 与 `go vet -mod=vendor ./...`：通过。
- IPA：XML / binary plist、无效包、重复主应用、超大元数据、模拟器包；
  模拟 vphoned 的上传、RPC 顺序、失败不得启动、部分成功与取消：通过。
- 下载缓存：中断后 Range 续传、服务器忽略 Range 后重下、错误 Content-Range 不追加、
  哈希错误不提交、镜像回退、取消保留部分文件、已有缓存复核与活动条目禁止清理：通过。
- 真实上游包：vphone-cli 2.19.0，46,854,986 字节，SHA-256
  `0a4a7c467e3907e08cb7bb476389598e9e30386568c1ebca4ba4b3fd9070fedb`。
  下载通过；主动中断后第二次从 31,895,861 字节续传并完成校验。
- 真实上游包：Reims Windows x64 runtime `runtime-2df30ff`，50,610,180 字节，
  SHA-256 `cd155c15b83de6d3d4534b882016c8a1d1fb7cb01cabd515f3a4902fefc180cd`。
  下载与校验通过；未在 Linux arm64 上执行 Windows 运行时。
- 本地 IPC：实际 Unix socket daemon、健康检查、空资料库、重复 daemon 拒绝、关闭：通过。
- 生命周期：使用真实的合成外部进程实现 QMP，覆盖登记、启动、重复启动拒绝、正常断电请求、
  退出后释放锁、日志读取，以及 supervisor 端关闭锁描述符时子进程继续占有锁：通过。
  这证明进程管理路径，不等同于真实 QEMU / iOS 验证。
- UI：五页导航、四种主题、减少动态效果、文件选择、后台结果与最小窗口操作可达：通过。
- 截图：五个页面 × light/dark × 1280×800 / 960×700，共 20 张实际离屏 PNG。
  已查看浅色设备页、深色运行时页，主要内容和操作可见，超出窗口的区域可滚动。
- Linux arm64 与 Windows amd64 构建、程序级 CLI / IPC smoke 由当前打包检查记录。
- Linux arm64 统一程序打包和 CLI / IPC smoke：通过；完整 ZIP 约 4.5 MB。
- Windows amd64 交叉构建：通过；含 WSL helper 的完整 ZIP 约 8.5 MB。
  Windows 原生 IPC / CLI 检查以对应 CI runner 的结果为准。

## CI 与原生平台

上一提交 `8628415` 的 Windows / macOS / Ubuntu 原生测试与打包全部通过。
提交 `227f3f7` 的 Linux / macOS 原生打包、CLI 与本地 IPC 检查通过，
Windows 编译和单元测试通过；程序级 Python 检查因默认 cp1252 解码中文 JSON 失败。
脚本已改为明确使用 UTF-8，Windows 程序级检查以修复后的 CI 结果为准。
macOS GUI 在原生 runner 上启用 CGO 与 Apple SDK，不将 Linux 的 CGO=0
交叉编译作为可用的 Mac GUI。

## 未完成与未实测

- 新 VM 自动固件下载、DAG 置备、首次启动与可恢复安装；现有 `vm create` 仅登记已有 bundle。
- macOS Reims / VZ 的 VM 创建与启动（已有固定下载配方不代表此能力已实现）。
- 真实 QEMU / vphone VM、iOS 主屏、真实 IPA 安装与启动。
- Windows 原生 UI → WSL CLI / localhost 转发 → 实际 AF_VSOCK → iOS 整条路径。
- macOS vphone-cli 的 VM 启动与代理端点接入。
- Windows/macOS 原生冷启动、空闲内存、静止 GPU 帧数、遮挡与动画 CPU 测量。
- 完整 UI 新建向导、任务时间线、首次启动引导、诊断包导出、应用内语言切换。
- 保存 guest 内存状态、自动首启快照、画面嵌入、MCP、CPU 转译。

VM 独占锁只约束 Sinapis 启动的实例，不能阻止其他程序绕过它直接操作磁盘。
无窗口驱动停止动画只证明该测试路径不继续申请帧，不充当原生 GPU 零帧测量。
