#!/usr/bin/env python3
r"""Compare two system emulators with the same freestanding A64 ELF.

Examples for x64 cache capacity and two-AP invalidation

  tcg-compare.py cold OLD NEW --apple --no-pmu --tb 6 --jit fit
  tcg-compare.py branch-remap OLD NEW --apple --no-pmu --cpus 2 --tb 1 \
      --stress-remap --direct-remap --split-wx on --jit flush

Repeat with --split-wx off and with --return-remap or --collide in place
of --direct-remap. Code size after a flush measures only the current cache.
"""

import argparse
import json
import os
from pathlib import Path
import re
import socket
from statistics import median
import struct
import subprocess
import tempfile
import time


HERE = Path(__file__).resolve().parent
NEON_RESULTS = {
    "neon-narrow": (1048576, 10995706271387654296),
    "neon-pixels": (524288, 102169751682030416),
    "neon-wide": (1572864, 11490767577682400775),
    "neon-table": (786432, 14799672272972340170),
    "neon-permute": (786432, 8112003964995071600),
    "neon-sum": (786432, 155253910540900),
}
EXPECTED_RESULTS = {
    **NEON_RESULTS,
    "cold": (8192, 17428480),
    "direct": (3145728, 8588886016),
    "mmu-widths": (2560, 0),
    "ras": (786432, 9043968),
    "tlb-user": (4096, 8448016),
    "sha256": (524288, 17229702917411913986),
    "ctz": (1048576, 1047962),
}


def expected_result(args):
    if args.case == "branch-remap":
        # Number of calls and sum over the two per-AP banks. Remapping
        # the return address adds two verified calls per round per AP.
        if args.stress_remap:
            return (1056768 if args.return_remap else 1048576), 132874240
        if args.direct_remap:
            return 1048576, 66813952
        return (66048 if args.return_remap else 65536), 4372480
    if args.case != "branch":
        return EXPECTED_RESULTS.get(args.case)
    # The odd stride visits every target once per pass. The mono control
    # instead dispatches to the function returning one on every call.
    targets = (args.branch_pages or 64) * 128
    calls = (args.branch_passes or 512) * targets
    return calls, calls if args.mono else calls * (targets - 1) // 2


def build(args, elf):
    linker = HERE / "guest.ld"
    flags = ["-DTCG_NO_PMU"] if args.no_pmu else []
    if args.jit:
        flags.append("-DTCG_QUERY_JIT")
    if args.stress_remap:
        flags.append("-DTCG_REMAP_STRESS")
    if args.case in NEON_RESULTS:
        # The MMU is off. Merged byte writes must not become unaligned stores.
        flags.append("-mstrict-align")
    if args.case == "pages":
        flags += [f"-DTCG_MIB={args.mib}"]
        if args.paged:
            flags.append("-DTCG_PAGED")
    if args.stores_only:
        flags.append("-DTCG_STORES_ONLY")
    if args.alternate:
        flags.append("-DTCG_ALTERNATE")
    if args.pair_race:
        flags.append("-DTCG_PAIR_RACE")
    if args.carry_tail:
        flags.append("-DTCG_CARRY_TAIL")
    if args.case == "tlb-conflict":
        flags.append(f"-DTCG_GAP_MIB={args.gap_mib}")
        if args.conflict_bursts:
            flags.append("-DTCG_CONFLICT_BURSTS")
        if args.conflict_policy != "grow":
            flags.append("-DTCG_VICTIM_GUARDS")
    if args.direct_remap:
        flags += ["-DTCG_DIRECT_REMAP"]
    if args.return_remap:
        flags += ["-DTCG_RETURN_REMAP"]
    if args.collide:
        flags += ["-DTCG_BRANCH_COLLIDE"]
    if args.case == "branch":
        if args.spread:
            flags += ["-DTCG_BRANCH_SPREAD"]
        if args.mono:
            flags += ["-DTCG_BRANCH_MONO"]
        if args.branch_passes:
            flags += [f"-DTCG_BRANCH_PASSES={args.branch_passes}"]
        if args.branch_pages:
            flags += [f"-DTCG_BRANCH_PAGES={args.branch_pages}"]
    if args.apple:
        flags += ["-DTCG_APPLE"]
        script = linker.read_text(encoding="utf-8")
        linker = elf.with_suffix(".ld")
        linker.write_text(script.replace("0x40080000", "0x70080000"), encoding="utf-8")
    subprocess.run([
        "clang", "--target=aarch64-none-elf", "-march=armv8.3-a", "-O2",
        "-ffreestanding", "-mgeneral-regs-only", "-nostdlib", "-fuse-ld=lld",
        "-Wall", "-Werror", *flags, "-Wl,-T," + str(linker),
        HERE / "guest.S", HERE / "tcg-measure.c", HERE / f"tcg-{args.case}.c",
        "-o", elf,
    ], check=True)


