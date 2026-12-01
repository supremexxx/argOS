// A small strict JSON model. Foundation's decoder accepts repeated keys, which
// the acknowledgment contract forbids, and its dictionaries and `String`
// equality treat canonically equivalent text as equal, which the catalog must
// not. This type compares text byte for byte and keeps member order.

enum JSONValue: Sendable {
    case null
    case bool(Bool)
    case number(Double)
    case string(String)
    case array([JSONValue])
    case object(JSONObject)

    var string: String? { if case .string(let value) = self { value } else { nil } }
    var object: JSONObject? { if case .object(let value) = self { value } else { nil } }
    var array: [JSONValue]? { if case .array(let value) = self { value } else { nil } }
}

extension String {
    /// Equality of the encoded text, without Unicode normalization.
    func isExactly(_ other: String) -> Bool { utf8.elementsEqual(other.utf8) }
}

struct JSONObject: Sendable {
    private(set) var members: [(key: String, value: JSONValue)]

    init(_ members: [(key: String, value: JSONValue)] = []) { self.members = members }

    var isEmpty: Bool { members.isEmpty }
    var count: Int { members.count }

    subscript(key: String) -> JSONValue? {
        get { members.first { $0.key.isExactly(key) }?.value }
        set {
            let index = members.firstIndex { $0.key.isExactly(key) }
            switch (index, newValue) {
            case let (index?, value?): members[index].value = value
            case let (index?, nil): members.remove(at: index)
            case let (nil, value?): members.append((key, value))
            case (nil, nil): break
            }
        }
    }

    /// Adds a member whose key the caller knows to be new.
    mutating func append(_ key: String, _ value: JSONValue) { members.append((key, value)) }
}

extension JSONObject: ExpressibleByDictionaryLiteral {
    init(dictionaryLiteral elements: (String, JSONValue)...) {
        self.init(elements.map { (key: $0.0, value: $0.1) })
    }
}

extension JSONValue: Equatable {
    static func == (left: JSONValue, right: JSONValue) -> Bool {
        switch (left, right) {
        case (.null, .null): true
        case let (.bool(a), .bool(b)): a == b
        case let (.number(a), .number(b)): a == b
        case let (.string(a), .string(b)): a.isExactly(b)
        case let (.array(a), .array(b)): a == b
        case let (.object(a), .object(b)): a == b
        default: false
        }
    }
}

extension JSONObject: Equatable {
    static func == (left: JSONObject, right: JSONObject) -> Bool {
        left.count == right.count && left.members.allSatisfy { right[$0.key] == $0.value }
    }
}

// MARK: - Writing

extension JSONValue {
    /// Compact UTF-8, escaped as `JSON.stringify` does.
    func encoded() -> [UInt8] {
        var output: [UInt8] = []
        write(to: &output)
        return output
    }

    private func write(to output: inout [UInt8]) {
        switch self {
        case .null: output.append(contentsOf: "null".utf8)
        case .bool(let value): output.append(contentsOf: (value ? "true" : "false").utf8)
        case .number(let value): output.append(contentsOf: JSONValue.text(of: value).utf8)
        case .string(let value): JSONValue.write(value, to: &output)
        case .array(let values):
            output.append(UInt8(ascii: "["))
            for (index, value) in values.enumerated() {
                if index > 0 { output.append(UInt8(ascii: ",")) }
                value.write(to: &output)
            }
            output.append(UInt8(ascii: "]"))
        case .object(let object):
            output.append(UInt8(ascii: "{"))
            for (index, member) in object.members.enumerated() {
                if index > 0 { output.append(UInt8(ascii: ",")) }
                JSONValue.write(member.key, to: &output)
                output.append(UInt8(ascii: ":"))
                member.value.write(to: &output)
            }
            output.append(UInt8(ascii: "}"))
        }
    }

    private static func text(of value: Double) -> String {
        guard value.isFinite else { return "null" }
        if value == value.rounded(), abs(value) <= 9_007_199_254_740_992 { return String(Int64(value)) }
        return value.description
    }

    private static func write(_ text: String, to output: inout [UInt8]) {
        let hex = Array("0123456789abcdef".utf8)
        output.append(UInt8(ascii: "\""))
        for byte in text.utf8 {
            switch byte {
            case UInt8(ascii: "\""), UInt8(ascii: "\\"): output.append(contentsOf: [UInt8(ascii: "\\"), byte])
            case 0x08: output.append(contentsOf: "\\b".utf8)
            case 0x09: output.append(contentsOf: "\\t".utf8)
            case 0x0A: output.append(contentsOf: "\\n".utf8)
            case 0x0C: output.append(contentsOf: "\\f".utf8)
            case 0x0D: output.append(contentsOf: "\\r".utf8)
            case 0..<0x20:
                output.append(contentsOf: "\\u00".utf8)
                output.append(hex[Int(byte >> 4)])
                output.append(hex[Int(byte & 0x0F)])
            default: output.append(byte)
            }
        }
        output.append(UInt8(ascii: "\""))
    }
}

// MARK: - Reading

extension JSONValue {
    static let maximumDepth = 10

    /// Reads one complete value. Invalid UTF-8, a byte order mark, repeated
    /// keys, unpaired surrogates in keys, numbers out of range, nesting beyond
    /// `maximumDepth` and trailing text all give `nil`. An unpaired surrogate in
    /// a string value becomes U+FFFD, as `String` cannot hold it.
    static func parse(_ bytes: [UInt8]) -> JSONValue? { parse(bytes, maximumDepth: maximumDepth) }

