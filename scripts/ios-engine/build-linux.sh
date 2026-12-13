#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=${SINAPIS_ENGINE_BUILD:?Set SINAPIS_ENGINE_BUILD}
renderer=${SINAPIS_RENDERER_PREFIX:?Set SINAPIS_RENDERER_PREFIX}
bash "$repo/scripts/ios-engine/build-nettle.sh"
python3 "$repo/scripts/ios-engine/prepare.py" --repo "$repo" --work "$work"
cmake -S "$work/lzfse" -B "$work/lzfse-build" -G Ninja \
    -DCMAKE_BUILD_TYPE=Release -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
    -DBUILD_SHARED_LIBS=OFF -DCMAKE_INSTALL_PREFIX="$work/deps"
cmake --build "$work/lzfse-build" --parallel "${SINAPIS_BUILD_JOBS:-2}"
cmake --install "$work/lzfse-build"
mkdir -p "$renderer/lib/pkgconfig" "$work/build"
cat > "$renderer/lib/pkgconfig/reims-vgpu.pc" <<EOF
prefix=$renderer
libdir=\${prefix}/lib
includedir=\${prefix}/include
Name: Sinapis Apple-PV renderer
Description: Pinned Apple-PV device implementation
Version: 0.1.0
Libs: -L\${libdir} -lreims_vgpu_c -Wl,-rpath,\${libdir}
Cflags: -I\${includedir}
EOF
export PKG_CONFIG_PATH="$work/deps/lib/pkgconfig:$renderer/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
cd "$work/build"
source "$repo/scripts/ios-engine/gcc-lto.sh"
arch_flags=""
if [[ $(${CC:-cc} -dumpmachine) == x86_64-* ]]; then
    arch_flags="-march=${SINAPIS_X86_ARCH:-x86-64-v3}"
    if [[ ${SINAPIS_BUILD_FASTMEM:-0} == 1 ]]; then
        arch_flags+=" -DSINAPIS_TCG_SHADOW"
    fi
fi
"$work/qemu/configure" --target-list=aarch64-softmmu \
    -Doptimization=3 --disable-debug-tcg --disable-debug-info --enable-lto -Db_lto_threads="${SINAPIS_BUILD_JOBS:-2}" \
    --extra-cflags="-I$work/deps/include $arch_flags" --extra-ldflags="-L$work/deps/lib" \
    --without-default-features --enable-tcg --enable-slirp --enable-zstd \
    --enable-pixman --enable-png --enable-tools --enable-lzfse --enable-nettle \
    --enable-pvg --disable-werror
ninja -j "${SINAPIS_BUILD_JOBS:-2}" qemu-system-aarch64 qemu-img
python3 "$repo/scripts/ios-engine/display-test.py" --build "$work/build" --out "$work/display-smoke.json"
python3 "$repo/scripts/ios-engine/smoke.py" --qemu "$work/build/qemu-system-aarch64" --out "$work/smoke.json"
python3 "$repo/scripts/ios-engine/vsock-smoke.py" --qemu "$work/build/qemu-system-aarch64" --out "$work/vsock-smoke.json"
