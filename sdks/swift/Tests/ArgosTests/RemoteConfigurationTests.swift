import Foundation
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

@Suite struct RemoteConfigurationVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("remote-config.json").count >= 45)
    }

    @Test(arguments: Vectors.cases("remote-config.json"))
    func theRulesEqualTheReference(vector: Vector) throws {
        let want = try #require(vector["want"]?.object)
        let local = try #require(vector["local"]?.object)
        let kept = Int(try #require(vector["keptVersion"]?.number))
        let text = try #require(vector["text"]?.string)
        let read = RemoteConfiguration.read(Array(text.utf8), keptVersion: kept)
        #expect((read != nil) == (want["accepted"] == .bool(true)))
        guard let read, let expected = vector["effective"]?.object else { return }
        #expect(Double(read.version) == want["version"]?.number)
        let modules = try #require(local["modules"]?.object)
        let asked = Set(RemoteConfiguration.modules.filter { modules[$0] == .bool(true) })
        let effective = EffectiveConfiguration(asked: asked, traceSampleRate: try #require(local["traceSampleRate"]?.number),
                                               networkEventsPerMinute: Int(try #require(local["networkEventsPerMinute"]?.number)),
                                               remote: read)
        let on = try #require(expected["modules"]?.object)
        #expect(Set(RemoteConfiguration.modules.filter { on[$0] == .bool(true) }) == effective.modules)
        #expect(effective.traceSampleRate == expected["traceSampleRate"]?.number)
        #expect(Double(effective.networkEventsPerMinute) == expected["networkEventsPerMinute"]?.number)
    }
}

/// Answers each read of the configuration from a script.
private final class Server: Transport, @unchecked Sendable {
    private let lock = NSLock()
    private var answers: [Delivery.Response?] = []
    private var asked: [String] = []

    var requests: [String] { lock.withLock { asked } }
    func answer(_ answers: Delivery.Response?...) { lock.withLock { self.answers += answers } }
    func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response? { nil }
    func invalidate() {}

    func get(_ path: String) async -> Delivery.Response? {
        lock.withLock {
            asked.append(path)
            return answers.isEmpty ? nil : answers.removeFirst()
        }
    }
}

private func document(_ version: Int, _ changes: String = "") -> Delivery.Response {
    Delivery.Response(status: 200, body: Array(#"{"schema_version":"1.0","version":\#(version)\#(changes)}"#.utf8))
}

private final class Clock: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_796_119_200)
    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
}

private struct Setup {
    let client: ArgosClient
    let queue: any EventQueue
    let server: Server
    let clock: Clock

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }, queue: any EventQueue = MemoryEventQueue(), server: Server = Server(),
         clock: Clock = Clock()) throws {
        var configuration = ArgosConfiguration(application: application, consent: true, captureNetwork: true, captureTraces: true,
                                               captureFlows: true, remoteConfiguration: true)
        configuration.catalog = ["payload.name": ["checkout"], "payload.route": ["/items/{item}"],
                                 "payload.definition": ["onboarding"], "payload.version": ["1"]]
        change(&configuration)
        self.queue = queue
        self.server = server
        self.clock = clock
        client = try ArgosClient(configuration: configuration, queue: queue, transport: server, now: { clock.now })
        client.start()
    }

    let address = URL(string: "https://shop.test/items/1")!

    func request() -> UUID? { client.captureRequest(url: address, duration: 0.01, status: 200) }
}

