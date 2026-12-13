#!/usr/bin/env python3
"""Compare the unmodified x64 engine with a -DSINAPIS_TCG_SHADOW build."""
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


def build(cc, directory, rw=False, group64=False, indexed=False, fault=False):
    linker = directory / "guest.ld"
    script = (HERE / "guest.ld").read_text(encoding="utf-8")
    linker.write_text(script.replace("0x40080000", "0x70080000"), encoding="utf-8")
    defines = ["-DTEST_RW"] if rw else []
    if fault:
        defines.append("-DTEST_FAULT")
    if group64:
        defines.append("-DTEST_GROUP64")
    if indexed:
        defines.append("-DTEST_INDEXED")
    # Windows 构建环境自带 Clang 和 LLD，裸机固件不能使用宿主的 PE 链接选项。
    target = (["--target=aarch64-none-elf", "-march=armv8.3-a", "-fuse-ld=lld"]
              if Path(cc).stem.lower() == "clang" else ["-no-pie"])
    subprocess.run([cc, *target, *defines, "-O2", "-ffreestanding", "-nostdlib", "-fno-pie",
                    "-mgeneral-regs-only", "-Wl,--build-id=none", "-Wl,-T," + str(linker),
                    "-Wall", "-Werror", HERE / "guest.S", HERE / "tcg-shadow-guest.c",
                    "-o", directory / "guest.elf"], check=True)


def run_guest(cmd, directory, env):
    serial = directory / "serial"
    serial.unlink(missing_ok=True)
    # Windows 的 stdio 管道会截断连续 QMP 请求。先监听再启动，避免端口被并发测试抢占。
    with socket.create_server(("127.0.0.1", 0), backlog=1) as listener, tempfile.TemporaryFile() as log:
        listener.settimeout(12)
        cmd += ["-qmp", f"tcp:127.0.0.1:{listener.getsockname()[1]},server=off"]
        with subprocess.Popen(cmd, cwd=directory, env=env, stdout=subprocess.DEVNULL, stderr=log) as proc:
            try:
                connection, _ = listener.accept()
                with connection, connection.makefile("rb") as channel:
                    connection.settimeout(5)
                    if "QMP" not in json.loads(channel.readline()):
                        raise RuntimeError("Missing QMP greeting")
                    deadline = time.monotonic() + 12
                    while not (serial.exists() and re.search(rb"valid=[01]\n", serial.read_bytes())):
                        if proc.poll() is not None or time.monotonic() >= deadline:
                            raise RuntimeError("Guest did not report validity")
                        time.sleep(0.01)
                    # stop 的回调会输出计数并撤销映射，须等到对应应答后才能退出。
                    for op in ("qmp_capabilities", "stop", "quit"):
                        request = json.dumps({"execute": op, "id": op}).encode("utf-8")
                        connection.sendall(request + b"\n")
                        while True:
                            # QEMU can close the transport before flushing the
                            # quit reply. Still require stop and exit status 0.
                            try:
                                line = channel.readline()
                            except ConnectionResetError:
                                if op != "quit":
                                    raise
                                line = b""
                            if not line and op == "quit":
                                break
                            reply = json.loads(line)
                            if "event" not in reply:
                                break
                        if line and (reply.get("id") != op or "return" not in reply or "error" in reply):
                            raise RuntimeError(f"QMP {op} failed: {reply}")
                if proc.wait(timeout=5):
                    raise RuntimeError(f"QEMU exited with {proc.returncode}")
            except Exception as exc:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()
                log.seek(0)
                raise RuntimeError(f"{exc}\n{log.read().decode('utf-8', errors='replace')}") from exc
        log.seek(0)
        return log.read().decode("utf-8", errors="replace")


