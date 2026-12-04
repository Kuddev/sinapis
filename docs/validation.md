# 验证记录

日期：2026-12-04。开发主机为 Linux arm64，Go 1.27.3，没有完整 iOS VM。
当前 UI 集成使用 Mujica `412bbbb5ba39b33dbe4237688885842cdaa37eaa`。

## 本轮 UI 与接口验证

| 验证 | 实际结果 |
| --- | --- |
| `go test -mod=vendor ./internal/app` | 通过 |
| `go vet -mod=vendor ./internal/app` | 通过 |
| 16 种页面/弹窗/滚动状态 × 两主题 × 两尺寸 | 64 组合通过控件命名、边界与 Tab 可达检查 |
| 向导键盘操作 | Enter 打开、Tab 留在弹窗、Escape 关闭并恢复焦点，通过 |
| 1000 设备首帧 | 高度提示限制可见行声明，通过 |
| 1000 设备命令搜索 | 结果有界，仍可查询第 1000 台设备，通过 |
| 减少动态效果 | 悬停/导航后停帧，通过 |
| 设置草稿 | 刷新保留草稿，保存响应更新已存设置，通过 |
| 翻译 | 静态 UI 文案覆盖、动态值保留和查询零分配检查通过 |
| 截图 | 12 场景 × light/dark × 1280×800 / 960×700，共 48 张离屏 PNG |

截图使用界面 fixture 显示设备、任务和目录状态，不是客体运行证据。
生成命令：

```sh
SINAPIS_SCREENSHOT_DIR=docs/screenshots go test -mod=vendor ./internal/app -run TestRenderSpecificationScreens -count=1
```

## 性能测量

本机 `BenchmarkLibraryPaint` 在 1000 台设备的预热资料库上测得约 **0.50ms/op、0B/op、
0allocs/op**。它测量当前驱动的绘制路径，原生窗口启动、GPU 提交和 VM 消耗另测。

```sh
go test -mod=vendor ./internal/app -run '^$' -bench BenchmarkLibraryPaint -benchmem -count=1
```

Mujica 按钮绘制为 448ns/op，VisualGroup 为 230.3ns/op，均为 0B/op、0allocs/op；
相关前后尺寸记录见 [Mujica 集成](mujica-ui.md)。

## 已完成的业务验证

下列记录包含先前里程碑的已执行结果；当前发布包的检查仍以其构建清单和 CI 为准。当前集成版本的全量 test/vet 结果由发布验证补充。

- IPA：XML/binary plist、无效包、重复主应用、超大元数据、Simulator 包；模拟 vphoned
  上传、安装/启动顺序、取消、安装失败不得启动及前台未确认提示，通过。
- 下载：Range 续传、服务器忽略 Range 后重下、错误 Content-Range、哈希错误、镜像回退、
  取消保留部分文件、已有缓存复核和活动文件禁止清理，通过。
- 真实上游下载：vphone-cli 2.19.0，46,854,986 bytes，SHA-256 为
  `0a4a7c467e3907e08cb7bb476389598e9e30386568c1ebca4ba4b3fd9070fedb`；
  主动中断后从 31,895,861 bytes 续传并校验完成。
- IPC：真实 Unix socket daemon、健康检查、资料库、重复 daemon 拒绝与关闭，通过。
- 生命周期：用合成外部进程实现 QMP，验证登记、启动、重复启动拒绝、正常断电、退出释放锁、
  日志和继承锁描述符，通过。该组测试的客体是协议 fixture。
- Service/runtime UI：设置原子保存、取消、快照所有权、端点选择、脱敏诊断包、真实下载
  阶段与失败能力标记已纳入测试。

此前统一入口版本通过 Linux arm64/Windows amd64 构建；当时 ZIP 分别为 4,461,268 与
8,507,423 bytes。该数字属于此前构建，当前 `v0.1.0-preview` 包体以 `BUILD.json` 和
SHA-256 清单为准。打包脚本以 40,000,000 bytes 为上限。

## Mujica 与下游兼容

Mujica 直接相关 gfx/components/ui/root/icons 测试、生成器一致性与 `go vet ./...` 通过。
Lyt、Pura 使用临时 module 文件替换依赖，在 Linux arm64 执行 headless 全量测试与构建通过；
最终加入列表高度提示和 VisualTransform 后，两者 headless 测试再次通过。

Mujica 全量测试有 11 项失败，均在未修改的 `3c348b5` 基线复现：

| 包 | 基线失败 |
| --- | --- |
| `app` | 2 项接口字体与系统字体测量差异 |
| `cmd/mujica` | 3 项 vet fixture 构建时获取 VCS 状态失败 |
| `internal/gallery` | markdown-editor 未列入可编辑组件登记表 |
| `internal/platform/linux` | 剪贴板 NUL、2 项字体图像、合成顺序、16px 窗口图标共 5 项 |

## 原生宿主与未完成项

此前 Sinapis `8628415` 的 Windows/macOS/Ubuntu 原生测试与打包已通过。当前集成版本的
三平台结果应以本次 Actions 运行记录为准；macOS GUI 需原生 Apple SDK 与 CGO。

