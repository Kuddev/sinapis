#!/usr/bin/env python3
"""Reject stale, wrong-platform or failed native publisher evidence."""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('engine_package', Path(__file__).with_name('package.py'))
package = importlib.util.module_from_spec(spec)
spec.loader.exec_module(package)


class DisplayGateTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.path = Path(self.directory.name) / 'display.json'
        self.report = {
            'schema': 1, 'test': 'synthetic-native-frame-publisher', 'passed': True, 'platform': 'win32',
            'sources': {name: package.digest(ROOT / name) for name in (
                'engine/framebus/display_probe.c', 'engine/qemu/ui/sinapis-display.c',
                'engine/qemu/ui/sinapis-d3d11.h',
                'engine/qemu/ui/sinapis-pixels.h', 'engine/qemu/include/ui/sinapis-display.h', 'engine/include/sinapis_frames.h',
                'scripts/ios-engine/display-test.py', 'scripts/ios-engine/tests/d3d11-shared.c')},
        }

    def load(self):
        self.path.write_text(json.dumps(self.report), encoding='utf-8')
        return package.load_display_report(ROOT, self.path)

    def test_matching_windows_report(self):
        self.assertEqual(self.load(), self.report)

    def test_failed_and_wrong_platform_reports(self):
        for key, value in [('passed', False), ('passed', 'true'), ('platform', 'linux'), ('schema', 2)]:
            with self.subTest(key=key, value=value):
                original = self.report[key]
                self.report[key] = value
                with self.assertRaises(SystemExit):
                    self.load()
                self.report[key] = original

    def test_stale_or_missing_source(self):
        for key in ('engine/include/sinapis_frames.h', 'scripts/ios-engine/tests/d3d11-shared.c'):
            with self.subTest(key=key):
                digest = self.report['sources'][key]
                self.report['sources'][key] = '0' * 64
                with self.assertRaises(SystemExit):
                    self.load()
                del self.report['sources'][key]
                with self.assertRaises(SystemExit):
                    self.load()
                self.report['sources'][key] = digest

    def test_failed_rerun_removes_previous_report(self):
        self.load()
        result = subprocess.run([sys.executable, str(ROOT / 'scripts/ios-engine/display-test.py'),
                                 '--build', self.directory.name, '--out', str(self.path)],
                                capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.path.exists())


if __name__ == '__main__':
    unittest.main()
