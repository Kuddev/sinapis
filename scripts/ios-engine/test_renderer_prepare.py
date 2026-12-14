"""Renderer patches may overlap and may be appended to a prepared build tree."""
from pathlib import Path
import subprocess
import tempfile
import unittest

from renderer.prepare import OBSERVATIONS, apply_series, stage


class RendererPrepareTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.source = Path(tmp.name)
        self.git('init', '-q')
        self.git('config', 'core.autocrlf', 'false')
        self.file = self.source / 'display.rs'
        self.file.write_bytes(b'old\n')
        self.git('add', 'display.rs')
        self.git('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid',
                 'commit', '--no-gpg-sign', '-qm', 'base')
        self.patches = []
        for n, (old, new) in enumerate([('old', 'first'), ('first', 'second'), ('second', 'third')]):
            patch = self.source / f'{n}.patch'
            patch.write_bytes(('--- a/display.rs\r\n+++ b/display.rs\r\n'
                               f'@@ -1 +1 @@\r\n-{old}\r\n+{new}\r\n').encode())
            self.patches.append(patch)

    def git(self, *args):
        return subprocess.check_output(['git', *args], cwd=self.source)

    def test_repeated_and_extended_series_preserves_index(self):
        (self.source / 'other').write_bytes(b'local')
        self.git('add', 'other')
        before = self.git('write-tree')
        for n in (2, 2, 3, 3):
            apply_series(self.source, self.patches[:n])
            self.assertEqual(self.file.read_bytes(), b'second\n' if n == 2 else b'third\n')
            self.assertEqual(self.git('write-tree'), before)

    def test_development_checkout_skips_only_recorded_observations(self):
        observations = self.source / OBSERVATIONS
        observations.mkdir(parents=True)
        shard = Path(OBSERVATIONS) / 'vulkan.jsonl'
        case = Path(OBSERVATIONS).parent / 'cases' / 'test.json'
        (self.source / case).parent.mkdir()
        for path in (shard, case):
            (self.source / path).write_bytes(b'{}')
            self.git('add', str(path))
        self.git('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid',
                 'commit', '--no-gpg-sign', '-qm', 'validation data')
        pin = {'url': self.source.as_uri(), 'commit': self.git('rev-parse', 'HEAD').strip().decode()}
        with tempfile.TemporaryDirectory() as tmp:
            here = Path(tmp)
            src = here / 'dev/metal2vulkan'
            patches = here / 'patches/metal2vulkan'
            patches.mkdir(parents=True)
            (patches / '001.patch').write_bytes(self.patches[0].read_bytes())
            for _ in range(2):
                stage(src, pin, here)
                self.assertFalse((src / shard).exists())
                self.assertEqual((src / case).read_bytes(), b'{}')
                self.assertEqual((src / 'display.rs').read_bytes(), b'first\n')
            with self.assertRaisesRegex(SystemExit, 'Full source'):
                stage(src, pin, here, full_source=True)
            full = here / 'full/metal2vulkan'
            stage(full, pin, here, full_source=True)
            self.assertEqual((full / shard).read_bytes(), b'{}')
            stage(full, pin, here)
            self.assertEqual((full / shard).read_bytes(), b'{}')
            other = here / 'dev/reims-vgpu'
            stage(other, pin, here)
            self.assertEqual((other / shard).read_bytes(), b'{}')

    def test_conflict_does_not_overwrite_edits(self):
        self.file.write_bytes(b'local change\n')
        with self.assertRaises(subprocess.CalledProcessError):
            apply_series(self.source, self.patches)
        self.assertEqual(self.file.read_bytes(), b'local change\n')


if __name__ == '__main__':
    unittest.main()