以下验收尚无成功结果：

- 真实 iOS VM 启动、主屏、实际 IPA 安装/启动，Windows UI→WSL→vsock 完整链路。
- Windows/macOS 原生冷启动、空闲内存、GPU 静止帧数、隐藏/遮挡和 120Hz 帧耗时。
- 自动固件准备/恢复/首次启动的完整置备流程，以及 macOS Reims/VZ 生命周期。
- 完整 guest 内存保存与恢复。固定 QEMU `be35519d` 的 `apple-gfx` 显式阻止迁移，
  因而尚不能验证“首次快照后秒开”。
- [UI 实施表](ui-spec.md) 中仍标为未接入的精确动效、画面嵌入和 MCP。

Windows 手工验收步骤见 [windows-test.md](windows-test.md)。

## 2026-12-04 集成修正

初次载入改用 Mujica Effect，在窗口唤醒通道绑定后读取资料库；即时返回的载入重复测试通过。
上传流程在 HTTP 响应返回后停止并等待进度回调，防止请求尾部 drain 在安装完成后回写旧进度；
该问题由 race 检出，修复后的 workflow/service 三次 race 检查通过。

最新页面截图为 12 个场景 × 浅深主题 × 1280×800/960×700，共 48 张。
已逐组查看两尺寸、两主题的合成检查图，操作区域和文本未见遮挡。
所有截图中的设备/进度是明确标记的 UI fixture，不用来证明客体已经运行。

发布集成检查：`go test -mod=vendor ./...` 与 `go vet -mod=vendor ./...` 通过。
Race 按四组主题/尺寸覆盖全部 64 个 UI 场景，另运行其余全部包及其余 UI 用例，均通过。
即时资料库载入、HTTP 上传尾部回调及关闭取消的回归检查通过。
预热绘制（本 Linux arm64 主机）：1000 设备资料库 0.534 ms/帧，任务时间线 0.240 ms/帧，
两项均为 0 B/0 alloc；这是启动器无窗口绘制结果。
客体健康检查要求明确的 `status=ok` 或 `ok=true`；普通 JSON 对象不能表示健康。

## 2026-12-04 基础协议与原生恢复集成

代码提交 `6e68edb92cd228e70b6acd975f5bd0d1416e5206`，开发工具链 Go 1.27.4。
本轮更新已取代上文涉及旧接口和旧目录的状态；逐项能力见 [基础实现表](arch/README.md)。

- 本机全量 `go test -mod=vendor ./...`（26 个有测试的包）与 `go vet` 通过。
  API、事件、审计、VM 迁移、CAS、配方、代理、帧传输、服务和生命周期的直接相关 race 检查通过。
- [三平台原生 CI](https://github.com/Kuddev/sinapis/actions/runs/47318921598) 通过：
  Linux/macOS/Windows 原生测试、打包和程序级 CLI/IPC 检查。Windows 子进程验证了
  Administrators deny-only 和特权移除；测试检查实际权限内容。
- [Windows 原生引擎](https://github.com/Kuddev/sinapis/actions/runs/47314179709) 通过：
  vresearch101、共享节内存、QMP 暂停/继续、三个 virtqueue、双向传输、16 MiB 背压、
  非法包断开、复位和 CID 拒绝。测试使用自编 A64 小客体。
- [Windows 完整恢复核心及打包](https://github.com/Kuddev/sinapis/actions/runs/47318921406) 通过。
  Linux arm64 同一核心编译/链接通过；7 项参数/源验证、7 项虚拟 USB 协议检查和
  3 项下载成功/HTTP 错误/响应截断检查通过。产物包含 DLL、校验清单及对应源码。
- 帧通道使用独立 C 写进程与 Go mmap 读进程验证三缓冲、读取期间不覆写、无订阅不工作、
  释放复用和关闭时的租约检查；这些像素为协议 fixture。
- 真实 IPA 归档检查：iSH 494（`app.ish.iSH`，1.3.2）与 UTM Remote 5.0.9
  （`com.utmapp.UTM-Remote`）通过。尚未在 iOS 客体内安装或运行。
- Windows 启动器预览包 14,059,582 字节；内含文件逐项核对 BUILD.json 的大小及 SHA-256。
  ZIP SHA-256 为 `5c951264c78a80963e4a325f5fc6da022ee3efd4b89be690345b70a71e574571`。
  [v0.1.1-preview](https://github.com/Kuddev/sinapis/releases/tag/v0.1.1-preview) 已在私有仓库上传，
  GitHub 返回的文件大小与 digest 和本地产物一致。

iOS 主屏仍未跑通。完整固件补丁/客体安装与 Windows PV 图形适配尚待完成。
Windows 渲染器独立分支 `sinapis/native-renderer` 的
[移植检查](https://github.com/Kuddev/sinapis/actions/runs/47318191294) 失败于 POSIX
内存/通知与窗口接口，已记录具体移植缺口；运行时 `graphics=false`、`ios_boot_verified=false`。
本机 Rust 编译被终止后，受控构建调度器报告共享内存池没有可分配余量；磁盘剩余约 13 GB。
