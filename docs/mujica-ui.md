# Mujica UI 集成

Sinapis 按 [02-ui.md](spec/02-ui.md) 实施，复用 Mujica 原生控件、保留场景、布局、焦点和
无窗口驱动。公共能力在 Mujica 独立 `sinapis-polish` 分支开发，应用行为留在 Sinapis。

当前固定提交为 `22fcf4ba44133b8d4387479c9794163e3a30cb75`，来源信息见
[third_party/mujica/source.json](../third_party/mujica/source.json)。构建使用 vendor 源码。

## 主题与控件

根包 `mujica.LightTheme()` / `DarkTheme()` 提供文档指定的芥绿主题；`ClassicLight()` /
`ClassicDark()` 保留原桌面配色与尺寸。`gfx.LightTheme()` / `DarkTheme()` 的 Vega 基础合同保留。

`gfx.Theme` 增加 Typography、Spacing、Radii、Elevation、StateLayers、Motion、Focus，以及
Sidebar、Placeholder、Tonal、Warning、Info 等语义颜色。新主题的 `Transition` 初始化为
`Motion.Normal`；`WithMotion` 同时更新两者。旧代码设置零 `Transition` 仍可关闭控件动效。

Solid 使用高对比主色，Tonal 使用低强调配色；原 Default API 保留。小/默认/大按钮为
28/32/40 逻辑像素。焦点环宽 2px、外扩 2px。边框由原有 canvas 按物理像素对齐。

`icons/lucide` 提供 75 个独立图形及 4 个兼容名称，包含源 SVG 和完整上游许可。
描边按主题的尺寸档位解析为逻辑像素，12/14/16/18/20/24px 图标分别取
1.25/1.5/1.5/1.75/1.75/2px；Classic/Vega 保留原缩放规则。路径通过编译生成
`gfx.PathCommand` 字面量；未使用图标不引入包初始化或图形数据。

`ui.Button.Color` 同时覆盖按钮文字和图标色，保留禁用透明度，适用于画面覆盖层。
此次共享修复通过 components/ui 测试，以及使用临时 module replacement 的 Lyt、Pura
headless 全量测试。components 的链接用例首次因临时目录 VCS 状态失败；设置
`GOFLAGS=-buildvcs=false` 后通过。

## 动效与列表 API

- Fast/Normal/Slow：120/180/260ms；SpringSnappy 为 420/34，SpringGentle 为 220/26。
- `Motion.Stagger.Delay(i)`：24ms/项，最多八项。组件是否使用该 token 见 [实施表](ui-spec.md)。
- `Presence.ExitMotion` 可独立设置关闭时长；对话框、Drawer、Toast、Switch 读取相应 token。
- `ui.Toaster.Duration = 4*time.Second` 设置四秒显示，悬停/焦点暂停倒计时。
- `ui.Box.Transform` / `ui.Look.Transform` 支持绘制层缩放、位移与透明度；配合 Transition
  插值。文本保留 rasterization bounds、字号与布局，只改变 quad/tint。
- 自定义绘制使用 `Canvas.BeginVisualGroup` / `EndVisualGroup`。父裁剪保持固定；位图可以
  移位，位图透明度和 native view 不属于当前组变换能力。
- `ListState.EstimatedRowHeight` 限制高卡片首帧的声明量，测量后的实际行高和平均值优先。

## 性能合同与证据

动画只改变合成属性；停止变化后不再申请帧。窗口隐藏/遮挡时应暂停帧调度。热绘制路径要求
零堆分配，120Hz 下每帧 CPU 目标不超过 2ms；完整窗口指标在原生宿主测量。

本机 Linux arm64、Go 1.27.3 的实际结果：

