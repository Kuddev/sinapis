#!/usr/bin/env python3
"""Package a Linux renderer with its exact source and required Apple-PV symbols."""
import hashlib
import json
import re
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile

work, output = map(Path, sys.argv[1:])
root = Path(__file__).resolve().parent
source = work / "reims-vgpu"
library = source / "target/release/libreims_vgpu_c.so"
symbols = set(line.split()[-1] for line in subprocess.check_output(
    ["nm", "-D", "--defined-only", str(library)], text=True).splitlines() if line.split())
required = {"rvg_device_create", "rvg_device_release", "rvg_display_create",
            "rvg_frame_release", "rvg_iosurface_device_create",
            "rvg_iosurface_device_save", "rvg_iosurface_device_load"}
missing = required - symbols
if missing:
    raise SystemExit("Missing Apple-PV entry points: " + ", ".join(sorted(missing)))
versions = subprocess.check_output(["objdump", "-T", str(library)], text=True)
glibc = max((tuple(map(int, match.split("."))) for match in re.findall(r"GLIBC_(\d+\.\d+)", versions)), default=(0, 0))
if glibc > (2, 39):
    raise SystemExit(f"Renderer requires GLIBC_{glibc[0]}.{glibc[1]}; build on Ubuntu 24.04")
output.mkdir(parents=True, exist_ok=False)
stage = output / "runtime"
(stage / "lib").mkdir(parents=True)
shutil.copy2(library, stage / "lib/libreims_vgpu_c.so")
shutil.copytree(source / "crates/reims-vgpu-c/include", stage / "include")
shutil.copy2(root / "NOTICE", stage / "NOTICE")
for path in source.glob("*LICENSE*"):
    if path.is_file():
        shutil.copy2(path, stage / path.name)
for path in source.glob("COPYING*"):
    if path.is_file():
        shutil.copy2(path, stage / path.name)
with library.open("rb") as stream:
    library_sha256 = hashlib.file_digest(stream, "sha256").hexdigest()
manifest = {
    "schema": 1, "component": "sinapis-ios-renderer", "platform": "linux-amd64",
    "sources": json.loads((root / "sources.json").read_text(encoding="utf-8")),
    "apple_pv_symbols_verified": True, "ios_boot_verified": False,
    "glibc_min": ".".join(map(str, glibc)),
    "library_sha256": library_sha256,
}
(stage / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
runtime_archive = output / "sinapis-ios-renderer-linux-amd64.tar.gz"
with tarfile.open(runtime_archive, "w:gz") as archive:
    archive.add(stage, arcname=".")
source_archive = output / "sinapis-ios-renderer-source.tar.gz"
def include(info):
    return None if {".git", "target", "__pycache__"}.intersection(Path(info.name).parts) else info
with tarfile.open(source_archive, "w:gz") as archive:
    for directory in ["reims-vgpu", "metal2vulkan"]:
        archive.add(work / directory, arcname=directory, filter=include)
    archive.add(root, arcname="sinapis-build", filter=include)
with (output / "SHA256SUMS").open("w", encoding="utf-8") as sums:
    for path in [runtime_archive, source_archive]:
        with path.open("rb") as stream:
            sums.write(f"{hashlib.file_digest(stream, 'sha256').hexdigest()}  {path.name}\n")
shutil.rmtree(stage)
