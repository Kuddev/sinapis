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
renderer=$(cygpath -u "${SINAPIS_RENDERER_PREFIX:?Set SINAPIS_RENDERER_PREFIX}")
renderer_artifact=$(cygpath -m "${SINAPIS_RENDERER_ARTIFACT:?Set SINAPIS_RENDERER_ARTIFACT}")
native_renderer=$(cygpath -m "$renderer")
mkdir -p "$renderer/lib/pkgconfig"
cat > "$renderer/lib/pkgconfig/reims-vgpu.pc" <<EOF
prefix=$native_renderer
libdir=\${prefix}/lib
includedir=\${prefix}/include
Name: Sinapis Apple-PV renderer
Description: Pinned Apple-PV device with Windows section memory
Version: 0.1.0
Libs: -L\${libdir} -lreims_vgpu_c
Cflags: -I\${includedir}
EOF
export PKG_CONFIG_PATH="$renderer/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
export PATH="$renderer/bin:$PATH"
cd "$work/build"
shadow_flags=""
if [[ ${SINAPIS_BUILD_FASTMEM:-0} == 1 ]]; then
    shadow_flags="-DSINAPIS_TCG_SHADOW"
fi
"$src/configure" --target-list=aarch64-softmmu --cc=clang --cxx=clang++ \
    -Doptimization=3 --disable-debug-tcg --disable-debug-info --enable-lto -Db_lto_threads="${SINAPIS_BUILD_JOBS:-4}" \
    --extra-cflags="-I$native_deps/include -march=${SINAPIS_X86_ARCH:-x86-64-v3} $shadow_flags" --extra-ldflags="-L$native_deps/lib" \
    --without-default-features --enable-tcg --enable-slirp --enable-zstd --enable-pixman --enable-png \
    --enable-tools --enable-lzfse --enable-nettle --enable-pvg --disable-werror
ninja -j "${SINAPIS_BUILD_JOBS:-4}" qemu-system-aarch64.exe qemu-img.exe
python "$native_repo/scripts/ios-engine/display-test.py" --build "$native_work/build" --out "$native_work/display-smoke.json"
python "$native_repo/scripts/ios-engine/smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --out "$native_work/smoke.json"
python "$native_repo/scripts/ios-engine/smoke.py" --graphics --qemu "$native_work/build/qemu-system-aarch64.exe" --out "$native_work/apple-pv-smoke.json"
python "$native_repo/scripts/ios-engine/vsock-smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --out "$native_work/vsock-smoke.json"
python "$native_repo/scripts/ios-engine/vsock-smoke.py" --qemu "$native_work/build/qemu-system-aarch64.exe" --malformed-rx --out "$native_work/vsock-malformed-rx.json"
if [[ ${SINAPIS_BUILD_FASTMEM:-0} == 1 ]]; then
    # 同一引擎切换模式只校验读写与失效语义，不用 CI 耗时判断性能。
    qemu="$native_work/build/qemu-system-aarch64.exe"
    python "$native_repo/scripts/ios-engine/tests/tcg-shadow.py" "$qemu" "$qemu" --pairs 1 --smp 2 --auto --indexed
    python "$native_repo/scripts/ios-engine/tests/tcg-shadow.py" "$qemu" "$qemu" --pairs 1 --smp 2 --auto --fault --rw
fi
python "$native_repo/scripts/ios-engine/package.py" --repo "$native_repo" --work "$native_work" --prefix "$native_prefix" --renderer "$native_renderer" --renderer-artifact "$renderer_artifact" --out "$native_repo/build/ios-engine"
