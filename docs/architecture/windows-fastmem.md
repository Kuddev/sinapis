# Windows x64 Fastmem 与影子 MMU

默认构建使用 QEMU SoftMMU。补丁 0025、0027、0028 和 0030 提供可选的每核只读路径，
0033 增加独立的实验性写入开关。
性能对比须同时计入映射、异常和失效成本。架构边界见 [原生引擎](../architecture.md)。

## 可选构建

在 Windows CLANG64 或 Linux x86-64 的引擎构建环境中设置
`SINAPIS_BUILD_FASTMEM=1`，用独立构建目录运行对应的 `build-windows.sh`
或 `build-linux.sh`。同一可执行文件可比较以下运行模式：

- `SINAPIS_TCG_SHADOW=off`：不生成影子快路径。
- `observe` 统计候选；`read` 在助手函数内读别名；`verify` 另测撤销后的精确故障回退。
- `fastread` 在 x64 JIT 生成窗口检查；`fastverify` 额外统计检查与命中次数。
- `fastrw` 允许通过读写标签检查的页复用写权限，`fastrwverify` 分别统计读写检查与命中。

实验要求 vresearch101、16 KiB 客体页。将 `SINAPIS_TCG_SHADOW_BASE` 设为
16 KiB 对齐的地址可固定 8 MiB 窗口；设为 `auto` 则由每个 AP 独立选择窗口。
单核故障注入模式 `verify` 仅接受固定地址。Windows 使用普通
Sinapis 共享 section，Linux 对照使用禁止缩小的共享 memfd。每个 MMU 模式的
512 个读标签仅由当前 SoftMMU 读标签和 RAM 偏移共同验证后填充。所有布局在采样与
授权前排除设备内存和带标签的普通内存。JIT 仅对自然对齐、
小端的普通 8、16、32、64、128 位访存复用映射。补丁 0039 允许 16 字节对齐的
LDP/STP 复用单页授权，由原 x64 后端按原子性要求选择两次整数访存或一次向量访存。
非自然对齐和跨页访问沿用 SoftMMU。换页、TLB 淘汰、失效、
ASID 切换和暂停撤销相应授权。TB 中不嵌入窗口指针。

补丁 0042 用虚拟页号低 9 位定位读标签。x64 生成的代码将完整的虚拟页地址和
访问宽度要求的对齐位一次性与标签比较。未授权项为全 1，地址零及高位不同的同槽地址
均须重新匹配。每个 MMU 模式的读表占 4 KiB，32 种模式合计 128 KiB/AP，
仅实验构建分配。整表失效时按每 8 项一组记录和清除已填充的标签。
独立的写标签由跨核脏页重置路径原子撤销。

补丁 0059 将普通 TLB 检查移至 x64 翻译块尾部。影子标签命中时顺序加载地址差值并
执行访存。未命中时，只有普通 TLB 的对齐要求恰好等于访问宽度时才复用刚计算的标签。
允许非对齐访问时重新检查页末。普通 TLB 命中后跳回原访存指令，未命中则调用原
SoftMMU 助手。两条路径共用同一个完成地址，写入只执行一次。

使用独立视图时，每个 AP 首次命中候选页才创建窗口，同一 VA 可在各核映射到不同的 RAM 页。
SEP 不参与。Windows 仅在两种读写模式下给副本句柄增加 `SECTION_MAP_WRITE`。
首次映射一页最多拆分两个 placeholder 边界，邻页共享已拆分的边界。Windows
用 9 个 64 位字和一个摘要记录全部 513 个边界。逆序填充时最多查询两个位图字，
仅在拆分成功后更新记录。所有 AP 停止后先撤销授权，再按已拆分的边界逆序释放
视图和占位区，最后关闭句柄。
映射模式默认使用普通页。Windows 上显式设置 `SINAPIS_LARGE_PAGES=1` 后，
`indexed` 和 `auto` 可复用已通过渲染器一致性检查的大页 RAM。引擎检查宿主大页大小、
基址和 RAM 长度，仍按 16 KiB 客体页独立授权。其他布局取得大页时使用 SoftMMU。
若系统未分配大页，Windows 后端自动使用普通页。
多核要求同步 TLBI，设置 `QEMU_TLB_UNSYNCED=1` 时不建立映射。
仅单核 `verify` 故障注入和下述 `fault`、`fault64` 标量读取实验安装故障处理器。

