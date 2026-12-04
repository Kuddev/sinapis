#!/usr/bin/env python3
"""Exercise the packaged program's CLI and native IPC without a guest VM."""
import json
import platform
from pathlib import Path
import subprocess
import sys
import tempfile
import time


def main():
    if sys.argv[1] == "--host":
        osname = {"win32": "windows", "darwin": "darwin", "linux": "linux"}[sys.platform]
        arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine().lower()]
        executable = Path("build") / f"{osname}-{arch}" / ("sinapis.exe" if osname == "windows" else "sinapis")
    else:
        executable = Path(sys.argv[1])
    exe = str(executable.resolve())
    for args in (("doctor",), ("recipe", "list")):
        result = subprocess.run([exe, *args], capture_output=True, text=True, encoding="utf-8", timeout=30, check=True)
        json.loads(result.stdout)
    with tempfile.TemporaryDirectory(prefix="sinapis-") as data:
        # A foreground daemon is owned by this smoke test and always reaped.
        daemon = subprocess.Popen([exe, "daemon", "--data-dir", data],
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            for attempt in range(50):
                result = subprocess.run([exe, "vm", "list", "--no-start", "--data-dir", data],
                                        capture_output=True, text=True, encoding="utf-8", timeout=10)
                if result.returncode == 0:
                    assert json.loads(result.stdout) == [], result.stdout
                    break
                if daemon.poll() is not None:
                    raise RuntimeError(daemon.communicate()[1].decode(errors="replace"))
                time.sleep(0.1)
            else:
                raise RuntimeError("daemon did not become ready")
        finally:
            daemon.terminate()
            try:
                daemon.communicate(timeout=10)
            except subprocess.TimeoutExpired:
                daemon.kill()
                daemon.communicate()
    print("Packaged CLI and native IPC smoke passed")


if __name__ == "__main__":
    main()
