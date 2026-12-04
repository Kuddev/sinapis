# AI 操作接口契约草案

本页定义后续接口。当前预览版尚未提供 MCP 服务、语义节点树、增量观察或批量自动化；
已实现的 vphoned 安装/启动通道位于 `internal/guest`。

## 通道与授权

```text
MCP 客户端
    → 宿主 Sinapis daemon
    → 按 VM 授权的会话
    → virtio-vsock
    → 客体代理与系统可访问性接口
```

MCP 首先提供 stdio，Streamable HTTP 为显式启用的本机端点。后续 gRPC/CLI 使用同一份
操作模型。iOS 适配扩展 vphoned:1339；macOS/Android/Windows/Linux 分别读取 AXUIElement、
UiAutomation、UIA、AT-SPI2。平台能力由 capabilities 返回。

vsock 是传输方式，CID 只标识连接目标。握手必须验证协议版本、VM ID、boot ID 和会话随机数，
使用每 VM 配对密钥验证请求；密钥保存在用户配置区并限制当前用户权限。重启或回滚令旧会话失效。
宿主将客户端授权收敛为 observe/input/apps/files/screenshot 等作用域，默认只允许本机访问。
批量动作逐项校验授权；人工接管立即取消排队输入并使当前控制租约失效。

## 语义快照

```json
{
  "vm_id": "device-1",
  "epoch": "boot-opaque-id",
  "cursor": "opaque-cursor",
  "foreground_app": "dev.example.app",
  "nodes": [{
    "ref": "n42",
    "parent": "n10",
    "role": "button",
    "label": "继续",
    "value": null,
    "bounds": {"x": 20, "y": 420, "width": 200, "height": 44},
    "states": ["enabled", "visible"],
    "actions": ["tap"]
  }],
  "truncated": false
}
```

`ref` 在同一 epoch 内跟随同一语义对象稳定，不取数组下标或屏幕坐标。节点销毁后该编号不再
分配给另一对象；代理不能确认对象连续性时生成新编号。窗口或前台改变不等于全部编号重建。
重启、回滚及代理重置产生新 epoch。敏感 value 默认脱敏，节点可以标注 `redacted`。

bounds 使用客体逻辑坐标，回复附 display ID、缩放和方向；动作前重新解析 ref 的当前位置。
快照允许 query、max_nodes 和 token_budget，按匹配与可操作性返回，并明确标注截断与继续游标。

## 观察与增量

`observe(vm_id, since?, query?, token_budget?, timeout_ms?)` 返回完整快照或从 since 之后的增量：
`added`、`updated`、`removed`、前台变化和新 cursor。只有字段变化时才发送 updated。

cursor 对应已确认的一致视图，客户端完整应用响应后才能推进。事件缓冲有界，cursor 太旧或
前一 epoch 已结束时返回 `reset_required` 和新快照。多次无变化观察允许等待事件或超时，
不以持续截图轮询代替语义变化。

## 动作、等待与 flow

动作包括 tap、long_press、swipe、scroll_to、type、key、home、back、launch、open_url。
优先使用 ref；坐标动作须携带 display ID 与期望 epoch。每项动作包含 request_id，可重复查询
结果，不能因网络重试重复点击或输入。

等待条件包括：元素出现/消失、文本匹配、前台应用改变、UI 空闲。等待有明确截止时间；
`idle` 的含义由平台适配器声明，不能把无绘制帧直接当作业务完成。

```json
{
  "vm_id": "device-1",
  "epoch": "boot-opaque-id",
  "request_id": "client-operation-17",
  "actions": [{"kind": "tap", "ref": "n42"}],
  "wait": {"kind": "text_matches", "query": "完成", "timeout_ms": 5000},
  "observe": {"since": "opaque-cursor", "token_budget": 1200}
}
```

`flow` 顺序执行动作、等待条件，再返回结果与增量快照。批量不是事务：已执行的点击无法回滚。
响应逐项给出 accepted/completed/failed/cancelled、失败索引、实际执行次数和后续是否停止。
动作确认表示代理接收；界面效果由等待条件或后续观察确认。

至少区分 `unsupported`、`permission_denied`、`stale_ref`、`epoch_changed`、
`timeout`、`cancelled`、`reset_required` 和 `guest_disconnected`。发生错误时保留已完成动作，
默认停止后续输入，不通过截图猜测成功。

## 截图与 VM 操作

截图为辅助能力：从宿主 scanout 获取，支持区域/缩放，可选节点编号覆盖层。返回帧时间、
display ID 和对应语义 cursor；语义与图像无法对应时明确说明。日常 observe 不自动携带图像。

snapshot/fork/rollback 通过单独 VM capability 暴露。只有运行时支持完整 CPU/内存/设备状态
并通过恢复验证后才启用；回滚产生新 epoch。当前 `apple-gfx` 迁移阻塞见 [架构](architecture.md)。

## 实现验收

- 稳定 ref 在增量更新中保持，销毁/重建和回滚不误命中旧节点。
- 有界事件队列可恢复丢失 cursor；客户端取消会停止等待和未执行输入。
- 批量部分成功可重放查询，重试不会重复执行。
- 跨 VM 授权、过期租约、错误 epoch 和人工接管均有拒绝测试。
- 语义快照 P50 <50ms、动作接收 <10ms 为待测目标，按平台/应用/节点量记录实测。
