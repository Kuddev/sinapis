# Windows x64 上的 iOS ARM64 性能接入

2026-12-06 的执行基线：保留固定 QEMU TCG，不重新实现 JIT/DBT。GPU 复用现有
Apple-PV → reims-vgpu → metal2vulkan → Vulkan 链路；性能工作先核对已有能力，再用
真实负载区分转译、图形、I/O 和准备阶段开销。源码优化不等于已测得端到端提速。

## 当前能力与本轮改动

| 方向 | 已接入能力 | 本轮动作与验证 |
| --- | --- | --- |
| GPU 卸载 | reims-vgpu `3b74486`，metal2vulkan `6adfad1`；Windows section 映射及 `VK_EXT_external_memory_host` 指针导入 | 本机真实桥接初始化选中 RTX 5060 Laptop，Apple-PV/shared memory/QMP pause-resume 通过；iOS 首帧单独验收 |
| PAC | 固定 apple-gxf 默认 `pauth-noop=true`；大部分 PAC/AUT 不执行认证 helper，PACGA 仍执行 | 保留固定上游行为；“当前 QARMA5 是主要瓶颈、内联即可再提速 2–4 倍”不适用于该默认配置 |
| GXF / SoftMMU | GXF 独立 MMUIdx，SPRR 同值免刷，权限变化必要失效；16 KiB 页、范围失效和广播 barrier | 沿用启动、恢复与 ramdisk 共用参数；新增补丁让关闭诊断时的 GEXIT 跳过客体文本读取 |
| 多核 / 内存序 | MTTCG；x86 上已有 acquire/release fence 策略、原子 TCG 指令；默认 fence mode 1 | 保留既有次序和原子语义；未把未验证的 mode 0/1 弱同步替代现有 TLB barrier mode 2 |
| 热点宿主执行 | TCG FP/Neon、DC ZVA 快路径；AES-NI/Nettle；DMG LZFSE 在宿主执行 | 客体准备的解包、提取、签名继续走 Windows 原生工具；通用运行时 HLE 拦截尚无实际热点证据，不把宿主准备冒充已实现运行时 HLE |
| 存储 / 通信 | Apple 变体 VirtIO 根盘与 NVRAM，异步 block API、Windows 线程池；用户态 virtio-vsock | 保留现有 Apple role/PCI ID、背压和非阻塞传输；未更换通用磁盘设备或未经实测的 IOThread 参数 |

## 小范围优化的具体依据

`target/arm/tcg/helper-a64.c` 的 `HELPER(gexit)` 原来在 CPU0 每次退出时都原子计数，
并用 `cpu_memory_rw_debug` 读取 255 字节文本，之后才判断是否输出诊断日志。
`0009-gxf-diagnostics-on-demand.patch` 在整个诊断块外检查 `LOG_GUEST_ERROR`。
正常运行关闭该日志时不再支付额外地址翻译和文本读取成本；开启诊断时保留原输出。
权限表、MMUIdx、TLB 失效、异常返回和 guest-visible 寄存器均沿用原函数。
收益取决于真实 GEXIT 频率；目前没有端到端百分比结论。

PAC 的 NOOP 是固定研究引擎既有语义，不是本轮新优化，也不是保留认证语义的内联实现。
只添加 `pauth-impdef=on` 不会覆盖 NOOP。未来若要恢复认证，需要一起验证 AppleMode、
SCTLR、错误指针及新 PAC 指令语义；不能把这些校验简单删掉后称为等价加速。

## 16 KiB 客体的 SoftMMU 在线扩容

补丁 `0034` 为 `vresearch101` 的 16 KiB 页保留 1024 槽起始表。两次整表失效之间，
冲突淘汰数达到表容量的两倍时，所属 vCPU 在退出翻译块后检查直接表占用率。
超过 70% 时表容量翻倍，最多在线增长至 8192 槽。原有映射和访问权限一同迁移，
整表失效时沿用上游缩容规则。设置 `VPHONE_TLB_LIVE_GROW=0` 可关闭在线增长，
`VPHONE_TLB_GROW_STATS=1` 会记录每次扩容。

补丁 `0057` 处理少量热点页反复争用同一槽的情况。在同一 MMU 模式内，只有命中
victim 表且主槽非空的访问才计数。按两个页号最低的差异位，分别累计可由
2048、4096 或 8192 槽分开的冲突。某档次数达到该档槽数后，所属 vCPU 在退出
翻译块时复核并直接扩至该档。整表失效和扩容都会清零计数。设置
`VPHONE_TLB_CONFLICT_GROW=0` 可单独关闭这条路径。

