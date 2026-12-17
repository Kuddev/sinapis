# 原生画面 gRPC 会话

`sinapis.v1.Devices.Display` 是本机双向流，`apiv1.Client` 实现
`uiapi.DisplayBackend`。Windows 使用当前用户命名管道，Linux 使用本机 Unix socket。
protobuf 只传控制消息和共享内存描述，不传像素。像素由客户端直接映射 F7 文件。

daemon 可单独注入显示后端，通用服务继续负责设备快照和其他操作：

```go
server := &apiv1.Server{
    Backend: service,
    DisplayBackend: uiapi.DisplayBackendFunc(host.OpenDisplay),
    // Tokens、Bus、Audit沿用daemon现有配置。
}
```

`DisplayBackend` 字段为空时，使用 `Backend` 已实现的同名接口。设备状态、capability 和
令牌检查在调用显示后端前完成；显式显示后端的失败直接返回客户端。

## 消息与权限

客户端首包是 `Open(id, display, fps, scale)`；ID 必须是 UUIDv7，display 为 0–15，
fps 为 1–240（0 使用 120），scale 为 1、2、4。服务端要求 `read`、设备处于
running/starting/paused，并且实际声明 `console.embed` 和 `frames.shm`。
`Opened(max_in_flight=2, input_allowed)` 确认会话建立。

| 客户端消息 | 服务端行为 |
| --- | --- |
| Input(request_id, events 或 button) | 检查 `operate`、递增的请求/事件序号、归一化坐标与实际输入能力；执行后返回 InputResult |
| Release(lease_id) | 归还本流交付的一个服务端帧租约；未知或重复 ID 是协议错误 |
| Close | 取消输入、退订后端，返回 Closed；继续接收存量租约的 Release |

单指、多指、键盘分别要求 `input.touch`、`input.multitouch`、`input.keyboard`；
触点 1–9 还要求多指能力。实体按钮使用 `button.<name>`。
后端 `DisplayUpdate.Capabilities` 非 nil 时替换服务端会话的输入能力表；Send 也必须
检查引擎当前能力。设备列表的能力仍由常规快照传递。

每次输入、帧和健康消息交付重新核对令牌；撤销通知即时关闭静止会话，到期由单次定时器关闭。
Release 在令牌失效后仍有效。输入使用容量 16 的顺序队列，每次后端 Send 的上限为 2 秒，
Close 和 Release 在 Send 期间仍可处理。队列溢出关闭输入会话，释放已按下的触点和按键。
`display.input` 按输入会话审计，记录一次 accepted 和一次 completed/failed，不记录坐标或键盘内容。
交互窗口通过可选 gRPC 元数据 `sinapis-display-interactive: 1` 请求在收帧期间提前准备输入。
仅持有 operate 的会话提前写入，首笔操作等待写入成功并重新核权。准备失败仍允许收帧，拒绝输入。
已准备而未使用的会话正常关闭时记为 unused。无提示的客户端和旧 daemon 沿用首次输入时写入。

## 描述符与所有权

每个 `Frame(lease_id, descriptor)` 包含：

| 字段 | 契约 |
| --- | --- |
| Path | 本机绝对规范路径；映射文件通过 F7 头部校验 |
| Generation | 文件/显示模式切换时递增；同一代路径和尺寸固定 |
| Sequence | 文件内精确槽序号；同一代递增 |
| Revision | 会话内跨代递增，供 UI 判定画面变化 |
| Width / Height / Stride | 1–8192 像素，BGRA8，stride 按 64 字节对齐 |
| TimestampNS | 与精确槽头部一致 |
| ABIVersion / Format | 当前固定 1 / BGRA8=1 |

原生 daemon 适配器将 `NativeDisplayUpdate.Path/Generation/Revision` 和
`framebus.Frame.Sequence/Width/Height/Stride/TimestampNS` 写入描述符，
`DisplayFrame.Release` 归还对应引擎帧。每次 Updates 发布转交独立租约。

描述符随该次帧更新一起发布，固定其映射身份。宿主适配器可按以下方式构造事件：

