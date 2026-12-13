#!/usr/bin/env python3
"""Sample a Linux QEMU process once per second using only procfs counters.

  python3 host-observe.py --pid 1234 --out /tmp/host.jsonl --seconds 900
  python3 host-observe.py --summary /tmp/host.jsonl

For QEMU without debug thread names, pass --vcpu-tids 1235,1236 using
host thread IDs from query-cpus-fast. Unrecognized threads count as other.
Each row ends at unix_ms, with elapsed time measured by the monotonic clock.
CPU and runnable queue time sum across threads. 100% CPU means one core.
Only threads seen at both endpoints contribute. If schedstat is missing,
CPU falls back to utime + stime and the group's wait time is null.
"""

import argparse
import json
import os
from pathlib import Path
import re
import sys
import time


GROUPS = ("vcpu", "renderer", "other")
GONE = (FileNotFoundError, ProcessLookupError)


def role(name):
    if re.fullmatch(r"(CPU \d+|ALL CPUs)/(TCG|KVM|HVF)", name):
        return "vcpu"
    if name.lower().startswith(("llvmpipe", "lavapipe", "reims-", "apple-gfx",
                                "vulkan", "renderer", "mesa:")):
        return "renderer"
    return "other"


def stat(path):
    # comm may contain spaces or parentheses. The first field after ')' is state.
    line = (path / "stat").read_bytes()
    head, _, tail = line.rpartition(b")")
    fields = tail.split()
    if len(fields) < 20 or fields[0] in (b"Z", b"X"):
        raise ProcessLookupError("task exited")
    name = head.partition(b"(")[2].decode("ascii", errors="replace")
    return int(fields[19]), role(name), int(fields[11]) + int(fields[12])


def sched(path):
    try:
        values = (path / "schedstat").read_bytes().split()
    except (FileNotFoundError, ProcessLookupError, PermissionError):
        return None
    if len(values) >= 3 and int(values[2]) > 0:
        return int(values[0]), int(values[1])
    return None


def memory(path, *keys):
    values = {}
    for line in path.read_bytes().splitlines():
        name, _, data = line.partition(b":")
        if name in keys:
            values[name] = int(data.split()[0])
    return [values.get(key) for key in keys]


def snapshot(root, pid, start):
    process = root / str(pid)
    if stat(process)[0] != start:
        raise ProcessLookupError("PID reused")
    rss, swap = memory(process / "status", b"VmRSS", b"VmSwap")
    available, = memory(root / "meminfo", b"MemAvailable")
    with (root / "stat").open("rb") as cpu:
        # guest and guest_nice are already included in user and nice.
        ticks = list(map(int, cpu.readline().split()[1:9]))
    threads = {}
    for task in (process / "task").iterdir():
        try:
            born, group, runtime = stat(task)
            threads[(int(task.name), born)] = (group, runtime, sched(task))
        except GONE:
            continue
    if stat(process)[0] != start:
        raise ProcessLookupError("PID reused")
    return dict(unix_ms=time.time_ns() // 1_000_000, monotonic_ns=time.monotonic_ns(),
                rss_kib=rss, swap_kib=swap, mem_available_kib=available,
                total=sum(ticks), steal=ticks[7], tasks=threads)


def interval(old, new, hz, pinned=frozenset()):
    row = {key: value for key, value in new.items() if key not in ("total", "steal", "tasks")}
    row["interval_ms"] = round((new["monotonic_ns"] - old["monotonic_ns"]) / 1e6, 3)
    total, stolen = new["total"] - old["total"], new["steal"] - old["steal"]
    row["steal_pct"] = round(100 * stolen / total, 3) if total > 0 and 0 <= stolen <= total else None
    row["threads"] = []
    for group in GROUPS:
        row[group] = dict(count=0, measured=0, cpu_ms=0, wait_ms=0)
    for key, (group, runtime, schedstat) in new["tasks"].items():
        if key in pinned:
            group = "vcpu"
        g = row[group]
        g["count"] += 1
        previous = old["tasks"].get(key)
        if not previous or (key not in pinned and previous[0] != group) or runtime < previous[1]:
            continue
        cpu = (runtime - previous[1]) * 1000 / hz
        wait = None
        if schedstat and previous[2]:
            run = schedstat[0] - previous[2][0]
            delay = schedstat[1] - previous[2][1]
            if run >= 0 and delay >= 0:
                cpu, wait = run / 1e6, delay / 1e6
        g["measured"] += 1
        g["cpu_ms"] += cpu
        if wait is None:
            g["wait_ms"] = None
        elif g["wait_ms"] is not None:
            g["wait_ms"] += wait
        if group != "other":
            row["threads"].append(dict(tid=key[0], group=group, cpu_ms=round(cpu, 3),
                                       wait_ms=None if wait is None else round(wait, 3)))
    for group in GROUPS:
        g = row[group]
        g["cpu_ms"] = round(g["cpu_ms"], 3) if g["measured"] else None
        if not g["measured"] or g["wait_ms"] is None:
            g["wait_ms"] = None
        else:
            g["wait_ms"] = round(g["wait_ms"], 3)
    return row


