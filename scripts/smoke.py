#!/usr/bin/env python3
"""Exercise the packaged program's CLI and native IPC without a guest VM."""
import json
import os
import platform
from pathlib import Path
import subprocess
import sys
import tempfile
import time


def command(exe, args, env, timeout=30):
    result = subprocess.run([str(exe), *args], capture_output=True, text=True,
                            encoding="utf-8", timeout=timeout, env=env)
    if result.returncode:
        raise RuntimeError(f"{Path(exe).name} {' '.join(args)} exited {result.returncode}\n"
                           f"stdout: {result.stdout[-8192:]}\nstderr: {result.stderr[-8192:]}")
    return json.loads(result.stdout)


def smoke(executable):
    exe = executable.resolve()
    cli = exe.with_name("sinapisctl.exe") if exe.suffix.lower() == ".exe" else exe
    if not cli.is_file():
        raise RuntimeError(f"Packaged CLI is missing: {cli}")
    with tempfile.TemporaryDirectory(prefix="sinapis-") as data, tempfile.TemporaryFile() as log:
        env = dict(os.environ, SINAPIS_DATA_DIR=data)
        # Every command uses the owned daemon; the test never starts a process
        # or reads a library in the developer's default control directory.
        daemon = subprocess.Popen([str(cli), "daemon", "--data-dir", data],
                                  stdout=log, stderr=log, env=env)
        try:
            for attempt in range(50):
                result = subprocess.run([str(cli), "vm", "list", "--no-start", "--data-dir", data],
                                        capture_output=True, text=True, encoding="utf-8", timeout=10, env=env)
                if result.returncode == 0:
                    assert json.loads(result.stdout) == [], result.stdout
                    break
                if daemon.poll() is not None:
                    log.seek(0)
                    raise RuntimeError(log.read()[-8192:].decode("utf-8", errors="replace"))
                time.sleep(0.1)
            else:
                raise RuntimeError(f"daemon did not become ready: {result.stderr[-8192:]}")
            for entry in dict.fromkeys((cli, exe)):
                for args in (("doctor",), ("recipe", "list")):
                    command(entry, args, env)
        finally:
            daemon.terminate()
            try:
                daemon.wait(timeout=10)
            except subprocess.TimeoutExpired:
                daemon.kill()
                daemon.wait(timeout=10)
    print("Packaged CLI and native IPC smoke passed")


def main():
    if sys.argv[1] == "--host":
        osname = {"win32": "windows", "darwin": "darwin", "linux": "linux"}[sys.platform]
        arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine().lower()]
        executable = Path("build") / f"{osname}-{arch}" / ("sinapis.exe" if osname == "windows" else "sinapis")
    else:
        executable = Path(sys.argv[1])
    smoke(executable)


if __name__ == "__main__":
    main()
