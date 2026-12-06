#!/usr/bin/env python3
"""Check the compiled restore core against complete and ramdisk-only trees."""
from pathlib import Path
import os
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

with tempfile.TemporaryDirectory() as directory:
    with (Path(directory) / 'System.dmg').open('wb') as stream:
        # 稀疏文件只占少量物理空间，仍可检验真实 CRT 的 64 位文件长度和定位。
        if os.name == 'nt':
            import ctypes
            import msvcrt
            returned = ctypes.c_ulong()
            success = ctypes.windll.kernel32.DeviceIoControl(
                ctypes.c_void_p(msvcrt.get_osfhandle(stream.fileno())),
                0x900C4, None, 0, None, 0, ctypes.byref(returned), None)
            if not success:
                raise ctypes.WinError()
        stream.write(b'HEAD')
        stream.seek((5 << 30) + 15)
        stream.write(b'TAIL')
    check(Path(directory), 'large-file', 0)

print(f'{cases} native restore component/progress validation cases passed')
