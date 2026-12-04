#!/usr/bin/env bash
set -euo pipefail

if [[ ${MSYSTEM:-} != CLANG64 ]]; then
    printf '%s\n' 'Run this build inside MSYS2 CLANG64.' >&2
    exit 1
fi
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=${SINAPIS_ENGINE_BUILD:-${RUNNER_TEMP:?Set RUNNER_TEMP or SINAPIS_ENGINE_BUILD}/sinapis-ios-native}
work=$(cygpath -u "$work")
[[ "$work" != *' '* ]] || { printf '%s\n' 'QEMU build path must not contain spaces.' >&2; exit 1; }
mkdir -p "$work"
python "$repo/scripts/ios-engine/prepare.py" --repo "$repo" --work "$work"
src="$work/qemu"
mkdir -p "$work/build"
export CC=clang CXX=clang++ AR=llvm-ar
cd "$work/build"
"$src/configure" --target-list=aarch64-softmmu --cc=clang --cxx=clang++ \
    --without-default-features --enable-tcg --enable-slirp --enable-zstd --enable-pixman --enable-png \
    --enable-tools --disable-pvg --disable-werror
ninja -j "${SINAPIS_BUILD_JOBS:-4}" qemu-system-aarch64.exe qemu-img.exe
python "$repo/scripts/ios-engine/smoke.py" --qemu "$work/build/qemu-system-aarch64.exe" --out "$work/smoke.json"
python "$repo/scripts/ios-engine/package.py" --repo "$repo" --work "$work" --prefix "$MINGW_PREFIX" --out "$repo/build/ios-engine"
