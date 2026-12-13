#!/usr/bin/env python3
"""Test compiled native probes against framed virtual USB fixtures, no VM needed."""
import json
from pathlib import Path
import socket
import struct
import subprocess
import sys
import threading

BUILD = Path(sys.argv[1]).resolve()
SUFFIX = '.exe' if sys.platform == 'win32' else ''
def read_exact(sock, count):
    data = bytearray()
    while len(data) < count:
        part = sock.recv(count-len(data))
        if not part:
            raise EOFError
        data.extend(part)
    return bytes(data)

def fixture(sock, actual_ecid, malformed=False, product=0x1227, stall_interface=None):
    with sock:
        sock.settimeout(5)
        while True:
            try:
                length, endpoint, kind = struct.unpack('<IBB', read_exact(sock, 6))
                payload = read_exact(sock, length)
            except EOFError:
                return
            assert endpoint == 0 and kind == 1
            request_type, request, value, index, wanted = struct.unpack('<BBHHH', payload[:8])
            if malformed:
                sock.sendall(struct.pack('<I', 65537))
                return
            if request == 6 and value == 0x100:
                data = struct.pack('<BBHBBBBHHHBBBB',18,1,0x200,0,0,0,64,0x5ac,product,0x100,1,2,3,1)
            elif request == 6 and value >> 8 == 3:
                text = f'CPID:8020 CPRV:11 CPFM:03 SCEP:01 BDID:0C ECID:{actual_ecid:016X} IBFL:3C SRTG:[iBoot-TEST]'
                if value & 255 == 1:
                    text = 'NONC:01020304 SNON:05060708'
                encoded = text.encode('utf-16-le')
                data = bytes([len(encoded)+2,3])+encoded
            elif request in (9,11) and not (request_type & 0x80):
                if request == 11 and index == stall_interface:
                    sock.sendall(struct.pack('<IBB', 2, 2, 0))
                    continue
                data = b''
            else:
                raise AssertionError((request_type,request,value,index,wanted))
            data = data[:wanted]
            sock.sendall(struct.pack('<IBB',len(data)+2,1,0)+data)

def probe(binary, expected, actual, *, malformed=False, success=True, events=False,
          product=0x1227, stall_interface=None):
    listener = socket.socket()
    listener.bind(('127.0.0.1',0)); listener.listen(1)
    endpoint=f'127.0.0.1:{listener.getsockname()[1]}'
    failures=[]
    def serve():
        try:
            conn,_=listener.accept();fixture(conn,actual,malformed,product,stall_interface)
        except Exception as error:
            failures.append(error)
    thread=threading.Thread(target=serve,daemon=True);thread.start()
    args=[str(BUILD/(binary+SUFFIX))]
    if binary=='sinapis-restore':args+=['probe']
    if events:args+=['--events']
    args += [endpoint,f'{expected:x}']
    result=subprocess.run(args,capture_output=True,text=True,timeout=10)
    thread.join(6);listener.close()
    assert not thread.is_alive(), 'probe did not close the virtual device'
    assert not failures, failures
    assert (result.returncode==0)==success,(result.returncode,result.stdout,result.stderr)
    if success:
        record=json.loads(result.stdout)
        assert int(record['ecid'],16)==expected and record['usb_product']==product

for executable in ['sinapis-restore','sinapis-irecovery-probe']:
    probe(executable,0x123456789,0x123456789)
    probe(executable,0x123456789,0xabcdef,success=False)
    probe(executable,0x123456789,0x123456789,malformed=True,success=False)
probe('sinapis-irecovery-probe',0x123456789,0x123456789,events=True)
# iBSS exposes recovery interface 0 without accepting SET_INTERFACE(0, 0).
# Claiming that interface is a host operation; only alternate interfaces need
# a USB control transfer. A refused alternate selection must still fail.
probe('sinapis-irecovery-probe',0x123456789,0x123456789,product=0x1281,stall_interface=0)
probe('sinapis-irecovery-probe',0x123456789,0x123456789,product=0x1281,stall_interface=0,events=True)
probe('sinapis-irecovery-probe',0x123456789,0x123456789,product=0x1283,stall_interface=0)
probe('sinapis-irecovery-probe',0x123456789,0x123456789,product=0x1283,stall_interface=1,success=False)

def transition_probe():
    listener = socket.socket()
    listener.bind(('127.0.0.1', 0)); listener.listen(1); listener.settimeout(6)
    failures = []
    finished = threading.Event()
    def serve():
        try:
            count = 0
            while not finished.is_set():
                try:
                    conn, _ = listener.accept()
                except socket.timeout:
                    return
                fixture(conn, 0x123456789, product=0x1227 if count == 0 else 0x1281,
                        stall_interface=0)
                count += 1
        except Exception as error:
            failures.append(error)
    thread = threading.Thread(target=serve, daemon=True); thread.start()
    result = subprocess.run([str(BUILD/('sinapis-irecovery-probe'+SUFFIX)),
        '--transitions', f'127.0.0.1:{listener.getsockname()[1]}', '123456789'],
        capture_output=True, text=True, timeout=10)
    finished.set(); thread.join(7); listener.close()
    assert not thread.is_alive() and not failures, failures
    assert result.returncode == 0, ('recovery worker missed device removal', result)

transition_probe()
print('12 native virtual-USB probe cases passed')
