"""Stage the iOS 26 userland algorithms without macOS host I/O dependencies."""
from pathlib import Path
import shutil


def stage_userland(cli: Path, patcher: Path, root: Path):
    source = cli / 'FirmwarePatcher/DyldSharedCache'
    target = patcher / 'DyldSharedCache'
    target.mkdir()
    names = [
        'DyldSharedCacheChunkSet.swift', 'DyldSharedCacheLocalSymbolTable.swift',
        'DyldSharedCacheUndoLog.swift', 'DyldSharedCacheError.swift',
        'DyldSharedCacheCodeSignature.swift',
    ]
    names += ['Patchers/DyldSharedCache' + name + 'Patcher.swift' for name in [
        'IOMFBForceKern', 'IOMFBSwapEnd', 'MaxSlide', 'LSDEmbeddedReg', 'XPCLWCR', 'LockdownMode',
    ]]
    for name in names:
        text = (source / name).read_text(encoding='utf-8').replace('import CryptoKit', '')
        text = text.replace('Data(SHA256.hash(data: pageData))', 'try portableSHA256(data: pageData)')
        text = text.replace('Data(SHA256.hash(data: page))', 'try portableSHA256(data: page)')
        if name == 'DyldSharedCacheUndoLog.swift':
            # Windows 文件属性能保留普通文件/符号链接检查，不将 lstat 的 POSIX ABI 带入移植层。
            old = '''                var metadata = stat()
                let path = directory.appendingPathComponent(record.chunk).path
                guard lstat(path, &metadata) == 0, metadata.st_mode & S_IFMT == S_IFREG else {
                    throw DyldSharedCacheError.undoRecordInvalid(chunk: record.chunk, reason: "not a regular file beside the cache")
                }
                size = Int(metadata.st_size)'''
            new = '''                let path = directory.appendingPathComponent(record.chunk).path
                let metadata = try FileManager.default.attributesOfItem(atPath: path)
                guard metadata[.type] as? FileAttributeType == .typeRegular,
                      let bytes = metadata[.size] as? NSNumber, bytes.int64Value >= 0 else {
                    throw DyldSharedCacheError.undoRecordInvalid(chunk: record.chunk, reason: "not a regular file beside the cache")
                }
                size = bytes.intValue'''
            assert text.count(old) == 1
            text = text.replace(old, new)
            old = '!record.chunk.contains("/"), record.chunk != "."'
            assert text.count(old) == 1
            text = text.replace(old, '!record.chunk.contains("/"), !record.chunk.contains("\\\\"), !record.chunk.contains(":"), record.chunk != "."')
        dest = target / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_text(text, encoding='utf-8')
    for name in ['DyldSharedCacheSymbolResolver.swift', 'PortablePool.swift', 'PortableDigest.swift']:
        shutil.copy2(root / 'portable/FirmwarePatcher' / name, target / name)
