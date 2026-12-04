# Sinapis 架构

Sinapis 是 Go + Mujica 原生启动器，提供窗口、CLI 和独立 daemon。系统镜像按需准备，
运行时通过外部进程接入。当前主线为完整 iOS VM 的登记、启动、关机，以及 IPA 安装与启动。

产品范围见 [01-plan.md](spec/01-plan.md)，UI 的唯一设计标准为
[02-ui.md](spec/02-ui.md)。[00-send-to-astra.md](spec/00-send-to-astra.md) 保留完整交接。
实现状态与性能证据分别记录在 [UI 实施表](ui-spec.md) 和 [验证记录](validation.md)。

## 进程与职责

```text
cmd/sinapis                       原生窗口 / CLI / daemon 统一入口
cmd/sinapisctl                    精简 CLI 构建入口，WSL helper 名为 sinapis
        │
internal/app                     窗口模型、页面、输入、绘制和任务反馈
internal/design                  Sinapis 主题选择与减少动态效果
        │
internal/uiapi                   Request / Event / Snapshot / Capability
        │
internal/service                 设置、环境检测、诊断包、IPA 与客体操作
internal/runtimeui               资料库/下载状态适配，生成可展示的快照
        ├─ internal/control      本机 IPC / Windows 调用 WSL CLI
        │       └─ daemon        引擎所有权、进程状态、日志
        │             ├─ vm      持久化设备定义
        │             └─ engine  vphone 外部进程、QMP 正常关机
        ├─ store + recipes       TOML 配方、校验缓存、续传与代理
        └─ guest + workflow      vphoned 协议与 IPA 安装流程
```

Linux/macOS daemon 使用 Unix socket，Windows 本机 daemon 使用限制到当前用户的命名管道。
Windows UI 管理 vphone-linux 时，`control` 以参数数组调用 WSL 内的 CLI，由 WSL daemon
管理 Linux 引擎。Windows 数据目录保存本机配置和下载缓存；WSL VM 目录使用 Linux 路径。

关闭窗口取消该窗口的观察与下载任务，daemon 管理的 VM 继续运行。当前下载任务状态保存在
`runtimeui` 内存中，部分文件持久化到缓存；重新打开后可重新发起下载以续传。

## UI 状态与事件

窗口模型属于窗口线程。绘制声明只读取模型、声明控件，并排入用户操作；文件选择使用原生
对话框，实际文件、网络和进程工作通过 `uiapi.Backend` 在后台执行。

每窗口同时执行一个后台操作。完成事件进入容量为 16 的 inbox，进度事件存入一个可替换槽；
高频进度只保留最新值。唤醒标志合并重复通知，窗口 `OnWake` 批量应用结果。操作编号拒绝
旧任务的迟到消息，初始加载期间不启动其他操作。刷新设备快照保留尚未保存的设置草稿。

无输入、无任务变化、动效结束时不请求刷新。设备列表按可见行生成，首帧使用卡片高度提示，
实测行高随后接管。命令搜索最多展示 30 台匹配设备。日志使用虚拟列表，后台保留最多 500 行。

Mujica 的 `sinapis-polish` 分支提供主题 token、Classic、静态 Lucide 图标、物理弹簧和
绘制层变换；当前依赖固定为 `412bbbb5ba39b33dbe4237688885842cdaa37eaa`。
变换保留布局和文字排版输入，使用图片四边形改变字形的显示位置。

## 设备状态与所有权

`vm.Spec` 保存名称、引擎、VM 目录、运行时路径、客体 CID 和宿主访问端点。
CID 用于 Linux 客体连接；宿主端点可为 `vsock://CID:1339` 或显式回环 HTTP 地址，二者分开保存。

登记已有 bundle 时规范化路径并检查目录/CID 冲突。启动前验证运行时和 VM 文件，daemon
持有独占锁；Linux/macOS 引擎继承锁描述符，因此 supervisor 退出时仍在运行的子进程继续持锁。
重启的 daemon 遇到占用锁会显示需要处理并拒绝重复启动。锁约束通过 Sinapis 发起的操作。

启动进程后记录 `starting`。真正就绪由客体响应确认；界面不根据进程创建猜测 iOS 已启动。
正常关机调用客体服务，Linux 路径失败时尝试 QMP `system_powerdown`。引擎日志有界读取。
UI 的 start/stop/console/snapshot 等操作依照快照中的 capability 开启。

## IPA 与客体通道

安装流程由 UI 和 CLI 共用：

```text
检查 IPA 与 Info.plist
  → 流式上传到客体独立缓存路径
  → apps.install
  → 验证安装响应
  → 可选 apps.launch
  → 分别返回 Installed / Launched / FrontmostVerified
```

检查支持 XML 和 binary plist，限制元数据解压大小，拒绝无效归档、重复主应用和 Simulator 包。
宿主只读归档，不把内容解压到工作区。上传为 `PUT /v1/files/content?path=…`，安装与启动使用
`POST /v1/rpc`。错误、取消和超时停止后续步骤；安装已完成但启动失败保留安装成功事实。

Linux/WSL 可直接访问 AF_VSOCK；Windows 使用 WSL 中的 `sinapis ios bridge` 转为回环 HTTP。
桥接限定 health/RPC/upload 路由并拒绝浏览器 Origin。macOS 使用上游显式建立的本地代理。
这个安装通道与后续 [AI 接口契约](ai-api.md) 是两项独立能力。

## 下载、置备与保存状态

TOML 配方固定来源、版本、大小和 SHA-256。内容寻址缓存使用独占锁、Range/If-Range 和
Content-Range 校验；中断保留 `.part`，服务器不接受续传时重下。完整文件校验通过后原子提交。
已完成缓存使用前复核；镜像源沿用原始哈希，支持 HTTP(S)/SOCKS5 代理。

当前运行时下载和已有 VM 生命周期已接入。自动固件准备、补丁、恢复和首次启动的 DAG 尚未
闭环；macOS Reims/VZ 的创建与生命周期也未接入。各系统是否可新建以实际 capability 为准。

完整 VM 保存状态有上游阻塞：vphone-linux `5c4e0ec` 固定的 QEMU 子模块为 `be35519d`，
其 [apple-gfx.c:1044](https://github.com/YahiaAngelo/qemu-vphone/blob/be35519d/hw/display/apple-gfx.c#L1044)
调用 `migrate_add_blocker`，原因为
`Migration state blocked by apple-gfx display device`。因此自动首启后保存内存并秒开还需要
解决设备迁移能力；磁盘快照不能替代 CPU、内存和设备状态保存。

## 验证边界

业务包不依赖 Mujica，UI fixture、协议模拟、真实进程/IPC、真实下载和完整 VM 验证分开记录。
原生窗口冷启动、GPU 帧提交、遮挡和 120Hz 测试须在目标宿主进行。性能指标只统计启动器，
VM 的 CPU、内存和 GPU 使用另列。
