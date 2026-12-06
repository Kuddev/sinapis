#!/usr/bin/env python3
"""Exercise the native worker against a freshly formatted, empty APFS image."""
import argparse
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import unittest


def request(operation, name='/', payload=b'', mode=0):
    name = name.encode('utf-8')
    return struct.pack('<IIIQ', operation, len(name), mode, len(payload)) + name + payload


def responses(data):
    result = []
    while data:
        if len(data) < 12:
            raise AssertionError('truncated response header')
        status, length = struct.unpack('<iQ', data[:12])
        if length > len(data) - 12:
            raise AssertionError('truncated response body')
        result.append((status, data[12:12 + length]))
        data = data[12 + length:]
    return result


class ImageTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='sinapis-apfs-')
        self.addCleanup(temporary.cleanup)
        self.image = Path(temporary.name) / 'prepared image 芥子.apfs'
        shutil.copyfile(self.fixture, self.image)

    def run_worker(self, data, mode='write', success=True):
        result = subprocess.run([str(self.helper), 'session', str(self.image), mode],
                                input=data, capture_output=True, timeout=30)
        diagnostics = result.stderr.decode('utf-8', errors='replace')[-4000:]
        if success:
            self.assertEqual(result.returncode, 0, diagnostics)
        else:
            self.assertNotEqual(result.returncode, 0, diagnostics)
        return responses(result.stdout)

    def test_files_survive_close_and_reopen(self):
        content = bytes(range(256)) * 600
        result = self.run_worker(
            request(4, '/usr', mode=0o755) +
            request(4, '/usr/bin', mode=0o755) +
            request(3, '/usr/bin/agent', content, 0o755) +
            request(5, '/tools', b'/usr/bin') +
            request(2, '/tools/agent') + request(1, '/usr/bin/agent'))
        self.assertEqual([status for status, _ in result], [0] * 6)
        self.assertEqual(result[4][1], content)
        metadata = result[5][1]
        self.assertEqual(len(metadata), 24)
        self.assertEqual(struct.unpack_from('<I', metadata)[0], 0o100755)
        self.assertEqual(struct.unpack_from('<Q', metadata, 16)[0], len(content))
        self.assertEqual(self.run_worker(request(2, '/usr/bin/agent'), 'read'), [(0, content)])
        self.assertEqual(self.run_worker(request(6, '/tools') + request(6, '/usr/bin/agent')),
                         [(0, b''), (0, b'')])
        self.assertEqual(self.run_worker(request(2, '/usr/bin/agent'), 'read'), [(-2, b'')])

    def test_missing_path_does_not_corrupt_next_response(self):
        result = self.run_worker(request(2, '/missing') + request(1), 'read')
        self.assertEqual(result[0], (-2, b''))
        self.assertEqual(result[1][0], 0)
        self.assertEqual(struct.unpack_from('<I', result[1][1])[0] & 0o170000, 0o040000)

    def test_readonly_image_rejects_writes(self):
        self.assertEqual(self.run_worker(request(4, '/new', mode=0o755), 'read'), [(-30, b'')])
        self.assertEqual(self.run_worker(request(1, '/new'), 'read'), [(-2, b'')])

    def test_invalid_paths_are_rejected(self):
        for name in ['relative', '/../outside', '/usr/../outside', '/file\x00suffix', '/a\\b']:
            with self.subTest(name=name):
                self.assertEqual(self.run_worker(request(4, name, mode=0o755), success=False), [])

    def test_truncated_request_is_rejected(self):
        self.assertEqual(self.run_worker(request(1)[:-1], success=False), [])

    def test_oversized_content_is_rejected(self):
        data = struct.pack('<IIIQ', 3, 5, 0o600, (8 << 30) + 1) + b'/file'
        self.assertEqual(self.run_worker(data, success=False), [])

    def test_damaged_image_is_rejected(self):
        self.image.write_bytes(b'authored invalid APFS image')
        self.assertEqual(self.run_worker(request(1), success=False), [])


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--helper', type=Path, required=True)
    parser.add_argument('--image', type=Path, required=True)
    args = parser.parse_args()
    ImageTests.helper, ImageTests.fixture = args.helper.resolve(), args.image.resolve()
    unittest.main(argv=[__file__], verbosity=2)
