# APFS preparation helper

The Windows preparation path needs to inject SSH tools into an unsealed APFS
restore ramdisk. This helper compiles the existing Linux APFS implementation
with LKL's native Windows host backend. It operates on a task-owned image in a
separate process and exchanges bounded file requests over stdin/stdout. It does
not install a kernel driver or require administrator privileges.

The process exposes only the selected filesystem image. Guest absolute symlinks
resolve inside that image through LKL chroot. File writes unlink the old regular
file before creating its replacement, preserving other hard links in stock
ramdisks. The caller supplies a disposable copy and publishes it only after the
worker exits successfully and the output is checked.

The helper also reads compressed APFS volumes directly for streaming installs.
`build.py` uses GNU patch to apply `lkl-decompression.patch` to the pinned
driver for both targets. LKL runs without an MMU: repeatedly requesting
contiguous 64 KiB blocks can exhaust the kernel's higher-order free pages.
Each open compressed file instead reuses one host allocation for output,
decoder scratch and input, protected by the driver's existing file mutex.

Both hosts must pass image verification before the worker enters the component catalog.
Source pins, the GPL-2.0 licenses and corresponding modified sources accompany
any distributable build.

## Win64 cross-build

Run from this directory on an x86-64 Linux build host with Python 3.12+,
GCC, make, bc, flex, bison, patch, curl, xz, zstd and the kernel build headers.
Keep the work directory outside Git. The first step verifies both archives
and stages LKL's pinned toolchain installer without requiring a compiler.

```sh
work=$(mktemp -d)
python3 build.py --work "$work" --prepare-only
export MSYS_CROSS_PREFIX="$work/cross" BINUTILS_PREFIX="$work/binutils"
export GNU_MIRROR=https://ftp.gnu.org/gnu
sh "$work/lkl/tools/lkl/scripts/win64-toolchain.sh"
export PATH="$BINUTILS_PREFIX/bin:$MSYS_CROSS_PREFIX/bin:$PATH"
python3 build.py --work "$work" --target windows
```

Keep the patched binutils ahead of the cross compilers on PATH. The kernel
uses Cygwin LP64 and the host adapter uses MinGW LLP64. The build checks
both ABIs, suppresses PE timestamps, strips the COFF symbol table and prints
the executable SHA-256. Compare builds with the same toolchain and inputs.

## Image checks

Use a fresh fixture on a Linux host with apfsprogs and a Wine prefix with
the default Z: mapping. Tests copy the fixture to a Unicode path per case.

```sh
truncate -s 512M "$work/empty.apfs"
mkapfs "$work/empty.apfs"
python3 test_helper.py --wine wine64 --helper "$work/sinapis-apfs.exe" --image "$work/empty.apfs"
```

On native Windows, run `py -3 test_helper.py --helper sinapis-apfs.exe --image empty.apfs`
with a copy of the fixture. Record native and Wine results separately.
These empty-volume checks cover the file protocol and remounting; compressed
SystemOS reads require a separate, read-only large-volume check.
