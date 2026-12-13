#!/usr/bin/env python3
"""Package the tested firmware helper, its runtime libraries and source pins."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import urllib.request


def sha(path):
    with path.open('rb') as file:
        return hashlib.file_digest(file, 'sha256').hexdigest()


def checked_report(path, binary):
    report = json.loads(path.read_text(encoding='utf-8'))
    if (report.get('platform') != 'linux' or report.get('passed') is not True
            or not report.get('passed_checks') or report.get('failed_checks') != []
            or report.get('binary_sha256') != sha(binary)):
        raise SystemExit('Linux component validation report does not match the binary')
    return report


work, output = map(Path, sys.argv[1:])
root = Path(__file__).resolve().parent
pins = json.loads((root / 'sources.json').read_text(encoding='utf-8'))
tool = work / ('vphone-linux-' + pins['vphone-linux']['commit']) / 'linux-create'
binary = tool / '.build/out/out/Products/Release-linux-x86_64/sinapis-firmware'
portable = work / 'portable'
component = portable / '.build/out/Products/Release-linux-x86_64/sinapis-firmware'
stage = output / 'runtime'
(stage / 'lib').mkdir(parents=True)
component_name = 'sinapis-firmware-components'
shutil.copy2(component, stage / component_name)
build_checks = checked_report(work / 'portable-checks.json', stage / component_name)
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
for directory in [portable / 'Vendor', portable / '.build/checkouts']:
    for path in directory.rglob('*'):
        if path.is_file() and path.name.upper().startswith(('LICENSE', 'COPYING', 'NOTICE')) and '.git' not in path.parts:
            target = notices / directory.name / path.relative_to(directory)
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(path, target)
for project, license_name in [('swift', 'LICENSE.txt'), ('swift-corelibs-foundation', 'LICENSE'), ('swift-foundation', 'LICENSE.md'), ('swift-corelibs-libdispatch', 'LICENSE')]:
    url = f'https://raw.githubusercontent.com/swiftlang/{project}/swift-6.4.1-RELEASE/{license_name}'
    with urllib.request.urlopen(url, timeout=30) as response:
        (notices / (project + '-LICENSE.txt')).write_bytes(response.read())
shutil.copy2(binary, stage / 'sinapis-firmware')
queue = [stage / 'sinapis-firmware', stage / component_name]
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
# patchelf changes the bytes. Verify the relocated binaries without the build
# environment and bind a second test report to the shipped component helper.
moved = output / 'relocated firmware'
stage.rename(moved)
env = {key: value for key, value in os.environ.items()
       if key not in ('SDKROOT', 'SWIFTFLAGS') and not key.startswith('LD_')}
env['PATH'] = '/usr/bin:/bin'
subprocess.run([str((moved / 'sinapis-firmware').resolve()), '--help'], cwd=output, env=env, check=True)
relocated = moved / component_name
for command in ['patch-preboot', 'patch-guest-executable']:
    subprocess.run([str(relocated.resolve()), command, '--help'], cwd=output, env=env, check=True)
report = moved / 'relocated-checks.json'
subprocess.run([sys.executable, str(root / 'test_portable.py'), str(relocated.resolve()),
                '--report', str(report.resolve())], cwd=output, env=env, check=True)
if checked_report(report, relocated)['passed_checks'] != build_checks['passed_checks']:
    raise SystemExit('Relocated firmware checks differ from the build checks')
moved.rename(stage)
shutil.copy2(work / 'portable-checks.json', stage / 'build-checks.json')
shutil.copy2(root / 'README.md', stage / 'README.md')
manifest = {'schema': 1, 'platform': 'linux-amd64', 'sources': pins,
            'swift': '6.4.1', 'firmware_patch_cli_verified': True,
            'component_helper': component_name, 'synthetic_component_checks_verified': True,
            'relocated_runtime_verified': True,
            'firmware_restore_verified': False, 'files': {}}
for path in sorted(stage.rglob('*')):
    if path.is_file():
        manifest['files'][str(path.relative_to(stage))] = sha(path)
(stage / 'manifest.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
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
    for directory, label in [(portable, 'staged'), (portable / '.build/checkouts', 'swift-dependencies')]:
        archive.add(directory, arcname=label, filter=lambda item: None if Path(item.name).name
                    in ('.git', '.build', '__pycache__') else item)
with (output / 'SHA256SUMS').open('w', encoding='utf-8') as sums:
    for path in archives:
        with path.open('rb') as file:
            sums.write(f"{hashlib.file_digest(file, 'sha256').hexdigest()}  {path.name}\n")
