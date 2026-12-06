// swift-tools-version:6.2
import PackageDescription

#if os(Windows)
let crypto = "libcrypto"
let zlib = "libz"
#else
let crypto = "crypto"
let zlib = "z"
#endif
let package = Package(
    name: "sinapis-firmware-components",
    dependencies: [
        .package(url: "https://github.com/apple/swift-argument-parser.git", revision: "46989693916f56d1186bd59ac15124caef896560"),
        .package(url: "https://github.com/Lakr233/libcapstone-spm.git", revision: "5d3f53a59fada26884ffc9ab32129288ce1ee48f"),
        .package(url: "https://github.com/apple/swift-crypto.git", exact: "3.15.1"),
    ],
    targets: [
        .target(name: "VLCompression", path: "Shims/VLCompression",
                linkerSettings: [.linkedLibrary("lzfse"), .linkedLibrary(zlib), .linkedLibrary("lzma")]),
        .target(name: "Img4OpenSSL", path: "Shims/Img4OpenSSL", linkerSettings: [.linkedLibrary(crypto)]),
        .target(name: "Img4tool", dependencies: ["VLCompression", "Img4OpenSSL"], path: "Vendor/Img4tool", exclude: ["LICENSE", "README.md"]),
        .target(name: "VPhonePatchKit", dependencies: [.product(name: "Capstone", package: "libcapstone-spm")]),
        .target(name: "VPhoneCoreKit"),
        .target(name: "FirmwarePatcher", dependencies: ["VPhonePatchKit", "VPhoneCoreKit", "Img4tool", .product(name: "Crypto", package: "swift-crypto")]),
        .executableTarget(name: "sinapis-firmware", dependencies: ["FirmwarePatcher", "VPhonePatchKit", "VPhoneCoreKit", "Img4tool", .product(name: "ArgumentParser", package: "swift-argument-parser")], path: "Command"),
    ],
    swiftLanguageModes: [.v5]
)