自动模式在 SoftMMU 助手内按 8 MiB 对齐区间采样低 48 位普通 RAM 读。
读写模式也采样无额外处理标志的普通写。
来自其他区间的样本抵消一票，首次净得 16 票时选定窗口，切换至少需净得 128 票。
`indexed` 布局还要求票数达到本次选区以来已授权的不同页数的一半，最高 256 票。
切换前清除本核所有 MMU 模式的读写授权，允许复用同一物理视图，新地址须重新授权。
暂停报告中的 `selections` 含首次选定，`base` 是最后的十进制基址。
`candidates/samples` 衡量自动选区对合格访存样本的覆盖率。JIT 命中率另看
`fastverify` 的 `hits/checks`。

补丁 0052 为自动模式按核选择两种翻译块。初始使用普通 SoftMMU，选定窗口后，
窗口内合格样本加一分，窗口外扣三分，最低为零。达到 16 分并成功授权页面后，
该核在退出翻译块时启用带影子检查的代码。此后每 512 个合格样本中若窗口内不足
64 个，该核切回普通版本并继续采样。评分只使用 SoftMMU 填充，不能直接代替
JIT 命中率。固定窗口始终使用带检查的版本。

自动模式下，冷区在达到 16 分前只采样，不创建视图或发布读写授权。
`deferred` 统计因此跳过的候选，计入 `bypass`。`indexed` 保留最近 32 个
采样虚拟页地址。启用时只从本核当前 MMU 的直接 TLB 表中回填，重新检查
完整虚拟地址、内存属性、RAM 范围和读写权限。不会遍历客体页表。
`seeded` 记录额外回填数，与常规填充计数 `direct` 分开。

两种代码以不同的翻译块标志区分，直接跳转只链接同一版本。各核可共享同一版本的
代码，各自核对地址和读写授权。暂停清除标志和授权，恢复后重新采样。
暂停统计的 `active` 表示该核是否已启用自动加速，`enables` 和 `disables`
记录本次运行中的切换次数。

独立视图和 `adaptive` 模式在一次合格的读或写填充时建立映射。读写标签均精确匹配无标志页地址，
且主机偏移与 SoftMMU 结果一致时才建立可写视图。映射后在 TLB 锁内再核对写标签，
发布独立的写标签。未授权的写和需要脏页处理的写沿用 SoftMMU。
补丁 0055 让跨核 `tlb_reset_dirty` 在同一把锁下遍历直接表和 victim 表。
对落入目标物理范围的每个别名，先按完整虚拟页地址撤销写标签，再设置
`TLB_NOTDIRTY`。64 KiB 视图整组撤销。其他页的写标签和原有读授权仍可复用。
全局失效仍撤销全部授权。用 `fastrwverify` 的 `st_hits/st_checks` 查看写命中率。

在 fast 系列模式下可另设 `SINAPIS_TCG_SHADOW_LAYOUT=adaptive`。若各页经 SoftMMU
核准的地址差值相同，JIT 复用 RAM 原有映射。每页独立检查权限，变更差值前撤销本核
当前窗口的授权。较短的异址尾段继续走 SoftMMU。遇到持续分散的物理页后，该核改用
独立视图，直至下一次选区。启动和恢复时探测独立视图粒度。即使主机只支持 64 KiB
视图，复用 RAM 时仍逐个授权 16 KiB 页。切换到独立视图前清空本核的所有授权，
再按探测结果逐页或分组建立视图。暂停时 `direct` 统计复用原映射的填充数，
`bypass` 统计留给 SoftMMU 的候选数，`sparse` 统计转入独立视图的次数。

补丁 0045 提供 `SINAPIS_TCG_SHADOW_LAYOUT=indexed`。在 fast 系列模式下，
每个 16 KiB 页单独复用 SoftMMU 核准的 RAM 地址差值。Windows 上即使 section 仅支持
64 KiB 视图，分散的物理页也可独立授权。该布局使用既有 RAM 映射，无需复制句柄或拆分
占位区。实验构建每个 MMU 模式增加 4 KiB 差值表，32 种模式合计增加 128 KiB/AP。
读写操作分别比较完整虚拟地址标签和对齐位。两者都用虚拟
页号低 9 位取差值。标签和写权限失效后，旧差值即不可用。暂停时 `direct` 记录授权次数，
`mapped` 和 `replaced` 应为零。

补丁 0046 允许 `indexed` 在首次写入时填充。0050 将此能力扩展到独立视图和
`adaptive`。四个相邻页依次写入时，最后一页可触发 64 KiB 分组检查。
暂停报告中的 `stores` 统计由写操作触发的独立视图填充，复用原 RAM 的填充仍计入
`direct`。首次写仍通过 SoftMMU 的原指针执行一次。
读写标签、RAM 地址和权限全部匹配时，后续读写才可命中。首次写涉及脏页跟踪、
代码保护或监视点时，保留原处理流程并跳过填充。

