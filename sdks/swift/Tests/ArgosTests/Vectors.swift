import Foundation
import Testing
@testable import Argos

/// Reads the shared files of `protocol/fixtures/v1/sdk` from the checkout,
/// which the simulator can reach on the host. Foundation decodes them, so that
/// the expectations do not depend on the SDK's own reader.
enum Vectors {
    static let directory: URL = {
        var url = URL(fileURLWithPath: #filePath)
        // Vectors.swift, ArgosTests, Tests, swift, sdks
        for _ in 0..<5 { url.deleteLastPathComponent() }
        return url.appendingPathComponent("protocol/fixtures/v1/sdk")
    }()

    static func load(_ file: String) throws -> JSONValue {
        let data = try Data(contentsOf: directory.appendingPathComponent(file))
        return try JSONDecoder().decode(Decoded.self, from: data).value
    }

    static func cases(_ file: String) -> [Vector] {
        guard let list = try? load(file).object?["cases"]?.array else { return [] }
        return list.compactMap { $0.object.map(Vector.init) }
    }
}

/// Not `JSONSerialization`, which drops a byte order mark that opens a string.
private struct Decoded: Decodable {
    let value: JSONValue

    init(from decoder: any Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            value = .null
        } else if let flag = try? container.decode(Bool.self) {
            value = .bool(flag)
        } else if let number = try? container.decode(Double.self) {
            value = .number(number)
        } else if let text = try? container.decode(String.self) {
            value = .string(text)
        } else if let list = try? container.decode([Decoded].self) {
            value = .array(list.map(\.value))
        } else {
            let members = try container.decode([String: Decoded].self)
            value = .object(JSONObject(members.map { (key: $0.key, value: $0.value.value) }))
        }
    }
}

struct Vector: Sendable, CustomTestStringConvertible {
    let fields: JSONObject
    var testDescription: String { fields["name"]?.string ?? "unnamed" }
    subscript(key: String) -> JSONValue? { fields[key] }
}

extension JSONValue {
    var number: Double? { if case .number(let value) = self { value } else { nil } }
}
