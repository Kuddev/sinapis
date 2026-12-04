#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=${SINAPIS_FIRMWARE_BUILD:?Set SINAPIS_FIRMWARE_BUILD}
python3 "$repo/engine/firmware/prepare.py" "$work"
python3 "$repo/engine/restore/build_dependencies.py" "$work/dependency-sources" "$work/deps"
tool="$work/vphone-linux-5c4e0ec33c0189ee10d484d965848b3b9d37e39f/linux-create"
export PKG_CONFIG_PATH="$work/deps/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"
export LIBRARY_PATH="$work/deps/lib${LIBRARY_PATH:+:$LIBRARY_PATH}"
mkdir -p "$tool/Shims/libarchive/lib"
ln -sfn "$(pkg-config --variable=libdir libarchive)/libarchive.so.13" "$tool/Shims/libarchive/lib/libarchive.so"
cd "$tool"
swift --version
swift build --build-system swiftbuild --scratch-path .build/out \
    --configuration release --product sinapis-firmware --jobs 2 \
    --force-resolved-versions -Xcc "-I$work/deps/include" \
    -Xlinker "-L$work/deps/lib" -Xlinker -lssl -Xlinker -ldl -Xlinker -lpthread
binary="$tool/.build/out/out/Products/Release-linux-$(uname -m)/sinapis-firmware"
"$binary" --help
"$binary" patch-firmware --help
"$binary" fw prepare --help
"$binary" cfw install --help
# CLI validation must fail before attempting to patch a missing firmware tree.
if "$binary" patch-firmware --vm-directory "$work/absent-vm"; then
    printf '%s\n' 'Firmware helper accepted a missing VM directory' >&2
    exit 1
fi
