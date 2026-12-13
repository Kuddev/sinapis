#!/usr/bin/env bash
# Build the pinned crypto dependency without replacing the host's libraries.
set -euo pipefail
repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
work=${SINAPIS_ENGINE_BUILD:?Set SINAPIS_ENGINE_BUILD}
read -r version url sha < <(python3 - "$repo/scripts/ios-engine/sources.json" <<'PY'
import json, sys
pin = json.load(open(sys.argv[1], encoding='utf-8'))['nettle']
print(pin['version'], pin['url'], pin['sha256'])
PY
)
mkdir -p "$work" "$work/nettle-build"
archive="$work/nettle-$version.tar.gz"
if ! test -f "$archive"; then
    curl --fail --location --retry 3 --proto '=https' --tlsv1.2 "$url" -o "$archive.part"
    printf '%s  %s\n' "$sha" "$archive.part" | sha256sum -c -
    mv "$archive.part" "$archive"
fi
printf '%s  %s\n' "$sha" "$archive" | sha256sum -c -
if ! test -d "$work/nettle-$version"; then
    tar -xzf "$archive" -C "$work" --no-same-owner
fi
cd "$work/nettle-build"
"$work/nettle-$version/configure" --prefix="$work/deps" --libdir="$work/deps/lib" \
    --disable-shared --enable-static --disable-documentation --with-pic
make -j "${SINAPIS_BUILD_JOBS:-2}"
make -j "${SINAPIS_BUILD_JOBS:-2}" check
make install
PKG_CONFIG_PATH="$work/deps/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}" \
    pkg-config --atleast-version="$version" nettle hogweed
