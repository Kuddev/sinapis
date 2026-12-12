#!/usr/bin/env python3
"""Compare two system emulators with the same freestanding A64 ELF."""

import argparse
from pathlib import Path
from statistics import median
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent


def build(case, elf):
    subprocess.run([
        "clang", "--target=aarch64-none-elf", "-march=armv8.3-a", "-O2",
        "-ffreestanding", "-mgeneral-regs-only", "-nostdlib", "-fuse-ld=lld",
        "-Wall", "-Werror", "-Wl,-T," + str(HERE / "guest.ld"),
        HERE / "guest.S", HERE / "tcg-measure.c", HERE / f"tcg-{case}.c",
        "-o", elf,
    ], check=True)


def measure(qemu, cpu, elf):
    command = [
        qemu, "-machine", "virt", "-cpu", cpu, "-accel", "tcg,thread=multi",
        "-smp", "1,maxcpus=2", "-m", "128M", "-nic", "none", "-display", "none",
        "-monitor", "none", "-serial", "stdio", "-semihosting-config",
        "enable=on,target=native", "-kernel", elf,
    ]
    out = subprocess.run(command, stdout=subprocess.PIPE, text=True, timeout=30)
    if out.returncode:
        raise RuntimeError(f"{qemu}: exit {out.returncode}: {out.stdout}")
    data = dict(line.split("=", 1) for line in out.stdout.splitlines())
    return {k: int(data[k]) for k in ("ops", "checksum", "hz", "ticks", "cycles")}


def compare(args, elf):
    samples = [[], []]
    reference = None
    for pair in range(args.pairs):
        for i in (pair % 2, 1 - pair % 2):
            data = measure((args.before, args.after)[i], args.cpu, elf)
            identity = (data["ops"], data["checksum"], data["hz"])
            if reference is None:
                reference = identity
            if reference != identity:
                raise RuntimeError(f"mismatch: {reference} vs {identity}")
            samples[i].append(data)
    print(args.case, args.cpu, "ops, checksum, Hz:", reference)
    times = []
    for label, group in zip(("before", "after"), samples):
        ms = [d["ticks"] * 1000 / d["hz"] for d in group]
        cycles = median(d["cycles"] / d["ops"] for d in group)
        print(label, [round(x, 3) for x in ms],
              f"median={median(ms):.3f} ms, PMU cycles/op={cycles:.3f}")
        times.append(median(ms))
    print(f"time reduction: {100 * (1 - times[1] / times[0]):.2f}%")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("case", choices=["pac"])
    parser.add_argument("before")
    parser.add_argument("after")
    parser.add_argument("--cpu", default="max,pauth-noop=off,pauth-qarma5=on")
    parser.add_argument("--pairs", type=int, default=5)
    args = parser.parse_args()
    if args.pairs < 1:
        parser.error("--pairs must be positive")
    with tempfile.TemporaryDirectory() as directory:
        elf = Path(directory) / "guest.elf"
        build(args.case, elf)
        compare(args, elf)


if __name__ == "__main__":
    main()
