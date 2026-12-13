# Windows 创建流程修复记录（2026-12-06）

基线：`sinapis/native-renderer` 的 `30e0966`；修改前备份提交 `27823f1`。

## 已实现

- 机型和系统版本目录内置固定上游源码快照，打开向导不发网络请求。首次解析实测 4.1066 ms；显式刷新下载信息时使用应用代理，并保留元数据读取失败时的版本选择。
- 新设备容量由用户自定义，支持 1–2048 GiB 正整数；64 GiB 只是默认填写值。界面、CLI、任务创建和稀疏磁盘创建均保留用户输入，不再强制 64 GiB。下载和恢复所需的宿主可用空间单独检查，客体系统实际占用由所选版本决定。
- 空存储位置自动分配 `DataDir/vms/<task-id>`；开始准备时检查数据位置至少 60 GiB、VM 位置至少 25 GiB 可用空间。
- 缺少外部 `provision.json` 时，从已核验的内置配方生成任务输入，识别便携包旁的 `engine/`，保留 iPhone/cloudOS 配对。正确区分配方 ID 与 iOS 版本号。
- Apple 固件缺少发布方 SHA-256 时使用独立的任务下载目录，保留来源、续传实体信息与观察摘要，不将观察摘要标为发布方校验。带预期 SHA-256 的下载继续使用原有严格 CAS 校验。
- 无预期摘要的下载收到 HTTP 416 时保留未完成状态，下一次重新下载，防止错误提交旧实体前缀。
- 缺少固件生成工具或 ROM 时停在实际缺失步骤；下载检查点保留，任务不显示成功。

## 已执行验证

- `go test -mod=vendor ./internal/catalog ./internal/store ./internal/provision ./internal/host ./internal/runtimeui ./internal/app` 通过。
- `nativeios` 的 NativePreparation 系列与 `TestWizardSelectionDownloadsBeforeMissingFirmwareTools` 通过：使用自制 IPSW fixture，完成下载与身份校验后等待完整固件生成组件。
- `iosbuild` 的 NativeBundle 系列通过，包含 96 GiB 稀疏文件逻辑长度检查。
- 上述八个修改相关包的 `go vet` 通过。
- 实际 Apple HEAD 返回推荐组合 12,453,836,445 字节，未提供 SHA-256。
- 实际 Apple 下载中断/续传通过：首次保留 2,339,478 字节；再次从该偏移继续至 4,954,326 字节。仅获取有限字节验证传输，测试临时数据已清理。
- 原生 Mujica 驱动在浅/深两主题中操作容量输入：63、64.5、2049 被拒绝，96 成功提交；关闭向导取消目录请求，迟到消息不覆盖新向导。截图均低于 53 KB。

## 当前验证限制与下一验收

- 完整包测试中的 `TestFirstBootWaitsForGuestAndCompletesSetupFromResponses` 在当前 Windows 会话返回 `Access is denied`；未修改的 `30e0966` 独立工作树也复现同一处零启动调用失败。
- `TestRestoreTransportReportsResetBetweenSameModeLeases` 曾在并行包测试中收到 Windows 连接重置；原始基线单独执行通过。没有为此改动无关恢复协议代码。
- Windows 包缺少完整 `patch-firmware`、恢复及客体安装准备组件；现有 portable firmware 工具仅支持组件级命令。此前 Linux 已完成真实主屏、Hello IPA 前台和点击验证，详见 `validation.md` 顶部。
- Windows 固件工具构建失败已定位到 Capstone C enum 的 Int32/UInt32 导入差异。源码生成阶段已加入 18 处明确转换并成功执行；该修正尚未完成 Windows Swift 编译验证。
- 用户明确要求下一验收从 Windows 新建设备入口按正常流程自动获取全部组件，完成固件准备、恢复、安装、首次启动和 Hello IPA 运行；不复用 Linux 已置备 VM。下载与模拟协议测试不能代替该验收。

## 上游依据

- [vphone-linux 创建文档](https://github.com/YahiaAngelo/vphone-linux/blob/main/docs/CREATE-ON-LINUX.md)：64 GiB 稀疏盘、恢复盘至少约 25 GB 可用空间。
- [固定兼容矩阵](https://github.com/YahiaAngelo/vphone-linux/blob/5c4e0ec33c0189ee10d484d965848b3b9d37e39f/setup/data/compatibility.json)。
- [固定固件目录](https://github.com/Lakr233/vphone-cli/blob/36bb0e562c0468aca98451c118eef86b2b7084ea/VPhoneKit/VPhoneCoreKit/Firmware/VPhoneFirmwareCatalog.swift)。
- [Go HTTP 客户端与重定向约定](https://pkg.go.dev/net/http#Client)。
