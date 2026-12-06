import Foundation
import VPhonePatchKit

// 仅承接两个 IOMFB 算法需要的静态符号解析；缓存布局遵循 Apple dyld_cache_format.h。
// 地址始终是未滑动的客体 VA，跨分块数据通过已有 ChunkSet 映射读取。
public final class DyldSharedCacheSymbolResolver {
    public enum Source: String, Sendable { case exportTrie, localSymbols }
    public struct Resolution: Sendable {
        public let name: String
        public let address: UInt64
        public let source: Source
    }
    private let chunks: DyldSharedCacheChunkSet
    private let locals: DyldSharedCacheLocalSymbolTable
    private let region: UInt64
    private let images: [String: UInt64]
    private var cached: [String: [String: Resolution]] = [:]

    public init(chunks: DyldSharedCacheChunkSet) throws {
        self.chunks = chunks
        let main = try Data(contentsOf: chunks.mainCacheURL, options: .mappedIfSafe)
        guard main.count >= 0x1C8, main.prefix(7) == Data("dyld_v1".utf8) else {
            throw DyldSharedCacheError.notADyldCache(chunks.mainCacheURL.path)
        }
        region = main.loadLE(UInt64.self, at: 0xE0)
        let offset = Int(main.loadLE(UInt32.self, at: 0x1C0))
        let count = Int(main.loadLE(UInt32.self, at: 0x1C4))
        guard offset >= 0x1C8, offset <= main.count, count > 0,
              count <= (main.count - offset) / 32 else {
            throw PatcherError.invalidFormat("Invalid dyld image table")
        }
        var found: [String: UInt64] = [:]
        for index in 0 ..< count {
            let entry = offset + index * 32
            let address = main.loadLE(UInt64.self, at: entry)
            let start = Int(main.loadLE(UInt32.self, at: entry + 24))
            guard start < main.count else { throw PatcherError.invalidFormat("Invalid image name offset") }
            let end = min(main.count, start + 4096)
            guard let zero = main[start ..< end].firstIndex(of: 0),
                  let name = String(data: main[start ..< zero], encoding: .utf8), name.hasPrefix("/"),
                  address >= region else { throw PatcherError.invalidFormat("Invalid dyld image identity") }
            if found[name] == nil { found[name] = address }
        }
        images = found
        let symbols = chunks.mainCacheURL.appendingPathExtension("symbols")
        guard FileManager.default.fileExists(atPath: symbols.path) else {
            throw DyldSharedCacheError.localSymbolsMissing(path: symbols.path)
        }
        locals = try DyldSharedCacheLocalSymbolTable(url: symbols)
    }

    public func requireLocalSymbols() throws {
        guard !locals.entries.isEmpty else { throw DyldSharedCacheError.localSymbolsMissing(path: locals.url.path) }
    }

    public func symbols(inImage name: String) throws -> [String: Resolution] {
        if let value = cached[name] { return value }
        guard let address = images[name] else { throw DyldSharedCacheError.imageNotFound(name) }
        var result = try exports(address: address)
        if let entry = locals.entry(forDylibOffset: address - region) {
            for (symbol, value) in locals.symbols(in: entry) where result[symbol] == nil {
                result[symbol] = Resolution(name: symbol, address: value, source: .localSymbols)
            }
        }
        cached[name] = result
        return result
    }

    public func symbols(inImage name: String, withPrefix prefix: String) throws -> [String: UInt64] {
        try symbols(inImage: name).filter { $0.key.hasPrefix(prefix) }.mapValues(\.address)
    }

    public func address(of symbol: String, inImage name: String) throws -> UInt64 {
        guard let value = try symbols(inImage: name)[symbol] else {
            throw DyldSharedCacheError.symbolNotFound(symbol: symbol, image: name)
        }
        return value.address
    }

