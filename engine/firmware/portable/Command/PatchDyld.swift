import ArgumentParser
import FirmwarePatcher
import Foundation

struct PatchDyld: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "patch-dyld", abstract: "Apply the six iOS 26 shared-cache boot and framebuffer transformations")
    @Option var directory: String

    mutating func run() throws {
        let url = URL(fileURLWithPath: directory).standardizedFileURL
        // 每项保留原始内容字节；恢复原件后仍需重算签名页。重试合并已有日志。
        let operations: [(String, (@escaping (DyldSharedCacheUndoLog) -> Void) throws -> Void)] = [
            ("maxslide", { _ = try DyldSharedCacheMaxSlidePatcher.patch(chunksDirectory: url, kernelRegionSize: DyldSharedCacheMaxSlidePatcher.patchedKernelSharedRegionSize, captureUndo: true, onUndo: $0) }),
            ("iomfb-force-kern", { _ = try DyldSharedCacheIOMFBForceKernPatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
            ("iomfb-swapend", { _ = try DyldSharedCacheIOMFBSwapEndPatcher.patch(chunksDirectory: url, targetSize: 0x560, captureUndo: true, onUndo: $0) }),
            ("lsd-embedded-reg", { _ = try DyldSharedCacheLSDEmbeddedRegPatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
            ("xpc-lwcr", { _ = try DyldSharedCacheXPCLWCRPatcher.apply(directory: url, captureUndo: true, onUndo: $0) }),
            ("lockdown-mode", { _ = try DyldSharedCacheLockdownModePatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
        ]
        for (name, operation) in operations {
            var saved: DyldSharedCacheUndoLog?
            let log = url.appendingPathComponent("sinapis-" + name + "-undo.json")
            let existing = FileManager.default.fileExists(atPath: log.path)
                ? try DyldSharedCacheUndoLog.decode(Data(contentsOf: log)) : nil
            func persist() throws {
                if let saved, let merged = DyldSharedCacheUndoLog.updated(existing: existing, captured: saved, patchID: name) {
                    try merged.encoded().write(to: log, options: .atomic)
                }
            }
            do { try operation { saved = $0 } }
            catch {
                let patchError = error
                do { try persist() }
                catch { throw ValidationError("\(name): \(patchError); saving undo log also failed: \(error)") }
                throw patchError
            }
            try persist()
            print("Completed dyld transformation: \(name)")
        }
    }
}
