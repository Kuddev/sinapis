#!/usr/bin/env python3
"""Stage pinned firmware patcher sources without downloading guest firmware."""
import hashlib
import json
from pathlib import Path
import shutil
import re
import subprocess
import sys
import tarfile
import urllib.request

work = Path(sys.argv[1]).resolve()
work.mkdir(parents=True, exist_ok=True)
root = Path(__file__).resolve().parent
pins = json.loads((root / 'sources.json').read_text(encoding='utf-8'))
trees = {}
for name, pin in pins.items():
    archive = work / (name + '.tar.gz')
    if not archive.exists():
        with urllib.request.urlopen(pin['url'], timeout=60) as response:
            with archive.with_suffix('.part').open('wb') as output:
                shutil.copyfileobj(response, output)
        archive.with_suffix('.part').rename(archive)
    with archive.open('rb') as source:
        if hashlib.file_digest(source, 'sha256').hexdigest() != pin['sha256']:
            raise SystemExit('source digest mismatch: ' + name)
    tree = work / (name + '-' + pin['commit'])
    if not tree.exists():
        with tarfile.open(archive) as package:
            package.extractall(work, filter='data')
    trees[name] = tree

tool = trees['vphone-linux'] / 'linux-create'
# The pinned CLI moved its socket implementation out of this probe. The Linux
# shim's old no-SIGPIPE edit is obsolete for this exact source revision.
edits = tool / 'edits/VPhoneCommand.txt'
text = edits.read_text(encoding='utf-8')
text = '\n'.join(line for line in text.splitlines()
                 if not line.startswith('Host/VPhoneHostAutomationProbe.swift\t')) + '\n'
edits.write_text(text, encoding='utf-8')
# VM detached-process management is owned by the Go daemon and has no callers
# among the firmware targets. Its Darwin-only implementation is not built.
excludes = tool / 'excludes/VPhoneCoreKit.txt'
text = excludes.read_text(encoding='utf-8')
if 'Process/VPhoneDetachedProcess.swift' not in text.splitlines():
    excludes.write_text(text.rstrip() + '\nProcess/VPhoneDetachedProcess.swift\n', encoding='utf-8')
import os
env = dict(os.environ, VPHONE_CLI=str(trees['vphone-cli']))
subprocess.run(['bash', str(tool / 'sync-sources.sh')], env=env, check=True)
socket = tool / 'Sources/VPhoneCoreKit/Process/VPhoneControlSocket.swift'
text = socket.read_text(encoding='utf-8')
text, count = re.subn(r'        var noSigPipe: Int32 = 1\n        _ = withUnsafePointer\(to: &noSigPipe\) \{\n.*?\n        \}\n', '', text, flags=re.S)
if count != 1:
    raise SystemExit('pinned control-socket SIGPIPE edit no longer matches')
text = text.replace('Glibc.write(fd, bytes.baseAddress, bytes.count)',
                    'Glibc.send(fd, bytes.baseAddress, bytes.count, Int32(MSG_NOSIGNAL))')
socket.write_text(text, encoding='utf-8')
manifest = tool / 'Package.swift'
text = manifest.read_text(encoding='utf-8')
text = text.replace('name: "vphone-linux-create"', 'name: "sinapis-firmware"')
text = text.replace('.executableTarget(name: "vphone-cli"', '.executableTarget(name: "sinapis-firmware"')
manifest.write_text(text, encoding='utf-8')
command = tool / 'Sources/VPhoneCommand/VPhoneCommand.swift'
text = command.read_text(encoding='utf-8')
text = text.replace('commandName: "vphone-cli"', 'commandName: "sinapis-firmware"')
text = text.replace('vphone-cli\'s firmware tooling, built for Linux by vphone-linux', 'Sinapis native firmware preparation helper')
command.write_text(text, encoding='utf-8')
print(tool)