def measure(qemu, mode, directory, aps, automatic, rw, adaptive, group64=False,
            probe_layout=False, indexed=False, large_pages=False, fault=False):
    layout = "group64" if group64 else "adaptive" if adaptive else "alias"
    if fault:
        layout = fault
    if indexed:
        layout = "indexed"
    if probe_layout and not adaptive:
        layout = "auto"
    # Separate the section slot from the VA index, including on a host
    # where groups must start on 64 KiB boundaries.
    fixed = "0x5fffc000" if indexed else "0x5fff0000" if rw and not fault else "0x60000000"
    env = dict(os.environ, SINAPIS_TCG_SHADOW=mode,
               SINAPIS_TCG_SHADOW_BASE="auto" if automatic else fixed,
               SINAPIS_TCG_SHADOW_LAYOUT=layout,
               SINAPIS_LARGE_PAGES="1" if large_pages else "off",
               VPHONE_TARGET_PAGE_BITS="14")
    backend = "memory-backend-sinapis" if os.name == "nt" else "memory-backend-memfd"
    cmd = [qemu, "-cpu", "apple-gxf", "-accel", "tcg,thread=multi",
           "-smp", f"{aps},maxcpus={aps + 1}",
           "-object", backend + ",size=128M,id=ram,share=on", "-m", "128M",
           "-machine", "vresearch101,gfx-device=none,memory-backend=ram",
           "-nic", "none", "-nodefaults", "-display", "none", "-monitor", "none",
           "-serial", "file:serial", "-bios", "boot.rom",
           "-device", "loader,file=guest.elf"]
    for index in range(2):
        cmd.extend(["-drive", f"if=pflash,index={index},format=raw,file=flash{index}"])
    log = run_guest(cmd, directory, env)
    if large_pages and mode.startswith("fast"):
        sizes = re.findall(r"shadow: indexed_large_kib=(\d+)", log)
        if len(sizes) != 1 or int(sizes[0]) <= 64:
            raise RuntimeError(("indexed Fastmem did not receive large pages", log))
        print(mode, "indexed RAM page size", sizes[0], "KiB", flush=True)
    grouped_views = group64
    if probe_layout and indexed and not large_pages and mode.startswith("fast"):
        sizes = re.findall(r"shadow: auto_indexed view_kib=(\d+)", log)
        if sizes not in (["0"], ["64"]):
            raise RuntimeError(("expected automatic indexed RAM grants", sizes, log))
        print(mode, "auto indexed, compatible view size", sizes[0], "KiB", flush=True)
    elif (probe_layout or adaptive) and not large_pages and mode.startswith("fast"):
        selected = re.findall(r"shadow: view_kib=(\d+)", log)
        sizes = ("16", "64") if adaptive else ("16",)
        if len(selected) != 1 or selected[0] not in sizes:
            raise RuntimeError(("unexpected automatic view size", selected,
                                "use --probe-layout --indexed for 64 KiB hosts", log))
        grouped_views = selected[0] == "64"
    values = dict(line.split("=", 1) for line in (directory / "serial").read_text(encoding="utf-8").splitlines())
    if (values.get("valid") != "1" or values.get("checksum") != "2148532224" or
            int(values.get("aps", 1)) != aps):
        raise RuntimeError((mode, values, log))
    rows = [{k: int(v) for k, v in re.findall(r"(\w+)=(\d+)", line)}
            for line in log.splitlines() if "shadow: ap=" in line]
    if mode not in ("before", "off") and sorted(r["ap"] for r in rows) != list(range(aps)):
        raise RuntimeError(("missing or unexpected AP", mode, log))
    times = {key: int(values[key]) * 1000 / int(values["hz"])
             for key in ("cold", "remap", "hot")}
    if fault:
        if values.get("read_abort") != "1":
            raise RuntimeError(("missing precise read abort", mode, values))
        times["chain"] = int(values["chain"]) * 1000 / int(values["hz"])
        if mode in ("before", "off"):
            if rows:
                raise RuntimeError(("unexpected fault handler", mode, log))
        else:
            sizes = re.findall(r"shadow: view_kib=(\d+)", log)
            if sizes != ["64"] and (fault == "fault64" or sizes != ["16"]):
                raise RuntimeError(("missing hardware window", mode, log))
            grouped_views = sizes == ["64"]
            for row in rows:
                if row["failed"] or not row["mapped"] or not row["faults"]:
                    raise RuntimeError(("missing JIT fault recovery", mode, log))
                # AP0 runs both the scan and the dependent chain. If a
                # partial invalidation leaves the window closed, the chain
                # alone loses 2,097,152 direct reads despite a correct sum.
                minimum = 1_000_000 if row["ap"] else 4_000_000
                if mode.endswith("verify") and not (
                        minimum < row["hits"] - row["faults"] < row["checks"]):
                    raise RuntimeError(("missing direct reads", mode, log))
        if not rw:
            return times, rows
    # Older prebuilt guests exercise the four scalar widths only.
    pair_stores = 4096 if "pair_stores" in values else 0
    if pair_stores and values["pair_stores"] != str(pair_stores):
        raise RuntimeError(("unexpected STP loop count", values))
    cold_stores = int(values.get("cold_stores", 0))
    if "cold_stores" in values and cold_stores != 4096:
        raise RuntimeError(("unexpected store-first count", values))
    changes = int(values.get("view_changes", 0))
    if "view_changes" in values and (changes != 4 or indexed):
        raise RuntimeError(("unexpected view permission workload", values))
    for row in rows:
        if changes and not row["ap"] and mode.startswith("fastrw"):
            minimum = changes * (1 if grouped_views else 4)
            if row.get("reprotected", 0) < minimum:
                raise RuntimeError(("missing in-place protection changes", minimum, log))
        elif (indexed or not mode.startswith("fastrw")) and row.get("reprotected"):
            raise RuntimeError(("unexpected view protection changes", mode, log))
        if "deferred" in row:
            minimum = 15 * row["enables"]
            if (not minimum <= row["deferred"] <= row["bypass"] or
                    (row["deferred"] and not (automatic and mode.startswith("fast")))):
                raise RuntimeError(("unexpected cold grants", mode, log))
        mapped_stores = row.get("stores", 0)
        if mapped_stores and (indexed or not mode.startswith("fastrw")):
            raise RuntimeError(("unexpected section store fill", mode, log))
        if (cold_stores and not indexed and not row["ap"] and
                mode.startswith("fastrw") and not mapped_stores):
            raise RuntimeError(("no section store fills", mode, log))
    after_scatter = values.get("after_scatter") == "1"
    if group64:
        if values.get("group64") != "1" or values.get("stores") != "1":
            raise RuntimeError(("missing grouped test load", mode, values))
        if mode in ("before", "off") and rows:
            raise RuntimeError(("unexpected shadow activity", mode, log))
        for row in rows:
            primary = row["ap"] == 0
            low, high = (210, 270) if primary else (100, 128)
            if (row["failed"] or row["faults"] or row["direct"] or
                    row["reads"] + row.get("stores", 0) + row["bypass"] != row["candidates"] or
                    row["bypass"] < 320 or not low <= row["mapped"] <= high):
                raise RuntimeError(("unexpected grouped views", mode, log))
            if mode.endswith("verify") and not 1_000_000 < row["hits"] < row["checks"]:
                raise RuntimeError(("missing grouped reads", mode, log))
            # Aligned stores and a second loop on a different group.
            # One store after sibling restoration, one per RW transition.
            expected = (5 * 4096 + pair_stores + 1 + cold_stores + changes // 2
                        if primary and mode == "fastrwverify" else 0)
            if row["st_hits"] != expected:
                raise RuntimeError(("incorrect grouped write grants", expected, log))
        return times, rows
    if adaptive and mode.startswith("fast"):
        for row in rows:
            primary = row["ap"] == 0
            if (row["failed"] or row["faults"] or row["direct"] < (1300 if primary else 300)
                    or row["direct"] + row["bypass"] + row["reads"] +
                    row.get("stores", 0) != row["candidates"]):
                raise RuntimeError(("missing linear translations", mode, log))
            if rw and primary:
                if grouped_views and not after_scatter:
                    raise RuntimeError("rebuild the --rw ELF to test a group after scatter")
                groups = 2 if cold_stores and mode.startswith("fastrw") else 1
                low, high = (groups, groups) if grouped_views else (100, 138)
                if row["sparse"] != 1 or not low <= row["mapped"] <= high:
                    raise RuntimeError(("no transition to private mappings", mode, log))
            elif row["mapped"] or row["sparse"]:
                raise RuntimeError(("unexpected private mappings", mode, log))
            if mode.endswith("verify"):
                minimum = 2_000_000 if primary else 1_400_000
                if not minimum <= row["hits"] < row["checks"]:
                    raise RuntimeError(("missing adaptive hits", mode, log))
        if not rw:
            return times, rows
    if indexed:
        if values.get("indexed_stores") != "128":
            raise RuntimeError(("missing indexed scatter workload", mode, values))
        if "cold_aliases" in values and values["cold_aliases"] != "2048":
            raise RuntimeError(("unexpected locality workload", values))
        if "cold_remaps" in values and values["cold_remaps"] != "2":
            raise RuntimeError(("unexpected cold remaps", values))
        if "tag_downgrades" in values and values["tag_downgrades"] != "16":
            raise RuntimeError(("unexpected write tag downgrades", values))
        if "code_aliases" in values and values["code_aliases"] != "2":
            raise RuntimeError(("unexpected code aliases", values))
        for row in rows:
            if "seeded" in row:
                if automatic and not row["enables"] <= row["seeded"] <= 31 * row["enables"]:
                    raise RuntimeError(("unexpected warmup grants", mode, log))
                if not automatic and row["seeded"]:
                    raise RuntimeError(("fixed window used warmup grants", mode, log))
            if automatic and "cold_aliases" in values:
                transitions = (row.get("enables"), row.get("disables"), row.get("active"))
                expected = (1, 0, 1) if row["ap"] else (2, 1, 1)
                if transitions != expected:
                    raise RuntimeError(("unexpected Fastmem switches", expected, mode, log))
            if (automatic and (row["base"] != 0x60000000 or
                               row["selections"] != (1 if row["ap"] else 3))):
                raise RuntimeError(("unexpected indexed window changes", mode, log))
            if (row["mapped"] or row["reads"] or row["replaced"] or row["sparse"] or
                    row["direct"] < (1500 if not row["ap"] else 300) or
                    row["direct"] + row["bypass"] != row["candidates"]):
                raise RuntimeError(("unexpected indexed RAM grants", mode, log))
            if mode.endswith("verify") and not 1_000_000 < row["hits"] < row["checks"]:
                raise RuntimeError(("missing indexed hits", mode, log))
    if rw:
        if values.get("stores") != "1":
            raise RuntimeError(("missing --rw test load", mode, values))
        for row in rows:
            if (row["failed"] or (not fault and row["faults"]) or
                    (not adaptive and not indexed and not fault and row["mapped"] < 480)):
                raise RuntimeError(("unexpected mapping failure", mode, log))
            if mode == "fastrwverify" and not row["ap"]:
                # Aligned widths, then two writes after BBM. Neither
                # the split store nor the write to translated code may hit.
                expected = 4 * 4096 + pair_stores + 2 + cold_stores + changes // 2
                if after_scatter or "group64" in values:
                    expected += 4096 + 1 + (0 if grouped_views else 512)
                if fault and grouped_views:
                    # The relocated leaf is no longer 64 KiB aligned.
                    # Both stores before code protection stay on SoftMMU.
                    expected -= 2
                if indexed:
                    expected += 128
                    # Protecting code retires both aliases but leaves
                    # the unrelated data page's store on the fast path.
                    if "code_aliases" in values:
                        expected += 1
                if not expected == row["st_hits"] < row["st_checks"]:
                    raise RuntimeError(("incorrect inline stores", expected, mode, log))
            elif row["st_hits"]:
                raise RuntimeError(("unexpected inline stores", mode, log))
        return times, rows
    if automatic and mode not in ("before", "off"):
        for row in rows:
            primary = row["ap"] == 0
            # AP0 fills A, B, A, then remaps A. Allow a half-window of
            # sampling per move. Other APs see only the initial warmup.
            minimum = 3 * 512 if primary else 512 - 32
            if (row["base"] != 0x60000000 or row["selections"] != (3 if primary else 1)
                    or not minimum <= row["candidates"] < row["samples"]
                    or row["failed"] or row["faults"]):
                raise RuntimeError(("unexpected automatic selection", mode, log))
            if mode == "observe":
                if row["mapped"] or row["reads"] or row["replaced"]:
                    raise RuntimeError(("unexpected observe mapping", mode, log))
            elif (row["reads"] + row.get("deferred", 0) != row["candidates"] or
                  row["mapped"] < minimum or
                  row["replaced"] != max(0, row["mapped"] - 512) or
                  (not primary and row["replaced"])):
                raise RuntimeError(("missing replacement", mode, log))
            if mode == "fastverify" and not 1_000_000 < row["hits"] < row["checks"]:
                raise RuntimeError(("missing automatic inline hits", mode, log))
        return times, rows
    stats = next((r for r in rows if not r["ap"]), {})
    for row in rows:
        if row["ap"] and (row["mapped"] != (0 if mode == "observe" else 512) or
                          row["failed"] or row["faults"] or row["replaced"] or
                          (mode == "fastverify" and not 1_000_000 < row["hits"] < row["checks"])):
            raise RuntimeError(("unexpected secondary statistics", mode, log))
    if mode in ("read", "verify", "fastread", "fastverify"):
        if (stats.get("mapped") != 1024 or stats.get("replaced") != 512 or
                stats.get("faults") != (512 if mode == "verify" else 0) or
                stats.get("failed") != 0 or stats.get("reads", 0) < 512 or
                stats["reads"] + stats["faults"] != stats["candidates"]):
            raise RuntimeError((mode, stats, log))
        # The first scans and full TLBI require misses. A single last-page
        # entry would pass a nonzero-hit check but miss nearly every hot read.
        if mode == "fastverify" and not (1_000_000 < stats.get("hits", 0) < stats.get("checks", 0)):
            raise RuntimeError(("missing inline hits or misses", mode, stats, log))
        if mode == "fastverify" and stats["candidates"] < 3 * 512:
            raise RuntimeError(("missing refill after TLBI", mode, stats, log))
        narrow = int(values.get("narrow", 0))
        if mode == "fastverify" and narrow and stats["hits"] < 2**21 + narrow - 3:
            raise RuntimeError(("missing narrow inline reads", mode, stats, log))
    elif mode == "observe":
        if stats.get("candidates", 0) < 1024 or stats.get("mapped") != 0:
            raise RuntimeError((mode, stats, log))
    elif "candidates" in stats:
        raise RuntimeError(("unexpected shadow activity", mode, stats))
    return times, rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("before", type=Path)
    parser.add_argument("after", type=Path)
    source = parser.add_mutually_exclusive_group()
    source.add_argument("--cc", default="clang" if os.name == "nt" else "aarch64-linux-gnu-gcc")
    source.add_argument("--elf", type=Path)
    parser.add_argument("--pairs", type=int, default=5)
    parser.add_argument("--smp", type=int, choices=range(1, 9), default=1)
    parser.add_argument("--auto", action="store_true", help="exercise per-AP window selection")
    layout = parser.add_mutually_exclusive_group()
    layout.add_argument("--fault", action="store_const", const="fault",
                        help="test scalar JIT reads and precise host fault recovery")
    layout.add_argument("--fault64", dest="fault", action="store_const", const="fault64",
                        help="require 64 KiB hardware windows for fault recovery")
    layout.add_argument("--adaptive", action="store_true", help="reuse linear RAM mappings")
    layout.add_argument("--indexed", action="store_true",
                        help="reuse scattered RAM pages individually (implies --rw)")
    parser.add_argument("--large-pages", action="store_true",
                        help="require a Windows large-page section for --indexed")
    layout.add_argument("--group64", action="store_true",
                        help="test aligned 64 KiB views and group revocation (implies --rw)")
    parser.add_argument("--alias-control", action="store_true",
                        help="also compare 16 KiB views on a host supporting both sizes")
    parser.add_argument("--probe-layout", action="store_true",
                        help="probe views, expect single-page grants with --indexed "
                             "or allow either view size with --adaptive")
    parser.add_argument("--rw", action="store_true", help="test writes, permissions and code invalidation")
    args = parser.parse_args()
    if args.fault and args.probe_layout:
        parser.error("fault recovery already probes hardware views")
    if args.alias_control and not args.group64:
        parser.error("--alias-control requires --group64")
    if args.probe_layout and args.alias_control:
        parser.error("--probe-layout cannot force an alias control")
    if args.group64 and args.probe_layout:
        parser.error("use --probe-layout --indexed for automatic selection "
                     "or --group64 alone to force 64 KiB views")
    if args.large_pages and (not args.indexed or os.name != "nt"):
        parser.error("--large-pages requires --indexed on Windows")
    args.rw = args.rw or args.group64 or args.indexed
    if args.pairs < 1:
        parser.error("--pairs must be positive")
    with tempfile.TemporaryDirectory() as tmp:
        d = Path(tmp)
        if args.elf:
            (d / "guest.elf").write_bytes(args.elf.read_bytes())
        else:
            build(args.cc, d, args.rw, args.group64, args.indexed, args.fault)
        (d / "boot.rom").write_bytes(struct.pack("<IIQ", 0x58000050, 0xd61f0200, 0x70080000))
        for index in range(2):
            with (d / f"flash{index}").open("wb") as disk:
                disk.truncate(16 << 20)
        modes = ["before", "off", "observe", "read", "verify", "fastread", "fastverify"]
        if args.smp > 1 or args.auto:
            modes.remove("verify")
        if args.rw:
            modes = ["before", "off", "fastverify", "fastrw", "fastrwverify"]
        elif args.probe_layout or args.fault:
            modes = ["before", "off", "fastread", "fastverify"]
        if (args.adaptive and not args.probe_layout) or args.alias_control:
            case = "fastrw" if args.rw else "fastread"
            modes.insert(modes.index(case), case + "-alias")
        results = {mode: [] for mode in modes}
        for i in range(args.pairs):
            for mode in (modes if i % 2 == 0 else reversed(modes)):
                qemu = args.before if mode == "before" else args.after
                times, stats = measure(qemu.resolve(), mode.removesuffix("-alias"), d,
                                       args.smp, args.auto, args.rw,
                                       args.adaptive and not mode.endswith("-alias"),
                                       args.group64 and not mode.endswith("-alias"),
                                       args.probe_layout, args.indexed, args.large_pages, args.fault)
                results[mode].append(times)
                print(mode, times, stats, flush=True)
        for mode, samples in results.items():
            print(mode, "median ms", {k: round(median(s[k] for s in samples), 4)
                                      for k in samples[0]})


if __name__ == "__main__":
    main()
