# Sinapis Hello

用于完整 iOS 客体安装、启动、点击、英文键盘和基础调试验收的原生 UIKit 应用。
Bundle ID 为 `dev.sinapis.hello`，最低 iOS 15.0，仅包含设备用 arm64 架构。
界面显示 **Sinapis Hello**、`Taps: 0`、**Tap me** 按钮和 **English text** 输入框。
计数与文本保存在当前进程内，重新启动后重置。

## 构建

需要 Python 3.9+、包含 Apple arm64 目标的 Clang 18 和 Mach-O 链接器
`ld64.lld` 18。本轮实际工具版本均为 Ubuntu LLVM 18.1.3，构建宿主为 Linux ARM64。
Python 仅使用标准库；构建脚本不联网、不下载 SDK。

在仓库根目录运行：

```sh
python3 samples/hello/build.py \
  --clang /usr/bin/clang \
  --linker /usr/lib/llvm-18/bin/ld64.lld \
  --out /home/dev/.local/state/sinapis/ipa-sample-omni/artifacts
```

`--out` 必须位于仓库外。默认值为当前用户的
`~/.local/state/sinapis/ipa-sample-omni/artifacts`。产物包括：

- `SinapisHello.ipa`：可交给 vphoned 签名安装的应用归档。
- `Payload/SinapisHello.app/SinapisHello`：Mach-O 主程序。
- `SinapisHello.ipa.sha256`：IPA 的 SHA-256。
- `build.json`、`build.log`：输入哈希、工具版本、命令和编译输出。
- `build/Hello.o`：包含 DWARF 的对象文件；最终可执行文件保留函数符号和 UUID。

脚本固定 ZIP 时间、权限和文件顺序，并移除带路径/时间戳的链接调试映射。
同一源码和工具版本下，可指定另一个外部输出目录重建并用 `cmp` 比较 IPA。
`Info.plist` 与 Mach-O 都声明 iPhoneOS / iOS 15.0；链接命令中的 SDK 版本字段
表示 ABI 目标，不表示本机安装了 Apple SDK。

## 本轮工具链选择

计划中的 xtool 路径需要 Swift / Apple SDK；当前环境没有这些依赖且根盘空间有限。
本轮采用 **Clang 原生 Objective-C 快速路径**，未运行 xtool。
Clang 实际编译 `main.m` 为 arm64 指令，LLD 链接真实的 UIKit 应用入口
`UIApplicationMain`，应用不包含 fixture 或模拟画面。

`PublicABI.h` 是自行编写的最小公开 API 声明，限定 arm64 ABI；`stubs/*.tbd`
是自行编写的链接符号清单。它们只描述本例所需符号，不包含 Apple SDK 头文件、
实现代码或动态库。运行时由 iOS 提供 UIKit、Foundation、CoreFoundation、
libobjc 和 libSystem。Objective-C runtime 符号由 Clang 的 ARC/消息发送代码使用。
LLD 使用默认的未定义符号错误检查，所有外部符号绑定到明确的系统库。

主程序带 LLD ad-hoc 签名，包内没有 provisioning profile。安装流程需要客体
vphoned 对应用包重新签名；不需要 Apple 账号。其目标是支持该签名流程的完整 iOS 客体。

界面使用系统字体与 Dynamic Type、语义颜色、安全区、44 pt 最小触摸高度、
键盘布局引导线和滚动容器；控件使用 UIKit 自带行为。输入默认 ASCII 键盘，
关闭自动大写、自动纠错和拼写检查，按 Return/Done 收起键盘。

参考：[Clang 交叉编译](https://clang.llvm.org/docs/CrossCompilation.html)、
[UIApplication 生命周期](https://developer.apple.com/documentation/uikit/uiapplication)、
[keyboardLayoutGuide](https://developer.apple.com/documentation/uikit/uiview/keyboardlayoutguide)。

## 主机检查

本项目的检查命令是 `sinapis ipa inspect`。检查与安装都支持相对路径，按调用命令时的
工作目录解析；以下示例使用完整产物路径：

```sh
sinapis --json ipa inspect /home/dev/.local/state/sinapis/ipa-sample-omni/artifacts/SinapisHello.ipa
file /home/dev/.local/state/sinapis/ipa-sample-omni/artifacts/Payload/SinapisHello.app/SinapisHello
llvm-objdump --macho --private-headers /home/dev/.local/state/sinapis/ipa-sample-omni/artifacts/Payload/SinapisHello.app/SinapisHello
```

检查应显示 Mach-O 64-bit arm64 executable、`LC_BUILD_VERSION` 的 `platform ios` /
`minos 15.0`、`LC_MAIN`、`LC_ENCRYPTION_INFO_64` 的 `cryptid 0`，以及上述五个系统依赖。
可用 `llvm-objdump --macho --disassemble` 查看真实代码，
`llvm-nm -m` 查看 `main` 和 Objective-C 方法符号。

## 客体验收

由管理目标客体的会话执行以下命令；`SINAPIS_HELLO_ENDPOINT` 设置为该客体的实际端点。
先用 `sinapis help` 核对已部署 CLI 的命令版本。

```sh
export SINAPIS_HELLO_ENDPOINT=vsock://3:1339
sinapis ios install --endpoint "$SINAPIS_HELLO_ENDPOINT" --launch \
  /home/dev/.local/state/sinapis/ipa-sample-omni/artifacts/SinapisHello.ipa
sinapis ios launch --endpoint "$SINAPIS_HELLO_ENDPOINT" dev.sinapis.hello
```

1. 分别记录安装响应、启动响应和前台 bundle ID；前台应为 `dev.sinapis.hello`。
2. 画面应出现标题、`Taps: 0`、按钮与输入框。连续点击三次，计数应变成 `Taps: 3`。
3. 输入 `hello sinapis 123`，验证字母、空格、数字、退格和 Return；Return 应收起键盘。
4. 切回主屏再打开，确认当前进程计数和文本保留；终止后重启，计数重置。
5. 在真实画面里保存静止、点击和键盘输入截图。帧率由宿主采集工具测量，应用没有固定刷新循环。
6. 采集进程 `SinapisHello` 的日志，筛选 `[SinapisHello]`：`entry`、`launch`、
   `visible`、`active`、`tap count=3`、`input length=…`、`input done length=…`。
   输入日志仅记录长度。前后台切换还会产生 `inactive` / `background`。

主协调会话提供的 debug CLI 可用于 `ios apps`、`ios foreground`、`ios logs`、
`ios screenshot`、`ios crashes` 和 `ios terminate`。例如支持这些命令的版本可执行：

```sh
sinapis ios foreground --endpoint "$SINAPIS_HELLO_ENDPOINT"
sinapis ios logs --endpoint "$SINAPIS_HELLO_ENDPOINT" --seconds 10 \
  --process SinapisHello --contains '[SinapisHello]'
sinapis ios crashes --endpoint "$SINAPIS_HELLO_ENDPOINT" --bundle-id dev.sinapis.hello
```

日志采集期间执行点击/输入动作。若使用 LLDB，可按 `main`、
`-[HelloViewController tap:]`、`-[HelloViewController textFieldShouldReturn:]` 设置断点；
调试附加权限由客体签名及 debugserver 环境决定。

本轮主机验证记录在外部 `ipa-sample-omni/result.md`。客体安装、前台画面、
交互、帧率和浅深色/iPhone/iPad 视觉验收需由目标客体会话执行并记录。

代码、最小 ABI 声明和链接 stub 均按 [MIT License](LICENSE) 提供。