    private func exports(address: UInt64) throws -> [String: Resolution] {
        let header = try chunks.bytesAtVMA(address, length: 32)
        guard header.loadLE(UInt32.self, at: 0) == 0xFEEDFACF else { throw PatcherError.invalidFormat("Expected 64-bit cache image") }
        let count = Int(header.loadLE(UInt32.self, at: 16))
        let size = Int(header.loadLE(UInt32.self, at: 20))
        guard size <= 1 << 20, count <= size / 8 else { throw PatcherError.invalidFormat("Invalid Mach-O load commands") }
        let (commandsVA, commandOverflow) = address.addingReportingOverflow(32)
        guard !commandOverflow else { throw PatcherError.invalidFormat("Mach-O command address overflow") }
        let commands = try chunks.bytesAtVMA(commandsVA, length: size)
        var cursor = 0, exportOffset: UInt64 = 0, exportSize = 0
        var segments: [(va: UInt64, offset: UInt64, size: UInt64)] = []
        for _ in 0 ..< count {
            guard cursor <= size - 8 else { throw PatcherError.invalidFormat("Truncated load command") }
            let kind = commands.loadLE(UInt32.self, at: cursor)
            let bytes = Int(commands.loadLE(UInt32.self, at: cursor + 4))
            guard bytes >= 8, bytes <= size - cursor else { throw PatcherError.invalidFormat("Invalid load command size") }
            if kind == 0x19 {
                guard bytes >= 72 else { throw PatcherError.invalidFormat("Truncated segment") }
                segments.append((commands.loadLE(UInt64.self, at: cursor + 24), commands.loadLE(UInt64.self, at: cursor + 40), commands.loadLE(UInt64.self, at: cursor + 48)))
            } else if kind == 0x80000033 {
                guard bytes >= 16 else { throw PatcherError.invalidFormat("Truncated exports command") }
                exportOffset = UInt64(commands.loadLE(UInt32.self, at: cursor + 8))
                exportSize = Int(commands.loadLE(UInt32.self, at: cursor + 12))
            } else if kind == 0x80000022 || kind == 0x22 {
                guard bytes >= 48 else { throw PatcherError.invalidFormat("Truncated dyld info") }
                exportOffset = UInt64(commands.loadLE(UInt32.self, at: cursor + 40))
                exportSize = Int(commands.loadLE(UInt32.self, at: cursor + 44))
            }
            cursor += bytes
        }
        if exportSize == 0 { return [:] }
        guard exportSize <= 64 << 20,
              let segment = segments.first(where: { exportOffset >= $0.offset && exportOffset - $0.offset <= $0.size && UInt64(exportSize) <= $0.size - (exportOffset - $0.offset) }) else {
            throw PatcherError.invalidFormat("Export trie leaves Mach-O segment")
        }
        let (trieVA, trieOverflow) = segment.va.addingReportingOverflow(exportOffset - segment.offset)
        guard !trieOverflow else { throw PatcherError.invalidFormat("Export trie address overflow") }
        let trie = try chunks.bytesAtVMA(trieVA, length: exportSize)
        var result: [String: Resolution] = [:], visits = 0
        func uleb(_ cursor: inout Int, limit: Int) throws -> UInt64 {
            var value: UInt64 = 0
            for shift in stride(from: 0, through: 63, by: 7) {
                guard cursor < limit else { throw PatcherError.invalidFormat("Truncated export ULEB") }
                let byte = trie[cursor]; cursor += 1
                guard shift != 63 || byte & 0x7E == 0 else { throw PatcherError.invalidFormat("Export ULEB overflow") }
                value |= UInt64(byte & 0x7F) << shift
                if byte & 0x80 == 0 { return value }
            }
            throw PatcherError.invalidFormat("Export ULEB too long")
        }
        func visit(_ offset: Int, _ prefix: String, _ ancestors: Set<Int>) throws {
            visits += 1
            guard visits <= 100000, prefix.utf8.count <= 4096, ancestors.count < 256,
                  !ancestors.contains(offset), offset < trie.count else { throw PatcherError.invalidFormat("Invalid export trie graph") }
            var cursor = offset
            let terminal = try uleb(&cursor, limit: trie.count)
            guard terminal <= UInt64(trie.count - cursor) else { throw PatcherError.invalidFormat("Invalid export terminal") }
            let children = cursor + Int(terminal)
            if terminal > 0 {
                let flags = try uleb(&cursor, limit: children)
                guard flags & 0x03 != 0x03 else { throw PatcherError.invalidFormat("Unknown export symbol kind") }
                if flags & 0x08 != 0 {
                    _ = try uleb(&cursor, limit: children)
                    guard cursor < children, let zero = trie[cursor ..< children].firstIndex(of: 0) else {
                        throw PatcherError.invalidFormat("Invalid re-export terminal")
                    }
                    cursor = zero + 1
                } else {
                    let value = try uleb(&cursor, limit: children)
                    if flags & 0x10 != 0 { _ = try uleb(&cursor, limit: children) }
                    let va: UInt64
                    if flags & 0x03 == 0x02 { va = value } else {
                        let (sum, overflow) = address.addingReportingOverflow(value)
                        guard !overflow else { throw PatcherError.invalidFormat("Export address overflow") }
                        va = sum
                    }
                    result[prefix] = Resolution(name: prefix, address: va, source: .exportTrie)
                }
                guard cursor == children else { throw PatcherError.invalidFormat("Unexpected export terminal bytes") }
            }
            cursor = children
            guard cursor < trie.count else { throw PatcherError.invalidFormat("Missing export children") }
            let childCount = Int(trie[cursor]); cursor += 1
            for _ in 0 ..< childCount {
                guard let zero = trie[cursor...].firstIndex(of: 0), zero - cursor <= 4096,
                      let edge = String(data: trie[cursor ..< zero], encoding: .utf8), !edge.isEmpty else { throw PatcherError.invalidFormat("Invalid export edge") }
                cursor = zero + 1
                let next = try uleb(&cursor, limit: trie.count)
                guard next < UInt64(trie.count) else { throw PatcherError.invalidFormat("Export child outside trie") }
                try visit(Int(next), prefix + edge, ancestors.union([offset]))
            }
        }
        try visit(0, "", [])
        return result
    }
}