独立视图的物理偏移未变且原映射允许写入时，权限切换先撤销该槽在所有 MMU
模式下的授权，再用 Windows `VirtualProtect` 或 Linux `mprotect` 就地修改视图。
64 KiB 视图要求四页权限一致。首次只读映射要升级为可写、物理偏移发生变化或
修改保护失败时，重新撤销并映射。发布写标签前仍在 TLB 锁内复核权限。
暂停统计中 `reprotected` 只计成功的原地切换，`mapped` 和 `replaced` 只计实际映射。

补丁 0051 让写位图、读标签和 RAM 地址差值表共用虚拟页号的低 9 位。
0054 增加 512 个独立的写标签，每个 MMU 模式增加 4 KiB，32 种模式共增加
128 KiB/AP。x64 写入用一次比较核对虚拟页、对齐和授权，随后加载地址差值。
位图只用于追踪须撤销的标签。失效时先清标签再清对应位，避免并发撤销漏掉有效项。

补丁 0036 提供 `SINAPIS_TCG_SHADOW_LAYOUT=group64`。该布局面向要求 64 KiB
对齐的 Windows section，须使用 fast 系列模式和 64 KiB 对齐的窗口基址或 `auto`。
每核最多建立 128 个视图。每次只检查同一 MMU 模式中已有的四个 16 KiB 直接表项，
要求 RAM 连续、文件偏移对齐、内存属性和权限一致。缺少任一表项时沿用 SoftMMU，
不会主动翻译邻页。任一子页失效都撤销整组授权，重新发布写权限前在 TLB 锁内复核四页。
暂停报告中 `mapped` 和 `replaced` 按 64 KiB 视图计数，`bypass` 按候选访问计数。
独立探针 `tcg-shadow.exe --group64` 仅检查这一路径，可用于不支持 16 KiB 视图的主机。

可在 x64 主机用以下命令比较两份引擎。测试用的是自编 EL1 负载，不需要系统盘。
Windows 没有 A64 编译器时使用 `--elf` 传入同一负载。

```sh
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --pairs 5
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 8 --pairs 1
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 8 --auto --pairs 1
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 2 --auto --rw --pairs 1
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 2 --auto --rw --adaptive --probe-layout --pairs 5
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 2 --auto --group64 --pairs 5
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 2 --indexed --pairs 1
python3 scripts/ios-engine/tests/tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --smp 2 --auto --indexed --pairs 1
```

测试覆盖窄读首次填充、符号扩展、窗口外同槽地址、整表失效、512 页重映射、
跨页读取、热循环校验与命中统计。`--auto` 校验主核在两个不同物理映射的区间
往返切换，副核保留原窗口。
`--smp` 支持 1 到 8 个 AP；多核时副核用各自页表逐字核验同一 VA 的不同内容，
主核同时执行重映射和广播 TLBI。Windows 原生映射和性能、更大窗口仍待验证。
`--rw` 使用 `-DTEST_RW` 客体，检查五种宽度、跨页写、页权限降级后的 ESR/FAR/ELR、
换页后的物理内容和代码失效。多核时由副核通过另一地址执行主核修改的代码。
当前测试 ELF 还会检查零地址和低 32 位相同的高地址别名，用 LDP 填充空槽，
校验 4096 次 STP 的两个半部、只读页拒写，
以及同一物理页改为设备或带标签内存后 STP 回退至 SoftMMU。
旧版未输出 `pair_stores` 的 ELF 仍按四种标量宽度检查。
`--adaptive --probe-layout` 根据探测结果核对两种粒度，省略强制 16 KiB 的对照组。
去掉 `--probe-layout` 可在支持逐页视图的主机上加跑对照。
`--rw` 新版 ELF 输出 `after_scatter=1`，按置换顺序访问 128 个物理页后反向填充一组连续页。
其中一页降权时，相邻可写页的 512 次写在逐页布局下命中，在分组布局下全部回退。
输出 `view_changes=4` 的客体还会对同一组四页执行两次降权和恢复。每次降权检查
各页的写异常，恢复后通过另一别名核对写入。读写模式下逐页视图至少原地切换
16 次，64 KiB 分组视图至少 4 次。
`--group64` 自动启用读写测试，预编译 ELF 需同时定义 `TEST_RW` 和 `TEST_GROUP64`。
该负载反向填充四页，降级其中一页后核对相邻页的 512 次写全部回退，恢复后再次核对写命中。
支持两种视图粒度的主机可以加上 `--alias-control` 在同一轮中对比 16 KiB 逐页视图。
`--indexed` 使用同时定义 `TEST_RW` 和 `TEST_INDEXED` 的客体，按另一种顺序写回
128 个分散页，并检查高位不同的同槽地址。固定模式把 `--indexed` 窗口基址前移一页，
其他读写布局前移四页，检查虚拟页索引与视图槽号不同的情况。
新版 `--rw` 客体输出 `cold_stores=4096`，逆序写入一组四页，
检查后续 4096 次写命中和降权后拒写。`--auto` 另测按核自动切换。
输出 `cold_aliases=2048` 的 `--indexed` 客体在主核交错访问四个远端区域，
随后重新扫描原窗口。`--auto` 下主核应启用两次、停用一次，副核只启用一次。
输出 `cold_remaps=2` 的负载在回填之前替换两个页并降为只读，仅重新读取第一个页。
窗口重新启用后，两页均须拒绝写入、返回新的内容并保留原物理页的数据。
输出 `tag_downgrades=16` 的客体检查每个 64 位追踪字两端的页被降权后均拒绝写入。
输出 `code_aliases=2` 的客体通过两个窗口别名轮流改写同一物理页，执行核经恒等映射
依次读到返回值 1、2、3。保护代码后，另一数据页的一次写仍须命中，两个代码别名的
改写均须进入 SoftMMU。此版本主核的 `fastrwverify` 应记录 29,316 次写命中。
Windows 上可在 `--indexed` 或 `--probe-layout --indexed` 后加 `--large-pages`。该选项要求每次 Fastmem 运行
都报告 `indexed_large_kib`，若回退到普通页则测试失败。

