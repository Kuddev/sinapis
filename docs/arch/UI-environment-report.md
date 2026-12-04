# 原生环境报告接口

UI v3 §6.1 使用 daemon 保存的 `uiapi.Environment`，窗口打开、关闭、失焦和例行刷新
不得清空报告。原生 Windows/Linux 的 iOS 引擎 ID 为 `sinapis-ios`。

本轮为现有结构增加以下可选字段，旧生产者保持可编译：

- `Environment.CheckedAt`、`Elapsed`：实际检测结束时间和耗时；缺失时 UI 不编造时间。
- `Environment.Engines`：报告涉及的已安装或选中原生引擎；缺失时 iOS UI 使用 `sinapis-ios`。
- `Check.Engines`：空值表示通用宿主检查，否则仅对列表中的引擎生效。
- `Check.Blocking`：失败时阻止创建设备。警告不设此标志；原生路径不要求 WSL。
- `Check.Repair`：分步说明、只展示/复制的命令，以及可选的原生设置入口。
- `CheckRepair.Action`：`CheckAction{ID, Available}`。仅后端已实现的 ID 设置 Available。

动作请求为 `Request{Action:"doctor.action", ID:<action>, Engine:"sinapis-ios"}`，
仅由用户点击触发。UI 允许的动作是 `windows.features`（Windows 功能）、
`windows.storage`（存储设置）、`windows.proxy`（代理设置）。后端必须再次校验 ID，
只打开对应原生设置页。命令块不参与动作执行，管理员命令始终由用户自行运行。

重新检测发送 `Request{Action:"doctor", Engine:"sinapis-ios"}`。检测期间保留上次
结果，行内显示检查状态；完成后原位替换。失败保留旧结果并显示错误、重试和导出诊断。

vm2 接入时需把可选字段追加到 `sinapis.v1` Environment/Check 的 protobuf 与转换函数，
并在 Doctor.Get / doctor.result 中传递；不能仅填本地 service 结构而在 RPC 中丢失。
发布不可变快照时可使用 `Environment.Clone()`。

输入能力也由后端实际实现决定：单指为 `input.touch`，多指额外需要
`input.multitouch`，键盘需要 `input.keyboard`。没有多指能力时 Alt 拖动不产生客体手势；
没有键盘能力时不捕获键盘、不显示捕获提示。映射函数存在不构成能力声明。
