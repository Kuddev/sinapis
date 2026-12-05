#!/usr/bin/env python3
"""Stage pinned firmware patcher sources without downloading guest firmware."""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import urllib.request

root = Path(__file__).resolve().parent

def fetch_sources(work):
    work = Path(work).resolve()
    work.mkdir(parents=True, exist_ok=True)
    pins = json.loads((root / 'sources.json').read_text(encoding='utf-8'))
    trees = {}
    for name, pin in pins.items():
        archive = work / (name + '-' + pin['commit'] + '.tar.gz')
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

    return trees


def main():
    trees = fetch_sources(sys.argv[1])
    tool = trees['vphone-linux'] / 'linux-create'
    import os
    env = dict(os.environ, VPHONE_CLI=str(trees['vphone-cli']))
    subprocess.run(['bash', str(tool / 'sync-sources.sh')], env=env, check=True)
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


if __name__ == '__main__':
    main()
