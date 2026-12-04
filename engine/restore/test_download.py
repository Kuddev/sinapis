#!/usr/bin/env python3
"""Exercise HTTP success, rejection and interrupted responses in the C helper."""
import http.server
from pathlib import Path
import subprocess
import sys
import threading

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        status = 404 if self.path == '/missing' else 200
        self.send_response(status)
        self.send_header('Content-Length', '50' if self.path == '/short' else '4')
        self.end_headers()
        self.wfile.write(b'test')
        self.close_connection = True
    def log_message(self, *args):
        pass

server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler)
thread = threading.Thread(target=server.serve_forever, daemon=True)
thread.start()
try:
    binary = str(Path(sys.argv[1]).resolve())
    for path, expected in [('/ok', 0), ('/missing', 1), ('/short', 1)]:
        result = subprocess.run([binary, f'http://127.0.0.1:{server.server_port}{path}'],
                                capture_output=True, text=True, timeout=10)
        assert result.returncode == expected, result
finally:
    server.shutdown()
    server.server_close()
    thread.join()
print('3 native restore download failure cases passed')