def query_jit(command, serial, env, timeout):
    """Wait for the guest checksum, then stop the CPUs and read the JIT counters."""
    serial.unlink(missing_ok=True)
    # Windows 的 stdio 管道会在批量写入 QMP 请求后挂起。先监听再启动，
    # 逐条确认 stop 和计数器结果后才退出，避免丢掉最后一轮统计。
    with socket.create_server(("127.0.0.1", 0), backlog=1) as listener:
        listener.settimeout(12)
        command += ["-serial", f"file:{serial}", "-qmp",
                    f"tcp:127.0.0.1:{listener.getsockname()[1]},server=off"]
        with subprocess.Popen(command, stdin=subprocess.DEVNULL, env=env) as proc:
            try:
                conn, _ = listener.accept()
                with conn, conn.makefile("rb") as stream:
                    conn.settimeout(10)
                    if "QMP" not in json.loads(stream.readline()):
                        raise RuntimeError("missing QMP greeting")
                    deadline = time.monotonic() + timeout
                    while True:
                        data = serial.read_text(encoding="ascii") if serial.exists() else ""
                        if re.search(r"^valid=[01]\n", data, re.M):
                            break
                        if proc.poll() is not None or time.monotonic() >= deadline:
                            raise RuntimeError(f"{command[0]}: exit={proc.poll()} guest output {data!r}")
                        time.sleep(0.01)
                    for op in ("qmp_capabilities", "stop", "x-query-jit", "quit"):
                        conn.sendall(json.dumps({"execute": op, "id": op}).encode() + b"\n")
                        if op == "quit":
                            # quit 允许先关闭连接，仍需验证子进程的退出码。
                            proc.wait(timeout=10)
                            break
                        while True:
                            reply = json.loads(stream.readline())
                            if "event" not in reply:
                                break
                        if reply.get("id") != op or "return" not in reply:
                            raise RuntimeError(f"{op} failed: {reply}")
                        if op == "x-query-jit":
                            stats = reply["return"]["human-readable-text"]
            finally:
                if proc.poll() is None:
                    proc.kill()
    if proc.returncode or not data.endswith("valid=1\n"):
        raise RuntimeError(f"{command[0]}: exit {proc.returncode}, guest output {data!r}")
    space = re.search(r"^gen code size\s+(\d+)/(\d+)$", stats, re.M)
    if not space:
        raise RuntimeError(stats)
    counters = {"bytes": int(space[1]), "capacity": int(space[2])}
    for name, label in (("blocks", "TB count"), ("flush", "TB flush count"),
                        ("invalid", "TB invalidate count")):
        match = re.search("^" + label + r"\s+(\d+)", stats, re.M)
        if not match:
            raise RuntimeError(stats)
        counters[name] = int(match[1])
    return data, counters