补丁 `0058` 处理扩容前和超过扩容上限的反复冲突。相同主槽和 victim 槽连续命中
四次后，后续最多七次可直接使用 victim 表中的翻译，第八次仍提升至主表。
线程只记录槽号、核号、MMU 模式和淘汰计数。每次访问都重新核对完整页标签并读取
当前权限。仅自然对齐的普通数据读写可复用，取指、跨页、原子助手、带处理标志的页
和正在运行的影子映射仍走原交换路径。设置 `VPHONE_TLB_VICTIM_REUSE=0` 关闭复用。
`VPHONE_TLB_GROW_STATS=1` 会记录每个执行线程首次触发复用的槽号。

下列命令在同一引擎上依次关闭、开启在线增长，对 80 MiB 工作集执行读写、
分页重映射和整表失效，核对三次扩容及结果校验和。

```sh
python3 scripts/ios-engine/tests/tcg-compare.py tlb-grow "$QEMU" "$QEMU" --apple --no-pmu --cpus 2 --pairs 3
```

`tlb-conflict` 交替读写两个虚拟页，检查扩容次数、代码改写及换页后的物理内容。
16、32、48、64 MiB 间隔应分别扩到 2048、4096、2048、8192 槽。8 MiB 间隔
在起始表中已分开，128 MiB 超过可分离范围，每 256 轮清表的短突发也应保持原容量。
对照组关闭两项优化。实验组默认仅开启冲突扩容，`--conflict-policy reuse` 单独打开
复用，`--conflict-policy both` 同时打开两项优化。含复用的负载在计时后另行检查
跨页读写和原子加法。

```sh
for gap in 8 16 32 48 64 128; do
    python3 scripts/ios-engine/tests/tcg-compare.py tlb-conflict "$QEMU" "$QEMU" --apple --no-pmu --cpus 2 --gap-mib "$gap" --pairs 3
done
python3 scripts/ios-engine/tests/tcg-compare.py tlb-conflict "$QEMU" "$QEMU" --apple --no-pmu --cpus 2 --conflict-bursts --pairs 1
python3 scripts/ios-engine/tests/tcg-compare.py tlb-conflict "$QEMU" "$QEMU" --apple --no-pmu --cpus 2 --conflict-policy reuse --gap-mib 128 --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py tlb-conflict "$QEMU" "$QEMU" --apple --no-pmu --cpus 2 --conflict-policy both --conflict-bursts --pairs 7
```

## AArch64 间接调用

补丁 `0037` 将 16 KiB 代码页内的高位指令索引折入原有 256 个槽，保留原页桶和
TLBI 范围。单个调用点的预测未命中时，`vresearch101` 从当前 vCPU 的跳转缓存
再取一个候选翻译块。只有取指 TLB 命中、代码宿主地址和翻译状态全部匹配，且翻译块
未失效时才跳转。设置 `VPHONE_IBC_JCACHE=0` 可单独关闭第二次预测。

补丁 `0047` 在 x64 的每个 64 字节跳转缓存项中保留上一个被替换的翻译块指针。
同槽的两个地址交替出现时，按目标地址选择候选。新旧候选都须匹配当前核的取指映射、
代码宿主地址和完整翻译状态。全局回收代码前清空两个指针。
设置 `VPHONE_IBC_VICTIM=0` 可关闭旧目标预测。

补丁 `0048` 将间接分支未命中时传入的参数缩减为 CPU 环境、动态目标地址和源翻译块。
Win64 用三个寄存器传递这些参数。助手从源块读取翻译状态，查找时排除源块的失效位，
仍检查目标块的有效性。

补丁 `0049` 在间接分支和返回预测未命中时复用跳转缓存索引。慢速查找可能改写缓存，
助手返回后重新读取目标块，核对地址及翻译状态后再更新预测。

补丁 `0044` 将每个 vCPU 的返回地址栈扩展到 128 项。映射或地址空间变更时，
清零栈顶即可丢弃预测。栈满后从第一项重新记录，空栈返回走常规查找。
只有返回地址、翻译状态和代码块有效性都匹配时才直接跳转。设置 `VPHONE_RAS=0`
可关闭返回预测。x64 启动器在 Apple GXF 的返回预测和内联查找同时启用时，
默认省去每次 BL/BLR 对返回地址跳转缓存的预读。设置 `VPHONE_RET_PREFETCH=2`
可恢复预读。显式关闭返回预测或内联查找时，启动器保留原来的预读默认值。

