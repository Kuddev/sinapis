import ArgumentParser
import FirmwarePatcher
import Foundation
import VPhonePatchKit

struct PatchDyld: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "patch-dyld", abstract: "Apply version-specific shared-cache boot and framebuffer transformations")
    @Option var directory: String
    @Option(help: "Installed iOS version, read from SystemVersion.plist.") var targetOS: String

    mutating func validate() throws {
        guard let version = VPhoneVersion(targetOS), [16, 17, 18, 26, 27].contains(version.major) else {
            throw ValidationError("patch-dyld requires a supported --target-os (16, 17, 18, 26 or 27)")
        }
        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: directory, isDirectory: &isDirectory), isDirectory.boolValue else {
            throw ValidationError("Shared-cache directory does not exist")
        }
    }

    mutating func run() throws {
        let url = URL(fileURLWithPath: directory).standardizedFileURL
        let version = VPhoneVersion(targetOS)!
        // 26.1+ 不需要这些启动补丁；把 27 的补丁套到 26.6 会改错共享缓存。
        // 适用范围与固定上游 VPhoneCustomFirmwareInstaller 的版本分支一致。
        let selected: Set<String>
        if version.major == 27 {
            selected = ["iomfb-force-kern", "maxslide", "lsd-embedded-reg", "xpc-lwcr", "lockdown-mode"]
        } else if [16, 17, 18].contains(version.major) || (version.major == 26 && version.minor == 0) {
            selected = ["iomfb-swapend"]
        } else {
            print("No boot/framebuffer transformations required for iOS \(targetOS)")
            return
        }
        // 每项保留原始内容字节；恢复原件后仍需重算签名页。重试合并已有日志。
        let operations: [(String, (@escaping (DyldSharedCacheUndoLog) -> Void) throws -> Void)] = [
            ("iomfb-force-kern", { _ = try DyldSharedCacheIOMFBForceKernPatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
            ("maxslide", { _ = try DyldSharedCacheMaxSlidePatcher.patch(chunksDirectory: url, kernelRegionSize: DyldSharedCacheMaxSlidePatcher.patchedKernelSharedRegionSize, captureUndo: true, onUndo: $0) }),
            ("iomfb-swapend", { _ = try DyldSharedCacheIOMFBSwapEndPatcher.patch(chunksDirectory: url, targetSize: 0x560, captureUndo: true, onUndo: $0) }),
            ("lsd-embedded-reg", { _ = try DyldSharedCacheLSDEmbeddedRegPatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
            ("xpc-lwcr", { _ = try DyldSharedCacheXPCLWCRPatcher.apply(directory: url, captureUndo: true, onUndo: $0) }),
            ("lockdown-mode", { _ = try DyldSharedCacheLockdownModePatcher.patch(chunksDirectory: url, captureUndo: true, onUndo: $0) }),
        ]
        for (name, operation) in operations where selected.contains(name) {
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
