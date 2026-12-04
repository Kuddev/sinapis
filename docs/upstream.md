# 上游核对记录

核对日期：2026-12-04。实现前直接读取了下列仓库的指定提交及其协议源码。

| 项目 | 固定提交 | 用途 |
| --- | --- | --- |
| Kuddev/mujica-ui | `3c348b5fd79ce58389ce492fcdcd7643ff74292f` | 原生 UI、事件驱动唤醒、无窗口驱动 |
| YahiaAngelo/vphone-linux | `5c4e0ec33c0189ee10d484d965848b3b9d37e39f` | 完整 iOS VM；`tools/install-ipa.py` 的客体安装协议 |
| Lakr233/vphone-cli | `36bb0e562c0468aca98451c118eef86b2b7084ea` | macOS 完整 iOS VM；平台与后续适配边界 |

当前实现依据 `vphone-linux/tools/install-ipa.py` 核对：

- 客体 CID 默认 3，vphoned vsock 端口 1339。
- 上传接口为 `PUT /v1/files/content?path=...`。
- RPC 接口为 `POST /v1/rpc`，请求包含 method / params / id。
- `apps.install` 参数为 `path`，`apps.launch` 参数为 `bundle_id`。
- 上游提示 Linux 默认 vsock 发送缓冲区可能使较大上传阻塞，需增大缓冲区。

本项目自行实现协议客户端，不复制上游 Python 脚本。
上游的兼容性、性能与许可说明不能转换为 Sinapis 的实测结果或通用法律保证。
不分发 Apple 镜像、固件、ROM 或预装 VM。第三方运行时按其各自许可单独处理。
