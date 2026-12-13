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
import tempfile
import urllib.request

ROOT = Path(__file__).resolve().parent


def run(args, cwd=None):
    subprocess.run([str(a) for a in args], cwd=cwd, check=True)


def check_windows_toolchain():
    # The kernel and the native adapter use different data models, even on x64.
    for target, long_size in [('x86_64-pc-cygwin', 8), ('x86_64-w64-mingw32', 4)]:
        compiler = target + '-gcc'
        if not shutil.which(compiler):
            raise SystemExit(f'Missing {compiler}; run tools/lkl/scripts/win64-toolchain.sh from the pinned LKL source')
        probe = f'_Static_assert(sizeof(void *) == 8 && sizeof(long) == {long_size}, "wrong Win64 ABI");'
        subprocess.run([compiler, '-x', 'c', '-fsyntax-only', '-'], input=probe, text=True, check=True)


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
    # Both host builds share the same pinned APFS source tree.
    compression = apfs / 'compress.c'
    with tempfile.TemporaryDirectory(dir=work) as tmp:
        patched = Path(tmp) / 'compress.c'
        run(['patch', '--batch', '--forward', '--fuzz=0', '-p1', '-o', patched,
             '-i', ROOT / 'lkl-decompression.patch'], trees['apfs'])
        if patched.read_bytes() != compression.read_bytes():
            patched.replace(compression)
    return kernel


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--work', type=Path, required=True)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument('--target', choices=['linux', 'windows'])
    action.add_argument('--prepare-only', action='store_true', help='Verify and patch sources before installing the cross toolchain')
    args = parser.parse_args()
    work = args.work.resolve()
    work.mkdir(parents=True, exist_ok=True)
    if args.target == 'windows':
        check_windows_toolchain()
    kernel = prepare(work)
    if args.prepare_only:
        print(kernel)
        return
    output = work / ('build-' + args.target)
    # Makefile.autoconf writes probes before Kbuild creates the output tree.
    for subdir in ('include', 'tests'):
        (output / 'tools/lkl' / subdir).mkdir(parents=True, exist_ok=True)
    cross = 'x86_64-w64-mingw32-' if args.target == 'windows' else ''
    if cross:
        os.environ.setdefault('KBUILD_BUILD_USER', 'sinapis')
        os.environ.setdefault('KBUILD_BUILD_HOST', 'builder')
        os.environ.setdefault('KBUILD_BUILD_VERSION', '1')
        os.environ.setdefault('KBUILD_BUILD_TIMESTAMP', 'Thu Jan 1 00:00:00 UTC 1970')
    run(['make', '-C', kernel/'tools/lkl', 'O='+str(output), 'CROSS_COMPILE='+cross,
         'LKL_HOST_CONFIG_VIRTIO_NET_SLIRP=n',
         '-j2', str(output)+'//tools/lkl/liblkl.a'])
    destination = work / ('sinapis-apfs.exe' if args.target == 'windows' else 'sinapis-apfs')
    run([cross+'gcc', '-O2', '-Wall', '-Wextra', '-Werror',
         '-isystem', output/'tools/lkl/include', '-isystem', kernel/'tools/lkl/include',
         *(['-isystem', kernel/'tools/lkl/include/mingw32'] if cross else []),
         ROOT/'helper.c', output/'tools/lkl/liblkl.a',
         # 沿用 LKL nt64_host 的低映像基址，使弱符号到零地址的 REL32 重定位仍在范围内。
         *(['-municode', '-lws2_32', '-static', '-s', '-Wl,--no-insert-timestamp,--image-base,0x10000000']
           if cross else ['-lpthread', '-lrt']), '-o', destination])
    with destination.open('rb') as stream:
        print('SHA256:', hashlib.file_digest(stream, 'sha256').hexdigest())
    print(destination)


if __name__ == '__main__':
    main()
