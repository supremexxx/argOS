import Foundation
import Testing
@testable import Argos

/// A queue that records every write and can be told to fail.
private final class Disk: EventQueue, @unchecked Sendable {
    private let lock = NSLock()
    private var events: [[UInt8]] = []
    private var broken = false
    private var keeps = false
    private var purged = 0

    var written: [[UInt8]] { lock.withLock { events } }
    var purges: Int { lock.withLock { purged } }
    func fail(_ value: Bool) { lock.withLock { broken = value } }
    /// Deletions fail while writes still work.
    func refusePurges(_ value: Bool) { lock.withLock { keeps = value } }

    struct Failure: Error {}

    var pending: Int { written.count }
    var losses: [String: Int] { [:] }
    func open() {}
    func close() {}
    func session() -> SessionRecord? { nil }
    func note(_ name: String) -> String? { nil }
    func commit(_ added: [PendingEvent], session: SessionUpdate, notes: [String: String]) throws -> Bool {
        try lock.withLock {
            if broken { throw Failure() }
            events.append(contentsOf: added.map(\.body))
            return true
        }
    }
    func due(at time: Int64, limit: Int) -> [PendingEvent] { [] }
    func find(_ ids: [String]) -> [PendingEvent] { [] }
    func apply(_ changes: [QueueChange]) {}
    func expire(queuedAtOrBefore time: Int64) {}
    func purge() throws {
        try lock.withLock {
            if broken || keeps { throw Failure() }
            events.removeAll()
            purged += 1
        }
    }
}

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private func makeClient(consent: Bool = true, catalog: [String: [String]] = [:], disk: Disk = Disk()) throws -> ArgosClient {
    let client = try ArgosClient(configuration: ArgosConfiguration(application: application, catalog: catalog, consent: consent), queue: disk)
    client.start()
    return client
}