def measure(qemu, args, elf, before=False):
    cpus = args.before_cpus if before and args.before_cpus else args.cpus
    size = args.before_tb if before and args.before_tb else args.tb
    accel = "tcg,thread=multi" + (f",tb-size={size}" if size else "")
    if args.split_wx:
        accel += f",split-wx={args.split_wx}"
    command = [
        qemu, "-cpu", args.cpu, "-accel", accel,
        "-smp", f"{cpus},maxcpus={cpus+1}", "-m", "128M", "-nic", "none", "-display", "none",
        "-monitor", "none",
    ]
    if not args.jit:
        command += ["-serial", "stdio", "-semihosting-config", "enable=on,target=native"]
    if args.apple:
        # Reset starts in firmware at 0x100000. Load the ELF in AP RAM.
        bios = elf.with_suffix(".rom")
        bios.write_bytes(struct.pack("<IIQ", 0x58000050, 0xd61f0200, 0x70080000))
        machine = "vresearch101,gfx-device=none"
        if args.shadow:
            backend = "memory-backend-sinapis" if os.name == "nt" else "memory-backend-memfd"
            command += ["-object", backend + ",id=ram,size=128M,share=on"]
            machine += ",memory-backend=ram"
        command += ["-machine", machine, "-nodefaults",
                    "-bios", bios, "-device", f"loader,file={elf}"]
        for index in range(2):
            disk = elf.with_suffix(f".flash{index}")
            with disk.open("wb") as stream:
                stream.truncate(16 << 20)
            command += ["-drive", f"if=pflash,index={index},format=raw,file={disk}"]
    else:
        command += ["-machine", "virt,gic-version=3", "-kernel", elf]
    growth = args.case in ("tlb-grow", "tlb-conflict")
    env = None
    if args.shadow:
        env = dict(os.environ, SINAPIS_TCG_SHADOW="off" if before else "fastrw",
                   SINAPIS_TCG_SHADOW_LAYOUT="indexed", SINAPIS_TCG_SHADOW_BASE="auto",
                   SINAPIS_LARGE_PAGES="off", VPHONE_TARGET_PAGE_BITS="14")
    elif args.case == "tlb-conflict":
        grow = not before and args.conflict_policy != "reuse"
        reuse = not before and args.conflict_policy != "grow"
        env = dict(os.environ,
                   VPHONE_TLB_CONFLICT_GROW="1" if grow else "0",
                   VPHONE_TLB_VICTIM_REUSE="1" if reuse else "0",
                   VPHONE_TLB_LIVE_GROW="1", VPHONE_TLB_GROW_STATS="1",
                   VPHONE_TARGET_PAGE_BITS="14", SINAPIS_TCG_SHADOW="off")
    elif growth:
        env = dict(os.environ, VPHONE_TLB_LIVE_GROW="0" if before else "1",
                   VPHONE_TLB_GROW_STATS="1", VPHONE_TARGET_PAGE_BITS="14")
    elif args.case == "neon-narrow":
        env = dict(os.environ, SINAPIS_TCG_NEON="pixels" if before else "narrow",
                   VPHONE_TARGET_PAGE_BITS="14", SINAPIS_TCG_SHADOW="off")
    elif args.case == "neon-pixels":
        env = dict(os.environ, SINAPIS_TCG_NEON="1" if before else "pixels",
                   VPHONE_TARGET_PAGE_BITS="14", SINAPIS_TCG_SHADOW="off")
    elif args.case in NEON_RESULTS:
        control = "permute" if args.case == "neon-wide" else "0"
        env = dict(os.environ, SINAPIS_TCG_NEON=control if before else "1")
    elif args.case == "nzcv":
        env = dict(os.environ, SINAPIS_TCG_ADDSUB_CV="0" if before else "1")
    elif args.case == "carry":
        env = dict(os.environ, SINAPIS_TCG_ADCS_CV="0" if before else "1")
    elif args.check_victim:
        # Instrumented runs compare mechanism only. Timings use --collide alone.
        log = elf.with_suffix(".ibc")
        log.unlink(missing_ok=True)
        command += ["-d", "guest_errors", "-D", log]
        env = dict(os.environ, VPHONE_IBC="1", VPHONE_IBC_JCACHE="1",
                   VPHONE_IBC_STATS="10", VPHONE_IBC_VICTIM="0" if before else "1")
    # Full invalidations and large indirect calls can exceed 30s under nested emulation.
    timeout = 180 if args.case in ("cold", "flush", "branch", "branch-remap") else 30
    counters = {}
    if args.jit:
        env = dict(env or os.environ, VPHONE_TARGET_PAGE_BITS="14", VPHONE_XPAGE_LINKS="1",
                   VPHONE_RAS="1", VPHONE_IBC="1", SINAPIS_TCG_SHADOW="off")
        serial, counters = query_jit(command, elf.with_suffix(".serial"), env, timeout)
        if not 0 < counters["bytes"] <= counters["capacity"] or (
                size and counters["capacity"] > size << 20):
            raise RuntimeError(f"{qemu}: unexpected cache usage at {size} MiB: {counters}")
        if args.case == "branch-remap" and not counters["invalid"]:
            raise RuntimeError(f"{qemu}: no TB invalidated: {counters}")
        if not before and ((args.jit == "fit" and counters["flush"]) or
                           (args.jit == "flush" and counters["flush"] < 2)):
            raise RuntimeError(f"{qemu}: expected {args.jit} at {size} MiB: {counters}")
    else:
        out = subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                             text=True, timeout=timeout,
                             env=env, stderr=subprocess.PIPE if growth else None)
        if out.returncode:
            raise RuntimeError(f"{qemu}: exit {out.returncode}: {out.stdout} {out.stderr or ''}")
        serial = out.stdout
    if growth:
        transitions = [line for line in out.stderr.splitlines() if "TLB live grow" in line]
        expected = [] if before else ["1024->2048", "2048->4096", "4096->8192"]
        if args.case == "tlb-conflict":
            target = {16: 2048, 32: 4096, 48: 2048, 64: 8192}.get(args.gap_mib)
            expected = ([f"1024->{target}"] if grow and target and
                        not args.conflict_bursts else [])
            reused = "TLB victim reuse cpu=0 " in out.stderr
            if reused != (reuse and args.gap_mib >= 16):
                raise RuntimeError(("unexpected victim reuse", out.stderr))
        if len(transitions) != len(expected) or any(
                f"entries={step} " not in line for step, line in zip(expected, transitions)):
            raise RuntimeError(("unexpected TLB growth", expected, out.stderr))
        if transitions:
            print(*transitions, sep="\n")
    data = dict(line.split("=", 1) for line in serial.splitlines())
    result = {k: int(data[k]) for k in ("ops", "checksum", "hz", "ticks", "cycles")}
    result.update(counters)
    if args.check_victim:
        lines = [s for s in log.read_text().splitlines() if "ibcstat cpu=0 " in s]
        if not lines:
            raise RuntimeError("no instrumented indirect branches")
        stats = dict(re.findall(r"(\w+)=(\d+)", lines[-1]))
        result["hits"] = int(stats["hit"])
        result["probes"] = sum(int(stats[k]) for k in ("hit", "empty", "tlb", "host", "keys"))
    return result


