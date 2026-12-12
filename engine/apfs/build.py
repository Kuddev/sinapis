#!/usr/bin/env python3
"""Build a native APFS worker from pinned LKL and APFS source archives."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import urllib.request

ROOT = Path(__file__).resolve().parent


def run(args, cwd=None):
    subprocess.run([str(a) for a in args], cwd=cwd, check=True)


def prepare(work):
    pins = json.loads((ROOT / 'sources.json').read_text(encoding='utf-8'))
    trees = {}
    for name, pin in pins.items():
        archive = work / (name + '.tar.gz')
        if not archive.exists():
            with urllib.request.urlopen(pin['url'], timeout=60) as response, archive.with_suffix('.part').open('wb') as out:
                shutil.copyfileobj(response, out)
            archive.with_suffix('.part').rename(archive)
        with archive.open('rb') as stream:
            if hashlib.file_digest(stream, 'sha256').hexdigest() != pin['sha256']:
                raise SystemExit('Source checksum mismatch: ' + name)
        tree = work / name
        if not tree.exists():
            stage = work / (name + '-extract')
            stage.mkdir()
            with tarfile.open(archive) as source:
                source.extractall(stage, filter='data')
            children = list(stage.iterdir())
            if len(children) != 1 or not children[0].is_dir():
                raise SystemExit('Unexpected source archive root: ' + name)
            children[0].rename(tree)
            stage.rmdir()
        trees[name] = tree
    kernel = trees['lkl']
    apfs = kernel / 'fs/apfs'
    if not apfs.exists():
        shutil.copytree(trees['apfs'], apfs)
        text = (apfs / 'Makefile').read_text(encoding='utf-8').replace('obj-m = apfs.o', 'obj-$(CONFIG_APFS_FS) += apfs.o')
        (apfs / 'Makefile').write_text(text, encoding='utf-8')
        run(['sh', './genver.sh'], apfs)
        with (kernel / 'fs/Makefile').open('a', encoding='utf-8') as file:
            file.write('\nobj-$(CONFIG_APFS_FS) += apfs/\n')
        with (kernel / 'fs/Kconfig').open('a', encoding='utf-8') as file:
            file.write('\nconfig APFS_FS\n\tbool "APFS image preparation"\n\tselect LIBCRC32C\n\tselect ZLIB_INFLATE\n\tdefault y\n')
        config = kernel / 'arch/lkl/configs/defconfig'
        text = config.read_text(encoding='utf-8')
        for option in ['CONFIG_XFS_FS', 'CONFIG_BTRFS_FS', 'CONFIG_DEBUG_INFO_DWARF4', 'CONFIG_BLK_DEV_NVME']:
            text = text.replace(option+'=y', '# '+option+' is not set')
        config.write_text(text + '\nCONFIG_APFS_FS=y\nCONFIG_LIBCRC32C=y\nCONFIG_ZLIB_INFLATE=y\n', encoding='utf-8')
    return kernel


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--work', type=Path, required=True)
    parser.add_argument('--target', choices=['linux', 'windows'], required=True)
    args = parser.parse_args()
    work = args.work.resolve()
    work.mkdir(parents=True, exist_ok=True)
    if args.target == 'windows' and not shutil.which('x86_64-pc-cygwin-gcc'):
        raise SystemExit('Win64 LKL requires its LP64 compiler; run tools/lkl/scripts/win64-toolchain.sh from the pinned LKL source')
    kernel = prepare(work)
    output = work / ('build-' + args.target)
    output.mkdir(exist_ok=True)
    cross = 'x86_64-w64-mingw32-' if args.target == 'windows' else ''
    run(['make', '-C', kernel/'tools/lkl', 'O='+str(output), 'CROSS_COMPILE='+cross,
         'LKL_HOST_CONFIG_VIRTIO_NET_SLIRP=n',
         '-j2', str(output)+'//tools/lkl/liblkl.a'])
    destination = work / ('sinapis-apfs.exe' if args.target == 'windows' else 'sinapis-apfs')
    run([cross+'gcc', '-O2', '-Wall', '-Wextra', '-Werror',
         '-isystem', output/'tools/lkl/include', '-isystem', kernel/'tools/lkl/include',
         *(['-isystem', kernel/'tools/lkl/include/mingw32'] if cross else []),
         ROOT/'helper.c', output/'tools/lkl/liblkl.a',
         # 沿用 LKL nt64_host 的低映像基址，使弱符号到零地址的 REL32 重定位仍在范围内。
         *(['-municode', '-lws2_32', '-static', '-Wl,--image-base,0x10000000'] if cross else ['-lpthread', '-lrt']), '-o', destination])
    print(destination)


if __name__ == '__main__':
    main()
