"""Linux packaging contract. Uses temporary ELF fixtures, not Swift firmware."""
import hashlib
import io
import json
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch


def sha(path):
    with path.open('rb') as file:
        return hashlib.file_digest(file, 'sha256').hexdigest()


@unittest.skipUnless(sys.platform == 'linux' and shutil.which('patchelf') and shutil.which('cc'),
                     'requires Linux, patchelf and a C compiler')
class LinuxPackageTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        base = Path(tmp.name)
        self.work, self.output = base / 'work', base / 'output'
        self.work.mkdir()
        root = base / 'firmware'
        root.mkdir()
        (base / 'restore').mkdir()
        self.script = root / 'package-linux.py'
        shutil.copy2(Path(__file__).with_name(self.script.name), self.script)
        (root / 'sources.json').write_text('{"vphone-linux":{"commit":"test"}}')
        (root / 'README.md').write_text('fixture')
        (self.work / 'vphone-linux-test.tar.gz').touch()
        tool = self.work / 'vphone-linux-test/linux-create'
        primary = tool / '.build/out/out/Products/Release-linux-x86_64/sinapis-firmware'
        primary.parent.mkdir(parents=True)
        shutil.copy2('/usr/bin/true', primary)
        (tool / 'Package.resolved').touch()
        portable = self.work / 'portable'
        source = portable / '.build/checkouts/fixture'
        source.mkdir(parents=True)
        (source / 'LICENSE').write_text('fixture license')
        (source / 'Source.swift').touch()
        self.binary = portable / '.build/out/Products/Release-linux-x86_64/sinapis-firmware'
        self.binary.parent.mkdir(parents=True)
        # Only the second executable needs libz. Require a clean loader environment.
        subprocess.run(['cc', '-x', 'c', '-', '-o', self.binary, '-l:libz.so.1'], text=True, check=True,
                       input='#include <stdlib.h>\nextern const char *zlibVersion(void);\n'
                             'int main(void) { return !zlibVersion() || getenv("LD_TEST_BUILD"); }')
        self.build = {'binary_sha256': sha(self.binary), 'platform': 'linux', 'passed': True,
                      'passed_checks': ['elf-fixture'], 'failed_checks': []}

    def package(self, *, changed_checks=False):
        (self.work / 'portable-checks.json').write_text(json.dumps(self.build))
        run = subprocess.run

        def invoke(args, **kwargs):
            if len(args) < 2 or Path(args[1]).name != 'test_portable.py':
                if args[-1] == '--help':
                    kwargs['stdout'] = subprocess.DEVNULL
                return run(args, **kwargs)
            binary, report = Path(args[2]), Path(args[4])
            self.assertIn(' ', binary.parent.name)
            self.assertEqual(kwargs['env']['PATH'], '/usr/bin:/bin')
            self.assertNotIn('LD_TEST_BUILD', kwargs['env'])
            checks = ['different'] if changed_checks else self.build['passed_checks']
            report.write_text(json.dumps(dict(self.build, binary_sha256=sha(binary), passed_checks=checks)))
            return subprocess.CompletedProcess(args, 0)

        with (patch.object(sys, 'argv', [str(self.script), str(self.work), str(self.output)]),
              patch.dict(os.environ, {'LD_TEST_BUILD': '1'}),
              patch('urllib.request.urlopen', side_effect=lambda *a, **kw: io.BytesIO(b'fixture')),
              patch('subprocess.run', side_effect=invoke)):
            runpy.run_path(str(self.script), run_name='__main__')

    def test_package(self):
        self.package()
        destination = self.output / 'extracted runtime'
        with tarfile.open(self.output / 'sinapis-firmware-linux-amd64.tar.gz') as archive:
            archive.extractall(destination, filter='data')
        manifest = json.loads((destination / 'manifest.json').read_text())
        for name, digest in manifest['files'].items():
            self.assertEqual(sha(destination / name), digest, name)
        self.assertIn('sinapis-firmware', manifest['files'])
        self.assertIn('licenses/checkouts/fixture/LICENSE', manifest['files'])
        self.assertIn('lib/libz.so.1', manifest['files'])
        binary = destination / manifest['component_helper']
        self.assertEqual(sha(binary), sha(self.output / 'runtime' / binary.name))
        self.assertNotEqual(sha(binary), sha(self.binary))
        report = json.loads((destination / 'relocated-checks.json').read_text())
        self.assertEqual(report['binary_sha256'], sha(binary))
        self.assertIn(str(destination / 'lib/libz.so.1'),
                      subprocess.check_output(['ldd', binary], text=True))
        with tarfile.open(self.output / 'sinapis-firmware-source.tar.gz') as archive:
            self.assertIn('swift-dependencies/fixture/Source.swift', archive.getnames())
            self.assertFalse(any('.build' in name for name in archive.getnames()))

    def test_mismatched_build(self):
        self.build['binary_sha256'] = '0' * 64
        with self.assertRaisesRegex(SystemExit, 'does not match'):
            self.package()
        self.assertFalse(list(self.output.glob('*.tar.gz')))

    def test_changed_checks(self):
        with self.assertRaisesRegex(SystemExit, 'differ'):
            self.package(changed_checks=True)
        self.assertFalse(list(self.output.glob('*.tar.gz')))


if __name__ == '__main__':
    unittest.main()
