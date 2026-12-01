import Testing
@testable import Argos

@Suite struct JSONTests {
    @Test func writesAsJSONStringifyDoes() {
        let value = JSONValue.object(["a\"\\": .string("\u{08}\t\n\u{0C}\r\u{01}\u{1F}/é😀"), "n": .array([.number(12), .number(-0.5), .number(0), .bool(false), .null])])
        #expect(String(decoding: value.encoded(), as: UTF8.self) == #"{"a\"\\":"\b\t\n\f\r\u0001\u001f/é😀","n":[12,-0.5,0,false,null]}"#)
        #expect(JSONValue.parse(value.encoded()) == value)
    }

    @Test func readsEscapesAndSurrogatePairs() {
        #expect(JSONValue.parse(Array(#" ["\ud83d\ude00\u00e9\/", 1.5e2, -0] "#.utf8)) == .array([.string("😀é/"), .number(150), .number(0)]))
        #expect(JSONValue.parse(Array(#""\ud800\u0041""#.utf8)) == .string("\u{FFFD}A"))
    }

    @Test func keepsCanonicallyEquivalentTextApart() {
        #expect(JSONValue.string("é") != JSONValue.string("e\u{301}"))
        #expect(JSONValue.parse(Array("{\"é\":1,\"e\u{301}\":2}".utf8))?.object?.count == 2)
    }

    @Test(arguments: [
        "", "{", "[1,]", "{\"a\":1,}", "{\"a\" 1}", "{a:1}", "01", "1.", ".5", "+1", "1e", "NaN", "Infinity", "1e999", "tru", "nulls",
        "\"open", "\"\\x\"", "\"\\u12\"", "\"\\ud800\\u12\"", "\"a\u{01}b\"", "{\"a\":1,\"a\":2}", "{\"\\ud800\":1}", "1 2", "[] x"
    ])
    func refusesInvalidText(text: String) {
        #expect(JSONValue.parse(Array(text.utf8)) == nil)
    }

    @Test(arguments: [[0xEF, 0xBB, 0xBF, 0x31], [0x22, 0xFF, 0x22], [0x22, 0xC0, 0xAF, 0x22], [0x22, 0xED, 0xA0, 0x80, 0x22]] as [[UInt8]])
    func refusesInvalidBytes(bytes: [UInt8]) {
        #expect(JSONValue.parse(bytes) == nil)
    }

    @Test func boundsNesting() {
        let nested = { (depth: Int) in Array((String(repeating: "[", count: depth) + String(repeating: "]", count: depth)).utf8) }
        #expect(JSONValue.parse(nested(10)) != nil)
        #expect(JSONValue.parse(nested(11)) == nil)
        #expect(JSONValue.parse(nested(100_000)) == nil)
    }
}
