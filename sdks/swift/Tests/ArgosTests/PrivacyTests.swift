import Testing
@testable import Argos

let canary = "SYNTHETIC_PRIVATE_CANARY"

private func catalog(_ value: JSONValue?) throws -> PrivacyCatalog {
    let entries = try #require(value?.object).members.map { member in
        (member.key, member.value.array?.compactMap(\.string) ?? [])
    }
    return try PrivacyCatalog(Dictionary(uniqueKeysWithValues: entries))
}

@Suite struct PrivacyVectorTests {
    @Test func vectorsAreAllRead() {
        let cases = Vectors.cases("privacy.json")
        #expect(cases.count >= 268)
        #expect(cases.allSatisfy { ["error", "crash", "log", "session", "lifecycle", "navigation", "network", "performance", "trace", "flow", "custom", "sdk"].contains($0["family"]?.string ?? "") })
    }

    @Test(arguments: Vectors.cases("privacy.json"))
    func filterMatchesTheReference(vector: Vector) throws {
        let policy = try catalog(vector["catalog"])
        let event = try #require(vector["event"])
        let expected = try #require(vector["expected"])
        let clean = PrivacyFilter.filter(event, catalog: policy)
        guard expected != .null else {
            #expect(clean == nil)
            return
        }
        let output = JSONValue.object(try #require(clean))
        #expect(output == expected)
        let written = output.encoded()
        #expect(!String(decoding: written, as: UTF8.self).contains(canary))
        // Filtering is stable, and what is written reads back unchanged.
        #expect(PrivacyFilter.filter(output, catalog: policy).map(JSONValue.object) == output)
        #expect(JSONValue.parse(written) == output)
    }
}

@Suite struct PrivacyLimitTests {
    private func event(causes: Int) -> JSONValue {
        .object([
            "schema_version": .string("1.0"), "event_id": .string("00000000-0000-4000-8000-000000000001"),
            "event_type": .string("error.handled"), "timestamp": .string("2026-12-01T10:00:00Z"),
            "application": .object(["id": .string("a"), "release": .string("1"), "build": .string("1"), "platform": .string("ios"), "environment": .string("test")]),
            "sdk": .object(["name": .string("argos.swift"), "version": .string("0")]),
            "payload": .object([
                "type": .string("E"), "message": .string(canary), "handled": .bool(true), "frames": .array([]),
                "causes": .array(Array(repeating: .object(["type": .string(canary)]), count: causes))
            ])
        ])
    }

    @Test(arguments: [(5_000, true), (15_000, false), (140_000, false)])
    func filteredEventsAreBounded(causes: Int, kept: Bool) throws {
        #expect((PrivacyFilter.filter(event(causes: causes), catalog: try PrivacyCatalog()) != nil) == kept)
    }

    @Test func nonFiniteNumbersAreRefused() throws {
        var input = try #require(event(causes: 0).object)
        var payload = try #require(input["payload"]?.object)
        payload["frames"] = .array([.object(["function": .string("f"), "line": .number(.infinity)])])
        input["payload"] = .object(payload)
        #expect(PrivacyFilter.filter(.object(input), catalog: try PrivacyCatalog()) == nil)
    }

    @Test func familiesNotYetImplementedAreRefused() throws {
        var input = try #require(event(causes: 0).object)
        input["event_type"] = .string("metrics.value")
        input["payload"] = .object(["name": .string("n")])
        #expect(PrivacyFilter.filter(.object(input), catalog: try PrivacyCatalog()) == nil)
    }

    @Test func catalogLimits() throws {
        let full = (0..<100).map(String.init)
        #expect(throws: Never.self) { try PrivacyCatalog(["payload.type": full, "payload.category": [String(repeating: "é", count: 64)]]) }
        #expect(throws: ArgosConfigurationError.invalidCatalog(path: "payload.type")) { try PrivacyCatalog(["payload.type": full + ["x"]]) }
        #expect(throws: ArgosConfigurationError.invalidCatalog(path: "payload.type")) { try PrivacyCatalog(["payload.type": [String(repeating: "é", count: 65)]]) }
    }
}
