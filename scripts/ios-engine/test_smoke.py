#!/usr/bin/env python3
"""Exercise the smoke harness with a noisy synthetic QMP subprocess."""
import contextlib
import importlib.util
import io
import json
import pathlib
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest import mock


def fake_qemu():
    if 'help' in sys.argv:
        print('memory-backend-sinapis vresearch101 apple-gxf vresearch-vusb sinapis-vsock-pci')
        return
    transport = sys.argv[sys.argv.index('-chardev') + 1]
    port = int(transport.split('port=')[1].split(',')[0])
    qmp = sys.argv[sys.argv.index('-qmp') + 1]
    qmp_port = int(qmp.split(':')[2].split(',')[0])
    with socket.create_connection(('127.0.0.1', port)), \
            socket.create_connection(('127.0.0.1', qmp_port)) as connection, \
            connection.makefile('rwb', buffering=0) as channel:
        channel.write(b'{"QMP": {}}\n')
        # Each stream exceeds ordinary pipe capacity. A harness that waits for
        # QMP while leaving either stream unread deadlocks during initialization.
        for output in (sys.stdout, sys.stderr):
            output.write('synthetic renderer startup diagnostic\n' * 8192)
            output.flush()
        running = False
        while raw := channel.readline():
            request = json.loads(raw)
            name = request['execute']
            result = {}
            if '--fail-qmp' in sys.argv:
                print('synthetic renderer initialization failed', file=sys.stderr, flush=True)
                channel.write(json.dumps({'id': request['id'], 'error': {'desc': 'fixture failure'}}).encode() + b'\n')
                return
            if name == 'cont':
                running = True
            elif name == 'stop':
                running = False
            elif name == 'query-status':
                result = {'status': 'running' if running else 'paused'}
            elif name == 'x-sinapis-display-info':
                result = {'display': 0, 'width': 0, 'height': 0}
            channel.write(json.dumps({'id': request['id'], 'return': result}).encode() + b'\n')
            if name == 'quit':
                return


class SmokeHarnessTests(unittest.TestCase):
    def setUp(self):
        spec = importlib.util.spec_from_file_location('engine_smoke', pathlib.Path(__file__).with_name('smoke.py'))
        self.smoke = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.smoke)
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.report = pathlib.Path(directory.name) / 'report.json'

    def run_smoke(self, fail=False):
        popen = subprocess.Popen

        def launch(argv, **kwargs):
            return popen([sys.executable, str(pathlib.Path(__file__).resolve()), '--fake-qemu'] +
                         (['--fail-qmp'] if fail else []) + argv[1:], **kwargs)

        argv = ['smoke.py', '--qemu', 'synthetic-qemu', '--out', str(self.report), '--graphics']
        with mock.patch.object(sys, 'argv', argv), mock.patch.object(subprocess, 'Popen', side_effect=launch):
            self.smoke.main()

    def test_verbose_renderer_reaches_qmp_and_quits(self):
        self.run_smoke()
        report = json.loads(self.report.read_text(encoding='utf-8'))
        self.assertTrue(report['apple_pv_device_realized'])
        self.assertTrue(report['qmp_pause_resume'])
        self.assertFalse(report['ios_boot_verified'])
        self.assertFalse(report['graphics_verified'])

    def test_failed_rerun_removes_report_and_keeps_diagnostics(self):
        self.report.write_text('{"qmp_pause_resume": true}', encoding='utf-8')
        diagnostics = io.StringIO()
        with contextlib.redirect_stderr(diagnostics), self.assertRaisesRegex(RuntimeError, 'QMP qmp_capabilities failed'):
            self.run_smoke(fail=True)
        self.assertFalse(self.report.exists())
        self.assertIn('synthetic renderer initialization failed', diagnostics.getvalue())


if __name__ == '__main__':
    if '--fake-qemu' in sys.argv:
        fake_qemu()
    else:
        unittest.main()