    /// The same with another limit of nesting, for a caller whose stack bears it.
    static func parse(_ bytes: [UInt8], maximumDepth: Int) -> JSONValue? {
        guard String(decoding: bytes, as: UTF8.self).utf8.elementsEqual(bytes) else { return nil }
        var reader = Reader(bytes: bytes, maximumDepth: maximumDepth)
        reader.skipSpace()
        guard let value = reader.value(depth: 1) else { return nil }
        reader.skipSpace()
        return reader.position == bytes.count ? value : nil
    }

    private struct Reader {
        let bytes: [UInt8]
        let maximumDepth: Int
        var position = 0

        func peek() -> UInt8? { position < bytes.count ? bytes[position] : nil }

        mutating func consume(_ expected: Character) -> Bool {
            guard peek() == expected.asciiValue else { return false }
            position += 1
            return true
        }

        mutating func skipSpace() {
            while let byte = peek(), byte == 0x20 || byte == 0x09 || byte == 0x0A || byte == 0x0D { position += 1 }
        }

        mutating func value(depth: Int) -> JSONValue? {
            switch peek() {
            case UInt8(ascii: "{"):
                guard depth <= maximumDepth else { return nil }
                position += 1
                return object(depth: depth)
            case UInt8(ascii: "["):
                guard depth <= maximumDepth else { return nil }
                position += 1
                return array(depth: depth)
            case UInt8(ascii: "\""):
                return string().map { .string($0.text) }
            case UInt8(ascii: "t"): return word("true", .bool(true))
            case UInt8(ascii: "f"): return word("false", .bool(false))
            case UInt8(ascii: "n"): return word("null", .null)
            default: return number()
            }
        }

        mutating func word(_ word: String, _ result: JSONValue) -> JSONValue? {
            guard bytes[position...].starts(with: word.utf8) else { return nil }
            position += word.utf8.count
            return result
        }

        mutating func digits() -> Bool {
            let start = position
            while let byte = peek(), (UInt8(ascii: "0")...UInt8(ascii: "9")).contains(byte) { position += 1 }
            return position > start
        }

        mutating func number() -> JSONValue? {
            let start = position
            _ = consume("-")
            if !consume("0") {
                guard digits() else { return nil }
            }
            if consume(".") {
                guard digits() else { return nil }
            }
            if consume("e") || consume("E") {
                if !consume("+") { _ = consume("-") }
                guard digits() else { return nil }
            }
            guard let result = Double(String(decoding: bytes[start..<position], as: UTF8.self)), result.isFinite else { return nil }
            return .number(result)
        }

        mutating func hexUnit() -> UInt32? {
            guard position + 4 <= bytes.count else { return nil }
            var unit: UInt32 = 0
            for byte in bytes[position..<position + 4] {
                guard let digit = Character(Unicode.Scalar(byte)).hexDigitValue, byte < 0x80 else { return nil }
                unit = unit * 16 + UInt32(digit)
            }
            position += 4
            return unit
        }

        mutating func string() -> (text: String, unpaired: Bool)? {
            guard consume("\"") else { return nil }
            var output: [UInt8] = []
            var unpaired = false
            func append(_ scalar: Unicode.Scalar) { output.append(contentsOf: String(scalar).utf8) }
            while let byte = peek() {
                position += 1
                if byte == UInt8(ascii: "\"") { return (String(decoding: output, as: UTF8.self), unpaired) }
                if byte < 0x20 { return nil }
                if byte != UInt8(ascii: "\\") {
                    output.append(byte)
                    continue
                }
                guard let escape = peek() else { return nil }
                position += 1
                switch escape {
                case UInt8(ascii: "\""), UInt8(ascii: "\\"), UInt8(ascii: "/"): output.append(escape)
                case UInt8(ascii: "b"): output.append(0x08)
                case UInt8(ascii: "f"): output.append(0x0C)
                case UInt8(ascii: "n"): output.append(0x0A)
                case UInt8(ascii: "r"): output.append(0x0D)
                case UInt8(ascii: "t"): output.append(0x09)
                case UInt8(ascii: "u"):
                    guard var unit = hexUnit() else { return nil }
                    if (0xD800..<0xDC00).contains(unit), bytes[position...].starts(with: "\\u".utf8) {
                        let mark = position
                        position += 2
                        guard let low = hexUnit() else { return nil }
                        if (0xDC00..<0xE000).contains(low) {
                            unit = 0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00)
                        } else {
                            position = mark
                        }
                    }
                    if let scalar = Unicode.Scalar(unit) {
                        append(scalar)
                    } else {
                        unpaired = true
                        append("\u{FFFD}")
                    }
                default: return nil
                }
            }
            return nil
        }

        mutating func object(depth: Int) -> JSONValue? {
            var result = JSONObject()
            var keys: Set<[UInt8]> = []
            skipSpace()
            if consume("}") { return .object(result) }
            repeat {
                skipSpace()
                guard let key = string(), !key.unpaired, keys.insert(Array(key.text.utf8)).inserted else { return nil }
                skipSpace()
                guard consume(":") else { return nil }
                skipSpace()
                guard let member = value(depth: depth + 1) else { return nil }
                result.append(key.text, member)
                skipSpace()
                if consume("}") { return .object(result) }
            } while consume(",")
            return nil
        }

        mutating func array(depth: Int) -> JSONValue? {
            var result: [JSONValue] = []
            skipSpace()
            if consume("]") { return .array(result) }
            repeat {
                skipSpace()
                guard let element = value(depth: depth + 1) else { return nil }
                result.append(element)
                skipSpace()
                if consume("]") { return .array(result) }
            } while consume(",")
            return nil
        }
    }
}