在同一 Fastmem 引擎内交替关闭和开启自动 `indexed` 布局时，可用以下对照。
前两条命令分别测量 8 MiB 热区的混合读写和 4,194,304 次写入。纯写负载在
计时后核对每个物理页的四个区段及被替换页。`--alternate` 在同一循环中先更新窗口内
的数据，再读写恒等映射页上的累加器。两条路径各执行 1,048,576 次读写对，
校验和为 1,341,128,704。后两条测量 16 和 64 MiB 随机读取，
`--paged` 启用 EL1 的 16 KiB 页表，去掉该参数可测量关闭客体 MMU 的访问。
计时模式关闭命中计数，使用上面的 `tcg-shadow.py` 单独核对切换和命中。

```sh
python3 scripts/ios-engine/tests/tcg-compare.py fastmem "$FAST" "$FAST" --apple --no-pmu --shadow --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py fastmem "$FAST" "$FAST" --apple --no-pmu --shadow --stores-only --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py fastmem "$FAST" "$FAST" --apple --no-pmu --shadow --alternate --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py pages "$FAST" "$FAST" --apple --no-pmu --shadow --paged --mib 16 --pairs 7
python3 scripts/ios-engine/tests/tcg-compare.py pages "$FAST" "$FAST" --apple --no-pmu --shadow --paged --mib 64 --pairs 7
```

### 自动探测视图粒度

Windows 的 fast 系列在未指定布局时使用 `SINAPIS_TCG_SHADOW_LAYOUT=auto`。
Linux 可显式选择同一模式。使用普通页时，每次启动或恢复都在分配 AP 窗口前用当前 RAM
共享句柄和独立临时窗口探测 16 KiB 视图。探测覆盖 64 KiB 内四种槽地址与四种文件偏移
的全部组合，执行只读映射、按运行模式替换和撤销，全程不读写客体数据。
若探测失败，且基址与偏移满足 64 KiB 对齐要求，引擎另建窗口探测整组视图。

补丁 0061 让 `auto` 在探测到 `view_kib=16` 时使用每核独立视图。仅支持整组视图
或两种视图均不可用时，分别记录 `auto_indexed view_kib=64` 或
`auto_indexed view_kib=0`，改用 `indexed` 逐页复用原有 RAM 映射。物理页可以分散，
每页仍须经过 SoftMMU 授权。两种结果共用逐页地址差值表，暂停时撤销授权，
恢复时可在已有翻译块上使用新探测结果。Windows 大页 RAM 通过校验后直接使用
`indexed`，跳过视图探测。

`adaptive` 按探测结果使用 16 或 64 KiB 视图，两种均不可用时沿用 SoftMMU。
`SINAPIS_TCG_SHADOW_BASE=auto` 单独控制每核窗口选址。

独立探针 `tcg-shadow.exe --auto` 分别报告只读和读写模式的粒度。用
`tcg-shadow.py DEFAULT_QEMU EXPERIMENTAL_QEMU --rw --probe-layout --pairs 1`
核对 16 KiB 视图。如果只支持 64 KiB 或无法创建视图，改用
`--auto --probe-layout --indexed --pairs 1` 检查逐页授权。`--auto` 保持窗口基址
按 64 KiB 对齐。单独使用 `--group64` 可强制检查分组视图。

### 以宿主缺页回退的标量读

