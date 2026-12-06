#!/usr/bin/env python3
"""Collect portable Linux runtime libraries and their exact distro sources."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess

parser = argparse.ArgumentParser()
parser.add_argument('--runtime', type=Path, required=True)
parser.add_argument('--sources', type=Path, required=True)
args = parser.parse_args()
runtime = args.runtime.resolve()
source_dir = args.sources.resolve()
source_dir.mkdir(parents=True, exist_ok=True)
licenses = runtime / 'licenses'
licenses.mkdir(exist_ok=True)
core = re.compile(r'^(?:ld-linux|linux-vdso|libc\.|libm\.|libdl\.|libpthread\.|librt\.|libresolv\.)')
queue = [runtime / 'qemu-system-aarch64', runtime / 'qemu-img', runtime / 'lib/libreims_vgpu_c.so']
seen = set()
packages = {}
while queue:
    binary = queue.pop()
    output = subprocess.check_output(['ldd', str(binary)], text=True)
    if 'not found' in output:
        raise SystemExit('Missing dependency of ' + str(binary) + '\n' + output)
    for name, path in re.findall(r'^\s*(\S+)\s+=>\s+(/\S+)\s', output, re.M):
        if name in seen or core.match(name):
            continue
        seen.add(name)
        path = Path(path)
        if name == 'libreims_vgpu_c.so':
            continue
        target = runtime / 'lib' / name
        if path.resolve() != target.resolve():
            shutil.copy2(path, target)
        queue.append(target)
        # Locate the binary package without depending on merged-/usr aliases.
        owner = subprocess.check_output(['dpkg-query', '-S', '*/' + path.name], text=True).splitlines()[0]
        package = owner.split(': /', 1)[0]
        source = subprocess.check_output(['dpkg-query', '-W', '-f=${source:Package}=${source:Version}', package], text=True)
        packages[package] = source
        notice = Path('/usr/share/doc') / package.split(':')[0] / 'copyright'
        if notice.is_file():
            shutil.copy2(notice, licenses / (package.replace(':', '-') + '-copyright'))
    subprocess.run(['patchelf', '--set-rpath', '$ORIGIN' if binary.parent.name == 'lib' else '$ORIGIN/lib', str(binary)], check=True)

for source in sorted(set(packages.values())):
    subprocess.run(['apt-get', 'source', '--download-only', source], cwd=source_dir, check=True)

repo = Path(__file__).resolve().parents[2]
manifest = json.loads((repo / 'scripts/ios-engine/sources.json').read_text(encoding='utf-8'))
manifest['platform'] = 'linux-amd64'
manifest['capabilities'].update(graphics=True, frames_shm=True, input_touch=True, ios_boot_verified=False)
manifest['capability_status']['graphics'] = {
    'state': 'implemented',
    'verification': 'Apple-PV Vulkan and native F7 publisher; Linux iOS 26.6.2 display verified with engine b766c36.',
}
manifest['capability_status']['input_touch'] = {
    'state': 'implemented',
    'verification': 'QMP absolute touch through the built-in USB touchscreen; Linux iOS 26.6.2 GUI clicks verified with launcher 98ab97b.',
}
manifest['system_libraries'] = packages
manifest['files'] = {}
for p in sorted(runtime.rglob('*')):
    if p.is_file():
        with p.open('rb') as file:
            manifest['files'][str(p.relative_to(runtime))] = hashlib.file_digest(file, 'sha256').hexdigest()
(runtime / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
