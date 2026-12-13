import Foundation

extension IM4P {
    /// Replace only the payload and compression record; preserve all other DER fields.
    public func replacingPayload(_ payload: Data, compression: String?) throws -> IM4P {
        let original = try DERElement.parse(data).children()
        guard original.count >= 4, !isEncrypted, !payload.isEmpty else {
            throw Img4Error.operationFailed("Expected an unencrypted IM4P and a nonempty payload")
        }
        let rebuilt = try IM4P(fourcc: fourcc, description: description, payload: payload, compression: compression)
        var elements = try DERElement.parse(rebuilt.data).children().map(\.raw)
        for field in original.dropFirst(4) {
            if field.tag == DERTag.octetString {
                throw Img4Error.operationFailed("Encrypted IM4P cannot be repacked")
            }
            if field.tag == DERTag.sequence {
                let record = try field.children()
                guard record.count == 2, record[0].tag == DERTag.integer,
                      record[1].tag == DERTag.integer, record[0].integerValue() == 1 else {
                    throw Img4Error.operationFailed("Unsupported IM4P compression record")
                }
                // The new container supplies compression metadata for its new payload.
                continue
            }
            // PAYP and other extension fields retain their exact encoded bytes.
            elements.append(field.raw)
        }
        return try IM4P(DERBuilder.sequence(elements))
    }
}
