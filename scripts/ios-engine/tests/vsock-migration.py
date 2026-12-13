#!/usr/bin/env python3
"""Save a stopped ARM virt board with the vsock device and load it in a fresh process."""
import argparse
import json
from pathlib import Path
import socket
import subprocess
import tempfile
import time


def call(stream, command, **arguments):
    stream.write(json.dumps({'execute': command, 'arguments': arguments}).encode() + b'\n')
    stream.flush()
    while True:
        message = json.loads(stream.readline())
        if 'error' in message:
            raise RuntimeError(f'{command}: {message["error"]}')
        if 'return' in message:
            return message['return']


def migrate(qemu, directory, incoming):
    with socket.socket() as listener:
        listener.bind(('127.0.0.1', 0))
        listener.listen(1)
        listener.settimeout(15)
        args = [qemu, '-machine', 'virt', '-cpu', 'cortex-a57', '-accel', 'tcg', '-m', '64M',
                '-display', 'none', '-serial', 'none', '-monitor', 'none', '-nic', 'none', '-S',
                '-chardev', 'null,id=vsock', '-device', 'sinapis-vsock-device,chardev=vsock,guest-cid=3',
                '-qmp', f'tcp:127.0.0.1:{listener.getsockname()[1]},server=off']
        if incoming:
            args.extend(['-incoming', 'defer'])
        proc = subprocess.Popen(args, cwd=directory, stdin=subprocess.DEVNULL)
        try:
            conn, _ = listener.accept()
            with conn, conn.makefile('rwb') as stream:
                conn.settimeout(15)
                if 'QMP' not in json.loads(stream.readline()):
                    raise RuntimeError('Missing QMP greeting')
                call(stream, 'qmp_capabilities')
                call(stream, 'migrate-incoming' if incoming else 'migrate', uri='file:vsock.state')
                deadline = time.monotonic() + 30
                while True:
                    state = call(stream, 'query-migrate')
                    if state.get('status') == 'completed':
                        break
                    if state.get('status') in ('failed', 'cancelled') or time.monotonic() >= deadline:
                        raise RuntimeError(state)
                    time.sleep(.02)
                print('load' if incoming else 'save', state['status'],
                      (directory / 'vsock.state').stat().st_size, call(stream, 'query-status')['status'])
                # QEMU can close a TCP monitor before flushing its quit reply.
                stream.write(b'{"execute":"quit"}\n')
                stream.flush()
            if proc.wait(timeout=10) != 0:
                raise RuntimeError(f'QEMU exited with {proc.returncode}')
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--qemu', type=Path, required=True)
    binary = parser.parse_args().qemu.resolve()
    with tempfile.TemporaryDirectory(prefix='sinapis-vsock-migration-') as directory:
        for incoming in (False, True):
            migrate(binary, Path(directory), incoming)
