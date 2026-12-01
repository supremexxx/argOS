import Foundation
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private final class Source: PerformanceSource, @unchecked Sendable {
    private let lock = NSLock()
    private var observer: (@Sendable (PerformanceSample) -> Void)?
    private var clock = (uptime: 100.0, processor: 2.0)
    private var held: UInt64? = 1_000
    private var counts = (started: 0, stopped: 0)

    let frameMethod = "display_link"
    let memoryMethod = "phys_footprint"
    let warningMethod = "memory_warnings"

    var uptime: TimeInterval { lock.withLock { clock.uptime } }
    var processorTime: TimeInterval { lock.withLock { clock.processor } }
    var memory: UInt64? { lock.withLock { held } }
    var started: Int { lock.withLock { counts.started } }
    var stopped: Int { lock.withLock { counts.stopped } }

    func advance(_ seconds: TimeInterval, processor: TimeInterval = 0) {
        lock.withLock { clock = (clock.uptime + seconds, clock.processor + processor) }
    }

    func hold(_ bytes: UInt64?) { lock.withLock { held = bytes } }

    func start(_ observe: @escaping @Sendable (PerformanceSample) -> Void) {
        lock.withLock {
            observer = observe
            counts.started += 1
        }
    }

    func stop() { lock.withLock { counts.stopped += 1 } }

    /// Reaches the last observer, even after `stop`, as a late callback would.
    func observe(_ sample: PerformanceSample) { lock.withLock { observer }?(sample) }
}

private struct Device {
    let source = Source()
    let queue = MemoryEventQueue()
    let client: ArgosClient

    init(consent: Bool = true, _ change: (inout ArgosConfiguration) -> Void = { _ in }) throws {
        var configuration = ArgosConfiguration(application: application, consent: consent, trackLifecycle: false,
                                              capturePerformance: true)
        change(&configuration)
        client = try ArgosClient(configuration: configuration, queue: queue, performance: source)
        client.start()
    }

    func events() throws -> [JSONObject] {
        try queue.events.map { try #require(JSONValue.parse($0.body)?.object) }
    }

    /// Each measure as its name and value.
    func values() throws -> [String: Double] {
        let pairs = try events().compactMap { event -> (String, Double)? in
            guard let payload = event["payload"]?.object, let metric = payload["metric"]?.string,
                  case .number(let value)? = payload["value"] else { return nil }
            return (metric, value)
        }
        return Dictionary(uniqueKeysWithValues: pairs)
    }
}

@Suite struct PerformanceTests {
    @Test func aPeriodInTheForegroundIsSummedUpWhenItEnds() throws {
        let device = try Device()
        device.client.applicationEnteredForeground()
        device.client.applicationEnteredForeground()
        #expect(device.source.started == 1)
        for _ in 0..<7 { device.source.observe(.frame(duration: 0.016, budget: 0.025)) }
        for _ in 0..<2 { device.source.observe(.frame(duration: 0.03, budget: 0.025)) }
        device.source.observe(.frame(duration: 0.8, budget: 0.025))
        device.source.observe(.memory(5_000))
        device.source.observe(.memoryWarning)
        device.source.observe(.memoryWarning)
        #expect(try device.events().isEmpty)
        device.source.hold(2_000)
        device.source.advance(10, processor: 0.5)
        device.client.applicationEnteredBackground()
        #expect(device.source.stopped == 1)
        #expect(try device.values() == [
            "frames.slow": 30, "frames.frozen": 10, "memory.peak": 5_000, "memory.warnings": 2, "cpu.usage": 5
        ])
        let events = try device.events()
        #expect(events.map { $0["event_type"]?.string } == [
            "performance.render", "performance.render", "performance.memory", "performance.memory", "performance.cpu"
        ])
        #expect(events.first?["payload"] == .object([
            "metric": .string("frames.slow"), "value": .number(30), "unit": .string("%"), "method": .string("display_link"),
            "period_ms": .number(10_000), "coverage": .number(1)
        ]))
        #expect(events.map { $0["payload"]?.object?["unit"]?.string } == ["%", "%", "bytes", "1", "%"])
        #expect(events.map { $0["payload"]?.object?["method"]?.string } == [
            "display_link", "display_link", "phys_footprint", "memory_warnings", "process_time"
        ])
        #expect(device.queue.events.allSatisfy { $0.importance == .measure })
    }

    @Test func eachPeriodStartsAfresh() throws {
        let device = try Device()
        device.client.applicationEnteredForeground()
        device.source.observe(.frame(duration: 1, budget: 0.025))
        device.source.advance(5, processor: 5)
        device.client.applicationEnteredBackground()
        let first = device.queue.events.count
        // What a stopped observation still says is not counted.
        device.source.observe(.memoryWarning)
        device.source.advance(60, processor: 60)
        device.client.applicationEnteredForeground()
        device.source.advance(2, processor: 1)
        device.client.applicationEnteredBackground()
        let second = try device.events().dropFirst(first).compactMap { $0["payload"]?.object }
        // Without a frame, nothing is said of the frames.
        #expect(second.map { $0["metric"]?.string } == ["memory.peak", "memory.warnings", "cpu.usage"])
        #expect(second.map { $0["value"] } == [.number(1_000), .number(0), .number(50)])
    }

    @Test func aTooShortPeriodSaysNothing() throws {
        let device = try Device()
        device.client.applicationEnteredForeground()
        device.source.advance(0.9)
        device.client.applicationEnteredBackground()
        #expect(try device.events().isEmpty)
    }

    @Test func theFirstFrameReportsTheColdStartAtOnce() throws {
        let device = try Device()
        device.client.applicationEnteredForeground()
        device.source.observe(.firstFrame(sinceProcessStart: 0.8126))
        let event = try #require(try device.events().first)
        #expect(event["event_type"] == .string("performance.startup"))
        #expect(event["payload"] == .object([
            "metric": .string("startup.cold"), "value": .number(813), "unit": .string("ms"),
            "method": .string("process_to_first_frame"), "period_ms": .number(813), "coverage": .number(1)
        ]))
    }

    @Test func nothingIsMeasuredInTheBackgroundOrWithoutConsent() throws {
        let device = try Device(consent: false)
        device.client.applicationEnteredForeground()
        #expect(device.source.started == 0)
        // Consent given while visible starts a period from then.
        device.client.setConsent(true)
        #expect(device.source.started == 1)
        device.source.advance(5)
        device.client.setConsent(false)
        #expect(device.source.stopped == 1)
        device.source.observe(.firstFrame(sinceProcessStart: 1))
        device.client.applicationEnteredBackground()
        device.client.setConsent(true)
        #expect(device.source.started == 1)
        #expect(try device.events().isEmpty)
    }

    @Test func shuttingDownReportsThePeriod() throws {
        let device = try Device()
        device.client.applicationEnteredForeground()
        device.source.advance(3)
        device.client.shutdown()
        #expect(try device.values().keys.contains("cpu.usage"))
    }

    @Test func nothingIsMeasuredUnlessAsked() throws {
        let device = try Device { $0.capturePerformance = false }
        device.client.applicationEnteredForeground()
        device.source.advance(5)
        device.client.applicationEnteredBackground()
        #expect(device.source.started == 0)
        #expect(try device.events().isEmpty)
    }
}
