#!/usr/bin/env python3
"""Bundle the tested native component helper with its DLLs and matching source."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import urllib.request
import zipfile


def sha(path):
    with path.open('rb') as file:
        return hashlib.file_digest(file, 'sha256').hexdigest()


def main():
    parser = argparse.ArgumentParser()
    for name in ['work', 'dependencies', 'vcpkg', 'output']:
        parser.add_argument('--' + name, type=Path, required=True)
    args = parser.parse_args()
    root = Path(__file__).resolve().parent
    stage = args.output / 'runtime'
    stage.mkdir(parents=True, exist_ok=False)
    binary = Path((args.work / 'binary-path.txt').read_text(encoding='utf-8-sig').strip())
    report = json.loads((args.work / 'portable-checks.json').read_text(encoding='utf-8'))
    if report['binary_sha256'] != sha(binary) or report['platform'] != 'win32' or not report['passed']:
        raise SystemExit('Windows component validation report does not match the binary')
    shutil.copy2(binary, stage / binary.name)
    swift = Path(shutil.which('swift')).resolve()
    swift_root = next((p for p in swift.parents if p.name.lower() == 'swift'), None)
    if swift_root is None:
        raise SystemExit('Cannot locate the installed Swift runtime root: ' + str(swift))
    candidates = [args.dependencies / 'bin', swift_root]
    redist = os.environ.get('VCToolsRedistDir')
    if redist:
        candidates.extend((Path(redist) / 'x64').glob('Microsoft.VC*.CRT'))
    libraries = {}
    for directory in candidates:
        for path in directory.rglob('*.dll'):
            # Swift installs x86_64 and ARM64 SDKs. Only x86_64 is distributable here.
            if any(part.lower() in ('arm64', 'aarch64', 'x86', 'i686') for part in path.parts):
                continue
            libraries.setdefault(path.name.lower(), path)
    system = Path(os.environ['SystemRoot']) / 'System32'
    queue = [stage / binary.name]
    copied = set()
    while queue:
        path = queue.pop()
        output = subprocess.check_output(['dumpbin', '/dependents', str(path)], text=True)
        for name in re.findall(r'^\s+([\w.+-]+\.dll)\s*$', output, re.M | re.I):
            key = name.lower()
            if key in copied:
                continue
            if key in libraries:
                source = libraries[key]
                target = stage / source.name
                shutil.copy2(source, target)
                copied.add(key)
                queue.append(target)
            elif not key.startswith(('api-ms-win-', 'ext-ms-win-')) and not (system / name).is_file():
                raise SystemExit('Unresolved firmware DLL: ' + name)
    licenses = stage / 'licenses'
    licenses.mkdir()
    pins = json.loads((root / 'sources.json').read_text(encoding='utf-8'))
    for name, pin in pins.items():
        tree = args.work / (name + '-' + pin['commit'])
        for path in list(tree.glob('*LICENSE*')) + list(tree.glob('COPYING*')):
            if path.is_file():
                shutil.copy2(path, licenses / (name + '-' + path.name))
    for path in (args.dependencies / 'share').glob('*/copyright'):
        shutil.copy2(path, licenses / (path.parent.name + '-copyright'))
    for directory in [args.work / 'portable/Vendor', args.work / 'portable/.build/checkouts']:
        for path in directory.rglob('*'):
            if path.is_file() and path.name.upper().startswith(('LICENSE', 'COPYING', 'NOTICE')) and '.git' not in path.parts:
                target = licenses / directory.name / path.relative_to(directory)
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(path, target)
    for project, filename in [('swift', 'LICENSE.txt'), ('swift-corelibs-foundation', 'LICENSE'), ('swift-foundation', 'LICENSE.md'), ('swift-corelibs-libdispatch', 'LICENSE')]:
        url = f'https://raw.githubusercontent.com/swiftlang/{project}/swift-6.4.1-RELEASE/{filename}'
        with urllib.request.urlopen(url, timeout=30) as response:
            (licenses / (project + '-LICENSE.txt')).write_bytes(response.read())
    shutil.copy2(root / 'README.md', stage / 'README.md')
    shutil.copy2(args.work / 'portable-checks.json', stage / 'build-checks.json')
    shutil.copy2(args.work / 'swift-version.txt', stage / 'swift-version.txt')
    # Re-run every transformation from a moved directory with only Windows on PATH.
    moved = args.output / 'relocated firmware 芥子'
    stage.rename(moved)
    env = {key: value for key, value in os.environ.items()
           if key.upper() not in ('PATH', 'SDKROOT', 'LIB', 'INCLUDE', 'SWIFTFLAGS')}
    env['PATH'] = str(system)
    subprocess.run([sys.executable, str(root / 'test_portable.py'), str((moved / binary.name).resolve()),
                    '--report', str((moved / 'relocated-checks.json').resolve())],
                   env=env, cwd=args.output, check=True)
    stage = moved
    manifest = {
        'schema': 1, 'platform': 'windows-amd64', 'component': 'sinapis-firmware-components',
        'sources': pins, 'swift': '6.4.1',
        'vcpkg': json.loads((root / 'portable/vcpkg.json').read_text(encoding='utf-8')),
        'operations': ['im4p-create', 'im4p-extract', 'im4p-repack', 'patch-component'],
        'components': ['txm', 'ibss', 'ibec', 'kernel-base', 'kernel-cfw'],
        'synthetic_component_checks_verified': True, 'relocated_runtime_verified': True,
        'firmware_prepare_verified': False, 'firmware_restore_verified': False,
        'files': {p.relative_to(stage).as_posix(): sha(p) for p in sorted(stage.rglob('*')) if p.is_file()},
    }
    (stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
    runtime = args.output / 'sinapis-firmware-windows-amd64.zip'
    source = args.output / 'sinapis-firmware-windows-source.zip'
    with zipfile.ZipFile(runtime, 'w', zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(stage.rglob('*')):
            if path.is_file():
                archive.write(path, path.relative_to(stage))
    with zipfile.ZipFile(source, 'w', zipfile.ZIP_DEFLATED) as archive:
        for name, pin in pins.items():
            path = args.work / (name + '-' + pin['commit'] + '.tar.gz')
            archive.write(path, 'upstream/' + path.name)
        for directory, label in [(root, 'sinapis-build'), (args.work / 'portable', 'staged'),
                                 (args.work / 'portable/.build/checkouts', 'swift-dependencies'),
                                 (args.vcpkg / 'downloads', 'c-dependency-archives'),
                                 (args.vcpkg / 'ports', 'vcpkg-ports')]:
            for path in sorted(directory.rglob('*')):
                relative = path.relative_to(directory)
                if not path.is_file() or any(part in ('.git', '.build', '__pycache__', 'tools') for part in relative.parts):
                    continue
                archive.write(path, Path(label) / relative)
        archive.writestr('vcpkg-commit.txt', manifest['vcpkg']['builtin-baseline'] + '\n')
    (args.output / 'SHA256SUMS').write_text(''.join(f'{sha(path)}  {path.name}\n' for path in [runtime, source]), encoding='utf-8')
    print(runtime)


if __name__ == '__main__':
    main()