def compare(args, elf):
    samples = [[], []]
    reference = None
    signature = expected_result(args)
    for pair in range(args.pairs):
        for i in (pair % 2, 1 - pair % 2):
            data = measure((args.before, args.after)[i], args, elf, before=i == 0)
            expected = args.before_cpus if i == 0 and args.before_cpus else args.cpus
            if args.case == "smp" and data["checksum"] >> 48 != expected:
                raise RuntimeError(f"not all {expected} APs completed: {data}")
            if args.case == "smp":
                data["checksum"] &= (1 << 48) - 1
            identity = (data["ops"], data["checksum"], data["hz"])
            if signature is not None and identity[:2] != signature:
                raise RuntimeError(f"unexpected {args.case} workload result: {identity}, expected {signature}")
            if reference is None:
                reference = identity
            if reference != identity:
                raise RuntimeError(f"mismatch: {reference} vs {identity}")
            samples[i].append(data)
    print(args.case, args.cpu, "ops, checksum, Hz:", reference)
    if args.check_victim:
        for old, new in zip(*samples):
            print("IBC hits off", old["hits"], "/", old["probes"],
                  "on", new["hits"], "/", new["probes"])
            if (new["hits"] * old["probes"] <= old["hits"] * new["probes"] or
                    2 * new["hits"] <= new["probes"]):
                raise RuntimeError(("missing victim hits", old, new))
        return
    times = []
    for label, group in zip(("before", "after"), samples):
        ms = [d["ticks"] * 1000 / d["hz"] for d in group]
        cycles = median(d["cycles"] / d["ops"] for d in group)
        print(label, [round(x, 3) for x in ms], f"median={median(ms):.3f} ms",
              "" if args.no_pmu else f"PMU cycles/op={cycles:.3f}")
        if args.jit:
            fields = ("bytes", "capacity", "blocks", "flush", "invalid")
            print(label, "JIT medians", {k: median(d[k] for d in group) for k in fields})
        times.append(median(ms))
    print(f"time reduction: {100 * (1 - times[1] / times[0]):.2f}%")


