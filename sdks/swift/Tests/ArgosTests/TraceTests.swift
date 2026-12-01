import Foundation
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

@Suite struct TraceVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("traces.json").count >= 14)
    }

    @Test(arguments: Vectors.cases("traces.json"))
    func theRulesEqualTheReference(vector: Vector) throws {
        switch try #require(vector["kind"]?.string) {
        case "sampling":
            let rate = vector["rate"]?.number ?? .nan
            #expect(Tracing.isSampled(try #require(vector["traceId"]?.string), rate: rate) == (vector["sampled"] == .bool(true)))
        default:
            let sampled = vector["sampled"] == .bool(true)
            let text = Tracing.traceparent(traceID: try #require(vector["traceId"]?.string),
                                           spanID: try #require(vector["spanId"]?.string), sampled: sampled)
            #expect(text == vector["text"]?.string)
        }
    }
}

/// Identifiers that count up, with the digits that decide sampling at the end.
private final class Identifiers: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0
    private var next: [String] = []

    /// The next identifiers to hand out, as the last twelve hexadecimal digits.
    func queue(_ digits: String...) { lock.withLock { next += digits } }

    func make() -> UUID {
        lock.withLock {
            count += 1
            let tail = next.isEmpty ? String(format: "%012x", count) : next.removeFirst()
            return UUID(uuidString: "00000000-0000-4000-8000-" + tail)!
        }
    }
}

private struct Recorder {
    let client: ArgosClient
    let queue = MemoryEventQueue()
    let identifiers = Identifiers()

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }) throws {
        var configuration = ArgosConfiguration(application: application, consent: true, captureNetwork: true, captureTraces: true)
        configuration.catalog = ["payload.name": ["checkout", "payment"], "payload.route": ["/items/{item}"]]
        change(&configuration)
        let identifiers = identifiers
        client = try ArgosClient(configuration: configuration, queue: queue, makeID: { identifiers.make() })
        client.start()
    }

    func events() throws -> [JSONObject] {
        try queue.events.map { try #require(JSONValue.parse($0.body)?.object) }
    }
}

@Suite struct TraceTests {
    @Test func aTraceHoldsItsSpansUnderOneIdentifier() throws {
        let recorder = try Recorder()
        let root = recorder.client.startTrace("checkout")
        let child = try #require(root.startSpan("payment"))
        #expect(child.traceID == root.traceID && child.spanID != root.spanID)
        #expect(root.traceID.count == 32 && root.spanID.count == 16)
        #expect(root.traceparent == "00-\(root.traceID)-\(root.spanID)-01")
        #expect(child.end(status: .error) != nil)
        #expect(root.end(status: .ok) != nil)
        let events = try recorder.events()
        #expect(events.map { $0["event_type"]?.string } == ["trace.span", "trace.span"])
        #expect(events.map { $0["trace_id"]?.string } == [root.traceID, root.traceID])
        #expect(events.map { $0["span_id"]?.string } == [child.spanID, root.spanID])
        let payloads = events.compactMap { $0["payload"]?.object }
        #expect(payloads.map { $0["name"]?.string } == ["payment", "checkout"])
        #expect(payloads.map { $0["status"]?.string } == ["error", "ok"])
        #expect(payloads[0]["parent_span_id"] == .string(root.spanID))
        #expect(payloads[1]["parent_span_id"] == nil)
        #expect(payloads.allSatisfy { ($0["duration_ms"]?.number ?? -1) >= 0 })
        #expect(recorder.queue.events.allSatisfy { $0.importance == .measure })
    }

    @Test func aSpanEndsOnce() throws {
        let recorder = try Recorder()
        let span = recorder.client.startTrace("checkout")
        #expect(span.end() != nil)
        #expect(span.end(status: .error) == nil)
        #expect(recorder.queue.events.count == 1)
    }

    @Test func theDecisionIsTakenAtTheRootAndFollowedByChildren() throws {
        let recorder = try Recorder { $0.traceSampleRate = 0.5 }
        // The trace identifier is the first one drawn, the span identifier the second.
        recorder.identifiers.queue("7fffffffffff", "000000000001")
        let kept = recorder.client.startTrace("checkout")
        #expect(kept.isSampled)
        recorder.identifiers.queue("800000000000", "000000000004")
        let dropped = recorder.client.startTrace("checkout")
        #expect(!dropped.isSampled && dropped.traceparent.hasSuffix("-00"))
        let child = recorder.client.startSpan("payment", parent: dropped)
        #expect(!child.isSampled && child.traceID == dropped.traceID)
        #expect(child.end() == nil)
        #expect(dropped.end() == nil)
        #expect(kept.end() != nil)
        // What was left out is counted, not queued.
        #expect(recorder.queue.events.count == 1)
        #expect(recorder.client.status().losses == ["sampled_out": 2])
    }

    @Test func aRateOfZeroKeepsNothingAndOneKeepsEverything() throws {
        let none = try Recorder { $0.traceSampleRate = 0 }
        #expect(none.client.startTrace("checkout").end() == nil)
        let all = try Recorder { $0.traceSampleRate = 1 }
        all.identifiers.queue("ffffffffffff", "000000000001")
        #expect(all.client.startTrace("checkout").end() != nil)
    }

    @Test(arguments: [-0.1, 1.1, Double.nan])
    func theRateIsBounded(rate: Double) {
        #expect(throws: ArgosConfigurationError.invalidSampleRate) {
            try ArgosClient(configuration: ArgosConfiguration(application: application, traceSampleRate: rate))
        }
    }

    @Test func nothingIsRecordedUnlessAskedForOrWithoutConsent() throws {
        let off = try Recorder { $0.captureTraces = false }
        let span = off.client.startTrace("checkout")
        #expect(!span.isSampled && span.traceparent.hasSuffix("-00"))
        #expect(span.end() == nil && off.queue.events.isEmpty)
        let recorder = try Recorder()
        let spanning = recorder.client.startTrace("checkout")
        recorder.client.setConsent(false)
        let without = recorder.client.startTrace("checkout")
        recorder.client.setConsent(true)
        #expect(!without.isSampled)
        #expect(spanning.end() == nil && without.end() == nil)
        #expect(recorder.queue.events.isEmpty)
        #expect(recorder.client.status().losses.isEmpty)
    }

    @Test func aRequestCanCarryTheTraceItBelongsTo() throws {
        let recorder = try Recorder()
        let span = recorder.client.startTrace("checkout")
        let url = try #require(URL(string: "https://shop.test/items/1"))
        #expect(recorder.client.startRequest(url: url, span: span).succeed(status: 200) != nil)
        #expect(recorder.client.captureRequest(url: url, duration: 0.01, status: 200, span: span) != nil)
        #expect(recorder.client.captureRequest(url: url, duration: 0.01, status: 200) != nil)
        let events = try recorder.events()
        #expect(events.map { $0["trace_id"]?.string } == [span.traceID, span.traceID, nil])
        #expect(events.map { $0["span_id"]?.string } == [span.spanID, span.spanID, nil])
    }

    @Test func unlistedNamesAreRedacted() throws {
        let recorder = try Recorder()
        _ = recorder.client.startTrace("not listed " + canary).end()
        let text = String(decoding: try #require(recorder.queue.events.first).body, as: UTF8.self)
        #expect(!text.contains(canary) && text.contains("[redacted]"))
    }
}
