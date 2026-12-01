import Foundation
import Testing
@testable import Argos

/// Answers each envelope from a script, then accepts everything.
private final class FakeTransport: Transport, @unchecked Sendable {
    struct Request {
        let envelope: JSONObject
        let compressed: Bool
        var ids: [String] { envelope["events"]?.array?.compactMap { $0.object?["event_id"]?.string } ?? [] }
    }

    typealias Answer = @Sendable (Request) async -> Delivery.Response?

    private let lock = NSLock()
    private var script: [Answer] = []
    private var received: [Request] = []
    private var closed = false

    var requests: [Request] { lock.withLock { received } }
    var invalidated: Bool { lock.withLock { closed } }
    func then(_ answers: Answer...) { lock.withLock { script.append(contentsOf: answers) } }
    func invalidate() { lock.withLock { closed = true } }

    func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response? {
        let plain = compressed ? inflate(body) : body
        guard let envelope = JSONValue.parse(plain)?.object else {
            Issue.record("the envelope is not valid JSON")
            return nil
        }
        let request = Request(envelope: envelope, compressed: compressed)
        let answer = lock.withLock {
            received.append(request)
            return script.isEmpty ? nil : script.removeFirst()
        }
        if let answer { return await answer(request) }
        return Self.rows(request, ["status": .string("accepted"), "durable": .bool(true)])
    }

    static func rows(_ request: Request, _ row: JSONObject) -> Delivery.Response {
        let results = request.ids.map { id -> JSONValue in
            var result = row
            result.append("event_id", .string(id))
            return .object(result)
        }
        let body = JSONValue.object(["envelope_id": request.envelope["envelope_id"] ?? .null, "results": .array(results)])
        return Delivery.Response(status: 200, body: body.encoded())
    }
}

private func status(_ code: Int, retryAfter: String? = nil) -> FakeTransport.Answer {
    { _ in Delivery.Response(status: code, retryAfter: retryAfter) }
}

private final class Clock: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_796_119_200)
    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
}

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private struct Setup {
    let client: ArgosClient
    let transport = FakeTransport()
    let clock = Clock()
    let queue: any EventQueue

    init(queue: any EventQueue = MemoryEventQueue(), flushInterval: TimeInterval = 0, catalog: [String: [String]] = [:]) throws {
        self.queue = queue
        let clock = self.clock
        client = try ArgosClient(configuration: ArgosConfiguration(application: application, catalog: catalog, consent: true),
                                 queue: queue, transport: transport, flushInterval: flushInterval, now: { clock.now }, random: { 1 })
        client.start()
    }

    func log(_ count: Int) {
        for _ in 0..<count { client.captureLog(.info, canary) }
    }
}

@Suite struct DeliveryClientTests {
    @Test func acknowledgedEventsLeaveTheQueue() async throws {
        let setup = try Setup()
        setup.log(3)
        let after = await setup.client.flush()
        #expect(after.pending == 0)
        #expect(after.losses.isEmpty)
        #expect(after.state == .running)
        let request = try #require(setup.transport.requests.first)
        #expect(setup.transport.requests.count == 1)
        #expect(request.ids.count == 3)
        #expect(request.compressed)
        #expect(request.envelope["schema_version"]?.string == "1.0")
        #expect(Formats.isUUID(try #require(request.envelope["envelope_id"]?.string)))
        #expect(Formats.isUTCTimestamp(try #require(request.envelope["sent_at"]?.string)))
    }

    @Test func aSmallEnvelopeIsNotCompressedAndOneHundredEventsFillABatch() async throws {
        let setup = try Setup()
        setup.log(1)
        await setup.client.flush()
        setup.log(250)
        await setup.client.flush()
        #expect(setup.transport.requests.map(\.ids.count) == [1, 100, 100, 50])
        #expect(setup.transport.requests.map(\.compressed) == [false, true, true, true])
    }

    @Test func aFlushSendsAtMostTwentyRequests() async throws {
        let setup = try Setup()
        setup.log(2_100)
        #expect(await setup.client.flush().pending == 100)
        #expect(setup.transport.requests.count == 20)
        #expect(await setup.client.flush().pending == 0)
    }