```go
if f := update.Frame; f != nil {
    event := uiapi.DisplayUpdate{Frame: &uiapi.DisplayFrame{
        Descriptor: &uiapi.FrameDescriptor{
            Path: update.Path, Generation: update.Generation,
            Sequence: f.Sequence, Revision: update.Revision,
            Width: uint32(f.Width), Height: uint32(f.Height), Stride: uint32(f.Stride),
            TimestampNS: f.TimestampNS,
            ABIVersion: uiapi.FrameABIVersion, Format: uiapi.FrameBGRA8,
        },
        Release: f.Release,
    }}
    // 向本会话的Updates交付event；交付前取消则调用event.Frame.Release。
}
```

服务端保留最多两个已交付租约，另保留一个最新待发帧。替换未发帧时立即归还旧租约；
已交付帧只在收到对应 Release 后归还。客户端用 `AcquireSequence` 固定指定槽，
按 generation 缓存映射；旧映射待本地最后一个租约归还后解除。单槽更新邮箱只保留最新帧，
被替换的未读帧自动归还。Release 幂等，不等待网络或文件解除映射。

Close 返回表示后端已退订、输入已清理；它不等待调用方归还存量帧。
正常和错误关闭都先发 Closed，再保留流直到租约全部归还。
`Closed.error` 为错误信息，`Closed.code` 为 gRPC 状态码，正常关闭两者为空/0。
OpenDisplay 的 context 取消走同一关闭流程；客户端最多等待 5 秒的关闭确认。

传输中断或协议错误使服务端关闭后端并回收本流租约。客户端已经固定的本地槽与映射独立
保留，直到本地 Release。客户端描述符/文件校验失败会终止传输，拒绝显示错误序号的像素。
后端 Close 必须保留已交付帧对应的文件内容，按租约退役，不能截断或原地重建旧映射。

## Apple-PV 宿主接入

原生引擎适配器按以下 QMP 契约连接 Apple-PV 共享内存生产者：

| 命令或事件 | 字段与行为 |
| --- | --- |
| x-sinapis-display-info | 请求 display；返回 width、height |
| x-sinapis-display-bind | 请求 display、path、fps、scale；绑定 Go 已创建并初始化的 F7 文件 |
| x-sinapis-display-unbind | 请求 display；取消生产者订阅 |
| SINAPIS_DISPLAY_MODE | display、width、height；创建新文件并递增 Generation，保留被租约固定的旧文件 |
| SINAPIS_FRAME | display、seq、timestamp-ns；通知帧可用，宿主取得槽租约后发布 descriptor |

QMP JSON 使用连字符键 `timestamp-ns`；Go 描述符为 `TimestampNS`，protobuf 字段为
`timestamp_ns`。描述符的数值取已固定帧的槽头，客户端据此校验共享文件。

文件尺寸与 descriptor 来自实际输出帧。模式变化使用新文件，不原地截断旧文件。
新文件的 Sequence 可重新开始，Revision 在会话内持续递增。忙槽导致的丢帧允许
Sequence 跳跃；服务端和客户端都只要求同代递增，不要求连续。

QMP 事件由原生引擎适配器处理；RPC 只等待 Updates。生产者在无订阅时停止 readback，
忙槽丢帧。该路径直接读取共享内存，不经过 VNC 或 screendump。

普通单指触摸经 `input-send-event` 的 abs + btn 路径发送。主屏的 iOS 客体已就绪且健康回执声明
`touch_edge` 时，从顶部或底部 2% 区域开始的单指手势使用 `input.touch` 和对应边缘标记。
每个回执须匹配起始边缘和触摸阶段。按下后通道固定，取消、断开和快照前释放也走原通道。
兼容旧客体时沿用 USB。手势回执只说明事件派发，系统界面状态需要独立验证。
键盘、多指、文本、pointer、scroll 和实体按钮各自需要已验证的能力；QMP 内部使用
abs + btn 不会自动获得这些能力。UI 滚轮合成的单指 Touch 仍走单触摸通道。

## 验证

`internal/apiv1/display*_test.go` 通过本机 gRPC 和合成共享文件验证权限、令牌失效、
输入顺序/取消/背压、显式归还、关闭/断线、显示模式切换、错误描述符和精确序号零拷贝。
`internal/framebus/process_test.go` 用原生 C 生产进程验证旧槽在服务端与客户端租约期间
不被覆盖，归还后可复用。真实 iOS、Win11 窗口和性能验收由原生链路集成后执行。
