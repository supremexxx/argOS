import Foundation
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private final class Clock: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_796_119_200)
    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
}

private final class Server: Transport, @unchecked Sendable {
    private let lock = NSLock()
    private var answers: [Delivery.Response?] = []
    func answer(_ answers: Delivery.Response?...) { lock.withLock { self.answers += answers } }
    func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response? { nil }
    func invalidate() {}
    func get(_ path: String) async -> Delivery.Response? { lock.withLock { answers.isEmpty ? nil : answers.removeFirst() } }
}

private struct Setup {
    let client: ArgosClient
    let queue: MemoryEventQueue
    let clock: Clock
    let server = Server()

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }, remote: Bool = false, queue: MemoryEventQueue = MemoryEventQueue(),
         clock: Clock = Clock()) throws {
        var configuration = ArgosConfiguration(application: application, consent: true, trackLifecycle: false,
                                               automaticSessions: false, remoteConfiguration: remote, sendDiagnostics: true)
        change(&configuration)
        self.queue = queue
        self.clock = clock
        client = try ArgosClient(configuration: configuration, queue: queue, transport: remote ? server : nil, now: { clock.now })
        client.start()
    }

    /// The counters waiting in the queue, by name.
    func counters() throws -> [String: Double] {
        var found: [String: Double] = [:]
        for event in try queue.due(at: Int64.max, limit: 10_000) {
            let object = try #require(JSONValue.parse(event.body)?.object)
            guard object["event_type"]?.string == "sdk.diagnostic" else { continue }
            let payload = try #require(object["payload"]?.object)
            #expect(object["session_id"] == nil)
            found[try #require(payload["name"]?.string)] = try #require(payload["value"]?.number)
        }
        return found
    }
}

@Suite struct SelfDiagnosticsTests {
    @Test func nothingIsSentUnlessTheApplicationAsksForIt() throws {
        let setup = try Setup { $0.sendDiagnostics = false }
        setup.client.captureLog(.info, "x")
        setup.client.applicationEnteredBackground()
        #expect(try setup.counters().isEmpty)
    }

    @Test func eachCounterIsOneEventWhenTheApplicationGoesToTheBackground() throws {
        let setup = try Setup()
        for _ in 0..<3 { setup.client.captureLog(.info, "x") }
        setup.client.applicationEnteredBackground()
        let counters = try setup.counters()
        #expect(Set(counters.keys) == ["events.captured", "events.lost", "queue.pending", "storage.failures", "delivery.failures", "init.ms"])
        #expect(counters["events.captured"] == 3)
        #expect(counters["queue.pending"] == 3)
        #expect(counters["events.lost"] == 0)
        #expect(counters["storage.failures"] == 0)
        #expect(counters["delivery.failures"] == 0)
        #expect((counters["init.ms"] ?? -1) >= 0)
    }

    @Test func theCountersThemselvesAreNotCounted() throws {
        let setup = try Setup()
        setup.client.captureLog(.info, "x")
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().captured == 1)
        #expect(setup.client.status().pending == 1 + 6)
    }

    @Test func theyAreSentAtMostOnceAnHour() throws {
        let setup = try Setup()
        setup.client.applicationEnteredBackground()
        setup.clock.advance(59 * 60)
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().pending == 6)
        setup.clock.advance(61)
        setup.client.captureLog(.info, "x")
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().pending == 6 + 1 + 6)
    }

    @Test func nothingIsSentWithoutConsent() throws {
        let setup = try Setup { $0.consent = false }
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().pending == 0)
        setup.client.setConsent(true)
        setup.client.setConsent(false)
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().pending == 0)
    }

    @Test func theConfigurationCountersAppearOnlyWithTheRemoteConfiguration() async throws {
        let off = try Setup()
        off.client.applicationEnteredBackground()
        #expect(try off.counters()["config.version"] == nil)
        let setup = try Setup(remote: true)
        setup.client.applicationEnteredBackground()
        // Nothing was read yet: there is a version, and no age to report.
        var counters = try setup.counters()
        #expect(counters["config.version"] == 0)
        #expect(counters["config.sync_age_s"] == nil)
        setup.server.answer(Delivery.Response(status: 200, body: Array(#"{"schema_version":"1.0","version":3}"#.utf8)))
        await setup.client.refreshConfiguration()
        setup.clock.advance(3690)
        setup.client.applicationEnteredBackground()
        counters = try setup.counters()
        #expect(counters["config.version"] == 3)
        #expect(counters["config.sync_age_s"] == 3690)
    }

    @Test func aMissingDocumentStillCountsAsASynchronization() async throws {
        let setup = try Setup(remote: true)
        setup.server.answer(Delivery.Response(status: 404, body: []))
        await setup.client.refreshConfiguration()
        setup.clock.advance(30)
        setup.client.applicationEnteredBackground()
        #expect(try setup.counters()["config.sync_age_s"] == 30)
    }

    @Test func whatWasChosenNotToBeKeptIsNotLost() throws {
        let setup = try Setup { $0.captureTraces = true; $0.traceSampleRate = 0 }
        setup.client.startTrace("checkout").end()
        setup.client.applicationEnteredBackground()
        #expect(setup.client.status().losses["sampled_out"] == 1)
        #expect(try setup.counters()["events.lost"] == 0)
    }

    @Test func theHourHoldsForTheInstallAndNotOnlyForTheProcess() throws {
        let first = try Setup()
        first.client.applicationEnteredBackground()
        first.client.shutdown()
        let second = try Setup(queue: first.queue, clock: first.clock)
        first.clock.advance(1800)
        second.client.applicationEnteredBackground()
        #expect(second.client.status().pending == 6)
        first.clock.advance(1801)
        second.client.applicationEnteredBackground()
        #expect(second.client.status().pending == 12)
    }

    @Test func lossesAreOfThisRunAndNotOfEveryRunBefore() throws {
        let queue = MemoryEventQueue()
        try queue.apply([.lose(code: "queue_full", count: 5)])
        let setup = try Setup(queue: queue)
        setup.client.applicationEnteredBackground()
        #expect(try setup.counters()["events.lost"] == 0)
    }

    @Test func theStatusTellsHowLongStartingTook() throws {
        let setup = try Setup()
        #expect(setup.client.status().initializationMilliseconds > 0)
        #expect(setup.client.status().initializationMilliseconds < 5000)
    }

    @Test func theyGiveWayFirstWhenTheQueueIsFull() {
        #expect(Importance(eventType: "sdk.diagnostic") == .measure)
    }
}