    @Test func aFailureKeepsTheEventAndBacksOff() async throws {
        let setup = try Setup()
        setup.log(1)
        setup.transport.then({ _ in nil }, status(500))
        #expect(await setup.client.flush().pending == 1)
        // Not due before two seconds, then not before four more.
        setup.clock.advance(1.999)
        await setup.client.flush()
        #expect(setup.transport.requests.count == 1)
        setup.clock.advance(0.001)
        #expect(await setup.client.flush().pending == 1)
        setup.clock.advance(3.999)
        await setup.client.flush()
        #expect(setup.transport.requests.count == 2)
        setup.clock.advance(0.001)
        #expect(await setup.client.flush().pending == 0)
        #expect(Set(setup.transport.requests.flatMap(\.ids)).count == 1)
    }

    @Test(arguments: [429, 503])
    func aRequestedWaitHoldsEveryEvent(code: Int) async throws {
        let setup = try Setup()
        setup.log(150)
        setup.transport.then(status(code, retryAfter: "60"))
        await setup.client.flush()
        #expect(setup.transport.requests.count == 1)
        setup.clock.advance(59)
        setup.log(1)
        #expect(await setup.client.flush().pending == 151)
        #expect(setup.transport.requests.count == 1)
        setup.clock.advance(1)
        #expect(await setup.client.flush().pending == 0)
    }

    @Test(arguments: [401, 403])
    func aRefusedKeySuspendsDelivery(code: Int) async throws {
        let setup = try Setup()
        setup.log(1)
        setup.transport.then(status(code))
        let after = await setup.client.flush()
        #expect(after.suspended)
        #expect(after.state == .degraded)
        #expect(after.pending == 1)
        setup.clock.advance(3_600)
        setup.log(1)
        #expect(await setup.client.flush().pending == 2)
        #expect(setup.transport.requests.count == 1)
    }

    @Test func aTooLargeBatchIsSplitWithTheSameEvents() async throws {
        let setup = try Setup()
        setup.log(4)
        setup.transport.then(status(413), status(413))
        #expect(await setup.client.flush().pending == 0)
        let sent = setup.transport.requests.map(\.ids)
        #expect(sent.map(\.count) == [4, 2, 2, 1, 1])
        #expect(Set(sent.dropFirst(2).flatMap { $0 }) == Set(sent[0]))
    }

    @Test func aRefusedEnvelopeIsNarrowedToTheOffendingEvent() async throws {
        let setup = try Setup()
        setup.log(4)
        let ids = Set(try setup.queue.due(at: .max, limit: 4).map(\.id))
        let offending = try #require(try setup.queue.due(at: .max, limit: 4).last?.id)
        let refuse: FakeTransport.Answer = { request in
            request.ids.contains(offending)
                ? Delivery.Response(status: 400)
                : FakeTransport.rows(request, ["status": .string("accepted"), "durable": .bool(true)])
        }
        for _ in 0..<5 { setup.transport.then(refuse) }
        #expect(await setup.client.flush().pending == 1)
        #expect(try setup.queue.find(Array(ids)).map(\.id) == [offending])
        // It then waits for its expiry.
        setup.clock.advance(3_600)
        let requests = setup.transport.requests.count
        await setup.client.flush()
        #expect(setup.transport.requests.count == requests)
        setup.clock.advance(7 * 24 * 3_600)
        let expired = await setup.client.flush()
        #expect(expired.pending == 0)
        #expect(expired.losses == ["retention_expired": 1])
    }

    @Test func aPermanentRejectionIsCounted() async throws {
        let setup = try Setup()
        setup.log(2)
        setup.transport.then({ FakeTransport.rows($0, ["status": .string("rejected_permanent"), "code": .string("invalid_event")]) })
        let after = await setup.client.flush()
        #expect(after.pending == 0)
        #expect(after.losses == ["invalid_event": 2])
    }

    @Test func anUnsupportedEncodingFallsBackToPlainJSON() async throws {
        let setup = try Setup()
        setup.log(10)
        setup.transport.then(status(415))
        #expect(await setup.client.flush().pending == 0)
        #expect(setup.transport.requests.map(\.compressed) == [true, false])
    }

    @Test func aRedirectHoldsTheEvents() async throws {
        let setup = try Setup()
        setup.log(1)
        setup.transport.then(status(307))
        await setup.client.flush()
        setup.clock.advance(3_600)
        #expect(await setup.client.flush().pending == 1)
        #expect(setup.transport.requests.count == 1)
    }

