#!/usr/bin/env python3
"""Compile patched AArch64 softmmu units as x64 objects using unpacked SDKs.

Use the generated target and QAPI headers of an aarch64-softmmu build.
The host feature subset is for compile probes only, not for linking QEMU.
"""

import argparse
import os
from pathlib import Path
import shutil
import subprocess


def probe(args, win):
    sdk = (args.mingw if win else args.linux).resolve()
    src = args.source.resolve()
    build = args.build.resolve()
    out = args.output / ("windows" if win else "linux")
    out.mkdir(parents=True, exist_ok=True)
    # The two portable zlib API headers suffice for helper-a64's crc32.
    for header in ("zlib.h", "zconf.h"):
        shutil.copyfile(args.zlib / header, out / header)
    tools = sdk / "usr/bin"
    env = dict(os.environ, PATH=str(tools) + os.pathsep + os.environ["PATH"])
    defines = ["HOST_X86_64", "CONFIG_TCG", "CONFIG_INT128", "CONFIG_INT128_TYPE",
               "CONFIG_ATOMIC64"]
    if args.shadow:
        defines.append("SINAPIS_TCG_SHADOW")
    if args.cx16:
        defines.append("CONFIG_CMPXCHG128")
    if win:
        defines.append("CONFIG_WIN32")
        cmd = [tools / "x86_64-w64-mingw32-gcc-posix",
               "-I", sdk / "mingw64/include/glib-2.0",
               "-I", sdk / "mingw64/lib/glib-2.0/include"]
    else:
        defines += ["CONFIG_LINUX", "CONFIG_POSIX", "CONFIG_EVENTFD", "CONFIG_IOVEC"]
        cmd = [tools / "x86_64-linux-gnu-gcc-13", "--sysroot=" + str(sdk),
               "-B" + str(sdk / "usr/x86_64-linux-gnu/bin") + "/",
               "-I", sdk / "usr/include/glib-2.0",
               "-I", sdk / "usr/lib/x86_64-linux-gnu/glib-2.0/include",
               "-isystem", src / "linux-headers", "-D_GNU_SOURCE"]
    (out / "config-host.h").write_text(
        "#pragma once\n" + "".join(f"#define {d} 1\n" for d in defines),
        encoding="utf-8")
    cmd += ["-I", out, "-O2", "-march=x86-64", "-std=gnu11", "-Wall",
            "-Werror=implicit-function-declaration", "-fno-strict-aliasing",
            "-D_FILE_OFFSET_BITS=64"]
    if args.cx16:
        cmd.append("-mcx16")
    target = ["-DCOMPILING_PER_TARGET", '-DCONFIG_TARGET="aarch64-softmmu-config-target.h"',
              '-DCONFIG_DEVICES="aarch64-softmmu-config-devices.h"']
    for directory in (out, build, src, build / "target/arm", src / "target/arm",
                      build / "libqemu-aarch64-softmmu.a.p",
                      build / "qapi", build / "trace", src / "include",
                      src / "host/include/x86_64", src / "host/include/generic",
                      src / "tcg/i386"):
        cmd += ["-iquote", directory]
    for unit in args.units:
        obj = out / (unit.replace("/", "_") + ".o")
        # Match libsystem's target-independent TCG compilation context.
        common = ("tcg/tcg.c", "tcg/tcg-op.c", "tcg/tcg-op-vec.c",
                  "tcg/tcg-common.c", "tcg/optimize.c",
                  "accel/tcg/cpu-exec.c", "accel/tcg/cpu-exec-common.c")
        config = ["-DCONFIG_SOFTMMU"] if unit in common else target
        subprocess.run([*cmd, *config, "-c", src / unit, "-o", obj], env=env, check=True)
        fmt = subprocess.check_output(["file", "-b", obj], text=True)
        if ("amd64 COFF" if win else "ELF 64-bit LSB relocatable, x86-64") not in fmt:
            raise RuntimeError(fmt)
        print(obj, fmt.strip())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--shadow", action="store_true")
    parser.add_argument("--cx16", action="store_true",
                        help="compile the x64 CMPXCHG16B path for both host ABIs")
    parser.add_argument("--zlib", type=Path, default=Path("/usr/include"))
    for name in ("source", "build", "linux", "mingw", "output"):
        parser.add_argument("--" + name, required=True, type=Path)
    parser.add_argument("units", nargs="+")
    args = parser.parse_args()
    probe(args, False)
    probe(args, True)


if __name__ == "__main__":
    main()
