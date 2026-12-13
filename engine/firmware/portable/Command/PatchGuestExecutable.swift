import ArgumentParser
import FirmwarePatcher
import Foundation

struct PatchGuestExecutable: ParsableCommand {
    enum Component: String, ExpressibleByArgument {
        case seputil, mobileactivationd
        case cacheLoader = "launchd-cache-loader"
    }
    static let configuration = CommandConfiguration(commandName: "patch-guest-executable", abstract: "Prepare the iOS 26.6.2 boot services with pinned native algorithms")
    @OptionGroup var files: Files
    @Option var component: Component
    @Option var targetOS: String

    mutating func validate() throws {
        guard targetOS == "26.6.2" else { throw ValidationError("Unsupported guest-service target; expected iOS 26.6.2") }
    }

    mutating func run() throws {
        var data = try files.read()
        // 原签名中的标识和权限仍由系统服务使用，只重算变动代码页；输入永远保留。
        switch component {
        case .seputil:
            _ = try CustomFirmwareSeputil.patch(&data, reattest: true)
        case .mobileactivationd:
            _ = try CustomFirmwareMobileActivation.patch(&data, resign: true)
        case .cacheLoader:
            _ = try CustomFirmwareCacheLoaderPatcher.patch(&data, reattestsCodeSignature: true)
        }
        try files.write(data)
        print("Prepared guest service: \(component.rawValue)")
    }
}