    @Test func nothingIsSentWithoutConsent() async throws {
        let setup = try Setup()
        setup.log(1)
        setup.client.setConsent(false)
        await setup.client.flush()
        setup.client.setConsent(true)
        await setup.client.flush()
        #expect(setup.transport.requests.isEmpty)
    }

    @Test func anAnswerThatCrossesAWithdrawalIsIgnored() async throws {
        let setup = try Setup()
        setup.log(1)
        let client = setup.client
        setup.transport.then({ _ in
            client.setConsent(false)
            client.setConsent(true)
            client.captureLog(.info, "x")
            return Delivery.Response(status: 429, retryAfter: "3600")
        })
        let after = await setup.client.flush()
        #expect(after.losses.isEmpty)
        #expect(after.pending == 1)
        // The wait asked of the withdrawn request does not hold the new event.
        #expect(await setup.client.flush().pending == 0)
    }

    @Test func concurrentFlushesShareOneDelivery() async throws {
        let setup = try Setup()
        setup.log(1)
        setup.transport.then({ request in
            try? await Task.sleep(nanoseconds: 100_000_000)
            return FakeTransport.rows(request, ["status": .string("accepted"), "durable": .bool(true)])
        })
        let client = setup.client
        await withTaskGroup(of: Void.self) { group in
            for _ in 0..<20 { group.addTask { await client.flush() } }
        }
        #expect(setup.transport.requests.count == 1)
    }

    @Test func shutdownStopsDeliveryAndKeepsTheQueue() async throws {
        let scratch = Scratch()
        let setup = try Setup(queue: SQLiteEventQueue(directory: scratch.url))
        setup.log(2)
        setup.client.shutdown()
        await setup.client.flush()
        #expect(setup.transport.requests.isEmpty)
        #expect(setup.transport.invalidated)
        let later = try Setup(queue: SQLiteEventQueue(directory: scratch.url))
        #expect(later.client.status().pending == 2)
        #expect(await later.client.flush().pending == 0)
    }

    @Test func eventsOlderThanSevenDaysExpireAtStart() throws {
        let scratch = Scratch()
        let first = try Setup(queue: SQLiteEventQueue(directory: scratch.url))
        first.log(1)
        first.client.shutdown()
        let queue = SQLiteEventQueue(directory: scratch.url)
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application), queue: queue,
                                     now: { Date(timeIntervalSince1970: 1_796_119_200 + 7 * 24 * 3_600) })
        client.start()
        #expect(client.status().pending == 0)
        #expect(client.status().losses == ["retention_expired": 1])
    }

    @Test func withdrawingBeforeStartDiscardsAnEarlierQueue() async throws {
        let scratch = Scratch()
        let first = try Setup(queue: SQLiteEventQueue(directory: scratch.url))
        first.log(1)
        first.client.shutdown()
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application),
                                     queue: SQLiteEventQueue(directory: scratch.url))
        client.setConsent(false)
        client.start()
        client.setConsent(true)
        #expect(client.status().pending == 0)
    }

    @Test func anUnusableQueueFallsBackToMemory() async throws {
        let scratch = Scratch()
        try Data().write(to: scratch.url)
        let setup = try Setup(queue: SQLiteEventQueue(directory: scratch.url))
        #expect(setup.client.state == .degraded)
        setup.log(1)
        #expect(setup.client.status().pending == 1)
        #expect(await setup.client.flush().pending == 0)
        #expect(setup.client.status().storageFailures == 1)
    }

    @Test func theTimerDeliversWithoutAnExplicitFlush() async throws {
        let setup = try Setup(flushInterval: 0.05)
        setup.log(1)
        // Long enough for a slow machine: the timer is the only thing being waited for.
        for _ in 0..<600 where setup.client.status().pending > 0 {
            try await Task.sleep(nanoseconds: 50_000_000)
        }
        #expect(setup.client.status().pending == 0)
        setup.client.shutdown()
    }

    @Test func aReleasedClientIsNotKeptAliveByItsTimer() async throws {
        weak var released: ArgosClient?
        do {
            let setup = try Setup(flushInterval: 0.01)
            released = setup.client
        }
        for _ in 0..<100 where released != nil { try await Task.sleep(nanoseconds: 20_000_000) }
        #expect(released == nil)
    }
}
