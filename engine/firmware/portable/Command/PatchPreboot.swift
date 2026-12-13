import ArgumentParser
import FirmwarePatcher
import Foundation

struct PatchPreboot: ParsableCommand {
    static let configuration = CommandConfiguration(commandName: "patch-preboot", abstract: "Prepare the restored iPhone17,3 device tree for native boot")
    @OptionGroup var files: Files
    @Option(help: "Original iPhone17,3 device-tree IM4P.") var donor: String
    @Option var targetOS: String

    mutating func validate() throws {
        guard targetOS == "26.6.2" else { throw ValidationError("Unsupported preboot target; expected iOS 26.6.2") }
        let board = URL(fileURLWithPath: donor).standardizedFileURL.resolvingSymlinksInPath()
        try Files.validateInput(board)
        guard board != files.outputURL else { throw ValidationError("Donor and output must differ") }
    }

    mutating func run() throws {
        let fm = FileManager.default
        let staged = files.outputURL.deletingLastPathComponent().appendingPathComponent(".preboot-" + UUID().uuidString)
        try files.read().write(to: staged, options: .withoutOverwriting)
        defer { try? fm.removeItem(at: staged) }
        // 固定上游先修身份再修设备声明；全部成功后才发布，保留原 IMG4 的个性化票据。
        _ = try CustomFirmwarePostRestoreDeviceTree.patch(at: staged)
        _ = try CustomFirmwarePostRestoreDeviceTree.presentPhoneProduct(at: staged, board: URL(fileURLWithPath: donor))
        _ = try CustomFirmwarePostRestoreDeviceTree.enableVirtualUSBDriverKit(at: staged)
        _ = try CustomFirmwarePostRestoreDeviceTree.removeHaptics(at: staged)
        _ = try CustomFirmwarePostRestoreDeviceTree.removeSecondaryDisplays(at: staged)
        _ = try CustomFirmwarePostRestoreDeviceTree.removeMicrophoneArrayClaims(at: staged)
        try files.write(Data(contentsOf: staged))
        print("Prepared iPhone17,3 Preboot device tree")
    }
}
