#!/usr/bin/env python3
"""Package the tested firmware helper, its runtime libraries and source pins."""
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import urllib.request

work, output = map(Path, sys.argv[1:])
root = Path(__file__).resolve().parent
pins = json.loads((root / 'sources.json').read_text(encoding='utf-8'))
tool = work / ('vphone-linux-' + pins['vphone-linux']['commit']) / 'linux-create'
binary = tool / '.build/out/out/Products/Release-linux-x86_64/sinapis-firmware'
stage = output / 'runtime'
(stage / 'lib').mkdir(parents=True, exist_ok=True)
notices = stage / 'licenses'
notices.mkdir(exist_ok=True)
for name, pin in pins.items():
    tree = work / (name + '-' + pin['commit'])
    for path in list(tree.glob('*LICENSE*')) + list(tree.glob('COPYING*')):
        if path.is_file():
            shutil.copy2(path, notices / (name + '-' + path.name))
for path in (tool / 'Vendor').glob('*/LICENSE*'):
    if path.is_file():
        shutil.copy2(path, notices / (path.parent.name + '-' + path.name))
for project, license_name in [('swift', 'LICENSE.txt'), ('swift-corelibs-foundation', 'LICENSE'), ('swift-foundation', 'LICENSE.md')]:
    url = f'https://raw.githubusercontent.com/swiftlang/{project}/swift-6.4.1-RELEASE/{license_name}'
    with urllib.request.urlopen(url, timeout=30) as response:
        (notices / (project + '-LICENSE.txt')).write_bytes(response.read())
shutil.copy2(binary, stage / 'sinapis-firmware')
queue = [stage / 'sinapis-firmware']
seen = set()
core = re.compile(r'^(?:ld-linux|linux-vdso|libc\.|libm\.|libdl\.|libpthread\.|librt\.|libresolv\.)')
while queue:
    path = queue.pop()
    deps = subprocess.check_output(['ldd', str(path)], text=True)
    if 'not found' in deps:
        raise SystemExit('Unresolved firmware helper dependency: ' + deps)
    for name, source in re.findall(r'^\s*(\S+)\s+=>\s+(/\S+)\s', deps, re.M):
        if name in seen or core.match(name):
            continue
        seen.add(name)
        target = stage / 'lib' / name
        shutil.copy2(source, target)
        owner = subprocess.run(['dpkg-query', '-S', '*/' + Path(source).name], text=True, capture_output=True)
        if owner.returncode == 0:
            package = owner.stdout.split(': /', 1)[0].split(':')[0]
            notice = Path('/usr/share/doc') / package / 'copyright'
            if notice.is_file():
                shutil.copy2(notice, notices / (package + '-copyright'))
        queue.append(target)
    subprocess.run(['patchelf', '--set-rpath', '$ORIGIN' if path.parent.name == 'lib' else '$ORIGIN/lib', str(path)], check=True)
subprocess.run([str((stage / 'sinapis-firmware').resolve()), '--help'], cwd=output, check=True)
manifest = {'schema': 1, 'platform': 'linux-amd64', 'sources': pins,
            'swift': '6.4.1', 'firmware_patch_cli_verified': True,
            'firmware_restore_verified': False, 'files': {}}
for path in stage.rglob('*'):
    if path.is_file():
        with path.open('rb') as file:
            manifest['files'][str(path.relative_to(stage))] = hashlib.file_digest(file, 'sha256').hexdigest()
(stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
shutil.copy2(root / 'README.md', stage / 'README.md')
archives = [output / 'sinapis-firmware-linux-amd64.tar.gz', output / 'sinapis-firmware-source.tar.gz']
with tarfile.open(archives[0], 'w:gz') as archive:
    archive.add(stage, arcname='.')
with tarfile.open(archives[1], 'w:gz') as archive:
    for name, pin in pins.items():
        source = work / (name + '-' + pin['commit'] + '.tar.gz')
        archive.add(source, arcname=source.name)
    for path in (work / 'dependency-sources').glob('*.tar.gz'):
        archive.add(path, arcname='dependencies/' + path.name)
    archive.add(root, arcname='sinapis-firmware-build', filter=lambda item: None if '__pycache__' in Path(item.name).parts else item)
    archive.add(root.parent / 'restore', arcname='sinapis-restore-build', filter=lambda item: None if '__pycache__' in Path(item.name).parts else item)
    archive.add(tool / 'Package.resolved', arcname='Package.resolved')
with (output / 'SHA256SUMS').open('w', encoding='utf-8') as sums:
    for path in archives:
        with path.open('rb') as file:
            sums.write(f"{hashlib.file_digest(file, 'sha256').hexdigest()}  {path.name}\n")