补丁 0082 为 Windows x64 的 VEH 和 Linux x64 的 SIGSEGV 提供同一套标量读回退。
使用带 Fastmem 的引擎，设置 `SINAPIS_TCG_SHADOW=fastread`、
`SINAPIS_TCG_SHADOW_LAYOUT=fault` 和 `SINAPIS_TCG_SHADOW_BASE=auto`。
固定基址须按 8 MiB 对齐。每核独占一个窗口，每个窗口同时只授权一个 MMU 模式。
自动模式在区域选定后要求局部性评分达到 128，减少短暂访问导致的 TB 版本切换。
`fault` 优先探测 16 KiB 视图，`fault64` 强制探测 64 KiB 分组。
分组要求四个客体页已分别通过 SoftMMU 检查。无法安装处理器或建立视图时保留 SoftMMU。

JIT 比较完整的窗口前缀和对齐位。自然对齐的 1、2、4、8 字节小端读取可直接执行
单条 x64 访存。窗口外、未对齐、跨页和成对读取保留原路径。映射在
SoftMMU 授权后才可读。TLB 失效先关闭对应 MMU 的窗口，在锁外的下一次填充中
撤销失效的物理视图后才重新开放。每组八个槽共用一个失效位，连续失效累积记录。
同一窗口重开时只核对标记的组，换区时重新核对全部视图。
部分失效时在窗口前缀中标记一次重查请求。下一次对齐的区内标量读取即使命中
普通 TLB 也经由助手复核，避免热循环一直停留在回退路径。全量失效清除请求。
64 KiB 视图缺页后先关闭窗口，凑齐一组再开放。
连续八次故障没有获得授权时，该核停用直读，暂停恢复后重新探测。

设置 `SINAPIS_TCG_SHADOW=fastrw` 可在同一窗口内复用写授权。
写入始终核对独立的完整写标签，标签失效、写保护、脏页处理和跨页写入走原路径。
写故障不会被读取处理器接管。使用 `fastrwverify` 分开统计读写命中。

每条可故障指令在 TB 发布前登记 RX 地址、慢路径偏移、地址寄存器、宽度和 MMU 索引。
表容量为 524288 项，槽冲突时改用普通 TLB 检查，TCG 代码区整体回收时清空登记。
处理器只接收执行该 AP 的线程在已登记指令上对空槽发出的读故障，核对 CPU、地址、
窗口偏移和寄存器后将 RIP 转到原有 SoftMMU 助手。助手完成当前读取或产生客体异常。
暂停时先关闭入口并撤销各核窗口，再卸载处理器。

以下裸机测试校验异核同址、换页、未映射页的 ELR、ESR、FAR 以及恢复后的数据。
`fastverify` 的 `hits` 包含进入窗口后发生缺页的读取，直接完成数为 `hits - faults`。
计时使用 `fastread`。除冷建、换页和热扫描外，`chain` 计时覆盖 32 个页上
2097152 次有地址依赖的指针读取。

```sh
python3 scripts/ios-engine/tests/tcg-shadow.py "$BASE" "$FAST" --fault --auto --smp 2 --pairs 5
python3 scripts/ios-engine/tests/tcg-shadow.py "$BASE" "$FAST" --fault64 --auto --smp 8 --pairs 1
python3 scripts/ios-engine/tests/tcg-shadow.py "$BASE" "$FAST" --fault64 --rw --auto --smp 2 --pairs 1
```

在 InstaBox Linux x64（AMD EPYC）上，用同一份单核 EL1 负载和自动选区，
每种粒度按正逆序交替测量 21 对。表中为毫秒中位数，基线为 `ee2dffe`，
实验版为启用重查的 `fastread`。每行使用各自的基线测量。

| 布局 | 冷建 | 512 页重映射 | 热扫描 | 依赖读 |
| --- | ---: | ---: | ---: | ---: |
| 16 KiB 基线 | 0.0818 | 0.1176 | 6.2100 | 5.2689 |
| 16 KiB 实验 | 1.7652 | 1.9022 | 6.6580 | 1.9974 |
| 64 KiB 基线 | 0.0937 | 0.1186 | 6.1525 | 5.2799 |
| 64 KiB 实验 | 0.6338 | 0.8122 | 6.6256 | 1.9860 |

指针依赖链加快，冷建、重映射和普通扫描耗时增加。该实验保持默认关闭。

## 后续设计约束

仅在独立的 Windows x64 引擎进程、vresearch101、TCG、16 KiB 目标页、4 KiB 宿主页、
单阶段 AArch64 EL0 的普通数据读上试点。先只处理一个用户地址区间，写入在脏页和
失效协议通过后单独开放。默认关闭，建议引擎参数 `x-shadow-mmu=off|observe|read|rw`；
observe 只计数，不改变访存语义。Go 不持有 RAM、section 或 JIT 指针。

