#!/usr/bin/env python3
"""Synthetic cold reads of a raw disk and a matching qcow2 overlay.

Use SINAPIS_TEST_QEMU_IMG and SINAPIS_TEST_QEMU_IO or QEMU tools on PATH.
Each sample times a fresh qemu-io process including open and pattern checks.
--cold-files also requests eviction of the two temporary files only.

  python3 qcow2-cold.py --gib 512 --cold-files --cases default 32M 64M
  python3 qcow2-cold.py --gib 128 --fanout 16 --cases raw 8M 64M
"""
import argparse
import json
import os
from pathlib import Path
import random
import re
import statistics
import subprocess
import tempfile
import time


IMG = os.environ.get('SINAPIS_TEST_QEMU_IMG', 'qemu-img')
IO = os.environ.get('SINAPIS_TEST_QEMU_IO', 'qemu-io')
MIB = 1 << 20
CASES = {
    'raw': ('raw', '', 'writeback'),
    'raw-direct': ('raw', '', 'none'),
    'default': ('qcow2', '', 'writeback'),
    '8M': ('qcow2', ',l2-cache-size=8M', 'writeback'),
    '32M': ('qcow2', ',l2-cache-size=32M', 'writeback'),
    '64M': ('qcow2', ',l2-cache-size=64M', 'writeback'),
    'linux': ('qcow2', ',discard=unmap,detect-zeroes=unmap,l2-cache-size=64M,cache-clean-interval=300', 'writeback'),
    'windows': ('qcow2', ',discard=unmap,detect-zeroes=unmap,l2-cache-size=64M,cache-clean-interval=0', 'writeback'),
    '64M-4K': ('qcow2', ',l2-cache-size=64M,l2-cache-entry-size=4096', 'writeback'),
}


def run(directory, cmd, commands=None):
    proc = subprocess.run(cmd, cwd=directory, input=commands, capture_output=True, timeout=120)
    if proc.returncode or b'Pattern verification failed' in proc.stdout:
        raise RuntimeError(f'{cmd}: {proc.stderr[-500:]} {proc.stdout[-500:]}')
    return proc


def io(directory, case, commands, trace=False):
    fmt, options, cache = CASES[case]
    name = 'Disk.img' if fmt == 'raw' else 'Disk.qcow2'
    cmd = [IO, '-t', cache, '-i', 'threads', '--image-opts',
           f'driver={fmt},file.driver=file,file.filename={name},file.locking=off{options}']
    if trace:
        cmd.extend(['-T', 'qcow2_cache_get_read', '-T', 'bdrv_co_preadv_part'])
    return run(directory, cmd, commands)


def workload(directory, gib, fanout):
    run(directory, [IMG, 'create', '-f', 'raw', 'Disk.img', f'{gib}G'])
    rng = random.Random(320)
    # Each 64 KiB L2 table translates 512 MiB. Place one overlay cluster per
    # table; additional reads in that region come from the raw backing file.
    reads, writes, pages = [], [], []
    for n in range(64):
        writes.append(f'write -q -P 17 {n * 65536} 64K')
        reads.append(f'read -q -P 17 {n * 65536} 64K')
    overlay = []
    for region in range(2 * gib):
        for index, slot in enumerate(rng.sample(range(16), fanout)):
            offset = (region * 512 + slot * 32 + 16) * MIB
            pattern = 1 + (region + slot) % 254
            write = f'write -q -P {pattern} {offset} 64K'
            writes.append(write)
            if index == 0:
                overlay.append(write)
            pages.append((offset, pattern))
    io(directory, 'raw', ('\n'.join(writes) + '\nflush\n').encode())
    run(directory, [IMG, 'create', '-f', 'qcow2', '-F', 'raw', '-b', 'Disk.img',
                    '-o', 'cluster_size=65536', 'Disk.qcow2'])
    io(directory, 'default', ('\n'.join(overlay) + '\nflush\n').encode())
    for page in range(3):
        rng.shuffle(pages)
        for offset, pattern in pages:
            reads.append(f'read -q -P {pattern} {offset + page * 16384} 16K')
    return ('\n'.join(reads) + '\n').encode()


def bench(directory, args):
    commands = workload(directory, args.gib, args.fanout)
    samples = {case: [] for case in args.cases}
    output = {}
    # Trace separately: each L2 miss immediately precedes its metadata pread.
    for case in samples:
        trace = io(directory, case, commands, trace=True).stderr
        sizes = re.findall(rb'qcow2_cache_get_read .*is_l2_cache 1 .*\n'
                           rb'.*bdrv_co_preadv_part .*bytes (\d+)', trace)
        if CASES[case][0] == 'qcow2' and (not sizes or len(sizes) != trace.count(b'is_l2_cache 1 ')):
            raise RuntimeError('Incomplete qemu-io L2 read trace; use a log-tracing build')
        output[case] = dict(l2_reads=len(sizes), l2_bytes=sum(map(int, sizes)))
    for r in range(args.rounds):
        for case in reversed(samples) if r % 2 else samples:
            if args.cold_files:
                for name in ['Disk.img', 'Disk.qcow2']:
                    with (directory / name).open('rb') as disk:
                        os.posix_fadvise(disk.fileno(), 0, 0, os.POSIX_FADV_DONTNEED)
            start = time.perf_counter_ns()
            io(directory, case, commands)
            samples[case].append(round((time.perf_counter_ns() - start) / 1e6, 3))
    for case, times in samples.items():
        output[case].update(median_ms=round(statistics.median(times), 3), ms=times)
    version = run(directory, [IO, '--version']).stdout.decode().splitlines()[0]
    return dict(**vars(args), qemu_io=version, requests=commands.count(b'\n'), results=output)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--gib', type=int, choices=(64, 128, 256, 512), default=64)
    parser.add_argument('--fanout', type=int, choices=(1, 2, 4, 8, 16), default=1,
                        help='distinct 32 MiB ranges per L2 table')
    parser.add_argument('--rounds', type=int, default=4)
    parser.add_argument('--cold-files', action='store_true')
    parser.add_argument('--cases', nargs='+', choices=CASES, default=['raw', 'default', '8M', '32M', '64M'])
    opts = parser.parse_args()
    if opts.rounds < 1:
        parser.error('--rounds must be positive')
    if opts.cold_files and not hasattr(os, 'POSIX_FADV_DONTNEED'):
        parser.error('--cold-files requires POSIX_FADV_DONTNEED')
    with tempfile.TemporaryDirectory(prefix='sinapis-qcow2-') as temp:
        print(json.dumps(bench(Path(temp), opts), indent=2))
