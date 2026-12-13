#!/usr/bin/env python3
"""Exercise the actual native frame publisher with deterministic QMP/clock seams."""
import argparse
import hashlib
import json
from pathlib import Path
import shlex
import subprocess
import sys

parser = argparse.ArgumentParser()
parser.add_argument('--build', type=Path, required=True)
parser.add_argument('--out', type=Path, required=True)
args = parser.parse_args()
report = args.out.resolve()
# A failed rerun must not leave an earlier success available to the packager.
report.unlink(missing_ok=True)
repo = Path(__file__).resolve().parents[2]
build = args.build.resolve()
commands = json.loads((build / 'compile_commands.json').read_text(encoding='utf-8'))
command = next(c for c in commands if c['file'].replace('\\', '/').endswith('/ui/sinapis-display.c'))
argv = command.get('arguments') or shlex.split(command['command'])
flags = []
i = 1
while i < len(argv):
    arg = argv[i]
    if arg in ('-o', '-MF', '-MQ', '-MT'):
        i += 2
    elif arg in ('-MD', '-MMD', '-c'):
        i += 1
    elif arg.replace('\\', '/').endswith('/ui/sinapis-display.c'):
        i += 1
    else:
        flags.append(arg)
        i += 1
libs = shlex.split(subprocess.check_output(['pkg-config', '--libs', 'glib-2.0', 'pixman-1'], text=True))


def run_probe(name, files, *options):
    binary = build / (name + ('.exe' if sys.platform == 'win32' else ''))
    subprocess.run([argv[0], '-iquote', str(repo / 'engine/qemu/include'), *flags,
                    *(str(repo / file) for file in files), *libs, '-o', str(binary)],
                   cwd=build, check=True)
    subprocess.run([str(binary), *options], cwd=build, check=True)


run_probe('sinapis-display-test', ['engine/framebus/display_probe.c', 'engine/qemu/ui/sinapis-display.c'])
# The two-device round trip needs a real Windows adapter; CI checks the contract on every host.
run_probe('sinapis-shared-test', ['scripts/ios-engine/tests/d3d11-shared.c'], '--contract')
sources = ['engine/framebus/display_probe.c', 'engine/qemu/ui/sinapis-display.c',
           'engine/qemu/ui/sinapis-d3d11.h',
           'engine/qemu/ui/sinapis-pixels.h', 'engine/qemu/include/ui/sinapis-display.h', 'engine/include/sinapis_frames.h',
           'scripts/ios-engine/display-test.py', 'scripts/ios-engine/tests/d3d11-shared.c']
result = {
    'schema': 1,
    'test': 'synthetic-native-frame-publisher',
    'platform': sys.platform,
    'passed': True,
    'sources': {name: hashlib.sha256((repo / name).read_bytes()).hexdigest() for name in sources},
}
report.write_text(json.dumps(result, indent=2) + '\n', encoding='utf-8')
