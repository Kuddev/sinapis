#!/usr/bin/env python3
"""Exercise a real portable helper: test_portable.py BINARY [--report JSON]."""

import argparse
import hashlib
import json
from pathlib import Path
import random
import struct
import subprocess
import sys
import tempfile


TIMEOUT = 30
# Swift ArgumentParser 在 Windows 使用 ERROR_BAD_ARGUMENTS (160)，POSIX 使用 EX_USAGE (64)。
REJECTION_CODES = (1, 160) if sys.platform == "win32" else (1, 64)
INPUT = "输入 文件.bin"
OUTPUT = "输出 文件.bin"
DESCRIPTION = "Synthetic portable firmware fixture"

# ldr x1,[x20,#0x38]; add x2,sp,#4; bl +16;
# ldp x0,x1,[x20,#0x30]; add x2,sp,#8; bl +4; ret.
# Both calls target the final ret; the selector24 patch replaces only the first.
TXM = struct.pack("<7I", 0xF9401E81, 0x910013E2, 0x94000004,
                  0xA9430680, 0x910023E2, 0x94000001, 0xD65F03C0)
PATCHED_TXM = TXM[:8] + struct.pack("<I", 0xD2800000) + TXM[12:]


def require(condition, message):
    if not condition:
        raise AssertionError(message)


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def der(tag, value):
    size = len(value)
    length = bytes([size]) if size < 128 else size.to_bytes((size.bit_length() + 7) // 8, "big")
    if size >= 128:
        length = bytes([0x80 | len(length)]) + length
    return bytes([tag]) + length + value


def integer(value):
    raw = value.to_bytes(max(1, (value.bit_length() + 7) // 8), "big")
    return der(2, (b"\0" if raw[0] & 0x80 else b"") + raw)


def im4p(payload, extra=b"", fourcc=b"trst"):
    return der(0x30, der(0x16, b"IM4P") + der(0x16, fourcc)
               + der(0x16, DESCRIPTION.encode("ascii")) + der(4, payload) + extra)


def read_der(data):
    """Read generated output independently, checking that every length fits."""
    require(len(data) >= 2, "Truncated DER header")
    size, offset = data[1], 2
    if size & 0x80:
        width = size & 0x7F
        require(0 < width <= 8 and len(data) >= offset + width, "Invalid DER length")
        size = int.from_bytes(data[offset:offset + width], "big")
        offset += width
    end = offset + size
    require(end <= len(data), "DER body exceeds its container")
    return data[0], data[offset:end], data[end:]


def container_fields(data, fourcc=b"trst"):
    tag, body, rest = read_der(data)
    require(tag == 0x30 and not rest, "Expected exactly one IM4P sequence")
    fields = []
    while body:
        tag, value, body = read_der(body)
        fields.append((tag, value))
    require(fields[:3] == [(0x16, b"IM4P"), (0x16, fourcc),
                           (0x16, DESCRIPTION.encode("ascii"))], "IM4P metadata changed")
    require(len(fields) >= 4 and fields[3][0] == 4, "Missing IM4P octet payload")
    return fields


def snapshot(directory):
    return {str(p.relative_to(directory)): sha256(p) if p.is_file() else "directory"
            for p in directory.rglob("*")}


class Suite:
    def __init__(self, binary, directory, report):
        self.binary = str(binary)
        self.directory = directory
        self.report = report

    def check(self, name, action):
        directory = self.directory / name
        directory.mkdir()
        try:
            action(directory)
        except Exception as error:
            message = f"{type(error).__name__}: {error}"
            self.report["failed_checks"].append({"name": name, "error": message})
            print(f"FAIL {name}: {message}", flush=True)
        else:
            self.report["passed_checks"].append(name)
            print(f"PASS {name}", flush=True)

    def invoke(self, directory, *arguments):
        # Deliberately inherit env, including PATH and DLL/library search settings.
        # No shell or executable lookup is needed, even when PATH is empty.
        return subprocess.run([self.binary, *arguments], cwd=directory,
                              stdin=subprocess.DEVNULL, capture_output=True,
                              encoding="utf-8", errors="replace", timeout=TIMEOUT)

    @staticmethod
    def diagnostic(result):
        return f"exit={result.returncode}; stdout={result.stdout[-2000:]!r}; stderr={result.stderr[-4000:]!r}"

    def success(self, directory, *arguments):
        result = self.invoke(directory, *arguments)
        require(result.returncode == 0, self.diagnostic(result))

    def reject(self, name, command, payload, options=(), existing=False, same=False, extra_files=None):
        def action(directory):
            if payload is not None:
                (directory / INPUT).write_bytes(payload)
            if existing:
                (directory / OUTPUT).write_bytes(b"preserve existing output\x00\xff")
            for name, data in (extra_files or {}).items():
                (directory / name).write_bytes(data)
            output = INPUT if same else OUTPUT
            before = snapshot(directory)
            result = self.invoke(directory, command, "--input", INPUT, "--output", output, *options)
            unchanged = snapshot(directory) == before
            require(result.returncode in REJECTION_CODES and unchanged,
                    f"Expected exit {REJECTION_CODES} and unchanged files (unchanged={unchanged}); "
                    + self.diagnostic(result))
        self.check(name, action)


def roundtrip(suite, directory, compression, payload):
    source = directory / INPUT
    source.write_bytes(payload)
    suite.success(directory, "im4p-create", "-i", INPUT, "-o", "容器 文件.im4p",
                  "--fourcc", "trst", "--description", DESCRIPTION,
                  "--compression", compression)
    container = (directory / "容器 文件.im4p").read_bytes()
    fields = container_fields(container)
    if compression == "none":
        require(container == im4p(payload), "Uncompressed IM4P differs from the independent fixture")
    elif compression == "lzss":
        require(fields[3][1].startswith(b"complzss"), "LZSS compression was not applied")
        require(struct.unpack_from(">I", fields[3][1], 12)[0] == len(payload), "Wrong LZSS length")
    else:
        require(len(fields) == 5 and fields[4] == (0x30, integer(1) + integer(len(payload))),
                "Wrong LZFSE compression metadata")
        require(fields[3][1].startswith((b"bvx-", b"bvx1", b"bvx2", b"bvxn")),
                "LZFSE compression was not applied")
    suite.success(directory, "im4p-extract", "-i", "容器 文件.im4p", "-o", OUTPUT)
    require((directory / OUTPUT).read_bytes() == payload, "Roundtrip payload mismatch")
    require(source.read_bytes() == payload, "Roundtrip modified its input")
    require((directory / "容器 文件.im4p").read_bytes() == container, "Extraction modified IM4P")


def patch_txm(suite, directory, compression):
    (directory / INPUT).write_bytes(TXM)
    source = INPUT
    options = ["--format", "raw"]
    if compression is not None:
        source = "TXM 容器.im4p"
        suite.success(directory, "im4p-create", "-i", INPUT, "-o", source,
                      "--fourcc", "trst", "--compression", compression)
        options = []  # Exercise the default IM4P input format.
    original = (directory / source).read_bytes()
    suite.success(directory, "patch-component", "--component", "txm", "--quiet",
                  "--input", source, "--output", OUTPUT, *options)
    result = (directory / OUTPUT).read_bytes()
    require(result == PATCHED_TXM, "Expected only BL at offset 8 to become mov x0,#0")
    require((directory / source).read_bytes() == original, "Patching modified its input")
    require((directory / INPUT).read_bytes() == TXM, "Patching modified the raw fixture")


def repack(suite, directory, compression, fourcc):
    (directory / INPUT).write_bytes(TXM)
    suite.success(directory, "im4p-create", "-i", INPUT, "-o", "原始.im4p",
                  "--fourcc", fourcc, "--description", DESCRIPTION, "--compression", compression)
    tag, body, rest = read_der((directory / "原始.im4p").read_bytes())
    require(tag == 0x30 and not rest, "Invalid original fixture")
    payp = der(0xA0, der(0x30, der(0x16, b"PAYP") + der(0x31, integer(0x1000))))
    extension = der(0xA1, der(4, b"Preserve unknown extension with PAYP marker"))
    original = der(0x30, body + payp + extension)
    (directory / "原始.im4p").write_bytes(original)
    # A different length catches a stale LZFSE uncompressed-size record.
    replacement = PATCHED_TXM * 17 + b"PAYP"
    (directory / "补丁.bin").write_bytes(replacement)
    suite.success(directory, "im4p-repack", "-i", "原始.im4p", "--payload", "补丁.bin", "-o", OUTPUT)
    rebuilt = (directory / OUTPUT).read_bytes()
    fields = container_fields(rebuilt, fourcc.encode("ascii"))
    require(rebuilt.endswith(payp + extension), "Repacking changed encoded extension fields")
    if fourcc == "ibss":
        require(fields[3][1].startswith((b"bvx-", b"bvx1", b"bvx2", b"bvxn")), "iBSS requires LZFSE")
        require(len(fields) == 7 and fields[4] == (0x30, integer(1) + integer(len(replacement))),
                "Repacking left stale or duplicate compression metadata")
    else:
        require(len(fields) == 6 and fields[3] == (4, replacement), "Expected an uncompressed replacement")
    suite.success(directory, "im4p-extract", "-i", OUTPUT, "-o", "提取.bin")
    require((directory / "提取.bin").read_bytes() == replacement, "Repacked payload mismatch")
    require((directory / "原始.im4p").read_bytes() == original, "Repacking changed the original")
    require((directory / "补丁.bin").read_bytes() == replacement, "Repacking changed the raw payload")


def kernel_header(commands=b"", count=1, declared=None, cpu=0x0100000C):
    return struct.pack("<8I", 0xFEEDFACF, cpu, 0, 2, count,
                       len(commands) if declared is None else declared, 0, 0) + commands


def keystore_kernel():
    # Synthetic selector-12 count check from the pinned upstream
    # FirmwarePatcherTests/Kernel/KernelAksUnlockBagTests.swift, with a code cave.
    words = (0xD503249F, 0xB9402A68, 0x71000D1F, 0x54000140,
             0x7100111F, 0x54000141, 0xB9405268, 0x35000108,
             0xF9401268, 0xF9400D09, 0xF100013F, 0x1A9F07F9,
             0x14000002, 0xD503201F, 0xD503201F, 0xD503201F)
    code = (b"\xd4" * 32 + struct.pack("<16I", *words) + b"\0" * 32).ljust(0x100, b"\xd4")
    command = struct.pack("<II16sQQQQiiII", 0x19, 72, b"__TEXT_EXEC",
                          0xFFFFFE0007004000, len(code), 0x100, len(code), 5, 5, 0, 0)
    return kernel_header(command).ljust(0x100, b"\0") + code


def patch_keystore(suite, directory, version):
    original = keystore_kernel()
    (directory / INPUT).write_bytes(original)
    suite.success(directory, "patch-component", "--component", "kernel-cfw", "--format", "raw",
                  "--target-os", version, "--quiet", "--input", INPUT, "--output", OUTPUT)
    expected = bytearray(original)
    struct.pack_into("<I", expected, 0x130, 0x1400000C)
    struct.pack_into("<6I", expected, 0x160, 0x7100111F, 0x54000080, 0x7100151F,
                     0x54000040, 0x17FFFFFB, 0x17FFFFF1)
    require((directory / OUTPUT).read_bytes() == expected,
            "Expected only the count-4/count-5 branch and its six-instruction trampoline")
    require((directory / INPUT).read_bytes() == original, "Kernel patch changed its input")


def segment(file_offset=0, file_size=0, vm_address=0x1000, vm_size=0x1000,
            sections=b"", count=None):
    return struct.pack("<II16sQQQQiiII", 0x19, 72 + len(sections), b"__TEXT",
                       vm_address, vm_size, file_offset, file_size, 7, 5,
                       len(sections) // 80 if count is None else count, 0) + sections


def malformed_kernels():
    section = struct.pack("<16s16sQQIIIIIIII", b"__text", b"__TEXT", 0x1000,
                          4, 184, 2, 0, 0, 0, 0, 0, 0)
    return {
        "short-header": kernel_header(count=0)[:28],
        "wrong-magic": b"\0" * 32,
        "wrong-cpu": kernel_header(count=0, cpu=0x01000007),
        "missing-table": kernel_header(declared=8),
        "huge-table": kernel_header(declared=0xFFFFFFFF),
        "huge-count": kernel_header(b"\0" * 8, count=0xFFFFFFFF),
        "zero-command": kernel_header(struct.pack("<II", 1, 0)),
        "oversized-command": kernel_header(struct.pack("<II", 1, 0xFFFFFFFF)),
        "short-second-command": kernel_header(struct.pack("<II", 1, 16) + b"\0" * 8, count=2),
        "unclaimed-command-bytes": kernel_header(struct.pack("<II", 1, 8) + b"\0" * 8),
        "short-segment": kernel_header(struct.pack("<II", 0x19, 8)),
        "segment-offset": kernel_header(segment(file_offset=0xFFFFFFFFFFFFFFFF)),
        "segment-size": kernel_header(segment(file_size=0xFFFFFFFFFFFFFFFF)),
        "segment-vm-overflow": kernel_header(segment(vm_address=0xFFFFFFFFFFFFFFFF, vm_size=1)),
        "section-count": kernel_header(segment(count=1)),
        "section-range": kernel_header(segment(sections=section)),
    }


def dyld_version(suite, directory, version, expected_success):
    # 无关版本必须保持缓存逐字节不变；需要补丁的版本仍须校验真实缓存结构。
    (directory / "dyld_shared_cache_arm64e").write_bytes(b"invalid cache sentinel")
    arguments = ["patch-dyld", "--directory", str(directory)]
    if version is not None:
        arguments += ["--target-os", version]
    before = snapshot(directory)
    result = suite.invoke(directory, *arguments)
    require((result.returncode == 0) if expected_success else result.returncode in REJECTION_CODES,
            suite.diagnostic(result))
    require(snapshot(directory) == before, "Version selection changed an unrelated or invalid cache")


def run_checks(suite):
    for version in ("26.1", "26.6.2", "26.10"):
        suite.check(f"dyld-no-boot-patches-{version}",
                    lambda directory, v=version: dyld_version(suite, directory, v, True))
    for version in (None, "invalid", "126.6", "26.0", "18.6", "27.0"):
        suite.check(f"dyld-reject-invalid-cache-{version or 'missing-version'}",
                    lambda directory, v=version: dyld_version(suite, directory, v, False))
    rng = random.Random(0x53494E41)
    random_data = bytes(rng.getrandbits(8) for _ in range(2048))
    for component in ("seputil", "mobileactivationd", "launchd-cache-loader"):
        suite.reject(f"guest-service-invalid-{component}", "patch-guest-executable", random_data,
                     ("--component", component, "--target-os", "26.6.2"))
    suite.reject("preboot-invalid-container", "patch-preboot", random_data,
                 ("--donor", "donor.im4p", "--target-os", "26.6.2"),
                 extra_files={"donor.im4p": im4p(TXM, fourcc=b"dtre")})
    payload = bytes(range(256)) * 16 + b"\0" * 1024 + random_data
    for compression in ("none", "lzss", "lzfse"):
        suite.check(f"roundtrip-{compression}",
                    lambda directory, c=compression: roundtrip(suite, directory, c, payload))
    for payload_size in (1, 2, 3):
        suite.check(f"roundtrip-lzss-{payload_size}-bytes",
                    lambda directory, n=payload_size: roundtrip(suite, directory, "lzss", b"x" * n))
    for compression in (None, "none", "lzss", "lzfse"):
        suite.check(f"txm-selector24-{compression or 'raw'}",
                    lambda directory, c=compression: patch_txm(suite, directory, c))
    for fourcc in ("trxm", "ibss"):
        for compression in ("none", "lzss", "lzfse"):
            suite.check(f"repack-{fourcc}-{compression}",
                        lambda directory, c=compression, tag=fourcc: repack(suite, directory, c, tag))

    repack_options = ("--payload", "补丁.bin")
    replacement = {"补丁.bin": PATCHED_TXM}
    for name, data in {
        "missing": None, "empty": b"", "malformed": b"\x30\x00",
        "encrypted": im4p(TXM, extra=der(4, b"keybag")),
        "misplaced-keybag": im4p(TXM, extra=der(0xA0, b"") + der(4, b"keybag")),
        "unsupported-compression": im4p(TXM, extra=der(0x30, integer(2) + integer(len(TXM)))),
        "invalid-compression-tags": im4p(TXM, extra=der(0x30, der(4, b"\x01") + integer(len(TXM)))),
    }.items():
        suite.reject(f"repack-{name}", "im4p-repack", data, repack_options, extra_files=replacement)
    suite.reject("repack-missing-payload", "im4p-repack", im4p(TXM), repack_options)
    suite.reject("repack-empty-payload", "im4p-repack", im4p(TXM), repack_options,
                 extra_files={"补丁.bin": b""})
    suite.reject("repack-existing-output", "im4p-repack", im4p(TXM), repack_options,
                 existing=True, extra_files=replacement)
    suite.reject("repack-same-path", "im4p-repack", im4p(TXM), repack_options,
                 same=True, extra_files=replacement)
    suite.reject("repack-output-is-payload", "im4p-repack", im4p(TXM), ("--payload", OUTPUT),
                 extra_files={OUTPUT: PATCHED_TXM})

    txm_options = ("--component", "txm", "--format", "raw", "--quiet")
    for component in ("txm", "ibss", "ibec", "kernel-base", "kernel-cfw"):
        options = ("--component", component, "--format", "raw", "--quiet")
        if component == "kernel-cfw":
            options += ("--target-os", "26.1")
        suite.reject(f"random-{component}", "patch-component", random_data, options)
    suite.reject("txm-ambiguous-selector24", "patch-component", TXM + TXM, txm_options)
    suite.reject("txm-unaligned", "patch-component", TXM + b"\0", txm_options)
    suite.reject("raw-requires-format", "patch-component", TXM, ("--component", "txm"))

    for command, data, options in (
        ("im4p-create", TXM, ("--fourcc", "trst")),
        ("im4p-extract", im4p(TXM), ()),
        ("patch-component", TXM, txm_options),
    ):
        suite.reject(f"{command}-missing", command, None, options)
        suite.reject(f"{command}-empty", command, b"", options)
        suite.reject(f"{command}-existing-output", command, data, options, existing=True)
        suite.reject(f"{command}-same-path", command, data, options, same=True)

    for name, data in {
        "random": random_data,
        "short-der": b"\x30",
        "empty-sequence": b"\x30\x00",
        "indefinite-der": b"\x30\x80\x00\x00",
        "truncated-length": b"\x30\x82\x01",
        "oversized-der": b"\x30\x84\xff\xff\xff\xff",
        "truncated-body": im4p(TXM)[:-1],
        "trailing-bytes": im4p(TXM) + b"\0",
        "empty-payload": im4p(b""),
        "wrong-payload-tag": der(0x30, der(0x16, b"IM4P") + der(0x16, b"trst")
                                 + der(0x16, b"fixture") + der(0x16, TXM)),
        "truncated-lzss-header": im4p(b"complzss"),
        "missing-fields": der(0x30, der(0x16, b"IM4P")),
        "wrong-magic": im4p(TXM).replace(b"IM4P", b"BAD!", 1),
        "wrong-fourcc": im4p(TXM, fourcc=b"bad"),
        "encrypted": im4p(TXM, extra=der(4, b"keybag")),
    }.items():
        suite.reject(f"extract-{name}", "im4p-extract", data)
        suite.reject(f"patch-{name}", "patch-component", data, ("--component", "txm"))

    for size in (512 * 1024 * 1024 + 1, 0xFFFFFFFF):
        compressed = b"complzss" + struct.pack(">4I", 1, size, 1, 1) + b"\0" * 352 + b"\0"
        suite.reject(f"lzss-size-{size}", "im4p-extract", im4p(compressed))
    truncated = b"complzss" + struct.pack(">4I", 1, 16, 2, 1) + b"\0" * 352 + b"\xffA"
    suite.reject("lzss-truncated", "im4p-extract", im4p(truncated))
    # A valid LZFSE uncompressed block keeps size-claim tests independent of encoders.
    lzfse = b"bvx-" + struct.pack("<I", 4) + b"test" + b"bvx$"
    for size in (512 * 1024 * 1024 + 1, 0xFFFFFFFFFFFFFFFF):
        info = der(0x30, integer(1) + integer(size))
        suite.reject(f"lzfse-size-{size}", "im4p-extract", im4p(lzfse, extra=info))
    suite.reject("lzfse-truncated", "im4p-extract",
                 im4p(b"bvx2", extra=der(0x30, integer(1) + integer(16))))

    for target in (None, "invalid"):
        options = ("--component", "kernel-cfw", "--format", "raw")
        if target is not None:
            options += ("--target-os", target)
        suite.reject(f"kernel-cfw-target-{target or 'missing'}", "patch-component", TXM, options)
    for component in ("kernel-base", "kernel-cfw"):
        options = ("--component", component, "--format", "raw", "--quiet")
        if component == "kernel-cfw":
            options += ("--target-os", "26.1")
        for name, data in malformed_kernels().items():
            suite.reject(f"{component}-{name}", "patch-component", data, options)
    for version in ("26.6", "26.6.2", "26.7"):
        suite.check(f"kernel-cfw-keystore-{version}",
                    lambda directory, v=version: patch_keystore(suite, directory, v))
    for version in ("26.5", "126.6"):
        suite.reject(f"kernel-cfw-keystore-unchanged-{version}", "patch-component", keystore_kernel(),
                     ("--component", "kernel-cfw", "--format", "raw", "--target-os", version, "--quiet"))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--report", type=Path)
    arguments = parser.parse_args()
    binary = arguments.binary.resolve()
    if arguments.report and arguments.report.resolve() == binary:
        parser.error("The report must not overwrite the executable")
    report = {"schema": 1, "binary": str(binary), "binary_sha256": "",
              "platform": sys.platform, "passed": False, "timeout_seconds": TIMEOUT,
              "passed_checks": [], "failed_checks": []}
    try:
        require(binary.is_file(), f"Executable does not exist: {binary}")
        report["binary_sha256"] = sha256(binary)
        with tempfile.TemporaryDirectory(prefix="sinapis portable 测试 ") as temporary:
            suite = Suite(binary, Path(temporary), report)
            run_checks(suite)
        require(sha256(binary) == report["binary_sha256"], "Executable changed during testing")
    except Exception as error:
        report["failed_checks"].append({"name": "runner", "error": f"{type(error).__name__}: {error}"})
        print(f"FAIL runner: {error}", file=sys.stderr)
    report["passed"] = bool(report["passed_checks"]) and not report["failed_checks"]
    if arguments.report:
        arguments.report.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"{len(report['passed_checks'])} passed, {len(report['failed_checks'])} failed")
    return 0 if report["passed"] else 1


if __name__ == "__main__":
    sys.exit(main())
