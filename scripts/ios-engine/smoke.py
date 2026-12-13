#!/usr/bin/env python3
"""Native engine gate using authored test firmware, never Apple assets."""
import argparse
import json
import os
import pathlib
import socket
import struct
import subprocess
import sys
import tempfile
import time


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--qemu', type=pathlib.Path, required=True)
    parser.add_argument('--out', type=pathlib.Path, required=True)
    parser.add_argument('--graphics', action='store_true', help='Initialize the real Apple-PV device on host Vulkan')
    parser.add_argument('--log', type=pathlib.Path, help='Retain native diagnostics, including renderer device selection')
    args = parser.parse_args()
    args.out.unlink(missing_ok=True)
    qemu = str(args.qemu.resolve())
    shared = subprocess.run([qemu, '-object', 'help'], check=True, capture_output=True, text=True)
    has_shared_memory = 'memory-backend-sinapis' in shared.stdout + shared.stderr
    if os.name == 'nt' and not has_shared_memory:
        raise SystemExit('Native Windows shared guest-memory backend is missing')
    has_vsock = False
    for flag, expected in [('-machine', 'vresearch101'), ('-cpu', 'apple-gxf'), ('-device', 'vresearch-vusb')]:
        result = subprocess.run([qemu, flag, 'help'], check=True, capture_output=True, text=True)
        if expected not in result.stdout + result.stderr:
            raise SystemExit(f'{expected} missing from {flag} help')
        if flag == '-device':
            has_vsock = 'sinapis-vsock-pci' in result.stdout + result.stderr
    with tempfile.TemporaryDirectory(prefix='sinapis-qmp-') as directory, tempfile.TemporaryFile() as output:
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
        stream = socket.socket()
        stream.bind(('127.0.0.1', 0))
        stream.listen(1)
        stream.settimeout(30)
        argv = [qemu, '-M', 'vresearch101,ecid=1', '-accel', 'tcg,thread=multi,tb-size=64',
                '-m', '256M', '-smp', '1,maxcpus=2', '-bios', str(directory / 'test-rom.bin'),
                '-drive', f'file={directory / "aux.img"},if=pflash,format=raw',
                '-drive', f'file={directory / "root.img"},if=pflash,format=raw',
                '-display', 'none', '-nic', 'user,model=virtio-net-pci',
                '-global', 'virtio-net-pci.romfile=',
                '-serial', 'none', '-monitor', 'none', '-S',
                '-qmp', f'tcp:127.0.0.1:{port},server=off']
        if has_vsock:
            argv += ['-chardev', f'socket,id=vsock,host=127.0.0.1,port={stream.getsockname()[1]},server=off',
                     '-device', 'sinapis-vsock-pci,chardev=vsock,guest-cid=3']
        if has_shared_memory:
            argv += ['-object', 'memory-backend-sinapis,id=sinapisram,size=256M',
                     '-machine', 'memory-backend=sinapisram']
        if args.graphics:
            if not has_shared_memory:
                argv += ['-object', 'memory-backend-memfd,id=sinapisram,size=256M,share=on',
                         '-machine', 'memory-backend=sinapisram']
            argv += ['-machine', 'gfx-device=apple-gfx-mmio,gfx-modes=320x480@120']
        env = dict(os.environ, REIMS_VGPU_WINDOW='0')
        # Renderer initialization can fill an unread pipe before QMP becomes
        # responsive. Spool both streams to disk while servicing the socket.
        proc = subprocess.Popen(argv, stdout=output, stderr=subprocess.STDOUT, env=env)
        stream_connection = None
        completed = False
        try:
            if has_vsock:
                stream_connection, _ = stream.accept()
            connection, _ = listener.accept()
            # The first response waits for cold Vulkan shader initialization.
            connection.settimeout(120 if args.graphics else 10)
            with connection, connection.makefile('rwb', buffering=0) as channel:
                greeting = json.loads(channel.readline())
                if 'QMP' not in greeting:
                    raise RuntimeError('QMP greeting missing')
                sequence = 0

                def call(name, arguments=None):
                    nonlocal sequence
                    sequence += 1
                    request = {'execute': name, 'id': sequence}
                    if arguments is not None:
                        request['arguments'] = arguments
                    channel.write(json.dumps(request).encode() + b'\n')
                    for _ in range(128):
                        try:
                            raw = channel.readline()
                        except ConnectionResetError:
                            if name == 'quit':
                                return None
                            raise
                        if not raw and name == 'quit':
                            return None
                        reply = json.loads(raw)
                        if 'event' in reply:
                            continue
                        if reply.get('id') != sequence or 'error' in reply or 'return' not in reply:
                            raise RuntimeError(f'QMP {name} failed: {reply}')
                        return reply['return']
                    raise RuntimeError('QMP event limit exceeded')

                call('qmp_capabilities')
                connection.settimeout(10)
                display_info = None
                if args.graphics:
                    display_info = call('x-sinapis-display-info', {'display': 0})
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
                raise RuntimeError(f'Native engine exited with status {proc.returncode}')
            report = {'schema': 1, 'board': 'vresearch101', 'native_process': True,
                      'firmware': 'authored-a64-infinite-branch', 'qmp_pause_resume': True,
                      'userspace_vsock_pci_realized': has_vsock,
                      'windows_section_memory_realized': has_shared_memory,
                      'ios_boot_verified': False, 'graphics_verified': False}
            if args.graphics:
                report['apple_pv_device_realized'] = True
                report['display_info_before_guest_mode'] = display_info
            args.out.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
            completed = True
        finally:
            listener.close()
            stream.close()
            if stream_connection is not None:
                stream_connection.close()
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
            if not completed:
                output.seek(0, os.SEEK_END)
                output.seek(max(0, output.tell() - 8000))
                sys.stderr.write(output.read().decode(errors='replace'))
            if args.log:
                output.seek(0)
                args.log.write_text(output.read().decode('utf-8', errors='replace'), encoding='utf-8')


if __name__ == '__main__':
    main()
