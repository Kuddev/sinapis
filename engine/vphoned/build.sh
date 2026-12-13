#!/usr/bin/env bash
# Use a fresh scratch tree. No signing identity, keychain import or device access.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/sinapis-vphoned.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
out=${1:?absolute output directory required}
[[ "$out" == /* ]]
mkdir "$out"
xcodebuild -version
sdk=$(xcrun --sdk iphoneos --show-sdk-path)
SDKROOT=$(xcrun --sdk macosx --show-sdk-path) python3 "$here/prepare.py" "$work" --frontend "$(xcrun --find swift-frontend)"
v="$work/vphone"
i="$work/icli"
src="$i/Sources/IcliSystemPrivate"
xcrun --sdk macosx clang -fobjc-arc -framework Foundation -I "$src/include" -I "$src" \
    "$here/tests/target-application.m" -o "$work/check"
"$work/check"

# Match the device build and guest runtime search path in upstream StageBundle.sh.
project="$v/VPhoneDaemon/VPhoneDaemon.xcodeproj"
xcodebuild -quiet -hideShellScriptEnvironment -project "$project" -scheme vphoned \
    -configuration Release -sdk iphoneos -derivedDataPath "$work/derived" \
    CODE_SIGNING_ALLOWED=NO SUPPORTS_MACCATALYST=NO EFFECTIVE_PLATFORM_NAME=-iphoneos build
cp "$work/derived/Build/Products/Release-iphoneos/vphoned" "$out/vphoned"
install_name_tool -add_rpath /usr/lib/vphone "$out/vphoned"
codesign --force --sign - --entitlements "$v/VPhoneDaemon/Configuration/VPhoneDaemon.entitlements" "$out/vphoned"

# Standalone diagnostic binary. vphoned embeds the patched libraries statically.
(
    cd "$i"
    args=(--configuration release --triple arm64-apple-ios15.0 --sdk "$sdk"
          --scratch-path .build/swiftpm --product icli --force-resolved-versions)
    swift build "${args[@]}"
    product=$(swift build "${args[@]}" --show-bin-path)
    xcrun vtool -set-build-version ios 15.0 "$(xcrun --sdk iphoneos --show-sdk-version)" \
        -replace -output .build/icli "$product/icli"
    codesign --force --sign - --entitlements Resources/icli.entitlements .build/icli
    python3 scripts/verify-binary.py
    cp .build/icli "$out/icli"
)
for name in icli vphoned; do
    file="$out/$name"
    test "$(lipo -archs "$file")" = arm64
    xcrun vtool -show-build "$file" | grep -E 'platform +IOS$'
    codesign --verify --strict --verbose=2 "$file"
    nm -u "$file" > "$work/imports"
    if grep '_swift_initBorrow' "$work/imports"; then exit 1; fi
    otool -L "$file"
    LC_ALL=C grep -aFq 'predicateMatchingBundleIdentifier:' "$file"
done
LC_ALL=C grep -aFq 'foreground_confirm' "$out/vphoned"
cp "$work/revisions.txt" "$here"/LICENSE.* "$i/THIRD_PARTY_NOTICES.md" "$out/"
cp "$v/VPhoneDaemon/Configuration/vphoned.plist" "$out/"
cd "$out"
xcodebuild -version >> revisions.txt
shasum -a 256 vphoned icli vphoned.plist > SHA256SUMS
tar -czf "$work/sinapis-guest-ios-arm64.tar.gz" ./*
mv "$work/sinapis-guest-ios-arm64.tar.gz" .
cat SHA256SUMS
