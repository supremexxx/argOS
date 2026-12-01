// Text formats of the version 1 schemas, checked byte by byte so that a
// trailing line break or a non-ASCII digit never passes.

enum Formats {
    private static func isDigit(_ byte: UInt8) -> Bool { (0x30...0x39).contains(byte) }
    private static func isLowerHex(_ byte: UInt8) -> Bool { isDigit(byte) || (0x61...0x66).contains(byte) }
    private static func isHex(_ byte: UInt8) -> Bool { isLowerHex(byte) || (0x41...0x46).contains(byte) }

    static func isUUID(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        guard bytes.count == 36 else { return false }
        return bytes.enumerated().allSatisfy { index, byte in
            [8, 13, 18, 23].contains(index) ? byte == UInt8(ascii: "-") : isHex(byte)
        }
    }

    /// `1.0`, `1.7`, `1.12`, without a leading zero in the minor number.
    static func isVersion(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        guard bytes.starts(with: "1.".utf8) else { return false }
        let minor = bytes.dropFirst(2)
        return !minor.isEmpty && minor.allSatisfy(isDigit) && (minor.count == 1 || minor.first != 0x30)
    }

    static func isUInt64(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        return !bytes.isEmpty && bytes.allSatisfy(isDigit) && (bytes.count == 1 || bytes[0] != 0x30) && UInt64(text) != nil
    }

    /// Lowercase trace or span identifier that is not all zeros.
    static func isTraceID(_ text: String, length: Int) -> Bool {
        let bytes = Array(text.utf8)
        return bytes.count == length && bytes.allSatisfy(isLowerHex) && bytes.contains { $0 != 0x30 }
    }

    /// A UUID, or 16 to 64 hexadecimal digits.
    static func isBuildID(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        return isUUID(text) || (16...64).contains(bytes.count) && bytes.allSatisfy(isHex)
    }

    /// The narrow formats of the three device fields.
    static func isDeviceValue(_ text: String, field: String) -> Bool {
        let bytes = Array(text.utf8)
        func isLetterOrDigit(_ byte: UInt8) -> Bool { isDigit(byte) || (0x41...0x5A).contains(byte) || (0x61...0x7A).contains(byte) }
        switch field {
        case "os_name":
            return ["Android", "iOS", "iPadOS", "macOS", "tvOS", "visionOS", "watchOS"].contains(where: text.isExactly)
        case "os_version":
            let parts = bytes.split(separator: UInt8(ascii: "."), omittingEmptySubsequences: false)
            return (1...4).contains(parts.count) && parts.enumerated().allSatisfy { index, part in
                (1...(index == 0 ? 4 : 6)).contains(part.count) && part.allSatisfy(isDigit)
            }
        case "model":
            return (1...64).contains(bytes.count) && isLetterOrDigit(bytes[0])
                && bytes.dropFirst().allSatisfy { isLetterOrDigit($0) || " ,._()+-".utf8.contains($0) }
        default:
            return false
        }
    }

    static func isAddress(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        return (3...18).contains(bytes.count) && bytes[0] == 0x30 && (bytes[1] | 0x20) == UInt8(ascii: "x") && bytes.dropFirst(2).allSatisfy(isHex)
    }

    /// `YYYY-MM-DDTHH:MM:SS[.f](Z|+00:00)` naming a real instant, with the leap
    /// second allowed at the end of a day.
    static func isUTCTimestamp(_ text: String) -> Bool {
        var rest = ArraySlice(Array(text.utf8))
        func number(_ length: Int) -> Int? {
            guard rest.count >= length, rest.prefix(length).allSatisfy(isDigit) else { return nil }
            defer { rest = rest.dropFirst(length) }
            return rest.prefix(length).reduce(0) { $0 * 10 + Int($1 - 0x30) }
        }
        func mark(_ character: Character) -> Bool {
            guard rest.first == character.asciiValue else { return false }
            rest = rest.dropFirst()
            return true
        }
        guard let year = number(4), mark("-"), let month = number(2), mark("-"), let day = number(2), mark("T"),
              let hour = number(2), mark(":"), let minute = number(2), mark(":"), let second = number(2) else { return false }
        if mark(".") {
            guard let first = rest.first, isDigit(first) else { return false }
            rest = rest.drop(while: isDigit)
        }
        guard rest.elementsEqual("Z".utf8) || rest.elementsEqual("+00:00".utf8),
              (1...12).contains(month), (1...daysIn(month: month, year: year)).contains(day) else { return false }
        return (hour <= 23 && minute <= 59 && second <= 59) || (hour == 23 && minute == 59 && second == 60)
    }

    static func daysIn(month: Int, year: Int) -> Int {
        let leap = year % 4 == 0 && (year % 100 != 0 || year % 400 == 0)
        return month == 2 && leap ? 29 : [31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][month - 1]
    }
}
