#!/usr/bin/env python3
"""Stage the matching Apple-PV renderer and shader runtime for native checks."""
import argparse
import json
import os
from pathlib import Path
import subprocess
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


OBSERVATIONS = 'crates/metal2vulkan-validation/corpus/observations'


def prepare(work, *, full_source=False):
    here = Path(__file__).resolve().parent
    sources = json.loads((here / 'sources.json').read_text(encoding='utf-8'))
    for key, directory in [('vgpu', 'reims-vgpu'), ('metal2vulkan', 'metal2vulkan')]:
        stage(work / directory, sources[key], here, full_source=full_source)


def stage(source, pin, here, *, full_source=False):
    directory = source.name
    source.mkdir(parents=True, exist_ok=True)
    if not (source / '.git').exists():
        subprocess.run(['git', 'init', '-q', str(source)], check=True)
        subprocess.run(['git', '-C', str(source), 'config', 'core.autocrlf', 'false'], check=True)
        subprocess.run(['git', '-C', str(source), 'remote', 'add', 'origin', pin['url']], check=True)
        subprocess.run(['git', '-C', str(source), 'fetch', '--depth', '1', 'origin', pin['commit']], check=True)
        # The pinned verification corpus expands to 1.41 GiB on tmpfs.
        # Set the pattern before checkout, while the index is still empty.
        if directory == 'metal2vulkan' and not full_source:
            subprocess.run(['git', '-C', str(source), 'sparse-checkout', 'set', '--no-cone', '--stdin'],
                           input=f'/*\n!/{OBSERVATIONS}/\n', text=True, check=True)
        subprocess.run(['git', '-C', str(source), 'checkout', '--detach', 'FETCH_HEAD'], check=True)
    actual = subprocess.check_output(['git', '-C', str(source), 'rev-parse', 'HEAD'], text=True).strip()
    if actual != pin['commit']:
        raise SystemExit(f'{directory}: source revision differs from pin')
    if full_source and directory == 'metal2vulkan':
        files = subprocess.check_output(['git', 'ls-files', '-t', '-z', '--', OBSERVATIONS], cwd=source)
        if any(item.startswith(b'S ') for item in files.split(b'\0')):
            raise SystemExit('Full source packaging requires a fresh WORK or git sparse-checkout disable')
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
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('work', type=Path)
    parser.add_argument('--full-source', action='store_true',
                        help='Include the upstream validation observations for source archives')
    args = parser.parse_args()
    work = args.work.resolve()
    prepare(work, full_source=args.full_source)
    print(work)
