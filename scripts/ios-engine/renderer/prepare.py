#!/usr/bin/env python3
"""Stage the matching Apple-PV renderer and shader runtime for native checks."""
import json
from pathlib import Path
import subprocess
import sys

repo = Path(__file__).resolve().parents[3]
work = Path(sys.argv[1]).resolve()
sources = json.loads((Path(__file__).parent / 'sources.json').read_text(encoding='utf-8'))
for key, directory in [('vgpu', 'reims-vgpu'), ('metal2vulkan', 'metal2vulkan')]:
    pin = sources[key]
    source = work / directory
    source.mkdir(parents=True, exist_ok=True)
    if not (source / '.git').exists():
        subprocess.run(['git', 'init', '-q', str(source)], check=True)
        subprocess.run(['git', '-C', str(source), 'config', 'core.autocrlf', 'false'], check=True)
        subprocess.run(['git', '-C', str(source), 'remote', 'add', 'origin', pin['url']], check=True)
        subprocess.run(['git', '-C', str(source), 'fetch', '--depth', '1', 'origin', pin['commit']], check=True)
        subprocess.run(['git', '-C', str(source), 'checkout', '--detach', 'FETCH_HEAD'], check=True)
    actual = subprocess.check_output(['git', '-C', str(source), 'rev-parse', 'HEAD'], text=True).strip()
    if actual != pin['commit']:
        raise SystemExit(f'{directory}: source revision differs from pin')
    for patch in sorted((Path(__file__).parent / 'patches' / directory).glob('*.patch')):
        command = ['git', '-C', str(source), 'apply']
        if subprocess.run(command + ['--reverse', '--check', str(patch)],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0:
            continue
        subprocess.run(command + ['--check', str(patch)], check=True)
        subprocess.run(command + [str(patch)], check=True)
    overlay = Path(__file__).parent / 'overlay' / directory
    if overlay.is_dir():
        import shutil
        for path in overlay.rglob('*'):
            if path.is_file():
                target = source / path.relative_to(overlay)
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(path, target)
print(work)
