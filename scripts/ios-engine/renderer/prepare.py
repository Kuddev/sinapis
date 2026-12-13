#!/usr/bin/env python3
"""Stage the matching Apple-PV renderer and shader runtime for native checks."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def apply_series(source, patches):
    # Later patches can replace earlier hunks. Compare the worktree with each
    # cumulative result, without staging local changes or undoing any patches.
    with tempfile.TemporaryDirectory() as tmp:
        env = dict(os.environ, GIT_INDEX_FILE=str(Path(tmp).resolve() / 'index'))

        def git(*args, **kwargs):
            return subprocess.run(['git', *args], cwd=source, env=env, check=True,
                                  stdout=subprocess.PIPE, **kwargs).stdout

        git('read-tree', 'HEAD')
        base = 'HEAD'
        for patch in patches:
            git('apply', '--cached', '-', input=patch.read_bytes().replace(b'\r\n', b'\n'))
            names = git('diff', '--cached', '--name-only', '-z', 'HEAD').split(b'\0')
            paths = [os.fsdecode(name) for name in names if name]
            if paths and subprocess.run(['git', 'diff', '--quiet', '--', *paths],
                                        cwd=source, env=env).returncode == 0:
                base = git('write-tree').strip().decode('ascii')
        delta = git('diff', '--cached', '--binary', '--no-ext-diff', '--no-renames', base)
        if delta:
            git('apply', '--check', '-', input=delta)
            git('apply', '-', input=delta)


def prepare(work):
    here = Path(__file__).resolve().parent
    sources = json.loads((here / 'sources.json').read_text(encoding='utf-8'))
    for key, directory in [('vgpu', 'reims-vgpu'), ('metal2vulkan', 'metal2vulkan')]:
        stage(work / directory, sources[key], here)


def stage(source, pin, here):
    directory = source.name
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
    apply_series(source, sorted((here / 'patches' / directory).glob('*.patch')))
    overlay = here / 'overlay' / directory
    if overlay.is_dir():
        import shutil
        for path in overlay.rglob('*'):
            if path.is_file():
                target = source / path.relative_to(overlay)
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(path, target)


if __name__ == '__main__':
    work = Path(sys.argv[1]).resolve()
    prepare(work)
    print(work)