@Suite struct ClientTests {
    @Test func lifecycle() throws {
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application, consent: true))
        #expect(client.state == .uninitialized)
        #expect(!client.isEnabled)
        #expect(client.captureLog(.info, "x") == nil)
        client.start()
        client.start()
        #expect(client.state == .running)
        #expect(client.captureLog(.info, "x") != nil)
        client.setConsent(false)
        #expect(client.state == .disabled)
        #expect(!client.isEnabled)
        client.setConsent(true)
        #expect(client.state == .running)
        client.shutdown()
        client.start()
        client.setConsent(true)
        #expect(client.state == .stopped)
        #expect(client.captureLog(.info, "x") == nil)
    }

    @Test func consentIsOffByDefaultAndNothingIsRead() throws {
        let disk = Disk()
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application), queue: disk)
        client.start()
        var read = false
        func message() -> String { read = true; return canary }
        #expect(client.state == .disabled)
        #expect(client.captureLog(.error, message()) == nil)
        #expect(!read)
        #expect(disk.written.isEmpty)
    }

    @Test func onlyFilteredEventsAreWritten() throws {
        let disk = Disk()
        let client = try makeClient(catalog: ["payload.category": ["checkout"]], disk: disk)
        let first = try #require(client.captureLog(.warning, canary, category: "checkout"))
        client.captureLog(.info, canary, category: canary)
        client.captureLog(.debug, canary)
        let events = try disk.written.map { try #require(JSONValue.parse($0)?.object) }
        #expect(events.count == 3)
        #expect(!disk.written.contains { String(decoding: $0, as: UTF8.self).contains(canary) })
        #expect(events[0]["event_id"]?.string == first.uuidString.lowercased())
        #expect(events.map { $0["payload"]?.object?["category"]?.string } == ["checkout", "[redacted]", "app"])
        #expect(events.map { $0["severity"]?.string } == ["warning", "info", "debug"])
        #expect(events[0]["application"]?.object?["platform"]?.string == "ios")
        #expect(events[0]["sdk"]?.object?["name"]?.string == "argos.swift")
    }

    /// The Node reference validates the same file in its own tests.
    @Test func aCapturedEventMatchesTheSharedExample() throws {
        let disk = Disk()
        let client = try ArgosClient(
            configuration: ArgosConfiguration(application: application, consent: true), queue: disk,
            now: { Date(timeIntervalSince1970: 1_796_119_200.25) },
            makeID: { UUID(uuidString: "0000000A-0000-4000-8000-00000000000B")! })
        client.start()
        client.captureLog(.info, canary)
        let written = try #require(disk.written.first.flatMap(JSONValue.parse))
        #expect(written == (try Vectors.load("swift-log.json")))
    }

    @Test func withdrawingConsentPurges() throws {
        let disk = Disk()
        let client = try makeClient(disk: disk)
        client.captureLog(.info, "x")
        client.setConsent(false)
        #expect(disk.written.isEmpty)
        #expect(disk.purges == 1)
        #expect(client.status().pending == 0)
    }

    @Test func aCaptureOverlappingAWithdrawalIsDiscarded() throws {
        let disk = Disk()
        let client = try makeClient(disk: disk)
        func message() -> String {
            client.setConsent(false)
            client.setConsent(true)
            return "x"
        }
        #expect(client.captureLog(.info, message()) == nil)
        #expect(disk.written.isEmpty)
        #expect(client.captureLog(.info, "x") != nil)
    }

    @Test func storageFailuresDegradeWithoutThrowing() throws {
        let disk = Disk()
        let client = try makeClient(disk: disk)
        disk.fail(true)
        #expect(client.captureLog(.error, "x") == nil)
        #expect(client.state == .degraded)
        #expect(client.isEnabled)
        disk.fail(false)
        #expect(client.captureLog(.error, "x") != nil)
        #expect(client.state == .running)
        disk.fail(true)
        client.setConsent(false)
        #expect(client.state == .disabled)
        #expect(client.status().storageFailures == 2)
        // Nothing is accepted until the withdrawn events are really gone.
        client.setConsent(true)
        #expect(client.captureLog(.error, "x") == nil)
        #expect(client.state == .degraded)
        disk.fail(false)
        #expect(client.captureLog(.error, "x") != nil)
        #expect(disk.written.count == 1)
        #expect(client.state == .running)
    }

    @Test func nothingIsAddedWhileWithdrawnEventsRemain() throws {
        let disk = Disk()
        let client = try makeClient(disk: disk)
        client.captureLog(.info, "x")
        disk.refusePurges(true)
        client.setConsent(false)
        client.setConsent(true)
        #expect(client.captureLog(.info, "x") == nil)
        #expect(disk.written.count == 1)
        #expect(client.state == .degraded)
        disk.refusePurges(false)
        #expect(client.captureLog(.info, "x") != nil)
        #expect(disk.written.count == 1)
        #expect(disk.purges == 1)
    }

    @Test func concurrentCapturesAreAllQueued() async throws {
        let client = try makeClient()
        let ids = await withTaskGroup(of: UUID?.self) { group in
            for _ in 0..<500 { group.addTask { client.captureLog(.info, "x") } }
            return await group.reduce(into: Set<UUID>()) { set, id in if let id { set.insert(id) } }
        }
        #expect(ids.count == 500)
        #expect(client.status().pending == 500)
    }

    @Test(arguments: ["", String(repeating: "é", count: 65)])
    func invalidApplicationFieldsAreReported(value: String) {
        var invalid = application
        invalid.build = value
        #expect(throws: ArgosConfigurationError.invalidApplicationField("build")) {
            try ArgosClient(configuration: ArgosConfiguration(application: invalid))
        }
    }

    @Test(arguments: [(0.0, "1970-01-01T00:00:00.000Z"), (951_827_696.789, "2000-02-29T12:34:56.789Z"), (-0.5, "1969-12-31T23:59:59.500Z")])
    func timestamps(seconds: Double, text: String) {
        #expect(ArgosClient.timestamp(Date(timeIntervalSince1970: seconds)) == text)
        #expect(Formats.isUTCTimestamp(text))
    }
}