def collect(pid, path, seconds, vcpu_tids=(), root=Path("/proc")):
    hz = os.sysconf("SC_CLK_TCK")
    start = stat(root / str(pid))[0]
    previous = snapshot(root, pid, start)
    # Include start ticks so a recycled TID never inherits a vCPU assignment.
    pinned = {key for key in previous["tasks"] if key[0] in vcpu_tids}
    if len(pinned) != len(vcpu_tids):
        raise ValueError("expected distinct --vcpu-tids belonging to the target PID")
    # Exclusive create keeps old runs intact and does not follow an existing symlink.
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as stream:
        base = time.monotonic()
        for tick in range(1, seconds + 1):
            remaining = base + tick - time.monotonic()
            if remaining <= 0:
                continue
            time.sleep(remaining)
            try:
                current = snapshot(root, pid, start)
            except GONE:
                return "process exited or PID changed"
            row = interval(previous, current, hz, pinned)
            print(json.dumps(row, separators=(",", ":")), file=stream, flush=True)
            previous = current
    return "duration reached"


def summarize(path, start_ms=None, end_ms=None):
    rows = []
    with path.open(encoding="utf-8") as stream:
        for line in stream:
            if not line.endswith("\n"):
                break  # A live recorder may still be writing the last interval.
            row = json.loads(line)
            if ((start_ms is None or start_ms <= row["unix_ms"])
                    and (end_ms is None or row["unix_ms"] < end_ms)):
                del row["threads"]
                rows.append(row)
    if not rows:
        raise ValueError("no complete intervals in selected range")

    def peak(key, fn=max):
        return fn((r[key] for r in rows if r[key] is not None), default=None)

    result = dict(intervals=len(rows), first_end_unix_ms=rows[0]["unix_ms"],
                  last_end_unix_ms=rows[-1]["unix_ms"], peak_rss_kib=peak("rss_kib"),
                  peak_swap_kib=peak("swap_kib"), min_available_kib=peak("mem_available_kib", min),
                  peak_steal_pct=peak("steal_pct"))
    for group in GROUPS:
        measured = [r for r in rows if r[group]["cpu_ms"] is not None]
        elapsed = sum(r["interval_ms"] for r in measured)
        cpu = sum(r[group]["cpu_ms"] for r in measured)
        waits = [r for r in measured if r[group]["wait_ms"] is not None]
        worst = max(waits, key=lambda r: r[group]["wait_ms"], default=None)
        result[group] = dict(cpu_pct=round(100 * cpu / elapsed, 2) if elapsed else None,
                             cpu_intervals=len(measured), wait_intervals=len(waits),
                             wait_ms=round(sum(r[group]["wait_ms"] for r in waits), 3) if waits else None,
                             peak_wait_ms=worst[group]["wait_ms"] if worst else None,
                             peak_wait_end_unix_ms=worst["unix_ms"] if worst else None)
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__,
                                     formatter_class=argparse.RawDescriptionHelpFormatter)
    source = parser.add_mutually_exclusive_group(required=True)
    source.add_argument("--pid", type=int)
    source.add_argument("--summary", type=Path)
    parser.add_argument("--out", type=Path, help="new JSON Lines file")
    parser.add_argument("--vcpu-tids", help="comma-separated host thread IDs for unnamed vCPUs")
    parser.add_argument("--seconds", type=int, default=900, help="1 to 3600, default 900")
    parser.add_argument("--start-ms", type=int, help="summary interval end time lower bound, inclusive")
    parser.add_argument("--end-ms", type=int, help="summary interval end time upper bound, exclusive")
    args = parser.parse_args()
    try:
        if args.summary:
            if args.out or args.vcpu_tids:
                parser.error("--out and --vcpu-tids require --pid")
            print(json.dumps(summarize(args.summary, args.start_ms, args.end_ms), indent=2))
        else:
            if args.pid <= 0 or not args.out or not 1 <= args.seconds <= 3600:
                parser.error("use a positive --pid, a new --out path and 1..3600 seconds")
            if args.start_ms is not None or args.end_ms is not None:
                parser.error("time bounds require --summary")
            tids = list(map(int, args.vcpu_tids.split(","))) if args.vcpu_tids else []
            print(collect(args.pid, args.out, args.seconds, tids), file=sys.stderr)
    except (OSError, ValueError, KeyError, TypeError, IndexError) as err:
        parser.error(str(err))
    except KeyboardInterrupt:
        sys.exit(130)


if __name__ == "__main__":
    main()