| 检查 | 结果 |
| --- | --- |
| 新主题按钮绘制 | 448ns/op，0B/op，0allocs/op |
| 一个矩形与文本的 VisualGroup | 230.3ns/op，0B/op，0allocs/op |
| Sinapis 1000 设备资料库预热绘制 | 约 0.50ms/op，0B/op，0allocs/op |
| `gfx.Theme` 值大小 | 520 → 1112 bytes |
| `gfx.Motion` / `gfx.Presence` 值大小 | 16 → 24 / 40 → 72 bytes |
| 空导入图标的 stripped 测试程序 | 1,433,272 → 1,340,760 bytes |

组件微基准与宿主原生帧测量分别记录。现有回归测试覆盖停帧、减少动态效果、弹簧连续性、
裁剪、文字排版输入不变、焦点及首帧虚拟化。

## 兼容验证

Lyt 和 Pura 使用临时 module 文件将依赖替换到该提交，Linux arm64 的
`go test -tags mujicahead ./...` 与 `go build -tags mujicahead ./...` 均通过；源码仓库未修改。
最终加入列表提示和 VisualTransform 后，两项目 headless 全量测试再次通过。

Mujica 直接相关包测试、图标生成一致性及 `go vet ./...` 通过。全量测试的 11 个失败均在
原始 `3c348b5` 复现：2 个 app 字体用例、3 个 CLI vet fixture 的 VCS 构建错误、
1 个 gallery 可编辑组件登记用例、5 个 Linux 剪贴板/字体/合成/窗口图标用例。
详见 [验证记录](validation.md)。

UI v3 的 Outline 按钮改为透明底与独立描边，悬停/按下叠加状态色，避免深色卡片上出现黑块。Classic/Vega 原有非 token 预设保持原填充，components/ui 与 Lyt/Pura headless 测试通过。

`Config.OnVisibility` 公开平台可见性事件，订阅者可在隐藏、最小化或平台报告完全遮挡时退订。Windows/macOS使用原生可见性事件；X11当前报告map/unmap。原生驱动提供SetVisible用于生命周期测试。

`Toaster.HoverOnly`只让悬停暂停计时，`PersistentErrors`让错误保留至关闭；默认调用行为保持兼容。Sinapis开启两项，成功/信息4秒消失。焦点离开与错误持久化回归通过。

## UI v4 接入

2026-12-06 将已完成的 Mujica M1–M20 合同固定到 `22fcf4b`，并正式更新 vendor。
框架的逐项实现见 [Mujica UI v4](https://github.com/Kuddev/mujica-ui/blob/22fcf4ba44133b8d4387479c9794163e3a30cb75/docs/ui-v4.md)。
这表示公共能力已可用，应用各页面的完整视觉审核仍以实际接入项为准。

本轮应用接入：资料库筛选使用 Choice；设备卡、列表、侧栏操作常驻布局并用 Reveal
显示；HoverWithin/FocusWithin 支持对子按钮的持续操作和键盘进入；卡片菜单保留稳定锚点。
卡片伸缩交给调用者，浅深主题分别初始化，绘制余量与 Select 最小宽度进入统一 token。

`internal/app/mujica_stability_test.go` 沿用已有原生 headless 驱动验证连续六帧矩形稳定、
菜单移出后保持、五个页面的侧栏宽度，以及 scale=1.5 的浅深离屏截图。
截图使用 UI fixture，不包含真实 iOS；全窗口人工交互与屏幕阅读器另行验收。

本次正式 vendor 验证：`internal/app`、`internal/design`、`internal/runtimeui`、`internal/uiapi`
测试及 vet 通过，Windows `cmd/sinapis` 可执行文件构建成功。浅深截图已按 1.5 倍缩放检查，
文件分别为 112,120 / 108,462 字节。Mujica 相关七包测试与 vet 通过；临时程序的 VCS
采集使用 Go 官方 `-buildvcs=false` 参数，与旧轮记录的环境问题一致。

`go mod tidy` 将间接 `x/net` 从旧版本统一到当前依赖图要求的 `v0.52.0`；vendor 与模块清单
一致。无关文件的纯换行差异已移除，保留真实依赖内容变化。
