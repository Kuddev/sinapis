#!/usr/bin/env python3
"""Check the compiled restore core against complete and ramdisk-only trees."""
from pathlib import Path
import subprocess
import sys
import tempfile

binary = str(Path(sys.argv[1]).resolve())
cases = 0

for mode in ['progress-cleanup', 'progress-update', 'progress-tag']:
    result = subprocess.run([binary, mode], capture_output=True, text=True,
                            encoding='utf-8', timeout=10)
    assert result.returncode == 0, result
    cases += 1

def check(directory, mode, expected):
    global cases
    result = subprocess.run([binary, str(directory), mode],
                            capture_output=True, text=True, timeout=10)
    assert result.returncode == expected, result
    cases += 1

with tempfile.TemporaryDirectory() as directory:
    tree = Path(directory)
    for name in ['kernelcache', 'ramdisk.dmg', 'devicetree']:
        (tree / name).write_bytes(b'synthetic component')
    check(tree, 'ramdisk', 0)
    check(tree, 'restore', 1)
    check(tree, 'ticket', 1)
    (tree / 'System.dmg').write_bytes(b'synthetic system image')
    for mode in ['ramdisk', 'restore', 'ticket']:
        check(tree, mode, 0)
    for name in ['kernelcache', 'ramdisk.dmg', 'devicetree']:
        (tree / name).unlink()
        check(tree, 'ramdisk', 1)
        check(tree, 'restore', 1)
        (tree / name).write_bytes(b'synthetic component')

print(f'{cases} native restore component/progress validation cases passed')
