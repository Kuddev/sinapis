#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Build an arm64 iOS app with Clang/LLD and a deterministic IPA with stdlib only."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import zipfile

SOURCE = Path(__file__).resolve().parent
DEFAULT_OUT = Path.home() / ".local/state/sinapis/ipa-sample-omni/artifacts"


def tool(value, fallback):
    found = shutil.which(value)
    if found:
        # LLD selects the Mach-O driver from argv[0]; keep the ld64.lld symlink.
        return os.path.abspath(found)
    if value == "ld64.lld" and fallback.is_file():
        return str(fallback)
    raise RuntimeError(f"Tool not found: {value}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, default=DEFAULT_OUT)
    parser.add_argument("--clang", default=os.environ.get("CLANG", "clang"))
    parser.add_argument("--linker", default=os.environ.get("LD64_LLD", "ld64.lld"))
    args = parser.parse_args()
    out = args.out.expanduser().resolve()
    # Keep IPA, objects, logs and any future build intermediates outside Git.
    repo = SOURCE.parents[1]
    if out == repo or repo in out.parents:
        parser.error("--out must be outside the source repository")
    clang = tool(args.clang, Path("/usr/bin/clang"))
    linker = tool(args.linker, Path("/usr/lib/llvm-18/bin/ld64.lld"))
    out.mkdir(parents=True, exist_ok=True)
    work = out / "build"
    app = out / "Payload/SinapisHello.app"
    work.mkdir(parents=True, exist_ok=True)
    app.mkdir(parents=True, exist_ok=True)
    obj = work / "Hello.o"
    exe = app / "SinapisHello"
    # Relative inputs and fixed debug directories make paths reproducible.
    compile_cmd = [clang, "-target", "arm64-apple-ios15.0", "-fobjc-arc",
                   "-fobjc-runtime=ios-15.0", "-ffreestanding", "-fno-stack-protector",
                   "-O1", "-g", "-gdwarf-4", "-fdebug-compilation-dir=.",
                   "-Wall", "-Wextra", "-Werror", "-c", "main.m", "-o", str(obj)]
    # Keep function symbols and the deterministic UUID. Remove timestamped OSO
    # debug-map entries; full DWARF remains available in build/Hello.o.
    # On Windows ld64.lld embeds the output argument in the ad-hoc
    # signature identifier. Link from the app directory with a bare filename.
    link_cmd = [linker, "-arch", "arm64", "-platform_version", "ios", "15.0", "15.0",
                "-e", "_main", "-adhoc_codesign", "-S", "-o", exe.name, str(obj)]
    link_cmd.extend(str(SOURCE / "stubs" / name) for name in
                    ["UIKit.tbd", "Foundation.tbd", "CoreFoundation.tbd", "libobjc.tbd", "libSystem.tbd"])
    commands = [compile_cmd, link_cmd]
    with (out / "build.log").open("w", encoding="utf-8") as log:
        versions = {}
        for name, executable in [("clang", clang), ("linker", linker)]:
            version = subprocess.check_output([executable, "--version"], text=True)
            versions[name] = version.strip()
            log.write(version)
        for command, cwd in zip(commands, (SOURCE, app)):
            log.write(json.dumps({"cwd": str(cwd), "argv": command}) + "\n")
            log.flush()
            subprocess.run(command, cwd=cwd, stdout=log, stderr=subprocess.STDOUT, check=True)
    exe.chmod(0o755)
    metadata = {
        "CFBundleDevelopmentRegion": "en",
        "CFBundleDisplayName": "Sinapis Hello",
        "CFBundleExecutable": "SinapisHello",
        "CFBundleIdentifier": "dev.sinapis.hello",
        "CFBundleInfoDictionaryVersion": "6.0",
        "CFBundleName": "SinapisHello",
        "CFBundlePackageType": "APPL",
        "CFBundleShortVersionString": "1.0",
        "CFBundleVersion": "1",
        "CFBundleSupportedPlatforms": ["iPhoneOS"],
        "DTPlatformName": "iphoneos",
        "MinimumOSVersion": "15.0",
        "LSRequiresIPhoneOS": True,
        "UIDeviceFamily": [1, 2],
        "UIRequiredDeviceCapabilities": ["arm64"],
        "UILaunchScreen": {},
        "UISupportedInterfaceOrientations": ["UIInterfaceOrientationPortrait"],
        "UISupportedInterfaceOrientations~ipad": ["UIInterfaceOrientationPortrait",
                                                "UIInterfaceOrientationPortraitUpsideDown",
                                                "UIInterfaceOrientationLandscapeLeft",
                                                "UIInterfaceOrientationLandscapeRight"],
    }
    (app / "Info.plist").write_bytes(plistlib.dumps(metadata, sort_keys=True))
    (app / "PkgInfo").write_bytes(b"APPL????")
    shutil.copyfile(SOURCE / "LICENSE", app / "LICENSE")
    ipa = out / "SinapisHello.ipa"
    # Explicit file list prevents stale signing files from entering a rebuild.
    with zipfile.ZipFile(ipa, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
        for name in ["Info.plist", "LICENSE", "PkgInfo", "SinapisHello"]:
            member = zipfile.ZipInfo(f"Payload/SinapisHello.app/{name}", (2026, 1, 1, 0, 0, 0))
            member.create_system = 3
            member.external_attr = (0o100755 if name == "SinapisHello" else 0o100644) << 16
            member.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(member, (app / name).read_bytes(), compresslevel=9)
    digest = hashlib.sha256(ipa.read_bytes()).hexdigest()
    (out / "SinapisHello.ipa.sha256").write_text(f"{digest}  SinapisHello.ipa\n", encoding="utf-8")
    report = {"ipa": str(ipa), "sha256": digest, "bytes": ipa.stat().st_size,
              "bundle_id": metadata["CFBundleIdentifier"], "minimum_ios": "15.0",
              "architecture": "arm64", "signing": "LLD ad-hoc; guest vphoned must re-sign the bundle",
              "tools": versions, "commands": commands,
              "inputs_sha256": {str(path.relative_to(SOURCE)): hashlib.sha256(path.read_bytes()).hexdigest()
                                for path in sorted(SOURCE.rglob("*")) if path.is_file()}}
    (out / "build.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps({key: report[key] for key in ["ipa", "sha256", "bytes", "bundle_id"]}, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f"Build failed: {error}; see OUT/build.log")
