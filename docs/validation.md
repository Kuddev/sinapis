# 验证记录

日期：2026-12-04。开发主机：Linux arm64，无原生桌面和可用的完整 iOS VM。

## 已执行

- `go test ./...`：通过。覆盖归档检查、XML / binary plist、超大元数据、重复主应用、
  模拟器包、真实 HTTP 请求的上传与 RPC 顺序、失败时不启动、部分成功和取消。
- `go vet ./...`：通过。
- Mujica 无窗口交互：四页导航、浅深主题、Classic、减少动态效果、文件选择、
  后台结果回流、900 × 640 窗口下操作可达：通过。
- 实际离屏渲染：四个页面的 light / dark 共八张 PNG，已生成。
  浅色设备页与深色应用页已人工检查，内容和控件可见。
- Linux arm64 GUI / CLI 编译：通过。
- Windows amd64 GUI / CLI 交叉编译：通过；Windows GUI 尚未在 Windows 桌面实测。
- WSL / Linux 回环桥接：模拟上游测试通过；上传内容、编码路径与 RPC 响应保持一致，
  非回环绑定与浏览器 Origin 被拒绝。
- Windows amd64 便携包（含 Linux amd64 WSL helper）：约 10.8 MB；
  Linux arm64 便携包：约 6.8 MB。脚本会校验完整 ZIP 不超过 40,000,000 字节。

## 平台边界

macOS CLI 可以从当前主机交叉编译。macOS GUI 的 CGO=0 交叉编译不成立：
Mujica 的 Darwin 原生窗口与文件监视后端需要 CGO / Apple SDK。
构建脚本与 CI 因此在 macOS 原生 runner 上启用 CGO；未将失败的交叉编译记为通过。

最终桥接改动已通过本机测试与 vet；三平台原生构建由 Actions 单独记录结果。

## 尚未验证

- 真正的 VM 创建、iOS 启动、真实 IPA 安装和启动。
- Windows 原生 UI → WSL localhost 转发 → 实际 AF_VSOCK → iOS 的整条路径。
- macOS 原生窗口及 vphone-cli 转发接入。
- 宿主原生窗口的冷启动、空闲内存与静止 GPU 帧数。

无窗口驱动停止申请动效帧，只证明这条测试路径没有继续动画，
不能直接充当 Windows / macOS 原生 GPU 的零帧测量。
