import Foundation
import SinapisDigest
import VPhonePatchKit

// 固件工具已携带 OpenSSL；复用同一库计算签名页摘要，避免另编译一整套加密运行时。
func portableSHA256(data: Data) throws -> Data {
    var digest = [UInt8](repeating: 0, count: 32)
    let success = data.withUnsafeBytes { bytes in
        sinapis_sha256(bytes.bindMemory(to: UInt8.self).baseAddress, bytes.count, &digest)
    }
    guard success == 1 else { throw PatcherError.invalidFormat("SHA-256 page digest failed") }
    return Data(digest)
}
