#!/usr/bin/env python3
"""Stage the pinned firmware component algorithms for native Windows/Linux."""
from pathlib import Path
import re
import shutil
import sys
import importlib.util

from prepare import fetch_sources

root = Path(__file__).resolve().parent


def stage(work):
    trees = fetch_sources(work)
    linux = trees['vphone-linux'] / 'linux-create'
    cli = trees['vphone-cli'] / 'VPhoneExecutable/VPhoneCommand'
    output = Path(work) / 'portable'
    if output.exists():
        raise SystemExit('Portable staging directory already exists: ' + str(output))
    output.mkdir()
    shutil.copy2(root / 'portable/Package.swift', output / 'Package.swift')
    shutil.copytree(root / 'portable/Command', output / 'Command')
    for name in ['VLCompression', 'Img4OpenSSL']:
        shutil.copytree(linux / 'Shims' / name, output / 'Shims' / name)
    shutil.copytree(root / 'portable/SinapisDigest', output / 'Shims/SinapisDigest')
    shutil.copytree(linux / 'Vendor/Img4tool', output / 'Vendor/Img4tool')
    shutil.copytree(root / 'portable/Img4tool', output / 'Vendor/Img4tool', dirs_exist_ok=True)
    patchkit = output / 'Sources/VPhonePatchKit'
    shutil.copytree(cli / 'VPhonePatchKit', patchkit)
    # Windows 把 Capstone 的 C enum 导入为 Int32；公共寄存器模型固定为 UInt32。
    # 保留枚举位模式；联合体只读取当前操作数类型对应的字段，避免把负立即数当寄存器转换。
    disassembler = patchkit / 'ARM64/ARM64Disassembler.swift'
    text = disassembler.read_text(encoding='utf-8')
    for value in ['raw.cc.rawValue', 'raw.reg.rawValue', 'raw.mem.base.rawValue',
                  'raw.mem.index.rawValue', 'raw.shift.type.rawValue']:
        original = 'rawValue: ' + value
        assert text.count(original) == 1, value
        text = text.replace(original, 'rawValue: UInt32(truncatingIfNeeded: ' + value + ')')
    for original, replacement in {
        'reg: ARM64Register(rawValue: UInt32(truncatingIfNeeded: raw.reg.rawValue)),':
            'reg: raw.type == AARCH64_OP_REG ? ARM64Register(rawValue: UInt32(truncatingIfNeeded: raw.reg.rawValue)) : .invalid,',
        'imm: raw.imm,': 'imm: raw.type == AARCH64_OP_IMM ? raw.imm : 0,',
        'mem: ARM64MemoryOperand(': 'mem: raw.type == AARCH64_OP_MEM ? ARM64MemoryOperand(',
        'disp: raw.mem.disp,\n            ),':
            'disp: raw.mem.disp,\n            ) : ARM64MemoryOperand(base: .invalid, index: .invalid, disp: 0),',
    }.items():
        assert text.count(original) == 1, original
        text = text.replace(original, replacement)
    text, count = re.subn(r'\bAARCH64_REG_[A-Z0-9_]+\.rawValue', r'UInt32(\g<0>)', text)
    assert count == 13, 'pinned Capstone register conversion sites changed'
    disassembler.write_text(text, encoding='utf-8')
    # External macOS patch-set loading is outside the component worker contract.
    # Keep the upstream types and metadata reader, but fail before loading code.
    bundle = patchkit / 'PatchSet/VPhonePatchSetBundle.swift'
    overlay = linux / 'overlay/VPhonePatchKit/PatchSet/VPhonePatchSetBundle.swift'
    text = overlay.read_text(encoding='utf-8')
    marker = '    public func loadPrincipal() throws -> VPhonePatchSetPrincipal {'
    assert text.count(marker) == 1
    text = text[:text.index(marker)] + marker + '\n' + (
        '        throw VPhonePatchSetError.executableUnloadable(path: url.path, '
        'reason: "External patch sets are unavailable in the component helper")\n    }\n}\n')
    bundle.write_text(text.replace('not supported on Linux', 'not supported by the component helper'), encoding='utf-8')
    patcher = output / 'Sources/FirmwarePatcher'
    for directory in ['Kernel', 'IBoot', 'TXM', 'SPTM', 'AVPBooter', 'DeviceTree']:
        shutil.copytree(cli / 'FirmwarePatcher' / directory, patcher / directory)
    shutil.copy2(root / 'portable/FirmwarePatcher/TXMRestorePatcher.swift', patcher / 'TXM/TXMRestorePatcher.swift')
    # Device-tree construction uses the upstream device catalogue and display
    # value types, without importing host virtualization or process management.
    core = output / 'Sources/VPhoneCoreKit'
    core.mkdir(parents=True)
    virtual = trees['vphone-cli'] / 'VPhoneKit/VPhoneCoreKit/VirtualMachine'
    for name in ['VPhoneGuestDevice.swift', 'VPhoneHomePodDisplay.swift']:
        shutil.copy2(virtual / name, core / name)
    manifest = (virtual / 'VPhoneVirtualMachineManifest.swift').read_text(encoding='utf-8')
    start = manifest.index('    public struct ScreenConfig:')
    end = manifest.index('    public struct NetworkConfig:', start)
    (core / 'ScreenConfig.swift').write_text(
        'import Foundation\npublic enum VPhoneVirtualMachineManifest {\n' +
        manifest[start:end] + '}\n', encoding='utf-8')
    target = patcher / 'CustomFirmware/CustomFirmwarePostRestoreDeviceTree.swift'
    target.parent.mkdir(parents=True)
    # 原生 Apple-PV 只输出一个显示面；沿用固定 Linux 上游的次显示节点修正。
    shutil.copy2(linux / 'overlay/FirmwarePatcher/CustomFirmware/CustomFirmwarePostRestoreDeviceTree.swift', target)
    shutil.copy2(linux / 'overlay/FirmwarePatcher/DeviceTree/DeviceTreeGuestDevicePatches.swift',
                 patcher / 'DeviceTree/DeviceTreeGuestDevicePatches.swift')
    guest = patcher / 'CustomFirmware'
    shutil.copytree(cli / 'FirmwarePatcher/CustomFirmware/ExecutablePatches/Jetsam', guest / 'Jetsam')
    for name in ['CacheLoader', 'MobileActivation', 'Sep']:
        shutil.copytree(cli / 'FirmwarePatcher/CustomFirmware/ExecutablePatches' / name, guest / name)
    for name in ['CustomFirmwareInjectDylib.swift', 'CustomFirmwareMachOCodeSignature.swift']:
        text = (cli / 'FirmwarePatcher/CustomFirmware' / name).read_text(encoding='utf-8')
        text = text.replace('import CryptoKit', '')
        text = text.replace('SHA256.byteCount', '32')
        text = text.replace('Data(SHA256.hash(data: data[range]))', 'try portableSHA256(data: data[range])')
        (guest / name).write_text(text, encoding='utf-8')
    for filename in ['IM4PHandler.swift', 'InPlaceRewrite.swift']:
        target = patcher / 'Binary' / filename
        target.parent.mkdir(exist_ok=True)
        shutil.copy2(cli / 'FirmwarePatcher/Binary' / filename, target)
    # Retain the exact upstream identifiers without pulling host I/O into the worker.
    constants = []
    for name, fields in {
        'FirmwarePatchSetCatalog': ['proMotionPatch', 'paravirtTask3Patch', 'paravirtGLESPatch', 'paravirtUserClientsPatch'],
        'FirmwareKernelCustomFirmwarePatchSet': ['tvTPROPagers', 'cssc'],
        'FirmwareResearchBoardPatchSet': ['deviceTreeConversion'],
    }.items():
        source = (cli / f'FirmwarePatcher/PatchSets/{name}.swift').read_text(encoding='utf-8')
        constants.append('enum ' + name + ' {')
        for field in fields:
            matches = re.findall(r'public static let ' + field + r' = "[^"]+"', source)
            assert len(matches) == 1, field
            constants.append('    ' + matches[0].removeprefix('public '))
        constants.append('}')
    (patcher / 'ComponentPatchIdentifiers.swift').write_text('\n'.join(constants) + '\n', encoding='utf-8')
    module_spec = importlib.util.spec_from_file_location('prepare_userland', root / 'prepare-userland.py')
    userland = importlib.util.module_from_spec(module_spec)
    module_spec.loader.exec_module(userland)
    userland.stage_userland(cli, patcher, root)
    # Reject corrupt compression size claims before allocating a destination.
    decompression = output / 'Vendor/Img4tool/Decompression.swift'
    text = decompression.read_text(encoding='utf-8')
    # The first token has no previous bytes: a closed 1...0 range traps in Swift.
    old = 'if maxLen > matchThreshold {'
    assert text.count(old) == 1
    text = text.replace(old, 'if maxLen > matchThreshold, maxLookback > 0 {')
    for allocation in ['var output = Data(capacity: expectedSize)', 'var output = Data(count: expectedSize)']:
        assert text.count(allocation) == 1
        text = text.replace(allocation, 'guard expectedSize > 0, expectedSize <= 512 * 1024 * 1024 else {\n'
                            '            throw Img4Error.extractionFailed("Invalid decompressed size (limit 512 MiB)")\n'
                            '        }\n        ' + allocation)
    # LZSS previously returned a short result for a truncated stream.
    assert text.count('return output') == 4
    text = text.replace('return output', 'guard output.count == expectedSize else {\n'
                        '            throw Img4Error.extractionFailed("Truncated LZSS payload")\n'
                        '        }\n        return output', 1)
    text = text.replace('guard decompressedSize > 0 else {', 'guard decompressedSize == expectedSize else {')
    decompression.write_text(text, encoding='utf-8')
    img4 = output / 'Vendor/Img4tool/Img4tool.swift'
    text = img4.read_text(encoding='utf-8')
    old = 'if uncompSize > 0 { return Int(uncompSize) }'
    assert text.count(old) == 1
    # A negative sentinel reaches the checked decoder without trapping on UInt64 -> Int.
    text = text.replace(old, 'return uncompSize > 0 && uncompSize <= 512 * 1024 * 1024 ? Int(uncompSize) : -1')
    old = 'children.count >= 4,\n              let typeStr'
    assert text.count(old) == 1
    text = text.replace(old, 'children.count >= 4, element.totalSize == data.count,\n'
                        '              children[0].tag == DERTag.ia5String,\n'
                        '              children[1].tag == DERTag.ia5String,\n'
                        '              children[2].tag == DERTag.ia5String,\n'
                        '              children[3].tag == DERTag.octetString,\n'
                        '              !children[3].value.isEmpty,\n'
                        '              let typeStr')
    old = 'var payloadData = children[3].value'
    assert text.count(old) == 1
    text = text.replace(old, old + '\n        if payloadData.starts(with: Data("complzss".utf8)), payloadData.count <= 376 {\n'
                        '            throw Img4Error.extractionFailed("Truncated LZSS header")\n        }')
    img4.write_text(text, encoding='utf-8')
    (output / 'source-pins.json').write_text((root / 'sources.json').read_text(encoding='utf-8'), encoding='utf-8')
    print(output)
    return output


if __name__ == '__main__':
    stage(Path(sys.argv[1]).resolve())
