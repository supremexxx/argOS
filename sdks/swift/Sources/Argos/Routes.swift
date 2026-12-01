// Port of `protocol/contracts/v1/routes.mjs`, checked against the shared
// vectors. Text is compared byte for byte.

enum Routes {
    static let unmatched = "/[redacted]"

    /// The route format of the event schema.
    static func isRoute(_ text: String) -> Bool {
        let bytes = Array(text.utf8)
        guard bytes.first == UInt8(ascii: "/"), bytes.dropFirst().first != UInt8(ascii: "/") else { return false }
        return !text.unicodeScalars.contains { scalar in
            switch scalar.value {
            // `?`, `#`, `\` and the white space of the reference.
            case 0x3F, 0x23, 0x5C, 0x09...0x0D, 0x20, 0xA0, 0x1680, 0x2000...0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF: true
            default: false
            }
        }
    }

    /// The template that names a percent-encoded path, which may still carry its
    /// query and fragment. The path itself is never returned unless it is one.
    static func match(_ templates: [String], _ path: String) -> String {
        let bytes = path.utf8.prefix { $0 != UInt8(ascii: "?") && $0 != UInt8(ascii: "#") }
        let parts = segments(bytes.isEmpty ? Array("/".utf8)[...] : Array(bytes)[...])
        var best: (template: String, segments: [ArraySlice<UInt8>])?
        for template in templates where isRoute(template) {
            let candidate = segments(Array(template.utf8)[...])
            guard candidate.count == parts.count,
                  zip(candidate, parts).allSatisfy({ isParameter($0) ? !$1.isEmpty : $0.elementsEqual($1) }) else { continue }
            if let current = best, !precedes((template, candidate), current) { continue }
            best = (template, candidate)
        }
        return best?.template ?? unmatched
    }

    private static func segments(_ bytes: ArraySlice<UInt8>) -> [ArraySlice<UInt8>] {
        bytes.split(separator: UInt8(ascii: "/"), omittingEmptySubsequences: false)
    }

    /// A whole segment such as `{item}`.
    private static func isParameter(_ segment: ArraySlice<UInt8>) -> Bool {
        segment.count > 2 && segment.first == UInt8(ascii: "{") && segment.last == UInt8(ascii: "}")
            && !segment.dropFirst().dropLast().contains { $0 == UInt8(ascii: "{") || $0 == UInt8(ascii: "}") }
    }

    /// At the first segment where only one template has fixed text, that one
    /// wins; otherwise their bytes order them.
    private static func precedes(_ first: (template: String, segments: [ArraySlice<UInt8>]),
                                 _ second: (template: String, segments: [ArraySlice<UInt8>])) -> Bool {
        for (a, b) in zip(first.segments, second.segments) where isParameter(a) != isParameter(b) {
            return !isParameter(a)
        }
        return first.template.utf8.lexicographicallyPrecedes(second.template.utf8)
    }
}
