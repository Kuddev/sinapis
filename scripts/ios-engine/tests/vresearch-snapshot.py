#!/usr/bin/env python3
"""Exercise vresearch101 savevm, loadvm and -loadvm on Linux with test ROMs."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import socket
import struct
import subprocess
import tempfile
import time


def build_roms(directory):
    for target in ('ap', 'sep'):
        subprocess.run(['clang', '--target=aarch64-none-elf', '-fuse-ld=lld', '-ffreestanding',
                        '-nostdlib', '-Wl,--oformat=binary', '-Wl,-Ttext=0', '-D' + target.upper(),
                        Path(__file__).with_name('vresearch-boot.S'),
                        '-o', directory / (target + '.bin')], check=True)


def call(stream, command, **arguments):
    stream.write(json.dumps({'execute': command, 'arguments': arguments}).encode() + b'\n')
    stream.flush()
    while True:
        reply = json.loads(stream.readline())
        if 'error' in reply:
            raise RuntimeError(f'{command} failed: {reply["error"]}')
        if 'return' in reply:
            return reply['return']


def snapshot(stream, command):
    reply = call(stream, 'human-monitor-command', **{'command-line': command + ' ready'})
    if reply.strip():
        raise RuntimeError(f'{command} failed: {reply}')


def check_fifo(stream, expected):
    # The read-only observation of the FIFO enable bit has no side effects.
    state = call(stream, 'human-monitor-command', **{'command-line': 'xp /1wx 0x30201000'})
    if int(state.split()[-1], 16) != expected:
        raise RuntimeError(f'Expected Apple-PV FIFO enable {expected}, got {state.strip()}')


def counters(stream):
    values = []
    for cpu in (0, 2):
        regs = call(stream, 'human-monitor-command',
                    **{'command-line': 'info registers', 'cpu-index': cpu})
        values.append(int(re.search(r'\bX0?2=([0-9a-f]+)', regs, re.I)[1], 16))
    return values


def check_scanout(stream):
    # Bind a fresh F7 reader. A restored surface or a repeated stale frame
    # cannot satisfy two different AP stamps with the red and green markers.
    deadline = time.monotonic() + 12
    while True:
        mode = call(stream, 'x-sinapis-display-info', display=0)
        if (mode['width'], mode['height']) == (256, 256):
            break
        if time.monotonic() >= deadline:
            raise RuntimeError(f'Expected EFI mode 256x256, got {mode}')
        time.sleep(.02)
    size = 1024 * 256
    with tempfile.NamedTemporaryFile(prefix='sni-f7-') as buf:
        buf.truncate(4096 + 3 * size)
        buf.write(struct.pack('<QIIQIIIIIIQ', 0x31304d5246504e53, 1, 4096,
                              0, 0, 1, 256, 256, 1024, 1, size))
        buf.flush()
        call(stream, 'x-sinapis-display-bind', display=0, path=buf.name, fps=60, scale=1)
        try:
            first = pixels = None
            while True:
                header = os.pread(buf.fileno(), 4096, 0)
                seq, slot = struct.unpack_from('<QI', header, 16)
                if seq and slot < 3 and struct.unpack_from('<Q', header, 136 + 320 * slot)[0] == seq:
                    pixels = struct.unpack('<III', os.pread(buf.fileno(), 12, 4096 + size * slot))
                    # Reject a concurrent publish during the sample.
                    if (pixels[:2] == (0xffff0000, 0xff00ff00) and
                            os.pread(buf.fileno(), 12, 16) == header[16:28]):
                        if first is None:
                            first = pixels[2]
                        elif pixels[2] != first:
                            print('F7 AP stamps', hex(first), '->', hex(pixels[2]))
                            return
                if time.monotonic() >= deadline:
                    raise RuntimeError(f'Stale EFI scanout: seq={seq}, pixels={pixels}')
                time.sleep(.02)
        finally:
            call(stream, 'x-sinapis-display-unbind', display=0)


def advance(stream, previous):
    deadline = time.monotonic() + 5
    while True:
        call(stream, 'cont')
        check_scanout(stream)
        call(stream, 'stop')
        current = counters(stream)
        if all(new > old for new, old in zip(current, previous)):
            return current
        if time.monotonic() >= deadline:
            raise RuntimeError(f'AP/SEP progress stalled: {previous} -> {current}')


def connection(listener, process):
    deadline = time.monotonic() + 60
    listener.settimeout(.25)
    while process.poll() is None and time.monotonic() < deadline:
        try:
            conn, _ = listener.accept()
        except socket.timeout:
            continue
        conn.settimeout(60)
        return conn
    raise RuntimeError(f'Missing connection, engine exit status {process.poll()}')


def exercise(cmd, directory, saved=None):
    with socket.socket(socket.AF_UNIX) as qmp, socket.socket(socket.AF_UNIX) as bridge:
        mode = 'fresh' if saved is None else 'restore'
        qmp.bind(str(directory / (mode + '.qmp')))
        bridge.bind(str(directory / (mode + '.bridge')))
        for sock in (qmp, bridge):
            sock.listen(4)
        args = cmd + ['-qmp', f'unix:{qmp.getsockname()},server=off',
                      '-chardev', f'socket,id=vsock,path={bridge.getsockname()},server=off,reconnect-ms=250',
                      '-device', 'sinapis-vsock-pci,chardev=vsock,guest-cid=3']
        if saved is not None:
            args += ['-loadvm', 'ready']
        env = dict(os.environ, REIMS_VGPU_WINDOW='0')
        proc = subprocess.Popen(args, cwd=directory, stdin=subprocess.DEVNULL, env=env)
        try:
            with connection(qmp, proc) as ctl, ctl.makefile('rwb') as stream, ExitStack() as links:
                if 'QMP' not in json.loads(stream.readline()):
                    raise RuntimeError('Missing QMP greeting')
                call(stream, 'qmp_capabilities')
                link = links.enter_context(connection(bridge, proc))
                if saved is None:
                    before = advance(stream, [0, 0])
                    check_fifo(stream, 1)
                    saved = advance(stream, before)
                    check_fifo(stream, 1)
                    snapshot(stream, 'savevm')
                    check_fifo(stream, 0)
                    advance(stream, saved)
                    check_fifo(stream, 1)
                    snapshot(stream, 'loadvm')
                check_fifo(stream, 1)
                if counters(stream) != saved:
                    raise RuntimeError(f'{mode}: AP/SEP registers not restored')
                # In-process load must close the old stream. With -loadvm the
                # async client can also finish connecting after pre_load.
                if mode == 'fresh':
                    link.settimeout(5)
                    if link.recv(1):
                        raise RuntimeError('Expected EOF on the previous vsock connection')
                    link = links.enter_context(connection(bridge, proc))
                progress = advance(stream, saved)
                check_fifo(stream, 1)
                for attempt in range(2):
                    link.setblocking(False)
                    try:
                        if link.recv(1, socket.MSG_PEEK):
                            break
                    except BlockingIOError:
                        break
                    if mode == 'fresh' or attempt:
                        raise RuntimeError('Restored vsock connection closed')
                    link = links.enter_context(connection(bridge, proc))
                print(mode, 'AP/SEP', saved, '->', progress, 'vsock connected')
                stream.write(b'{"execute":"quit"}\n')
                stream.flush()
                if proc.wait(timeout=10):
                    raise RuntimeError(f'Engine exited with status {proc.returncode}')
                return saved
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--qemu', type=Path, required=True)
    parser.add_argument('--qemu-img', type=Path, required=True)
    parser.add_argument('--roms', type=Path, help='Directory containing prebuilt ap.bin and sep.bin')
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='sni-vr-') as tmp:
        directory = Path(tmp).resolve()
        if args.roms is None:
            build_roms(directory)
        roms = (args.roms or directory).resolve()
        cmd = [args.qemu.resolve(), '-machine', f'vresearch101,ecid=1,sep-rom={roms}/sep.bin,'
               'memory-backend=ram0,gfx-device=apple-gfx-mmio,gfx-modes=256x256@60',
               '-accel', 'tcg,thread=multi,tb-size=64', '-smp', '2,maxcpus=3', '-cpu', 'apple-gxf',
               '-m', '256M', '-object', 'memory-backend-memfd,id=ram0,size=256M,share=on',
               '-bios', roms / 'ap.bin', '-monitor', 'none', '-display', 'none', '-serial', 'none',
               '-nic', 'user,model=virtio-net-pci', '-global', 'virtio-net-pci.romfile=', '-S']
        for disk in ('root-pci', 'aux-pci', 'sep-storage'):
            subprocess.run([args.qemu_img.resolve(), 'create', '-q', '-f', 'qcow2', directory / disk,
                            '16M'], check=True)
            cmd += ['-drive', f'file={disk},if=none,id={disk},format=qcow2']
        saved = exercise(cmd, directory)
        exercise(cmd, directory, saved)


if __name__ == '__main__':
    main()
