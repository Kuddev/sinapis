#!/usr/bin/env python3
"""Drive an authored A64 guest through real virtqueues and private socket IPC."""
import argparse
import json
import pathlib
import queue
import socket
import struct
import subprocess
import sys
import tempfile
import threading

HEADER = struct.Struct('<QQIIIHHIII')


def exact(connection, length):
    value = bytearray()
    while len(value) < length:
        part = connection.recv(length - len(value))
        if not part:
            raise RuntimeError('Engine socket closed before the complete packet')
        value.extend(part)
    return bytes(value)


def disconnected(connection, size=1, flags=0):
    """Windows reports an intentional peer reset as WSAECONNRESET, not EOF."""
    try:
        return connection.recv(size, flags)
    except ConnectionResetError:
        return b''


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--qemu', type=pathlib.Path, required=True)
    parser.add_argument('--clang', default='clang')
    parser.add_argument('--out', type=pathlib.Path, required=True)
    parser.add_argument('--malformed-rx', action='store_true')
    args = parser.parse_args()
    qemu = str(args.qemu.resolve())
    sources = pathlib.Path(__file__).parent / 'tests'
    report = {'schema': 1, 'guest': 'authored-bare-metal-a64', 'transport': 'virtio-mmio', 'checks': []}
    with tempfile.TemporaryDirectory(prefix='sinapis-vsock-') as directory:
        directory = pathlib.Path(directory)
        kernel = directory / 'vsock-test.elf'
        subprocess.run([args.clang, '--target=aarch64-none-elf', '-fuse-ld=lld', '-nostdlib',
                        '-ffreestanding', '-fno-builtin', '-fno-stack-protector', '-mno-outline-atomics',
                        '-mgeneral-regs-only', '-O2', '-g', '-Wl,-T,' + str(sources / 'guest.ld'),
                        str(sources / 'guest.S'), str(sources / 'vsock_guest.c'), '-o', str(kernel)], check=True)
        listener = socket.socket()
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 262144)
        listener.bind(('127.0.0.1', 0))
        listener.listen(1)
        listener.settimeout(15)
        argv = [qemu, '-machine', 'virt', '-cpu', 'cortex-a57', '-accel', 'tcg', '-m', '128M', '-nic', 'none',
                '-display', 'none', '-monitor', 'none', '-serial', 'stdio', '-kernel', str(kernel),
                '-semihosting-config', 'enable=on,target=native', '-global', 'virtio-mmio.force-legacy=false',
                '-chardev', f'socket,id=vsock,host=127.0.0.1,port={listener.getsockname()[1]},server=off,reconnect-ms=100',
                '-device', 'sinapis-vsock-device,chardev=vsock,guest-cid=3']
        proc = subprocess.Popen(argv, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        lines = queue.Queue()
        observed = []

        def read_lines():
            for line in proc.stdout:
                value = line.decode(errors='replace').strip()
                observed.append(value)
                lines.put(value)
            lines.put('<EOF>')

        threading.Thread(target=read_lines, daemon=True).start()

        def line(expected):
            value = lines.get(timeout=15)
            if value != expected:
                raise RuntimeError(f'Guest expected {expected}, received {value}')
            report['checks'].append(value)

        try:
            connection, _ = listener.accept()
            connection.settimeout(15)
            line('CONFIG_OK')
            # QEMU's initial device reset closes the first connection before the
            # guest owns queues. The private stream reconnects to the same host.
            for attempt in range(3):
                prefix = disconnected(connection, HEADER.size, socket.MSG_PEEK)
                if prefix:
                    break
                connection.close()
                connection, _ = listener.accept()
                connection.settimeout(15)
            else:
                raise RuntimeError('Transport did not reconnect after device initialization')
            with connection:
                first = HEADER.unpack(exact(connection, HEADER.size))
                if first[:5] != (3, 2, 1339, 50000, 4) or exact(connection, 4) != b'PING':
                    raise RuntimeError('Guest TX header or data changed')
                if args.malformed_rx:
                    connection.sendall(HEADER.pack(2, 3, 50000, 1339, 65537, 1, 5, 0, 1 << 20, 4))
                    if disconnected(connection) or proc.poll() is not None:
                        raise RuntimeError('Malformed host packet did not disconnect safely')
                    report['checks'].append('MALFORMED_RX_DISCONNECTED_WITH_PROCESS_ALIVE')
                    report['passed'] = True
                    args.out.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
                    return
                connection.sendall(HEADER.pack(2, 3, 50000, 1339, 8, 1, 5, 0, 1 << 20, 4) + b'RESP1234')
                line('RX_OK')
                # Deliberately withhold reads until the guest observes a full host socket.
                line('BACKPRESSURE_OK')
                expected = bytes(range(256)) * 256
                for _ in range(256):
                    header = HEADER.unpack(exact(connection, HEADER.size))
                    if header[4] != len(expected) or exact(connection, len(expected)) != expected:
                        raise RuntimeError('Backpressured packet lost or reordered')
                line('TX_OK')
                line('MALFORMED_OK')
                line('RESET_OK')
                if disconnected(connection):
                    raise RuntimeError('Guest reset left transport data pending')
            proc.wait(timeout=15)
            if proc.returncode:
                raise RuntimeError(proc.stderr.read().decode(errors='replace'))
            for invalid in [2, 4294967295]:
                check = subprocess.run([qemu, '-machine', 'virt', '-nic', 'none', '-display', 'none', '-monitor', 'none',
                                        '-serial', 'none', '-S', '-chardev', 'null,id=vsock',
                                        '-device', f'sinapis-vsock-device,chardev=vsock,guest-cid={invalid}'],
                                       capture_output=True, text=True, timeout=10)
                if check.returncode == 0 or 'guest-cid' not in check.stderr:
                    raise RuntimeError(f'Invalid CID {invalid} was not rejected: {check.stderr}')
            report['checks'].append('INVALID_CID_OK')
            report['passed'] = True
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
            if not report.get('passed'):
                sys.stderr.write(f'Native guest exit={proc.returncode}, serial={observed}\n')
                sys.stderr.write(proc.stderr.read().decode(errors='replace')[-8000:])


if __name__ == '__main__':
    main()
