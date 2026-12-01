/// The labels allowed through the privacy filter, listed by field path as in
/// the protocol privacy contract. Values come from reviewed build constants;
/// never learn them from captured data.
struct PrivacyCatalog: Sendable {
    static let valuesPerPath = 100
    static let bytesPerValue = 128

    private let allowed: [String: Set<[UInt8]>]

    init(_ values: [String: [String]] = [:]) throws {
        var allowed: [String: Set<[UInt8]>] = [:]
        for (path, labels) in values {
            guard labels.count <= Self.valuesPerPath, labels.allSatisfy({ $0.utf8.count <= Self.bytesPerValue }),
                  path != "device" || labels.allSatisfy({ label in DeviceContext.fields.contains(where: label.isExactly) }),
                  path != "build_ids" || labels.allSatisfy({ $0.isExactly("hex") }) else {
                throw ArgosConfigurationError.invalidCatalog(path: path)
            }
            allowed[path] = Set(labels.map { Array($0.utf8) })
        }
        self.allowed = allowed
    }

    /// The listed labels of a path, in no order.
    func values(_ path: String) -> [String] {
        allowed[path]?.map { String(decoding: $0, as: UTF8.self) } ?? []
    }

    /// Matches the whole value, byte for byte.
    func allows(_ path: String, _ value: String) -> Bool {
        allowed[path]?.contains(Array(value.utf8)) == true
    }
}