`ras` 覆盖深度达到 263 的递归、TLBI 和未配对返回。`branch-remap` 让两个核将同一
虚拟地址映射到不同物理代码页，逐次检查换页及自修改后的返回值。`--direct-remap`
经由共享代码页上的直接分支跳转，`--return-remap` 在被调函数返回前替换调用者的代码页。
`--collide` 让同页的函数两两占用相同的跳转缓存槽。加上 `--check-victim` 后，在同一
引擎上交替关闭与开启旧目标预测，比较间接分支缓存命中数。计时时去掉统计开关。

```sh
python3 scripts/ios-engine/tests/tcg-compare.py branch "$BEFORE" "$AFTER" --apple --no-pmu --spread --branch-pages 4 --branch-passes 64
python3 scripts/ios-engine/tests/tcg-compare.py branch "$BEFORE" "$AFTER" --apple --no-pmu --mono --branch-pages 4
python3 scripts/ios-engine/tests/tcg-compare.py branch "$AFTER" "$AFTER" --apple --no-pmu --collide --check-victim --branch-pages 4 --branch-passes 128 --pairs 1
python3 scripts/ios-engine/tests/tcg-compare.py branch-remap "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2 --collide
python3 scripts/ios-engine/tests/tcg-compare.py ras "$BEFORE" "$AFTER" --apple --no-pmu
python3 scripts/ios-engine/tests/tcg-compare.py branch-remap "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2
python3 scripts/ios-engine/tests/tcg-compare.py branch-remap "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2 --direct-remap
python3 scripts/ios-engine/tests/tcg-compare.py branch-remap "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2 --return-remap
```

## AArch64 成对原子比较交换

补丁 `0060` 在支持 CX16 和 128 位原子助手的 x64 构建中，将多线程 TCG 的小端
128 位比较交换降为 `LOCK CMPXCHG16B`。CASP 和成对独占写都能使用这条路径。
客体地址和宿主地址须同时满足 16 字节对齐，且 SoftMMU 的读写标签均须匹配裸页地址。
未命中、写保护及带处理标志的页沿用原助手。Win64 通过引用接收两对输入，用 XMM0
返回旧值，要求 AVX 可用。SysV 通过通用寄存器传递和返回两半数据。

`lse-pair` 先在 TLBI 后检查首次访问，再检查 LDAXP/STLXP。计时部分执行
1,572,864 次 CASPAL，分别验证更新成功、仅低位不匹配和仅高位不匹配，预期校验和
为 `524286`。`contention --pair-race` 让两个核用 CASPAL 更新独立数据页上的计数器
及其按位取反值，每次尝试后都核对两半数据。共完成 500,000 次更新，预期校验和
为 `124999750002`。用 `tcg-cross.py --cx16` 可在两个 ABI 的编译探针中启用这段代码。

```sh
python3 scripts/ios-engine/tests/tcg-compare.py lse-pair "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2 --pairs 5
python3 scripts/ios-engine/tests/tcg-compare.py contention "$BEFORE" "$AFTER" --apple --no-pmu --cpus 2 --pair-race --pairs 5
```

## AArch64 加减与比较

补丁 `0043` 在 x86-64 TCG 后端合并 ADDS、SUBS 和比较指令的结果、进位和溢出计算。
减法取无借位条件，32 位运算清零目标寄存器的高 32 位。后续指令覆盖标志且中途无需保存时，
省略相应的 SETcc。设置 `SINAPIS_TCG_ADDSUB_CV=0` 可切回原有标志计算路径。

`nzcv` 在同一引擎上交替关闭和开启这条路径。先用 144 组边界输入和 4096 组伪随机输入
检查寄存器、立即数、移位、扩展及条件比较，再计时 2,097,152 次加减及其标志消费者。
预期校验和为 `4183786653`，可与原生 ARM64 执行结果对照。

补丁 `0053` 将 ADCS、SBCS 降为 x64 ADC、SBB。相邻指令中，若只有下一条
指令消费进位且无须保存溢出位，直接复用宿主进位。加减方向改变时反转进位。
遇到访存、分支、助手调用或需要保存标志时，先将标志写回。设置
`SINAPIS_TCG_ADCS_CV=0` 单独关闭带进位的路径。

