#!/usr/bin/env python3
"""Run a Linux build with a reserve for other users of its cgroup v2 budget."""
import argparse
import os
from pathlib import Path
import signal
import subprocess
import sys
import time


MIB = 1 << 20


def groups(membership=Path('/proc/self/cgroup'), root=Path('/sys/fs/cgroup')):
    for line in membership.read_text().splitlines():
        if line.startswith('0::/'):
            path = root / line[4:]
            if '..' not in path.parts and path.is_dir():
                while True:
                    if (path / 'memory.max').exists():
                        yield path
                    if path == root:
                        return
                    path = path.parent
            break
    raise RuntimeError('Cannot locate the current cgroup v2 hierarchy')


def clean_cache(path):
    try:
        stats = dict(line.split() for line in (path / 'memory.stat').read_text().splitlines())
        inactive = int(stats['inactive_file'])
        pending = int(stats['file_dirty']) + int(stats['file_writeback'])
        return max(0, min(inactive, int(stats['file']) - int(stats['shmem'])) - pending)
    except (OSError, ValueError, KeyError):
        return 0


def headroom(paths, credit=0):
    limits = []
    for path in paths:
        maximum = (path / 'memory.max').read_text().strip()
        if maximum != 'max':
            room = int(maximum) - int((path / 'memory.current').read_text())
            if credit:
                room += min(credit, clean_cache(path))
            limits.append((room, path))
    if not limits:
        raise RuntimeError('No finite cgroup v2 memory limit visible')
    return min(limits)


def stop(child):
    # Keep the leader unreaped until the last signal so the PGID cannot be reused.
    try:
        os.killpg(child.pid, signal.SIGTERM)
        time.sleep(0.4)
        os.killpg(child.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    child.wait()


def run(command, reserve, paths, credit=0):
    child = None
    low = None
    try:
        while True:
            room, path = headroom(paths, credit)
            low = room if low is None else min(low, room)
            if room <= reserve:
                action = 'Stopping' if child else 'Skipping'
                print(f'{action} build. {path} has {room // MIB} MiB left, '
                      f'reserve {reserve // MIB} MiB', file=sys.stderr)
                return 125
            if child is None:
                child = subprocess.Popen(command, start_new_session=True)
            try:
                status = child.wait(timeout=0.1)
                return status if status >= 0 else 128 - status
            except subprocess.TimeoutExpired:
                pass
    finally:
        if child is not None and child.returncode is None:
            stop(child)
        if low is not None:
            kind = 'estimated' if credit else 'raw'
            print(f'Lowest sampled {kind} cgroup headroom {low // MIB} MiB', file=sys.stderr)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--reserve-mib', type=int, default=1024)
    parser.add_argument('--credit-clean-mib', type=int, default=0,
                        help='Count up to this much clean inactive file cache as reclaimable')
    parser.add_argument('command', nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if args.command[:1] == ['--']:
        args.command.pop(0)
    if not args.command or args.reserve_mib < 1:
        parser.error('Provide a positive reserve and a command')

    if not 0 <= args.credit_clean_mib <= args.reserve_mib // 2:
        parser.error('Cache credit must be between zero and half the reserve')

    def interrupt(sig, frame):
        raise SystemExit(128 + sig)

    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, interrupt)
    try:
        return run(args.command, args.reserve_mib * MIB, list(groups()), args.credit_clean_mib * MIB)
    except (RuntimeError, OSError, ValueError) as error:
        parser.error(str(error))


if __name__ == '__main__':
    sys.exit(main())
