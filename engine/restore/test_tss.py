#!/usr/bin/env python3
"""Exercise TSS responses and certificate rejection in the native library."""
import http.server
from pathlib import Path
import ssl
import subprocess
import sys
import tempfile
import threading


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers['Content-Length']))
        data = (b'STATUS=0&MESSAGE=SUCCESS&REQUEST_STRING='
                b'<?xml version="1.0" encoding="UTF-8"?>'
                b'<plist version="1.0"><dict><key>fixture</key><true/></dict></plist>')
        self.send_response(503 if self.path == '/unavailable' else 200)
        if self.path == '/chunked-short':
            self.send_header('Transfer-Encoding', 'chunked')
            data = f'{len(data):x}\r\n'.encode() + data + b'\r\n'
        else:
            self.send_header('Content-Length', str(len(data) + (20 if self.path == '/short' else 0)))
        self.end_headers()
        self.wfile.write(data)
        self.close_connection = True

    def log_message(self, *args):
        pass


binary = str(Path(sys.argv[1]).resolve())
with tempfile.TemporaryDirectory(prefix='sinapis-tss-') as directory:
    root = Path(directory)
    cert, key = root/'cert.pem', root/'key.pem'
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
        '-keyout', str(key), '-out', str(cert), '-days', '1', '-subj', '/CN=localhost',
        '-addext', 'subjectAltName=IP:127.0.0.1'], check=True,
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    cases = ((False, '/TSS'), (True, '/TSS'), (False, '/short'),
             (False, '/chunked-short'), (False, '/unavailable'))
    for secure, path in cases:
        server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        if secure:
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(cert, key)
            server.socket = context.wrap_socket(server.socket, server_side=True)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            scheme = 'https' if secure else 'http'
            result = subprocess.run([binary, f'{scheme}://127.0.0.1:{server.server_port}{path}'],
                capture_output=True, text=True, timeout=10)
            if secure:
                assert result.returncode == 1, result
                assert 'certificate verification failed' in result.stderr, result
            elif path != '/TSS':
                assert result.returncode == 1, result
                assert 'TSS transfer failed' in result.stderr, result
            else:
                assert result.returncode == 0, result
        finally:
            server.shutdown()
            server.server_close()
            thread.join()
print(f'{len(cases)} native TSS response and certificate checks passed')