- 保留 `target/arm/ptw.c` 和 `accel/tcg/cputlb.c` 作为唯一翻译、权限及异常来源。
  影子映射是派生缓存，不自行遍历页表，不从 VA 推断 PA，不通过 VEH 合成客体异常。
- 只接收 `memory-backend-sinapis` 直接 RAM，第一版排除 ROM、设备/子页映射、
  IOMMU、内存热插拔、加密/私有页、写合并、带标志 TLB 项、MTE/TBI、取指、
  原子、DC ZVA、非自然对齐与跨页访问。调试器、watchpoint、插件、单步、icount、
  回放、迁移与脏页跟踪活动时停用。保留原有内存序与异常检查。
- 故障重定向试点仅处理小端 1/2/4/8 字节、可由单条 x86 MOV/MOVZX/MOVSX 实现的访问。全部其他情况
  在发射期或执行期转原 `prepare_host_addr`。代码缓存继续遵守 x64 的 2 GiB 限制；
  窗口属于数据地址空间，不消耗 TB 配额。

## 地址窗口与预算

每个 AP vCPU 独占一个 1 GiB、64 KiB 对齐的稀疏窗口，两端各留 64 KiB 不可访问。
8 个 AP 预留约 8 GiB 用户虚拟地址，SEP 不分配。只为已映射页建立视图，不创建
第二份物理 RAM。每核用 16,384 个 64 KiB 一级槽，每槽按需引用四个 16 KiB 叶，
按 32 B/槽预算 512 KiB/核。另限制实际视图数为 2,048/核（16 KiB 模式最多覆盖 32 MiB 热页），
单独计量反向索引、工作集、页表和 VAD。先用 observe 统计热区，达到上限时停止安装，
批量回收冷槽。窗口换区只在 vCPU 安全点进行，频繁振荡则退回 SoftMMU。

窗口键包含完整的 VA 高位、有效地址宽度、mmu_idx、EL/安全状态、PAN、GXF、SPRR
权限代数、TTBR0/1、有效 ASID、TCR/SCTLR/MAIR、地址空间与 RAMBlock 版本。EL0 试点
也要区分以其他 mmu_idx 访问同一 VA 的指令。切换上下文先关闭旧窗口，不能把
0022 的“保留纯全局 TTBR1 TLB”直接推广到影子别名。共享 TB 从当前 CPU 状态读取
活动窗口，禁止把某一核的基址或 ASID 烧入 TB。

```text
delta = unsigned64(original_va - guest_window_start)
if !active_for_this_mmu_idx || delta > window_size - width: goto soft
if delta & (width - 1): goto soft
host = host_window_start + (delta & (window_size - 1))
fault_site: result = MOV [host]           # 或单条 MOV [host], value
resume:     ...
soft:       existing_tlb_probe_and_helper(original_va, oi, guest_pc)
```

保留原始 VA；使用无符号范围检查防低地址下溢，掩码只限制推测访存，绝不能代替
高位判断。窗口未激活时基址指向保留的不可访问区。先测检查成本，再考虑 TB 内提升
不变量；任何可能改变权限或页表的 helper 都终止该复用范围。

## Windows 映射

1. 从 `engine/qemu/backends/hostmem-sinapis-windows.c` 的
   `sinapis_memory_section(mr)` 借用句柄。持有 MemoryRegion/owner 引用并在进程内
   DuplicateHandle，按需只取读或读写权限。映射偏移必须是该 section 内的 RAMBlock
   偏移，检查整数溢出和整个覆盖范围，不能直接使用 GPA 或 GPU 视图地址。
   初版排除 `SEC_LARGE_PAGES`，即使现有渲染器的单页别名探针通过也不能推断可反复撤销。
2. 用 GetSystemInfo 区分 4 KiB 页大小和通常为 64 KiB 的分配粒度。动态解析
   VirtualAlloc2、MapViewOfFile3、UnmapViewOfFile2。用
   `MEM_RESERVE | MEM_RESERVE_PLACEHOLDER, PAGE_NOACCESS` 预留；
   `VirtualFree(start, size, MEM_RELEASE | MEM_PRESERVE_PLACEHOLDER)` 按边界拆分。
   普通 VirtualAlloc 预留不能直接替换成共享 section，禁止先释放再抢占同一地址。
3. 在独立测试 section 上探测偏移 0、16、32、48 KiB、非 64 KiB 对齐的窗口槽，
   验证每个 4 KiB 子页首尾及替换后可见性。扩展上线探针还需覆盖目标槽的所有余数、
   PAGE_READONLY、保护故障及撤销后访问。仅在当前系统和 section 类型的契约与实测均
   允许时使用 16 KiB 路径。宿主四页等于客体一页，不等于任意偏移都可映射。
