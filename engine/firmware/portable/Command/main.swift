import ArgumentParser
import FirmwarePatcher
import Foundation
import Img4tool
import VPhonePatchKit

struct FirmwareCommand: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "sinapis-firmware",
        abstract: "Native firmware component processing",
        subcommands: [PatchFirmware.self, PatchComponent.self, PatchLaunchd.self, PatchGuestExecutable.self, PatchDyld.self, PatchPreboot.self, IM4PCreate.self, IM4PExtract.self, IM4PRepack.self]
    )
}

struct Files: ParsableArguments {
    @Option(name: [.short, .long], help: "Existing component file, up to 512 MiB.") var input: String
    @Option(name: [.short, .long], help: "New output file; existing files are preserved.") var output: String

    var inputURL: URL { URL(fileURLWithPath: input).standardizedFileURL.resolvingSymlinksInPath() }
    var outputURL: URL { URL(fileURLWithPath: output).standardizedFileURL.resolvingSymlinksInPath() }

    mutating func validate() throws {
        try Self.validateInput(inputURL)
        guard inputURL != outputURL else { throw ValidationError("Input and output must differ") }
        guard !FileManager.default.fileExists(atPath: outputURL.path) else {
            throw ValidationError("Output already exists")
        }
        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: outputURL.deletingLastPathComponent().path, isDirectory: &isDirectory),
              isDirectory.boolValue else { throw ValidationError("Output directory does not exist") }
    }

    static func validateInput(_ url: URL) throws {
        let attributes = try FileManager.default.attributesOfItem(atPath: url.path)
        guard attributes[.type] as? FileAttributeType == .typeRegular,
              let size = attributes[.size] as? NSNumber, size.int64Value > 0,
              size.int64Value <= 512 * 1024 * 1024 else {
            throw ValidationError("Input must be a nonempty regular file no larger than 512 MiB")
        }
    }

    func read() throws -> Data { try Data(contentsOf: inputURL) }
    func write(_ data: Data) throws {
        // .withoutOverwriting also rejects a file created after validation.
        try data.write(to: outputURL, options: .withoutOverwriting)
    }
}

enum ContainerFormat: String, ExpressibleByArgument { case raw, im4p }
enum Compression: String, ExpressibleByArgument { case none, lzss, lzfse }

struct IM4PCreate: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "im4p-create", abstract: "Wrap raw bytes in an IM4P container")
    @OptionGroup var files: Files
    @Option(help: "Four ASCII characters identifying the component.") var fourcc: String
    @Option var description: String = "Sinapis firmware component"
    @Option var compression: Compression = .none

    mutating func validate() throws {
        guard fourcc.utf8.count == 4, fourcc.utf8.allSatisfy({ $0 >= 32 && $0 < 127 }) else {
            throw ValidationError("FourCC must contain exactly four printable ASCII characters")
        }
        guard !description.isEmpty else { throw ValidationError("Description must not be empty") }
    }
    mutating func run() throws {
        let container = try IM4P(fourcc: fourcc, description: description, payload: files.read(),
                                 compression: compression == .none ? nil : compression.rawValue)
        try files.write(container.data)
    }
}

func decodeContainer(_ data: Data) throws -> IM4P {
    let container = try IM4P(data)
    guard container.fourcc.utf8.count == 4, !container.isEncrypted else {
        throw ValidationError("Expected an unencrypted IM4P with a four-character component tag")
    }
    return container
}

struct IM4PExtract: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "im4p-extract", abstract: "Extract and decompress an unencrypted IM4P payload")
    @OptionGroup var files: Files
    mutating func run() throws {
        try files.write(decodeContainer(files.read()).payload())
    }
}

struct IM4PRepack: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "im4p-repack", abstract: "Replace an IM4P payload, preserving its metadata")
    @OptionGroup var files: Files
    @Option(help: "Patched raw payload file, up to 512 MiB.") var payload: String

    var payloadURL: URL { URL(fileURLWithPath: payload).standardizedFileURL.resolvingSymlinksInPath() }

    mutating func validate() throws {
        try Files.validateInput(payloadURL)
        guard payloadURL != files.outputURL else { throw ValidationError("Payload and output must differ") }
    }

    mutating func run() throws {
        let original = try decodeContainer(files.read())
        // Match the pinned boot pipeline: the boot ROM requires LZFSE for iBSS.
        let compression = original.fourcc == "ibss" ? "lzfse" : nil
        let rebuilt = try original.replacingPayload(Data(contentsOf: payloadURL), compression: compression)
        try files.write(rebuilt.data)
    }
}

struct PatchComponent: ParsableCommand {
    enum Component: String, ExpressibleByArgument {
        case txm, ibss, ibec
        case restoreTXM = "restore-txm"
        case kernelBase = "kernel-base"
        case kernelCFW = "kernel-cfw"
    }
    static let configuration = CommandConfiguration(commandName: "patch-component", abstract: "Apply pinned boot component patches; write raw payload bytes")
    @OptionGroup var files: Files
    @Option var component: Component
    @Option(help: "Input format; raw requires an explicit selection.") var format: ContainerFormat = .im4p
    @Option(help: "Target OS version, required for kernel-cfw (e.g. 26.1).") var targetOS: String?
    @Flag(name: [.short, .long]) var quiet: Bool = false

