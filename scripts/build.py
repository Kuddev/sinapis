#!/usr/bin/env python3
"""Build native launchers and a portable archive; never download guest OS assets."""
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

ROOT = Path(__file__).resolve().parents[1]
VERSION = "0.1.2-preview"


def run(argv, env=None):
    subprocess.run(argv, cwd=ROOT, env=env, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"), help="Go executable")
    parser.add_argument("--target", choices=[f"{osname}-{arch}" for osname in
                        ("windows", "linux", "darwin") for arch in ("amd64", "arm64")])
    parser.add_argument("--acceptance-tools", action="store_true", help="Include native acceptance scripts and frame capture")
    args = parser.parse_args()
    if not args.go:
        parser.error("Go is required; use --go /path/to/go")
    go = str(Path(args.go).resolve())
    target = args.target or subprocess.check_output(
        [go, "env", "GOOS", "GOARCH"], cwd=ROOT, text=True).strip().replace("\n", "-")
    osname, arch = target.split("-")
    env = dict(os.environ, GOOS=osname, GOARCH=arch, GOWORK="off",
               CGO_ENABLED="1" if osname == "darwin" else "0")
    output = ROOT / "build" / target
    output.mkdir(parents=True, exist_ok=True)
    ext = ".exe" if osname == "windows" else ""
    gui = output / ("sinapis" + ext)
    flags = "-s -w" + (" -H=windowsgui" if osname == "windows" else "")
    run([go, "build", "-mod=vendor", "-trimpath", "-ldflags=" + flags,
         "-o", str(gui), "./cmd/sinapis"], env)
    if osname == "windows":
        host_env = dict(os.environ, GOWORK="off")
        run([go, "run", "-mod=vendor", "scripts/iconpack.go", "--exe", str(gui),
             "--version", VERSION.split("-")[0]], host_env)
    files = []
    extra = []
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    if osname == "darwin":
        files.append((gui, "Sinapis.app/Contents/MacOS/Sinapis"))
        files.append((ROOT / "assets/icons/icon.icns", "Sinapis.app/Contents/Resources/icon.icns"))
        files.append((gui, "sinapis"))
        extra.append(("Sinapis.app/Contents/Info.plist", plistlib.dumps({
            "CFBundleIdentifier": "dev.sinapis.launcher", "CFBundleName": "Sinapis",
            "CFBundleDisplayName": "Sinapis · 芥子", "CFBundleExecutable": "Sinapis",
            "CFBundlePackageType": "APPL", "CFBundleIconFile": "icon.icns",
            "CFBundleShortVersionString": VERSION.split("-")[0],
            "CFBundleVersion": "1", "NSHighResolutionCapable": True,
        })))
    else:
        files.append((gui, gui.name))
    if osname == "linux":
        files.append((ROOT / "assets/icons/icon.png", "icons/sinapis.png"))
    if osname == "windows":
        helper = output / "sinapisctl.exe"
        run([go, "build", "-mod=vendor", "-trimpath", "-ldflags=-s -w",
             "-o", str(helper), "./cmd/sinapisctl"], env)
        files.append((helper, helper.name))
    if args.acceptance_tools:
        capture = output / ("sinapis-frame-capture" + ext)
        run([go, "build", "-mod=vendor", "-trimpath", "-ldflags=-s -w",
             "-o", str(capture), "./scripts/ios-engine/capture"], env)
        files.extend([(capture, capture.name),
                      (ROOT / "scripts/accept_native.py", "scripts/accept_native.py"),
                      (ROOT / "docs/windows-acceptance-20261207.md", "docs/windows-acceptance-20261207.md"),
                      (ROOT / "internal/nativeios/README.md", "internal/nativeios/README.md"),
                      (ROOT / "docs/handoff-20261206-native-ios.md", "docs/handoff-20261206-native-ios.md"),
                      (ROOT / "scripts/ios-engine/README.md", "scripts/ios-engine/README.md")])
    for name in ("README.md", "README.zh-CN.md", "LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md", "docs/validation.md", "docs/windows-test.md", "docs/windows-ios-devloop.md"):
        source = ROOT / name
        if source.is_file():
            files.append((source, name))
    # Every vendored module carries its own notices, including API and keychain
    # dependencies added after the initial launcher package.
    modules = []
    for line in (ROOT / "vendor/modules.txt").read_text(encoding="utf-8").splitlines():
        if line.startswith("# ") and " => " not in line:
            modules.append(line.split()[1])
    for module in modules:
        for name in ("LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING", "NOTICE", "PATENTS"):
            source = ROOT / "vendor" / module / name
            if source.is_file():
                files.append((source, f"licenses/{module}/{name}"))
    files.extend([(ROOT / "assets/icons/LICENSE", "licenses/lucide/LICENSE"),
                  (ROOT / "third_party/mujica/THIRD_PARTY_NOTICES.md",
                   "licenses/mujica/THIRD_PARTY_NOTICES.md"),
                  (ROOT / "third_party/go/LICENSE", "licenses/go/LICENSE"),
                  (ROOT / "third_party/go/PATENTS", "licenses/go/PATENTS")])
    for source in (ROOT / "third_party/firmware-catalog").glob("*.LICENSE"):
        files.append((source, f"licenses/firmware-catalog/{source.name}"))
    manifest = {"version": VERSION, "commit": commit, "target": target, "contains_guest_images": False,
                "source_dirty": bool(subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT, text=True).strip()),
                "acceptance_tools": args.acceptance_tools,
                "go": subprocess.check_output([go, "version"], text=True).strip(),
                "files": {name: {"bytes": source.stat().st_size,
                                   "sha256": hashlib.sha256(source.read_bytes()).hexdigest()}
                          for source, name in files}}
    extra.append(("BUILD.json", json.dumps(manifest, ensure_ascii=False, indent=2).encode()))
    suffix = f"-acceptance-{commit[:8]}" if args.acceptance_tools else ""
    archive = ROOT / "build" / f"sinapis-{VERSION}-{target}{suffix}.zip"
    with zipfile.ZipFile(archive, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as z:
        for source, name in files:
            z.write(source, name)
        for name, data in extra:
            z.writestr(name, data)
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    archive.with_suffix(".zip.sha256").write_text(f"{digest}  {archive.name}\n")
    print(json.dumps({"archive": str(archive), "bytes": archive.stat().st_size,
                      "sha256": digest}, ensure_ascii=False))
    if archive.stat().st_size > 40_000_000:
        raise SystemExit("Portable archive exceeds the 40 MB acceptance target")


if __name__ == "__main__":
    main()
