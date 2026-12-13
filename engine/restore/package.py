#!/usr/bin/env python3
"""Bundle the native restore executable, its shared-library closure and source provenance."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import zipfile

parser = argparse.ArgumentParser()
for name in ['build', 'prefix', 'deps', 'sources', 'output']:
    parser.add_argument('--' + name, type=Path, required=True)
parser.add_argument('--system-prefix', type=Path, default=None)
parser.add_argument('--platform', default='windows-amd64' if sys.platform == 'win32' else 'linux-amd64')
args = parser.parse_args()

root = Path(__file__).resolve().parent
stage = args.output / 'restore-runtime'
if stage.exists():
    raise SystemExit('Restore package staging already exists')
stage.mkdir(parents=True)

is_windows = args.platform.startswith('windows-')
suffix = '.exe' if is_windows else ''
queue = []
for base in ['sinapis-restore-core', 'sinapis-restore', 'sinapis-irecovery-probe']:
    name = base + suffix
    target = stage / name
    shutil.copy2(args.build / name, target)
    queue.append(target)

if is_windows:
    if args.system_prefix is None:
        raise SystemExit('--system-prefix is required for Windows packaging')
    msys = args.system_prefix
    libraries = {p.name.lower(): p for prefix in [msys, args.prefix] for p in (prefix / 'bin').glob('*.dll')}
    system = Path(os.environ.get('SystemRoot', 'C:/Windows')) / 'System32'
    copied = set()
    while queue:
        binary = queue.pop()
        output = subprocess.check_output(['llvm-objdump', '-p', str(binary)], text=True)
        for name in re.findall(r'DLL Name:\s*(\S+)', output, re.I):
            key = name.lower()
            if key in copied:
                continue
            if key in libraries:
                copied.add(key)
                target = stage / libraries[key].name
                shutil.copy2(libraries[key], target)
                queue.append(target)
            elif not key.startswith(('api-ms-win-', 'ext-ms-win-')) and not (system / name).is_file():
                raise SystemExit('Unresolved restore DLL: ' + name)
else:
    lib_dir = stage / 'lib'
    prefix_lib = args.prefix / 'lib'
    if prefix_lib.is_dir():
        for lib in prefix_lib.glob('*.so*'):
            if lib.is_file() and not lib.is_symlink():
                lib_dir.mkdir(exist_ok=True)
                shutil.copy2(lib, lib_dir / lib.name)
    if lib_dir.is_dir() and shutil.which('patchelf'):
        for binary in queue:
            subprocess.check_call(['patchelf', '--set-rpath', '$ORIGIN/lib', str(binary)])

licenses = stage / 'licenses'
licenses.mkdir()
for name in ['NOTICE', 'README.md']:
    shutil.copy2(root / name, stage / name)
license_prefixes = [args.prefix]
if args.system_prefix is not None:
    license_prefixes.insert(0, args.system_prefix)
for prefix in license_prefixes:
    for directory in (prefix / 'share/licenses').glob('*'):
        if directory.is_dir():
            shutil.copytree(directory, licenses / directory.name, dirs_exist_ok=True)
for directory in args.deps.iterdir():
    if directory.is_dir():
        for name in ['COPYING', 'COPYING.LESSER', 'LICENSE', 'LICENSE.txt']:
            file = directory / name
            if file.is_file():
                target = licenses / directory.name
                target.mkdir(exist_ok=True)
                shutil.copy2(file, target / name)
for file in args.sources.rglob('*'):
    if file.is_file() and file.name.upper() in ['COPYING', 'LICENSE', 'NOTICE']:
        target = licenses / 'restore-source' / file.relative_to(args.sources)
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(file, target)

def sha(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()

manifest = {
    'schema': 1,
    'component': 'sinapis-restore',
    'platform': args.platform,
    'ios_restore_verified': False,
    'files': {str(p.relative_to(stage)).replace('\\', '/'): sha(p) for p in stage.rglob('*') if p.is_file()},
    'sources': json.loads((root / 'sources.json').read_text()),
    'dependencies': json.loads((root / 'dependencies.json').read_text()),
    'tss_trust': json.loads((root / 'tss-trust.json').read_text()),
}
(stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
archive = args.output / f'sinapis-native-restore-{args.platform}.zip'
with zipfile.ZipFile(archive, 'w', zipfile.ZIP_DEFLATED) as z:
    for p in stage.rglob('*'):
        if p.is_file():
            z.write(p, p.relative_to(stage))
source_archive = args.output / 'sinapis-native-restore-source.zip'
with zipfile.ZipFile(source_archive, 'w', zipfile.ZIP_DEFLATED) as z:
    for base, label in [(root, 'sinapis-build'), (args.sources, 'upstream'), (args.build / 'restore', 'patched-restore')]:
        for p in base.rglob('*'):
            if p.is_file() and '__pycache__' not in p.parts:
                z.write(p, Path(label) / p.relative_to(base))
    for p in args.deps.glob('*.tar.gz'):
        z.write(p, Path('dependencies') / p.name)
    z.write(args.build / 'libirecovery.c', 'patched-libirecovery.c')
    z.write(args.deps / 'libtatsu/src/tss.c', 'patched-libtatsu/tss.c')
(args.output / 'SHA256SUMS.txt').write_text(''.join(f'{sha(p)}  {p.name}\n' for p in [archive, source_archive]), encoding='utf-8')
print(archive)