    mutating func validate() throws {
        if component == .kernelCFW {
            guard let targetOS, VPhoneVersion(targetOS) != nil else {
                throw ValidationError("kernel-cfw requires a valid --target-os")
            }
        } else if targetOS != nil {
            throw ValidationError("--target-os applies only to kernel-cfw")
        }
    }

    mutating func run() throws {
        let input = try files.read()
        let payload = try format == .raw ? input : decodeContainer(input).payload()
        guard payload.count >= 4, payload.count % 4 == 0 else {
            throw ValidationError("Expected an aligned ARM64 component payload")
        }
        if component == .kernelBase || component == .kernelCFW { try validateKernel(payload) }
        let patcher: any BufferedPatcher
        switch component {
        case .txm: patcher = TXMPatcher(data: payload, verbose: !quiet)
        case .restoreTXM: patcher = TXMDevPatcher(data: payload, verbose: !quiet)
        case .ibss: patcher = IBootPatcher(data: payload, mode: .ibss, verbose: !quiet)
        case .ibec: patcher = IBootPatcher(data: payload, mode: .ibec, verbose: !quiet)
        case .kernelBase: patcher = KernelPatcher(data: payload, verbose: !quiet)
        case .kernelCFW:
            let kernel = KernelCustomFirmwarePatcher(data: payload, verbose: !quiet)
            let version = VPhoneVersion(targetOS!)!
            kernel.applyIOS27 = version.major == 27
            kernel.applyAksUnlockBag5 = kernel.applyIOS27 || (version.major == 26 && version.minor >= 6)
            kernel.applyParavirtUserClients = !kernel.applyIOS27
            patcher = kernel
        }
        let records: [PatchRecord]
        // 上游 TXMDevPatcher 是 final；复用它的恢复专用入口，保留完整固件的原有方案。
        if component == .restoreTXM, let restore = patcher as? TXMDevPatcher {
            records = try restore.findRestorePatches()
        } else {
            records = try patcher.findAll()
        }
        guard !records.isEmpty else { throw ValidationError("No matching patches found") }
        _ = try patcher.apply()
        let result = patcher.patchedData
        guard result.count == payload.count else { throw ValidationError("Patch changed the component size") }
        for record in records {
            let offset = record.fileOffset
            guard offset >= 0, offset <= result.count,
                  record.patchedBytes.count <= result.count - offset,
                  Data(result[offset ..< offset + record.patchedBytes.count]) == record.patchedBytes else {
                throw ValidationError("Patch output does not match its record")
            }
        }
        try files.write(result)
        if !quiet { print("Applied \(records.count) patches to \(component.rawValue)") }
    }
}

func validateKernel(_ data: Data) throws {
    guard data.count >= 32, data.loadLE(UInt32.self, at: 0) == 0xFEED_FACF,
          data.loadLE(UInt32.self, at: 4) == 0x0100_000C else {
        throw ValidationError("Expected an ARM64 Mach-O kernel")
    }
    let commandBytes = Int(data.loadLE(UInt32.self, at: 20))
    let count = Int(data.loadLE(UInt32.self, at: 16))
    guard commandBytes <= data.count - 32, count <= commandBytes / 8 else {
        throw ValidationError("Invalid Mach-O command table")
    }
    var offset = 32
    for _ in 0 ..< count {
        guard offset <= 32 + commandBytes - 8 else { throw ValidationError("Truncated Mach-O command") }
        let size = Int(data.loadLE(UInt32.self, at: offset + 4))
        guard size >= 8, size <= 32 + commandBytes - offset else { throw ValidationError("Invalid Mach-O command size") }
        if data.loadLE(UInt32.self, at: offset) == 0x19 {
            guard size >= 72 else { throw ValidationError("Truncated Mach-O segment") }
            let fileOffset = data.loadLE(UInt64.self, at: offset + 40)
            let fileSize = data.loadLE(UInt64.self, at: offset + 48)
            let vmAddress = data.loadLE(UInt64.self, at: offset + 24)
            let vmSize = data.loadLE(UInt64.self, at: offset + 32)
            guard fileOffset <= UInt64(data.count), fileSize <= UInt64(data.count) - fileOffset,
                  vmSize <= UInt64.max - vmAddress,
                  data.loadLE(UInt32.self, at: offset + 64) <= UInt32((size - 72) / 80) else {
                throw ValidationError("Invalid Mach-O segment bounds")
            }
        }
        offset += size
    }
    guard offset == 32 + commandBytes else { throw ValidationError("Invalid Mach-O command extent") }
    for section in MachOParser.parseSections(from: data).values {
        // Zero-fill sections have no on-disk bytes.
        if [UInt32(1), 0xC, 0x12].contains(section.flags & 0xFF) { continue }
        guard UInt64(section.fileOffset) <= UInt64(data.count),
              section.size <= UInt64(data.count) - UInt64(section.fileOffset) else {
            throw ValidationError("Invalid Mach-O section bounds")
        }
    }
}

FirmwareCommand.main()