def main():
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("case", choices=[
        "pac", "switches", "impdef", "eret", "sprr", "branch", "pages",
        "smp", "genter", "asid", "flush", "zva", "lse", "lse-pair", "lse-narrow", "lse-bits",
        "lse-minmax", "contention", "fastmem", "broadcast", "tlb-grow", "tlb-sparse",
        "branch-remap", "nzcv", "carry", "tlb-conflict",
        *EXPECTED_RESULTS,
    ])
    parser.add_argument("--mib", type=int, choices=[16, 64], default=16)
    parser.add_argument("--paged", action="store_true",
                        help="use EL1 translation and 16 KiB leaves for pages --apple")
    parser.add_argument("--shadow", action="store_true",
                        help="request auto indexed Fastmem off/on with shared RAM")
    fastmem = parser.add_mutually_exclusive_group()
    fastmem.add_argument("--stores-only", action="store_true",
                         help="time 4,194,304 stores and verify the backing RAM after timing")
    fastmem.add_argument("--alternate", action="store_true",
                         help="alternate alias and identity-mapped read/write pairs")
    parser.add_argument("--carry-tail", action="store_true",
                        help="time 2,097,152 ADC/SBC consumers of adjacent ADDS/SUBS")
    parser.add_argument("--pair-race", action="store_true",
                        help="race two CPUs using CASPAL on a dedicated 16 KiB page")
    parser.add_argument("--gap-mib", type=int, choices=(8, 16, 32, 48, 64, 128),
                        help="virtual page separation for tlb-conflict (default 16)")
    parser.add_argument("--conflict-bursts", action="store_true",
                        help="flush before conflicts can accumulate across intervals")
    parser.add_argument("--conflict-policy", choices=("grow", "reuse", "both"),
                        help="tlb-conflict policy compared with both optimizations off (default grow)")
    remap = parser.add_mutually_exclusive_group()
    remap.add_argument("--direct-remap", action="store_true",
                       help="route branch-remap through shared cross-page direct branches")
    remap.add_argument("--return-remap", action="store_true",
                       help="replace the calling page while a return prediction is live")
    layout = parser.add_mutually_exclusive_group()
    layout.add_argument("--spread", action="store_true",
                        help="spread branch destinations over each 16 KiB code page")
    layout.add_argument("--mono", action="store_true",
                        help="repeat one indirect target at the same call site")
    layout.add_argument("--collide", action="store_true",
                        help="pair indirect targets in each jump-cache slot")
    parser.add_argument("--check-victim", action="store_true",
                        help="compare IBC hit counts with victim prediction off and on")
    parser.add_argument("--branch-passes", type=int, choices=(16, 64, 128, 512),
                        help="sweeps of all branch targets (default 512)")
    parser.add_argument("--branch-pages", type=int, choices=(1, 4, 16, 64),
                        help="code pages with 128 targets each (default 64)")
    parser.add_argument("before")
    parser.add_argument("after")
    parser.add_argument("--cpu")
    parser.add_argument("--apple", action="store_true")
    parser.add_argument("--elf", type=Path,
                        help="run a prebuilt workload with a known signature for this board and PMU")
    parser.add_argument("--no-pmu", action="store_true")
    parser.add_argument("--cpus", type=int, default=1)
    parser.add_argument("--before-cpus", type=int)
    parser.add_argument("--tb", type=int)
    parser.add_argument("--before-tb", type=int)
    parser.add_argument("--split-wx", choices=("on", "off"),
                        help="set TCG split-wx for both engines")
    parser.add_argument("--jit", choices=("report", "fit", "flush"),
                        help="query JIT stats for cold, branch-remap or NEON, optionally require "
                             "zero (fit) or at least two (flush) cache flushes after the change")
    parser.add_argument("--stress-remap", action="store_true",
                        help="run 2048 remap/SMC rounds, exercising CBZ and BL with --direct-remap")
    parser.add_argument("--pairs", type=int, default=5)
    args = parser.parse_args()
    if args.paged and (args.case != "pages" or not args.apple):
        parser.error("--paged requires pages --apple")
    if (args.stores_only or args.alternate) and args.case != "fastmem":
        parser.error("--stores-only and --alternate require fastmem")
    if args.carry_tail and args.case != "carry":
        parser.error("--carry-tail requires carry")
    if args.pair_race and args.case != "contention":
        parser.error("--pair-race requires contention")
    if (args.gap_mib or args.conflict_bursts or args.conflict_policy) and args.case != "tlb-conflict":
        parser.error("conflict options require tlb-conflict")
    args.gap_mib = args.gap_mib or 16
    args.conflict_policy = args.conflict_policy or "grow"
    if args.shadow and (args.case not in ("fastmem", "pages") or not args.apple):
        parser.error("--shadow requires --apple with fastmem or pages")
    if args.jit and (not args.apple or args.case not in ("cold", "branch-remap", *NEON_RESULTS)):
        parser.error("--jit requires --apple with cold, branch-remap or NEON")
    if (args.direct_remap or args.return_remap or args.stress_remap) and args.case != "branch-remap":
        parser.error("remapping options require branch-remap")
    if args.spread and (args.case != "branch" or not args.apple):
        parser.error("--spread requires branch --apple")
    if args.collide and (args.case not in ("branch", "branch-remap") or not args.apple):
        parser.error("--collide requires --apple with branch or branch-remap")
    if args.check_victim and (not args.collide or args.case != "branch"):
        parser.error("--check-victim requires branch --collide")
    if (args.branch_passes or args.branch_pages or args.mono) and args.case != "branch":
        parser.error("--branch-passes, --branch-pages and --mono require branch")
    if args.collide and args.case == "branch":
        # The control deliberately takes a slow lookup on nearly every call.
        args.branch_pages = args.branch_pages or 4
        args.branch_passes = args.branch_passes or 128
    if args.case in ("tlb-grow", "tlb-sparse", "tlb-conflict", "tlb-user", "neon-pixels") and not args.apple:
        parser.error(f"{args.case} needs --apple")
    if args.case == "contention" and min(args.before_cpus or args.cpus, args.cpus) < 2:
        parser.error("contention needs --cpus 2 or more")
    if args.case in ("broadcast", "branch-remap") and (
            not args.apple or min(args.before_cpus or args.cpus, args.cpus) < 2):
        parser.error(f"{args.case} needs --apple --cpus 2 or more")
    if not args.cpu:
        args.cpu = "apple-gxf" if args.apple else "max"
        if args.case == "pac":
            args.cpu += ",pauth-noop=off,pauth-qarma5=on"
    if args.pairs < 1:
        parser.error("--pairs must be positive")
    if args.elf and expected_result(args) is None:
        parser.error("--elf requires a workload with a known signature")
    with tempfile.TemporaryDirectory() as directory:
        elf = Path(directory) / "guest.elf"
        if args.elf:
            elf.write_bytes(args.elf.read_bytes())
        else:
            build(args, elf)
        compare(args, elf)


if __name__ == "__main__":
    main()