@Suite struct RemoteConfigurationTests {
    @Test func aDocumentSwitchesModulesOffAndLowersLimits() async throws {
        let setup = try Setup()
        setup.server.answer(document(3, #","modules":{"network":false},"trace_sample_rate":0"#))
        let status = await setup.client.refreshConfiguration()
        #expect(status.configurationVersion == 3)
        #expect(setup.server.requests == ["/api/ingest/v1/config"])
        #expect(setup.request() == nil)
        #expect(setup.client.startTrace("checkout").end() == nil)
        #expect(setup.client.startFlow("onboarding", version: "1") != nil)
    }

    @Test func aLimitIsLoweredAndNeverRaised() async throws {
        let setup = try Setup { $0.networkEventsPerMinute = 5 }
        setup.server.answer(document(1, #","network_events_per_minute":2"#))
        await setup.client.refreshConfiguration()
        #expect([setup.request(), setup.request(), setup.request()].compactMap { $0 }.count == 2)
        let wider = try Setup { $0.networkEventsPerMinute = 2 }
        wider.server.answer(document(1, #","network_events_per_minute":6000"#))
        await wider.client.refreshConfiguration()
        #expect([wider.request(), wider.request(), wider.request()].compactMap { $0 }.count == 2)
    }

    @Test func aDocumentNeverSwitchesAnythingOn() async throws {
        let setup = try Setup { $0.captureTraces = false; $0.captureNetwork = false }
        setup.server.answer(document(1, #","modules":{"traces":true,"network":true}"#))
        await setup.client.refreshConfiguration()
        #expect(setup.client.startTrace("checkout").end() == nil)
        #expect(setup.request() == nil)
    }

    @Test func theDocumentIsKeptAndAppliedBeforeAnyNewRead() async throws {
        let queue = MemoryEventQueue()
        let first = try Setup(queue: queue)
        first.server.answer(document(4, #","modules":{"network":false}"#))
        await first.client.refreshConfiguration()
        first.client.shutdown()
        let second = try Setup(queue: queue)
        #expect(second.client.status().configurationVersion == 4)
        #expect(second.request() == nil)
        #expect(second.server.requests.isEmpty)
    }

    @Test func aDocumentThatIsInvalidOlderOrAbsentChangesNothing() async throws {
        let setup = try Setup()
        setup.server.answer(document(5, #","modules":{"network":false}"#))
        await setup.client.refreshConfiguration()
        let ignored: [Delivery.Response?] = [
            document(4), Delivery.Response(status: 200, body: Array("{".utf8)), Delivery.Response(status: 404, body: []),
            Delivery.Response(status: 500, body: []), Delivery.Response(status: 200, body: Array(#"{"schema_version":"2.0","version":9}"#.utf8)), nil
        ]
        for answer in ignored {
            setup.server.answer(answer)
            let status = await setup.client.refreshConfiguration()
            #expect(status.configurationVersion == 5)
        }
        #expect(setup.request() == nil)
        // A newer one without restrictions lifts them.
        setup.server.answer(document(6))
        await setup.client.refreshConfiguration()
        #expect(setup.request() != nil)
    }

    @Test func theServerIsAskedAtTheFirstDeliveryThenOnceInSixHours() async throws {
        let setup = try Setup()
        setup.server.answer(document(1), document(2))
        await setup.client.flush()
        await setup.client.flush()
        #expect(setup.server.requests.count == 1)
        setup.clock.advance(6 * 3600 - 1)
        await setup.client.flush()
        #expect(setup.server.requests.count == 1)
        setup.clock.advance(2)
        await setup.client.flush()
        #expect(setup.server.requests.count == 2)
        #expect(setup.client.status().configurationVersion == 2)
    }

    @Test func aFailureIsTriedAgainSoonerButNotAtOnce() async throws {
        let setup = try Setup()
        setup.server.answer(nil, document(1))
        await setup.client.flush()
        await setup.client.flush()
        #expect(setup.server.requests.count == 1)
        setup.clock.advance(15 * 60 + 1)
        await setup.client.flush()
        #expect(setup.server.requests.count == 2)
        #expect(setup.client.status().configurationVersion == 1)
    }

    @Test func nothingIsReadUnlessAskedForOrWithConsent() async throws {
        let off = try Setup { $0.remoteConfiguration = false }
        await off.client.refreshConfiguration()
        await off.client.flush()
        #expect(off.server.requests.isEmpty)
        let without = try Setup { $0.consent = false }
        await without.client.refreshConfiguration()
        #expect(without.server.requests.isEmpty)
        let none = try ArgosClient(configuration: ArgosConfiguration(application: application, consent: true, remoteConfiguration: true),
                                   queue: MemoryEventQueue())
        none.start()
        #expect(await none.refreshConfiguration().configurationVersion == 0)
    }

    @Test func withdrawingConsentForgetsTheDocument() async throws {
        let queue = MemoryEventQueue()
        let setup = try Setup(queue: queue)
        setup.server.answer(document(2, #","modules":{"network":false}"#))
        await setup.client.refreshConfiguration()
        setup.client.setConsent(false)
        #expect(queue.note("remote_config") == nil)
        setup.client.setConsent(true)
        #expect(setup.client.status().configurationVersion == 0)
        #expect(setup.request() != nil)
    }

    @Test func aDocumentThatArrivesAfterAWithdrawalIsDiscarded() async throws {
        final class Slow: Transport, @unchecked Sendable {
            var client: ArgosClient?
            func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response? { nil }
            func invalidate() {}
            func get(_ path: String) async -> Delivery.Response? {
                client?.setConsent(false)
                client?.setConsent(true)
                return document(9, #","modules":{"network":false}"#)
            }
        }
        let slow = Slow()
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application, consent: true, captureNetwork: true,
                                                                        remoteConfiguration: true),
                                     queue: MemoryEventQueue(), transport: slow)
        slow.client = client
        client.start()
        #expect(await client.refreshConfiguration().configurationVersion == 0)
    }

    @Test func flowsSwitchedOffAreForgottenWithoutAWord() async throws {
        let queue = MemoryEventQueue()
        let setup = try Setup(queue: queue)
        let flow = try #require(setup.client.startFlow("onboarding", version: "1"))
        setup.server.answer(document(1, #","modules":{"flows":false}"#))
        await setup.client.refreshConfiguration()
        #expect(flow.step("profile") == nil && flow.complete() == nil)
        #expect(setup.client.startFlow("onboarding", version: "1") == nil)
        setup.client.shutdown()
        let again = try Setup(queue: queue)
        again.client.shutdown()
        let names = try queue.due(at: .max, limit: 100).compactMap { event in
            JSONValue.parse(event.body)?.object?["event_type"]?.string
        }
        #expect(names.filter { $0.hasPrefix("flow.") } == ["flow.start"])
    }

    @Test func aRequestInADroppedTraceCarriesNoIdentifiers() async throws {
        let setup = try Setup { $0.traceSampleRate = 0 }
        let span = setup.client.startTrace("checkout")
        _ = setup.client.captureRequest(url: setup.address, duration: 0.01, status: 200, span: span)
        let stored = try #require((setup.queue as? MemoryEventQueue)?.events.first)
        let event = try #require(JSONValue.parse(stored.body)?.object)
        #expect(event["trace_id"] == nil && event["span_id"] == nil)
    }

    @Test func aDocumentStopsWhatItSwitchesOff() async throws {
        let performance = PerformanceStub()
        let queue = MemoryEventQueue()
        let server = Server()
        let client = try ArgosClient(
            configuration: ArgosConfiguration(application: application, consent: true, trackLifecycle: false, capturePerformance: true,
                                              remoteConfiguration: true),
            queue: queue, transport: server, performance: performance)
        client.start()
        client.applicationEnteredForeground()
        #expect(performance.started == 1)
        server.answer(document(1, #","modules":{"performance":false}"#))
        await client.refreshConfiguration()
        #expect(performance.stopped == 1)
        client.applicationEnteredBackground()
        client.applicationEnteredForeground()
        #expect(performance.started == 1)
        // Lifting the restriction measures again.
        server.answer(document(2))
        await client.refreshConfiguration()
        #expect(performance.started == 2)
    }
}

private final class PerformanceStub: PerformanceSource, @unchecked Sendable {
    private let lock = NSLock()
    private var counts = (started: 0, stopped: 0)
    var started: Int { lock.withLock { counts.started } }
    var stopped: Int { lock.withLock { counts.stopped } }
    let frameMethod = "display_link", memoryMethod = "phys_footprint", warningMethod = "memory_warnings"
    var processorTime: TimeInterval { 0 }
    var uptime: TimeInterval { 0 }
    var memory: UInt64? { nil }
    func start(_ observe: @escaping @Sendable (PerformanceSample) -> Void) { lock.withLock { counts.started += 1 } }
    func stop() { lock.withLock { counts.stopped += 1 } }
}
