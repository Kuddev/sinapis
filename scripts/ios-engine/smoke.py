#!/usr/bin/env python3
"""Native engine gate using authored test firmware, never Apple assets."""
import argparse
import json
import pathlib
import socket
import struct
import subprocess
import tempfile
import time


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--qemu', type=pathlib.Path, required=True)
    parser.add_argument('--out', type=pathlib.Path, required=True)
    args = parser.parse_args()
    qemu = str(args.qemu.resolve())
    for flag, expected in [('-machine', 'vresearch101'), ('-cpu', 'apple-gxf'), ('-device', 'vresearch-vusb')]:
        result = subprocess.run([qemu, flag, 'help'], check=True, capture_output=True, text=True)
        if expected not in result.stdout + result.stderr:
            raise SystemExit(f'{expected} missing from {flag} help')
    with tempfile.TemporaryDirectory(prefix='sinapis-qmp-') as directory:
        directory = pathlib.Path(directory)
        # A64 `b .` is enough to exercise TCG stop/cont on an owned test board.
        (directory / 'test-rom.bin').write_bytes(struct.pack('<I', 0x14000000))
        for name in ['aux.img', 'root.img']:
            with (directory / name).open('wb') as file:
                file.truncate(16 << 20)
        listener = socket.socket()
        listener.bind(('127.0.0.1', 0))
        listener.listen(1)
        listener.settimeout(30)
        port = listener.getsockname()[1]
        argv = [qemu, '-M', 'vresearch101,ecid=1', '-accel', 'tcg,thread=multi,tb-size=64',
                '-m', '256M', '-smp', '1,maxcpus=2', '-bios', str(directory / 'test-rom.bin'),
                '-drive', f'file={directory / "aux.img"},if=pflash,format=raw',
                '-drive', f'file={directory / "root.img"},if=pflash,format=raw',
                '-display', 'none', '-serial', 'none', '-monitor', 'none', '-S',
                '-qmp', f'tcp:127.0.0.1:{port},server=off']
        proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            connection, _ = listener.accept()
            connection.settimeout(10)
            with connection, connection.makefile('rwb', buffering=0) as channel:
                greeting = json.loads(channel.readline())
                if 'QMP' not in greeting:
                    raise RuntimeError('QMP greeting missing')
                sequence = 0

                def call(name):
                    nonlocal sequence
                    sequence += 1
                    channel.write(json.dumps({'execute': name, 'id': sequence}).encode() + b'\n')
                    for _ in range(128):
                        reply = json.loads(channel.readline())
                        if 'event' in reply:
                            continue
                        if reply.get('id') != sequence or 'error' in reply or 'return' not in reply:
                            raise RuntimeError(f'QMP {name} failed: {reply}')
                        return reply['return']
                    raise RuntimeError('QMP event limit exceeded')

                call('qmp_capabilities')
                before = call('query-status')
                call('cont')
                time.sleep(.05)
                running = call('query-status')
                call('stop')
                paused = call('query-status')
                if running.get('status') != 'running' or paused.get('status') != 'paused':
                    raise RuntimeError(f'Unexpected state transition: {before}, {running}, {paused}')
                call('quit')
            proc.wait(timeout=10)
            if proc.returncode:
                raise RuntimeError(proc.stderr.read().decode(errors='replace'))
            report = {'schema': 1, 'board': 'vresearch101', 'native_process': True,
                      'firmware': 'authored-a64-infinite-branch', 'qmp_pause_resume': True,
                      'ios_boot_verified': False, 'graphics_verified': False}
            args.out.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
        finally:
            listener.close()
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


if __name__ == '__main__':
    main()
