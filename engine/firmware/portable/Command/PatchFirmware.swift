import ArgumentParser
import FirmwarePatcher
import Foundation
import Img4tool
import VPhoneCoreKit
import VPhonePatchKit

// This is the standard boot-chain plan for the pinned iPhone17,3 / 23E5207q
// pairing. Filesystem and SSH ramdisk preparation are separate operations.
struct PatchFirmware: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "patch-firmware", abstract: "Prepare the supported native iPhone boot chain")
    @Option(name: .customLong("vm-directory")) var directory: String
    @Option(name: .customLong("records-out")) var recordsOut: String?
    @Option var preset: String = "standard"
    @Flag(name: [.short, .long]) var quiet = false

    mutating func run() throws {
        guard preset == "standard" else { throw ValidationError("Only the standard firmware preset is supported") }
        let root = URL(fileURLWithPath: directory).standardizedFileURL
        let fm = FileManager.default
        let trees = try fm.contentsOfDirectory(at: root, includingPropertiesForKeys: [.isDirectoryKey, .isSymbolicLinkKey]).filter {
            $0.lastPathComponent.contains("Restore") && (try? $0.resourceValues(forKeys: [.isDirectoryKey]).isDirectory) == true
        }
        guard trees.count == 1 else { throw ValidationError("Expected exactly one Restore tree") }
        let tree = trees[0]
        guard (try tree.resourceValues(forKeys: [.isSymbolicLinkKey]).isSymbolicLink) != true else {
            throw ValidationError("Restore tree must not be a symbolic link")
        }
        let manifest = try readPlist(tree.appendingPathComponent("BuildManifest.plist"))
        let base = try readPlist(tree.appendingPathComponent("iPhone-BuildManifest.plist"))
        guard let versionText = base["ProductVersion"] as? String,
              let version = VPhoneVersion(versionText), versionText == "26.6.2",
              base["ProductBuildVersion"] as? String == "23G90",
              manifest["ProductBuildVersion"] as? String == "23E5207q"
        else { throw ValidationError("Unsupported iPhone/cloudOS build pairing") }
        guard let identities = manifest["BuildIdentities"] as? [[String: Any]],
              let identity = identities.first,
              let components = identity["Manifest"] as? [String: Any]
        else { throw ValidationError("BuildManifest has no components") }
        let verbose = !quiet
        let donor = try decodeContainer(Data(contentsOf: tree.appendingPathComponent("Firmware/all_flash/DeviceTree.d47ap.im4p"))).payload()
        let specs: [(String, String, [(Data) -> any BufferedPatcher])] = [
            ("iBSS", "Firmware/dfu/iBSS.vresearch101.RELEASE.im4p", [
                { IBootPatcher(data: $0, mode: .ibss, verbose: verbose) },
                { IBootCustomFirmwarePatcher(data: $0, mode: .ibss, verbose: verbose) }
            ]),
            ("iBEC", "Firmware/dfu/iBEC.vresearch101.RELEASE.im4p", [{ IBootPatcher(data: $0, mode: .ibec, verbose: verbose) }]),
            ("LLB", "Firmware/all_flash/LLB.vresearch101.RELEASE.im4p", [{ IBootPatcher(data: $0, mode: .llb, verbose: verbose) }]),
            ("TXM", "Firmware/txm.iphoneos.research.im4p", [{ TXMDevPatcher(data: $0, verbose: verbose) }]),
            ("kernelcache", try componentPath("KernelCache", components), [
                { KernelPatcher(data: $0, verbose: verbose, isDev: false, applyExcGuard: false) },
                { bytes in
                    let p = KernelCustomFirmwarePatcher(data: bytes, verbose: verbose)
                    p.applyIOS27 = false
                    p.applyAksUnlockBag5 = version.minor >= 6
                    p.applyFrida = false
                    p.applyProMotion = true
                    p.applyTVTPROPagers = false
                    p.applyParavirtUserClients = true
                    p.applyParavirtTask3 = false
                    p.applyParavirtGLES = false
                    return p
                }
            ]),
            ("DeviceTree", try componentPath("RestoreDeviceTree", components), [
                { DeviceTreePatcher(data: $0, verbose: verbose, includeIdentityPatches: true, device: .iPhone17_3, role: .restore) }
            ]),
            ("GuestDeviceTree", try componentPath("DeviceTree", components), [
                { DeviceTreePatcher(data: $0, verbose: verbose, includeIdentityPatches: true, device: .iPhone17_3, role: .installed, sourceTree: donor) }
            ])
        ]
        if let recordsOut, fm.fileExists(atPath: recordsOut) { throw ValidationError("Patch records already exist") }
        let stage = root.appendingPathComponent(".firmware-patches-" + UUID().uuidString)
        try fm.createDirectory(at: stage, withIntermediateDirectories: false)
        defer { try? fm.removeItem(at: stage) }
        var records: [PatchRecord] = []
        var outputs: [(URL, URL)] = []
        for (index, spec) in specs.enumerated() {
            let (name, relative, factories) = spec
            let source = tree.appendingPathComponent(relative).standardizedFileURL
            guard source.path.hasPrefix(tree.path + "/") else { throw ValidationError("Component path leaves the Restore tree") }
            try Files.validateInput(source)
            let container = try decodeContainer(Data(contentsOf: source))
            var bytes = try container.payload()
            for make in factories {
                let patcher = make(bytes)
                let found = try patcher.findAll()
                guard !found.isEmpty else { throw ValidationError("No patch sites found in \(name)") }
                _ = try patcher.apply()
                bytes = patcher.patchedData
                records += found
            }
            let rewritten = try container.replacingPayload(bytes, compression: container.fourcc == "ibss" ? "lzfse" : nil)
            let output = stage.appendingPathComponent(String(index))
            try rewritten.data.write(to: output, options: .withoutOverwriting)
            outputs.append((source, output))
            if !quiet { print("Prepared \(name)") }
        }
        // Every transformation has succeeded before the staged restore tree is
        // changed. The Go owner discards this entire tree if publication fails.
        for (destination, output) in outputs {
            try fm.removeItem(at: destination)
            try fm.moveItem(at: output, to: destination)
        }
        if let recordsOut {
            let encoder = JSONEncoder()
            encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
            try encoder.encode(records).write(to: URL(fileURLWithPath: recordsOut), options: .withoutOverwriting)
        }
        if !quiet { print("Applied \(records.count) boot-chain patches") }
    }
}

private func readPlist(_ url: URL) throws -> [String: Any] {
    guard let value = try PropertyListSerialization.propertyList(from: Data(contentsOf: url), format: nil) as? [String: Any]
    else { throw ValidationError("Invalid firmware plist: \(url.lastPathComponent)") }
    return value
}

private func componentPath(_ key: String, _ components: [String: Any]) throws -> String {
    guard let component = components[key] as? [String: Any],
          let info = component["Info"] as? [String: Any], let path = info["Path"] as? String,
          !path.isEmpty, !path.hasPrefix("/"), !path.contains("\\"), !path.split(separator: "/").contains("..")
    else { throw ValidationError("Missing or invalid firmware component: \(key)") }
    return path
}