4. 受 64 KiB 粒度限制时，仅在同一上下文已经分别验证四个连续 16 KiB 叶、
   VA/section 起点均 64 KiB 对齐、同一 section 连续偏移且权限/属性相同时合并。
   不提前访问另外三页，不替客体置 AF/DBM。缺一页就走 SoftMMU；任一子页失效撤销整组。
5. 安装时 MapViewOfFile3 指定精确的占位地址和长度、`MEM_REPLACE_PLACEHOLDER`、
   PAGE_READONLY 或 PAGE_READWRITE，禁止执行权限、写时复制或额外可见邻页。
   撤销用 `UnmapViewOfFile2(..., MEM_PRESERVE_PLACEHOLDER)`，批量回收时合并相邻
   占位；最后 VirtualFree(..., 0, MEM_RELEASE)。映射失败留下空槽并限速重试。
   撤销失败时保持窗口禁用并隔离残留视图，直到清理完成，绝不在其上发布新代数。

参考：[VirtualAlloc2](https://learn.microsoft.com/en-us/windows/win32/api/memoryapi/nf-memoryapi-virtualalloc2)、
[VirtualFree](https://learn.microsoft.com/en-us/windows/win32/api/memoryapi/nf-memoryapi-virtualfree)、
[MapViewOfFile3](https://learn.microsoft.com/en-us/windows/win32/api/memoryapi/nf-memoryapi-mapviewoffile3)、
[UnmapViewOfFile2](https://learn.microsoft.com/en-us/windows/win32/api/memoryapi/nf-memoryapi-unmapviewoffile2)。

## 填表与失效

`EMPTY → CANDIDATE → RO → RW`，任一状态都可进入 `REVOKING → EMPTY`。
候选项保存槽号、guest VA、RAMBlock 和偏移、权限、索引、上下文代数与翻译序号。
维护由物理页到所有窗口别名的反向表，不能只按 VA 管理。

- **填表。** 在 `tlb_set_page_full` 完成后提取候选信息，不在 TLB 锁内调用 Windows
  API。只有与本次访问相符的完整读标签等于裸页 VA 时才允许 RO；RW 还要求读写
  标签均为裸页、已完成首次写脏和所有代码保护处理。正常 helper 成功返回后，在
  vCPU 安全点复核实际主表项、RAMBlock 引用和代数；不匹配则丢弃。只安装反复命中
  的候选页。视图可访问前必须登记反向索引，发布前再检查撤销请求。
- **本核。** 在 `tlb_flush_mmuidx_work` 的 dirty 短路之前、单页/范围失效、
  ASID 切换、寄存器权限变化、重置和 TLB 重填改变同一 VA 时检查影子记录。
  窗口有独立有效集，不能依赖直接映射 TLB 项仍在或 dirty 位恰好置位。先禁用，
  递增代数并停止安装，撤销受影响视图，清反向索引，才允许恢复匹配的新上下文。
  若无法证明某次局部失效覆盖所有别名，撤整个窗口。
- **跨核。** 使用 QEMU 的同步跨核工作队列和退出 TB 机制，在持有者线程上执行撤销。
  必须让所有受影响 AP 离开旧 TB、完成撤销并确认后，发起核才完成同步 TLBI/DSB
  或释放 RAM。队列通知和确认使用 release/acquire；不得持有 TLB 锁、BQL 或
  反向表写锁等待目标核。首版关闭影子参与核的 UNSYNCED 捷径，不能靠超时假装成功。
  安装与失效用同一序号串行化，迟到的旧代候选不可复活。
- **物理页。** 写保护、`tlb_reset_dirty`、代码页加入 TB、SMC、内存监听器修改
  MemoryRegion 或 DMA/IOMMU 改映射时，在新保护/拓扑生效前同步撤销所有相关别名。
  仅数据变化由共享 section 保持一致；设备 DMA、GPU 及 CPU 仍走各自的 QEMU 脏页、
  代码失效与同步协议。若写保护路径无法先让写者静止，则只允许 RO，不能靠定期扫描补救。
- **退场。** 保存快照、迁移、停机、热拔、调试器接入前先禁用入口并同步所有核，
  撤销和清空映射。窗口、句柄和故障表不序列化。恢复时重新探测和冷填。卸载时等所有
  JIT 执行者和异常处理者退出，再移除 VEH、释放元数据、窗口、句柄和 region 引用。

## 精确异常回退

在 `tcg/i386/tcg-target.c.inc` 现有标量访存发射点旁生成可回退的单条访存和
`TCGLabelQemuLdst` 慢路径。为每条可故障 MOV 建立只读记录：
`{rx_rip, slow_rip, resume_rip, tb_epoch, width, access, oi, guest_pc, live_regs}`。
以 RX 地址而非可写 JIT 别名为键，按代码页建立不可变索引，发布先于 TB 可达。
原 VA、store 源、env 和慢路径所需寄存器必须在故障点仍存活，不能在此前写回客体
寄存器、改变 NZCV 或完成部分写。慢路径保留原有 helper GETPC 到指令的还原关系。

1. [AddVectoredExceptionHandler](https://learn.microsoft.com/en-us/windows/win32/api/errhandlingapi/nf-errhandlingapi-addvectoredexceptionhandler)
   只处理本引擎 vCPU 线程、非嵌套、EXCEPTION_ACCESS_VIOLATION、读/写方向与记录
   一致、RIP 精确命中、当前 TB 代数匹配且故障地址等于该操作数预期窗口地址的异常。
   对取指、非窗口地址、未知 RIP、既有权限下不应发生的异常返回
   EXCEPTION_CONTINUE_SEARCH。使用预先初始化的线程局部指针，不锁、不分配、不打印、
   不调用 QEMU helper，不在处理器内创建视图。
2. 只把 CONTEXT.Rip 改为已登记的同一 TB 慢路径入口，返回
   EXCEPTION_CONTINUE_EXECUTION。异常指令尚未完成，按原 VA 走正常 SoftMMU，成功后
   沿 resume_rip 继续；客体异常由原 helper 恢复现场并退出，不重试可能已经执行的写。
   不改指令字节，不在 VEH 中 longjmp。TB 无效、代码区回收或重编译时先禁止新进入，
   等执行者及 VEH 读者经过静止点后回收记录，防止地址复用。
3. 对长期不可映射的地址和频繁进入慢路的 PC 建立负缓存；在安全点让对应 TB 退回
   原发射路径，避免每次访问都触发宿主异常。建议首个熔断条件：连续两个 100 ms 窗口
   内每万次候选超过 10 次 VEH，关闭该核窗口至下一次地址空间切换。运行时开关关闭
   时仍须允许在途故障退回慢路。

## 验证与上线

```sh
cd scripts/ios-engine/tests
cc -std=gnu11 -O2 -Wall -Wextra -Werror tcg-window.c -o /tmp/tcg-window
/tmp/tcg-window
x86_64-w64-mingw32-gcc -std=gnu11 -O2 -Wall -Wextra -Werror tcg-window.c -o /tmp/tcg-window.exe
python3 tcg-compare.py fastmem /path/to/before /path/to/after --apple --pairs 5
```

- **P0：平台能力。** 在 Windows 10/11 x64 真机运行 tcg-window.exe。退出 0 表示测试
  section 的四次替换及 16 个子页读写一致，77 表示缺接口或粒度不支持，1 表示操作或
  一致性失败。Linux memfd 只作语义对照。逐项注入拆分、映射、撤销和分配失败，检查
  句柄、视图、保留区与引用回收。未通过 16 KiB 探针时保持关闭，另验 64 KiB 合并。
- **P1：observe 与 RO。** 同一构建开关 A/B，固定板卡参数、核数、TB 大小、RAM、
  编译选项和客体 ELF。tcg-fastmem 使用 512 个 16 KiB 叶，先换掉首叶并 TLBI，
  再跨四个 4 KiB 子页运行 4,194,304 次读写，核验新旧别名与校验和 3219128320。
  增加纯读、跨页第二页出错、同 VA 不同 ASID、PAN/SPRR 降权、MMIO 与正常 Windows
  异常透传测试。对照关闭版的寄存器、内存、ESR/FAR/ELR 与异常次数。
- **P2：RW。** 加测读后写、只读异常、AF/DBM、SMC、别名写、DMA、快照恢复、
  watchpoint、跨核 BBM + TLBI、TB 地址复用、8 AP 压力和高频切换。记录所有客体
  差异；出现一次越权、陈旧映射、漏脏、重复写或宿主异常误接管即阻断启用。
- **P3：性能。** 每核采样覆盖率、RO/RW 命中率、每万次 VEH、映射/撤销时间、
  同步等待、VAD 数、提交量、TB 字节和重编次数。交替运行至少 5 对，报告中位数和
  长尾；短基准外另采集多轮真实 iOS 启动、应用启动和交互帧时间。建议门槛：目标访存
  负载中位数改善至少 10%，真实工作负载 p95 不退化超过 2%，稳定运行无持续资源增长。
  只有观测到的端到端数据可用于默认开启决策。
