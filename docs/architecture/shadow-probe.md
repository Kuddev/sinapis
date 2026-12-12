# TCG 16 KiB 别名实验

影子映射补丁和 `engine/qemu` 覆盖层只为 x86-64 Linux、Windows 的系统模拟器提供实验开关。
常规构建不定义 `SINAPIS_TCG_SHADOW`，没有附加的访存分支、信号处理器或地址空间预留。

## 复现

在仓库根目录分别用宿主 GCC 和 MinGW 编译独立探针，在对应宿主运行。返回 77 表示
宿主缺少所需的别名映射能力。Linux 用两个独立子进程验证不相关的故障会正常终止。

```sh
cc -O2 -std=gnu11 -pthread scripts/ios-engine/tests/tcg-shadow.c -o /tmp/tcg-shadow
x86_64-w64-mingw32-gcc -O2 -std=gnu11 scripts/ios-engine/tests/tcg-shadow.c -o /tmp/tcg-shadow.exe
```

用相同的引擎源码与配置准备两份构建，第二份的 C 编译参数追加
`-DSINAPIS_TCG_SHADOW`。在安装了 aarch64-linux-gnu-gcc 的主机运行：

```sh
python3 scripts/ios-engine/tests/tcg-shadow.py /path/to/control /path/to/probe --pairs 7
```

也可用 `--elf` 指定由脚本中的链接脚本和 `tcg-shadow-guest.c` 构建的 A64 测试客体。
脚本将页大小固定为 16 KiB，设置虚拟基址 `SINAPIS_TCG_SHADOW_BASE=0x60000000`，
交替测试 `SINAPIS_TCG_SHADOW` 的 off、observe、read、verify、fastread、fastverify 和基线。
用 `--auto` 启用逐核自动选区，`--smp` 指定 1 至 8 核；自动选区或多核跳过 verify。
用 `--rw` 对比 fastrw、fastrwverify 与只读和关闭模式。使用预编译负载时需传入
带 `-DTEST_RW` 的 ELF。
运行参数与计数口径见 [Windows Fastmem](windows-fastmem.md)。
停止客体时读取计数，核对串口校验和、换页、回退次数和 QMP 应答。

## 边界

- 仅 vresearch101，每个 AP 独占 512 个 16 KiB 槽，前后有保护区。每槽覆盖四个
  4 KiB 宿主页，Windows 使用普通 RAM section 和 placeholder，Linux 使用禁止缩小的
  共享 memfd。大页、私有或可调整大小的内存不参加实验。
- 入口在 SoftMMU 慢路径的地址和权限检查之后。仅处理自然对齐的 8 至 64 位小端普通 RAM，
  安装时复核物理偏移；跨页、监视点和 MMIO 保留原路径。
  fastread 和 fastverify 仅复用读映射。fastrw 和 fastrwverify 单独核验写标签，
  保护代码页或重置脏页时撤销写权限。
- observe 只统计。read 在映射失败时退回常规加载。verify 在换页时撤销旧映射，
  仅对当前线程的一次指定读指令和指定地址处理故障，返回原加载路径。暂停后释放窗口。
  不接管其他指令、地址、线程或活跃映射的异常。

Instabox 的 512 槽冷建和重映射开销高于普通 SoftMMU；本实验用于验证别名正确性和
故障隔离。开启生产加速前还需要原生 Windows 采样及真实负载多核失效验证。
