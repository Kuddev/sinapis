import ArgumentParser
import FirmwarePatcher
import Foundation

struct PatchLaunchd: ParsableCommand {
    static let configuration = CommandConfiguration(
        commandName: "patch-launchd",
        abstract: "Prepare the iOS 26 launchd jetsam patch and guest hook load command"
    )
    @OptionGroup var files: Files

    mutating func run() throws {
        var data = try files.read()
        // 先完整定位再输出；保留上游的边界检查和签名页重算，避免发布半成品。
        _ = try CustomFirmwareJetsamPatcher.patch(&data, reattest: true)
        let injections = try CustomFirmwareInjectDylib.inject(
            dylibPath: "/vh", into: &data, weak: true, policy: .keepAndReattest
        )
        guard !injections.isEmpty else { throw ValidationError("Guest hook was not injected") }
        try files.write(data)
        print("Prepared launchd jetsam guard and /vh guest hook")
    }
}
