#!/usr/bin/env python3
"""Package the verified native core and the exact modified source together."""
import argparse
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import tarfile
import zipfile


def digest(path):
    with path.open('rb') as file:
        return hashlib.file_digest(file, 'sha256').hexdigest()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--repo', type=pathlib.Path, required=True)
    parser.add_argument('--work', type=pathlib.Path, required=True)
    parser.add_argument('--prefix', type=pathlib.Path, required=True)
    parser.add_argument('--out', type=pathlib.Path, required=True)
    args = parser.parse_args()
    sources = json.loads((args.repo / 'scripts/ios-engine/sources.json').read_text(encoding='utf-8'))
    smoke = json.loads((args.work / 'smoke.json').read_text(encoding='utf-8'))
    transport = json.loads((args.work / 'vsock-smoke.json').read_text(encoding='utf-8'))
    malformed_rx = json.loads((args.work / 'vsock-malformed-rx.json').read_text(encoding='utf-8'))
    if not smoke.get('qmp_pause_resume') or not smoke.get('native_process'):
        raise SystemExit('Native QMP smoke gate did not pass.')
    if not smoke.get('windows_section_memory_realized'):
        raise SystemExit('Windows shared section memory gate did not pass.')
    if not transport.get('passed') or not malformed_rx.get('passed'):
        raise SystemExit('Native virtqueue transport gate did not pass.')
    stage = args.work / 'package'
    if stage.exists():
        raise SystemExit('Package staging directory already exists; use a fresh build directory.')
    stage.mkdir()
    queue = []
    for name in ['qemu-system-aarch64.exe', 'qemu-img.exe']:
        target = stage / name
        shutil.copy2(args.work / 'build' / name, target)
        queue.append(target)
    libraries = {p.name.lower(): p for p in (args.prefix / 'bin').glob('*.dll')}
    system = pathlib.Path(os.environ.get('SystemRoot', 'C:/Windows')) / 'System32'
    copied = set()
    while queue:
        binary = queue.pop()
        output = subprocess.check_output(['llvm-objdump', '-p', str(binary)], text=True)
        for name in re.findall(r'DLL Name:\s*(\S+)', output, re.IGNORECASE):
            lower = name.lower()
            if lower in copied:
                continue
            if lower in libraries:
                copied.add(lower)
                target = stage / libraries[lower].name
                shutil.copy2(libraries[lower], target)
                queue.append(target)
            elif not lower.startswith(('api-ms-win-', 'ext-ms-win-')) and not (system / name).is_file():
                raise SystemExit(f'Unresolved native DLL dependency: {name}')
    license_dir = stage / 'licenses'
    license_dir.mkdir()
    shutil.copy2(args.work / 'qemu/COPYING', license_dir / 'QEMU-COPYING')
    shutil.copy2(args.work / 'lzfse/LICENSE', license_dir / 'LZFSE-LICENSE')
    for directory in (args.prefix / 'share/licenses').glob('*'):
        if directory.is_dir():
            shutil.copytree(directory, license_dir / directory.name)
    shutil.copy2(args.repo / 'scripts/ios-engine/README.md', stage / 'README.md')
    shutil.copy2(args.work / 'smoke.json', stage / 'smoke.json')
    shutil.copy2(args.work / 'vsock-smoke.json', stage / 'vsock-smoke.json')
    shutil.copy2(args.work / 'vsock-malformed-rx.json', stage / 'vsock-malformed-rx.json')
    sources['files'] = {p.name: digest(p) for p in stage.iterdir() if p.is_file()}
    sources['patches'] = {p.name: digest(p) for p in (args.repo / 'scripts/ios-engine/patches').glob('*.patch')}
    sources['msys2_packages'] = subprocess.check_output(['pacman', '-Q'], text=True).splitlines()
    (stage / 'manifest.json').write_text(json.dumps(sources, indent=2) + '\n', encoding='utf-8')
    args.out.mkdir(parents=True, exist_ok=True)
    binary_archive = args.out / 'sinapis-engine-ios-windows-amd64-core.zip'
    with zipfile.ZipFile(binary_archive, 'w', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for file in sorted(stage.rglob('*')):
            if file.is_file():
                archive.write(file, file.relative_to(stage))
    if binary_archive.stat().st_size > 500_000_000:
        raise SystemExit('Native core archive exceeds the 500 MB gate.')
    source_archive = args.out / 'sinapis-engine-ios-native-source.tar.gz'
    with tarfile.open(source_archive, 'w:gz') as archive:
        for file in sorted((args.work / 'qemu').rglob('*')):
            relative = file.relative_to(args.work / 'qemu')
            if '.git' in relative.parts or file.is_symlink():
                continue
            if file.is_file():
                archive.add(file, arcname=pathlib.PurePosixPath('qemu') / relative)
        archive.add(args.repo / 'scripts/ios-engine', arcname='sinapis-build')
        for file in sorted((args.work / 'lzfse').rglob('*')):
            relative = file.relative_to(args.work / 'lzfse')
            if '.git' not in relative.parts and file.is_file() and not file.is_symlink():
                archive.add(file, arcname=pathlib.PurePosixPath('lzfse') / relative)
        overlay = args.repo / 'engine/qemu'
        if overlay.is_dir():
            archive.add(overlay, arcname='sinapis-overlay')
    sums = ''.join(f'{digest(p)}  {p.name}\n' for p in [binary_archive, source_archive])
    (args.out / 'SHA256SUMS.txt').write_text(sums, encoding='utf-8')


if __name__ == '__main__':
    main()
