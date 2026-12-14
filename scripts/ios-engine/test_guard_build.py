import importlib.util
from pathlib import Path
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('guard', Path(__file__).with_name('guard-build.py'))
guard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guard)


@unittest.skipUnless(sys.platform.startswith('linux'), 'requires Linux process groups')
class GuardTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        self.parent = root / 'slice'
        self.child = self.parent / 'build'
        self.child.mkdir(parents=True)
        membership = root / 'membership'
        membership.write_text('0::/slice/build\n')
        (self.parent / 'memory.max').write_text(str(12 * guard.MIB))
        self.counter = self.parent / 'memory.current'
        self.counter.write_text(str(10 * guard.MIB))
        (self.child / 'memory.max').write_text('max\n')
        self.paths = list(guard.groups(membership, root))

    def test_limits(self):
        self.assertEqual(guard.headroom(self.paths), (2 * guard.MIB, self.parent))
        (self.child / 'memory.max').write_text(str(5 * guard.MIB))
        (self.child / 'memory.current').write_text(str(4 * guard.MIB))
        self.assertEqual(guard.headroom(self.paths), (guard.MIB, self.child))

    def test_bounded_cache_credit(self):
        stat = self.parent / 'memory.stat'
        stat.write_text('file 9000\nshmem 7000\ninactive_file 3000\n'
                        'file_dirty 100\nfile_writeback 400\n')
        self.assertEqual(guard.headroom(self.paths)[0], 2 * guard.MIB)
        self.assertEqual(guard.headroom(self.paths, 500)[0], 2 * guard.MIB + 500)
        self.assertEqual(guard.headroom(self.paths, 9000)[0], 2 * guard.MIB + 1500)
        stat.write_text('file 9000\nshmem 7000\n')
        self.assertEqual(guard.headroom(self.paths, 9000)[0], 2 * guard.MIB)

    def test_no_limit(self):
        (self.parent / 'memory.max').write_text('max')
        with self.assertRaises(RuntimeError):
            guard.run(['unreachable'], guard.MIB, self.paths)

    def test_preflight(self):
        self.assertEqual(guard.run(['unreachable'], 2 * guard.MIB, self.paths), 125)

    def test_exit_status(self):
        self.assertEqual(guard.run([sys.executable, '-c', 'exit(42)'], guard.MIB, self.paths), 42)

    def test_pressure(self):
        command = [sys.executable, '-c',
                   'import time, sys, pathlib; p=pathlib.Path(sys.argv[1]); '
                   'tmp=p.with_suffix(".tmp"); tmp.write_text(str(11<<20)); '
                   'tmp.replace(p); time.sleep(3)', str(self.counter)]
        self.assertEqual(guard.run(command, guard.MIB, self.paths), 125)