`carry` 交替关闭与开启该路径，用两段半宽加法核对结果和 NZCV，覆盖两种初始
进位、32 位清高位、零寄存器和访存隔开的运算。计时循环混合执行 3,670,016 次
带进位加减，预期校验和为 `0xd6a6f1bcebe17ede`。

补丁 `0056` 将不改写 NZCV 的 ADC、SBC 纳入同一条路径。只有最后一个进位消费者
可以直接使用宿主 CF。后续仍须读取客体标志时，保留原值。无需写回的进位和溢出
不占用输出寄存器。`carry` 在计时前逐一检查 16 种 NZCV 输入和多个连续消费者。
加上 `--carry-tail` 后，计时部分执行 2,097,152 次紧随 ADDS、SUBS 的 ADC、SBC，
覆盖两种位宽和加减方向切换，预期校验和为 `0xd7382d26ee94b74e`。

```sh
python3 scripts/ios-engine/tests/tcg-compare.py nzcv "$QEMU" "$QEMU" --apple --no-pmu --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py carry "$QEMU" "$QEMU" --apple --no-pmu --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py carry "$QEMU" "$QEMU" --apple --no-pmu --carry-tail --pairs 7
```

## 可重复的宿主 GPU 核验

```powershell
python scripts/ios-engine/vulkan-probe.py --loader PATH_TO_RUNTIME/vulkan-1.dll --driver hardware --out hardware-vulkan.json
python scripts/ios-engine/smoke.py --qemu PATH_TO_RUNTIME/qemu-system-aarch64.exe --graphics --out hardware-apple-pv.json --log hardware-apple-pv.log
```

`vulkan-probe.py` 默认仍要求固定的 Mesa CI 驱动；`--driver hardware` 要求 integrated/discrete
设备、外部宿主内存扩展及 graphics/compute 队列。枚举报告不声称运行时已选择该设备。
`smoke.py --log` 保留真实 renderer 输出，用来确认实际选卡。自编四字节 ROM 只验证
初始化和控制，不修改任何 iOS 镜像，也不将空白显示算成 iOS 已启动。

本机报告保存于 `E:/Sinapis/restore-debug/performance-20261206/`。
RTX 5060 与 AMD 610M 均通过硬件能力枚举；真实桥接日志选择 RTX 5060。

## CFW 上传与读回

SFTP 写入与读取均采用最多 16 个在途请求、每项最多 32 KiB。读取按请求 ID 恢复顺序，
短响应继续从缺口读取，收齐窗口内 EOF 后才复用连接；重复/未知编号、超长或畸形响应
关闭通道。到达读取上限后仍探测一个字节，避免把增长文件的前缀当作完整文件。
上传后的逐文件 SHA-256 读回、原件哈希比对和原子替换继续执行。

每个文件的 root 所有者、组和权限改为在现有 SFTP 会话中依次发送 `SETSTAT`，替代
分别启动 `chown`、`chmod` 两个客体进程。先设所有者、后设权限，保留 set-ID 位。
3218 文件的基础清单因此减少 6436 次此类进程启动；
属性设置失败时保留原文件，已经校验完成的文件在重试时仍重新设置权限。

Linux arm64 开发机上的 `BenchmarkSFTPReadLatency` 使用 2 MiB 自制内容，给每个读取
响应施加 5 ms 延迟。三次、每次三轮的结果：串行策略 343.97–352.45 ms，16 请求窗口
31.20–31.50 ms；同一延迟模型的吞吐量由 5.95–6.10 MB/s 提高至 66.58–67.22 MB/s。
这是等待响应的协议基准；Windows 实机 6.4 GB 文件集的上传及读回耗时在验收时记录。

```sh
go test -mod=vendor ./internal/iosbuild -run '^$' -bench BenchmarkSFTPReadLatency -benchtime=3x -count=3
```

## 固定来源

- [PAC 默认与算法选择](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/target/arm/cpu64.c#L747)
- [PAC helper 与认证行为](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/target/arm/tcg/pauth_helper.c#L308)
- [GXF MMUIdx](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/target/arm/cpu.h#L2880)
- [SPRR 权限失效](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/hw/arm/apple-silicon/a13_gxf.c#L195)
- [TLB barrier](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/accel/tcg/cputlb.c#L459)
- [Apple VirtIO 根盘](https://github.com/YahiaAngelo/qemu-vphone/blob/74a7cda52b41843da77fc1091c439c03dd56104d/hw/vmapple/vresearch101.c#L886)
