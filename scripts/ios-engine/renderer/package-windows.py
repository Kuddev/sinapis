#!/usr/bin/env python3
"""Package and load the native Windows Apple-PV DLL and MinGW import library."""
import ctypes
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import zipfile

work, target, output = map(Path, sys.argv[1:])
root = Path(__file__).resolve().parent
source = work / 'reims-vgpu'
library = target / 'x86_64-pc-windows-msvc/release/reims_vgpu_c.dll'
exports = subprocess.check_output(['llvm-readobj', '--coff-exports', str(library)], text=True)
symbols = set(re.findall(r'^\s*Name:\s*(\S+)\s*$', exports, re.M))
required = {'rvg_device_create', 'rvg_device_release', 'rvg_display_create',
            'rvg_frame_release', 'rvg_iosurface_device_create',
            'rvg_iosurface_device_save', 'rvg_iosurface_device_load',
            'sinapis_rvg_device_create_with_sections'}
if required - symbols:
    raise SystemExit('Missing native Apple-PV exports: ' + str(sorted(required - symbols)))
output.mkdir(parents=True, exist_ok=False)
stage = output / 'runtime'
for directory in ['bin', 'lib']:
    (stage / directory).mkdir(parents=True)
shutil.copy2(library, stage / 'bin' / library.name)
shutil.copytree(source / 'crates/reims-vgpu-c/include', stage / 'include')
definition = stage / 'lib/reims_vgpu_c.def'
definition.write_text('LIBRARY reims_vgpu_c.dll\nEXPORTS\n' + '\n'.join(sorted(symbols)) + '\n', encoding='utf-8')
subprocess.run(['llvm-dlltool', '-m', 'i386:x86-64', '-d', str(definition),
                '-l', str(stage / 'lib/libreims_vgpu_c.dll.a')], check=True)
with os.add_dll_directory(str((stage / 'bin').resolve())):
    loaded = ctypes.CDLL(str((stage / 'bin' / library.name).resolve()))
    for symbol in required:
        getattr(loaded, symbol)
shutil.copy2(root / 'NOTICE', stage / 'NOTICE')
for path in list(source.glob('*LICENSE*')) + list(source.glob('COPYING*')):
    if path.is_file():
        shutil.copy2(path, stage / path.name)
manifest = {'schema': 1, 'component': 'sinapis-ios-renderer', 'platform': 'windows-amd64',
            'sources': json.loads((root / 'sources.json').read_text(encoding='utf-8')),
            'apple_pv_symbols_verified': True, 'dll_loaded': True, 'ios_boot_verified': False,
            'library_sha256': hashlib.sha256(library.read_bytes()).hexdigest()}
(stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
runtime_archive = output / 'sinapis-ios-renderer-windows-amd64.zip'
with zipfile.ZipFile(runtime_archive, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
    for path in stage.rglob('*'):
        if path.is_file():
            archive.write(path, path.relative_to(stage))
def include(info):
    return None if {'.git', 'target', '__pycache__'}.intersection(Path(info.name).parts) else info
source_archive = output / 'sinapis-ios-renderer-source.tar.gz'
with tarfile.open(source_archive, 'w:gz') as archive:
    for directory in ['reims-vgpu', 'metal2vulkan']:
        archive.add(work / directory, arcname=directory, filter=include)
    archive.add(root, arcname='sinapis-build', filter=include)
with (output / 'SHA256SUMS').open('w', encoding='utf-8') as sums:
    for path in [runtime_archive, source_archive]:
        with path.open('rb') as stream:
            sums.write(f"{hashlib.file_digest(stream, 'sha256').hexdigest()}  {path.name}\n")
