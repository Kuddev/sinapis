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
import sys
import tarfile
import zipfile


def digest(path):
    with path.open('rb') as file:
        return hashlib.file_digest(file, 'sha256').hexdigest()


def load_display_report(repo, path):
    report = json.loads(path.read_text(encoding='utf-8'))
    if (report.get('schema') != 1 or report.get('passed') is not True or
            report.get('test') != 'synthetic-native-frame-publisher' or
            report.get('platform') != 'win32'):
        raise SystemExit('Native Windows frame publisher gate did not pass.')
    inputs = ['engine/framebus/display_probe.c', 'engine/qemu/ui/sinapis-display.c',
              'engine/qemu/ui/sinapis-d3d11.h',
              'engine/qemu/ui/sinapis-pixels.h', 'engine/qemu/include/ui/sinapis-display.h', 'engine/include/sinapis_frames.h',
              'scripts/ios-engine/display-test.py', 'scripts/ios-engine/tests/d3d11-shared.c']
    expected = {name: digest(repo / name) for name in inputs}
    if report.get('sources') != expected:
        raise SystemExit('Native frame publisher report does not match the packaged source.')
    return report


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--repo', type=pathlib.Path, required=True)
    parser.add_argument('--work', type=pathlib.Path, required=True)
    parser.add_argument('--prefix', type=pathlib.Path, required=True)
    parser.add_argument('--renderer', type=pathlib.Path, required=True)
    parser.add_argument('--renderer-artifact', type=pathlib.Path, required=True)
    parser.add_argument('--out', type=pathlib.Path, required=True)
    args = parser.parse_args()
    sources = json.loads((args.repo / 'scripts/ios-engine/sources.json').read_text(encoding='utf-8'))
    smoke = json.loads((args.work / 'smoke.json').read_text(encoding='utf-8'))
    transport = json.loads((args.work / 'vsock-smoke.json').read_text(encoding='utf-8'))
    malformed_rx = json.loads((args.work / 'vsock-malformed-rx.json').read_text(encoding='utf-8'))
    load_display_report(args.repo, args.work / 'display-smoke.json')
    graphics = json.loads((args.work / 'apple-pv-smoke.json').read_text(encoding='utf-8'))
    if not graphics.get('apple_pv_device_realized') or not graphics.get('windows_section_memory_realized'):
        raise SystemExit('Native Windows Apple-PV device gate did not pass.')
    pins = json.loads((args.repo / 'scripts/ios-engine/windows-graphics.json').read_text(encoding='utf-8'))
    renderer = json.loads((args.renderer / 'manifest.json').read_text(encoding='utf-8'))
    for kind in ('runtime', 'source'):
        if digest(args.renderer_artifact / pins['renderer'][kind]) != pins['renderer'][kind + '_sha256']:
            raise SystemExit(f'Renderer {kind} archive does not match its pin.')
    library = args.renderer / 'bin/reims_vgpu_c.dll'
    if digest(library) != renderer.get('library_sha256'):
        raise SystemExit('Renderer DLL does not match its manifest.')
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
    shutil.copy2(library, stage / library.name)
    queue.append(stage / library.name)
    # ash loads Vulkan at runtime, so it is absent from the PE import table.
    loader = stage / 'vulkan-1.dll'
    shutil.copy2(args.prefix / 'bin' / loader.name, loader)
    queue.append(loader)
    libraries = {p.name.lower(): p for p in (args.prefix / 'bin').glob('*.dll')}
    system = pathlib.Path(os.environ.get('SystemRoot', 'C:/Windows')) / 'System32'
    copied = {library.name.lower(), loader.name.lower()}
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
            elif lower.startswith(('vcruntime140', 'msvcp140')) or lower == 'concrt140.dll':
                # These are the Visual C++ redistributable, not Windows API DLLs.
                target = stage / name
                shutil.copy2(system / name, target)
                copied.add(lower)
                queue.append(target)
            elif not lower.startswith(('api-ms-win-', 'ext-ms-win-')) and not (system / name).is_file():
                raise SystemExit(f'Unresolved native DLL dependency: {name}')
    license_dir = stage / 'licenses'
    license_dir.mkdir()
    shutil.copy2(args.work / 'qemu/COPYING', license_dir / 'QEMU-COPYING')
    shutil.copy2(args.work / 'lzfse/LICENSE', license_dir / 'LZFSE-LICENSE')
    for name in ('LICENSE', 'NOTICE'):
        shutil.copy2(args.renderer / name, license_dir / ('renderer-' + name))
    (license_dir / 'VC-Runtime.txt').write_text(
        'Microsoft Visual C++ Runtime (x64), copied from the Windows build host.\n'
        'Redistributable licensing: https://visualstudio.microsoft.com/license-terms/\n', encoding='utf-8')
    for directory in (args.prefix / 'share/licenses').glob('*'):
        if directory.is_dir():
            shutil.copytree(directory, license_dir / directory.name)
    shutil.copy2(args.repo / 'scripts/ios-engine/README.md', stage / 'README.md')
    shutil.copy2(args.work / 'smoke.json', stage / 'smoke.json')
    shutil.copy2(args.work / 'vsock-smoke.json', stage / 'vsock-smoke.json')
    shutil.copy2(args.work / 'vsock-malformed-rx.json', stage / 'vsock-malformed-rx.json')
    shutil.copy2(args.work / 'display-smoke.json', stage / 'display-smoke.json')
    shutil.copy2(args.work / 'apple-pv-smoke.json', stage / 'apple-pv-smoke.json')
    shutil.copy2(args.renderer / 'manifest.json', stage / 'renderer-manifest.json')
    # Exercise the relocated package without build-tool DLL search paths. The
    # pinned CPU Vulkan driver remains explicit and is not shipped to users.
    clean_env = dict(os.environ, PATH=str(system))
    for graphics_mode, name in [(False, 'relocated-smoke.json'), (True, 'relocated-apple-pv-smoke.json')]:
        command = [sys.executable, str(args.repo / 'scripts/ios-engine/smoke.py'),
                   '--qemu', str(stage / 'qemu-system-aarch64.exe'), '--out', str(stage / name)]
        if graphics_mode:
            command.append('--graphics')
        subprocess.run(command, cwd=stage, env=clean_env, check=True)
    sources['renderer'] = pins['renderer']
    sources['test_driver'] = pins['test_driver']
    sources['capabilities'].update(apple_pv_device_verified=True, graphics=True,
                                   frames_shm=True, input_touch=True)
    sources['capability_status']['graphics'] = {
        'state': 'implemented',
        'verification': 'Native Windows Apple-PV initialization, shared frame publisher and relocated-package gates passed; real iOS validation pending.',
    }
    sources['capability_status']['input_touch'] = {
        'state': 'implemented',
        'verification': 'QMP absolute touch through the built-in USB touchscreen; real iOS GUI clicks verified on Linux, Windows guest validation pending.',
    }
    sources['files'] = {p.name: digest(p) for p in stage.iterdir() if p.is_file()}
    sources['patches'] = {p.name: digest(p) for p in (args.repo / 'scripts/ios-engine/patches').glob('*.patch')}
    sources['msys2_packages'] = subprocess.check_output(['pacman', '-Q'], text=True).splitlines()
    (stage / 'manifest.json').write_text(json.dumps(sources, indent=2) + '\n', encoding='utf-8')
    args.out.mkdir(parents=True, exist_ok=True)
    binary_archive = args.out / 'sinapis-engine-ios-windows-amd64-graphics.zip'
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
        archive.add(args.repo / 'engine/framebus', arcname='sinapis-engine/framebus')
        archive.add(args.repo / 'engine/include', arcname='sinapis-engine/include')
    renderer_source = args.out / pins['renderer']['source']
    shutil.copy2(args.renderer_artifact / renderer_source.name, renderer_source)
    sums = ''.join(f'{digest(p)}  {p.name}\n' for p in [binary_archive, source_archive, renderer_source])
    (args.out / 'SHA256SUMS.txt').write_text(sums, encoding='utf-8')


if __name__ == '__main__':
    main()
