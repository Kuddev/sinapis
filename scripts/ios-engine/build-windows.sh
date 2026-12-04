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
native_repo=$(cygpath -m "$repo")
native_work=$(cygpath -m "$work")
native_prefix=$(cygpath -m "$MINGW_PREFIX")
python "$native_repo/scripts/ios-engine/prepare.py" --repo "$native_repo" --work "$native_work"
src="$work/qemu"
mkdir -p "$work/build"
export CC=clang CXX=clang++ AR=llvm-ar
cmake -S "$work/lzfse" -B "$work/lzfse-build" -G Ninja \
    -DCMAKE_POLICY_VERSION_MINIMUM=3.5 -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF -DCMAKE_INSTALL_PREFIX="$work/deps"
cmake --build "$work/lzfse-build" --parallel "${SINAPIS_BUILD_JOBS:-4}"
cmake --install "$work/lzfse-build"
native_deps=$(cygpath -m "$work/deps")
cd "$work/build"
"$src/configure" --target-list=aarch64-softmmu --cc=clang --cxx=clang++ \
    --extra-cflags="-I$native_deps/include" --extra-ldflags="-L$native_deps/lib" \
    --without-default-features --enable-tcg --enable-slirp --enable-zstd --enable-pixman --enable-png \
    --enable-tools --enable-lzfse --enable-nettle --disable-pvg --disable-werror
ninja -j "${SINAPIS_BUILD_JOBS:-4}" qemu-system-aarch64.exe qemu-img.exe
python "$native_repo/scripts/ios-engine/display-test.py" --build "$native_work/build"
python "$native_repo/scripts/ios-engine/smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --out "$native_work/smoke.json"
python "$native_repo/scripts/ios-engine/vsock-smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --out "$native_work/vsock-smoke.json"
python "$native_repo/scripts/ios-engine/vsock-smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --malformed-rx --out "$native_work/vsock-malformed-rx.json"
python "$native_repo/scripts/ios-engine/package.py" --repo "$native_repo" --work "$native_work" --prefix "$native_prefix" --out "$native_repo/build/ios-engine"
