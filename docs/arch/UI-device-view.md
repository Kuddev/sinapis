# 原生设备视图

`internal/app/device_view.go` 声明 Mujica 原生控件和绘制；`device_input.go` 生成
`sinapis.agent.v1.InputEvent`；`device_session.go` 管理窗口外的订阅与输入工作线程。

## 后端接入

`uiapi.Backend` 可以额外实现 `uiapi.DisplayBackend.OpenDisplay`。请求携带设备 ID、
显示器编号、FPS 与缩放分母，设备视图请求显示器 0、120 FPS、原始尺寸。界面只在设备
声明 `console.embed` 且后端实现该接口时显示入口。

返回的 `DisplaySession` 提供：

- `Updates()`：事件驱动的帧与健康结果。`DisplayFrame` 包含不可变 BGRA 图像和
  非阻塞 `Release`，可以持有 F7 共享内存槽租约。每次发布转交一个独立租约；会话关闭后
  已交付租约仍然有效，最后一个租约归还后才能解除映射。
- `Send(ctx, DisplayInput)`：按顺序发送既有 agent v1 输入数组或实体按钮。实现必须尊重
  取消。会话只占用一个有界输入队列；队列满或发送失败时关闭会话，避免丢掉抬手事件后继续输入。
- `Close()`：退订画面，释放此会话的全部触点与按键，包括发送失败后的残留状态。
  尚未交付给 UI 的帧租约由后端归还。

`Frame.Revision` 在每个订阅中单调递增。分辨率、步长和数据长度先校验，再进入绘制。
`PixelsPerPoint` 是客体像素/逻辑点之比，用于触控板与滚轮映射。`HealthKnown/Healthy`
来自实际健康检查；没有新画面且健康检查失败达到五秒才显示无响应。

单指触摸需要 `input.touch`；Alt双指手势还需要 `input.multitouch`；键盘需要 `input.keyboard`。没有对应能力时不捕获、不发送输入，能力撤销时释放已按下的输入。实体按钮使用独立能力
`button.home`、`button.multitask`、`button.lock`、`button.volume_up`、
`button.volume_down`、`button.rotate_left`、`button.rotate_right`，`DisplayInput.Button`
为去掉 `button.` 的名称。未声明的按钮隐藏；组内没有按钮时分隔线也隐藏。

原生会话首次发送触摸前，通过 `device.input_devices` 检查客体是否枚举到集成触屏。
慢速启动时，iOS 的 USB HID 驱动可能加载超时；QMP 仍会接收输入，但应用没有收到触摸。
确认触屏缺失后，会话通过现有 QMP 连接重连原 hub 的 `2.1` 端口，并等待客体重新枚举。
重连验证 hub 的不可移除位，保留键盘和其他端口；取消、驱动未就绪和 QMP 失败沿用输入
失败处理。后续触摸直接发送，不在每个事件上查询客体。新建根 hub 会被 iOS 视作外接设备，
即使 HID 枚举成功也会丢弃触摸，因此恢复必须保留原端口。

## 帧所有权与调度

工作线程把帧合并到独立单槽邮箱，归还被替换的未读帧。窗口接收新帧后，把旧租约放入
待释放列表；页面生成新绘制命令后归还旧租约。当前帧保持固定，即使设备暂停或窗口最小化。
关闭视图或窗口释放当前帧。窗口线程不打开共享内存、不发网络请求、不调用后端进程。

键盘通过 Mujica 的原始按下/释放接口接入；窗口或控件失去键盘时，Mujica 产生释放事件。
点击画面外还会取消触摸并释放本地已记录的按键。关闭订阅的最后一道清理由后端完成。

## 待接入与验证

真实引擎适配由后端实现此接口后启用。当前 Mujica 位图路径执行整帧上传；UI v3 的脏矩形、
mipmap 采样和可等待交换链预算需在渲染器接入后验证。窗口最小化和离开页面已退订；
平台可见性通知也会退订并在重新可见时恢复。Windows/macOS使用原生通知，X11当前报告
map/unmap，尚无完全遮挡检测。共享元素转场、截图与性能 HUD 尚未接入。

现有滚轮事件是平台归一化像素，默认一格为 48，映射到 56 客体点；Windows 自定义滚动行数
下要严格固定每格距离，需要公共事件补充原始滚轮增量。

`device_view_test.go` 使用诊断色彩图和模拟会话，验证比例、帧租约、原生输入路由、
输入释放、静止停帧、最小化退订与首帧打开。真实 Win11/Linux 的 G1–G4 和延迟、帧率、
CPU/内存测量另行记录。

2026-12-04 本机 Linux arm64、Go 1.27.4 的 `BenchmarkDeviceViewPaint` 为
203047 ns/op、0 B/op、0 allocs/op（预热后的静态帧、原生无窗口驱动）。app/design/uiapi
测试及竞态检查通过；Windows amd64 app 测试程序交叉编译通过。两主题 × 两尺寸 × 五种
状态的 20 张诊断图截图由 `SINAPIS_DEVICE_SCREENSHOT_DIR` 导出。

## 应用安装反馈

运行中的 iOS 设备声明 `app.install` 后，设备视图任意位置、资料库卡片和应用详情接受
一个 `.ipa` 文件。UI 发送已有 `install` 请求，默认 `Launch=true`；文件读取、归档与加密
检查、上传和安装属于后端。声明能力前，后端须先拒绝 Mach-O `cryptid != 0` 的归档。

安装卡独立记录该操作，普通刷新或诊断导出不会覆盖它。后端进度显示上传百分比，后续阶段
显示安装或启动状态。最终结果分别记录 Installed、Launched、Frontmost；安装成功但启动
失败保留安装成功事实，失败卡不自动消失，有 bundle ID 时重试只发 `launch`。

文件名从拖放元数据获取，当前使用通用应用图标；IPA 应用名与 CgBI 图标需后端提供解码结果。
拖放、上传、安装、启动和失败卡各增加两主题、两尺寸截图，总共 40 张诊断图。

静止画面期间，指针、滚轮、快捷键和任务结果读取 Canvas 的当前事件时钟，不复用上一绘制帧时间。滚轮按120Hz插值到目标坐标，最后一次滚动60ms后抬手；间隔超过400ms的主屏幕快捷键不会误触多任务。
