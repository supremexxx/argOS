import Foundation

/// How a span ended.
public enum ArgosSpanStatus: String, Sendable, CaseIterable {
    case unset, ok, error
}

enum Tracing {
    /// A trace is kept when the last twelve hexadecimal digits of its identifier,
    /// read as a number, are below `rate` times 2^48: the same identifier gives
    /// the same answer everywhere.
    static func isSampled(_ traceID: String, rate: Double) -> Bool {
        guard rate > 0 else { return false }
        guard rate < 1 else { return true }
        guard let digits = UInt64(traceID.suffix(12), radix: 16) else { return false }
        return Double(digits) < rate * 281_474_976_710_656
    }

    static func traceparent(traceID: String, spanID: String, sampled: Bool) -> String {
        "00-\(traceID)-\(spanID)-\(sampled ? "01" : "00")"
    }
}

/// A span, from `ArgosClient.startTrace` or `startSpan`. The application passes
/// it where it wants a trace to continue, and adds `traceparent` to its requests.
/// Only its first end is recorded.
public final class ArgosSpan: @unchecked Sendable {
    public let traceID: String
    public let spanID: String
    /// Whether the trace is kept. A child follows its parent.
    public let isSampled: Bool
    private weak var client: ArgosClient?
    private let name: String
    private let parentID: String?
    /// The consent under which the span began, and whether it is recorded.
    private let epoch: Int
    private let recording: Bool
    private let started = DispatchTime.now()
    private let lock = NSLock()
    private var ended = false

    init(client: ArgosClient, name: String, traceID: String, spanID: String, parentID: String?, sampled: Bool, epoch: Int,
         recording: Bool) {
        self.client = client
        self.name = name
        self.traceID = traceID
        self.spanID = spanID
        self.parentID = parentID
        isSampled = sampled
        self.epoch = epoch
        self.recording = recording
    }

    /// The identifiers a request carries: only those of a trace that is kept.
    var keptTraceID: String? { isSampled ? traceID : nil }
    var keptSpanID: String? { isSampled ? spanID : nil }

    /// The `traceparent` header value for requests made within this span.
    public var traceparent: String { Tracing.traceparent(traceID: traceID, spanID: spanID, sampled: isSampled) }

    /// A span within this one.
    public func startSpan(_ name: String) -> ArgosSpan? { client?.startSpan(name, parent: self) }

    /// Ends the span and returns its event ID, or `nil` when nothing was queued.
    @discardableResult
    public func end(status: ArgosSpanStatus = .unset) -> UUID? {
        let first = lock.withLock {
            defer { ended = true }
            return !ended
        }
        guard first, let client else { return nil }
        let elapsed = DispatchTime.now().uptimeNanoseconds - started.uptimeNanoseconds
        return client.record(SpanCall(name: name, traceID: traceID, spanID: spanID, parentID: parentID, sampled: isSampled,
                                      recording: recording, milliseconds: Double(elapsed) / 1_000_000, status: status), under: epoch)
    }
}

/// A finished span.
struct SpanCall: Sendable {
    let name: String
    let traceID: String
    let spanID: String
    let parentID: String?
    let sampled: Bool
    let recording: Bool
    let milliseconds: Double
    let status: ArgosSpanStatus

    var payload: JSONObject {
        var payload: JSONObject = [
            "name": .string(name), "duration_ms": .number((milliseconds * 1000).rounded() / 1000), "status": .string(status.rawValue)
        ]
        if let parentID { payload.append("parent_span_id", .string(parentID)) }
        return payload
    }
}

/// A flow, from `ArgosClient.startFlow`. Close it with `complete` or `abandon`;
/// a flow left open is reported as abandoned, as inferred, once its session ends
/// or the application next starts.
public final class ArgosFlow: @unchecked Sendable {
    private weak var client: ArgosClient?
    private let id: String
    private let epoch: Int

    init(client: ArgosClient, id: String, epoch: Int) {
        self.client = client
        self.id = id
        self.epoch = epoch
    }

    public var instanceID: String { id }

    /// Reaches a step. A step can be repeated, to go back.
    @discardableResult
    public func step(_ name: String) -> UUID? { client?.advance(.step(id: id, name: name), epoch: epoch) }

    @discardableResult
    public func complete() -> UUID? { client?.advance(.complete(id: id), epoch: epoch) }

    @discardableResult
    public func abandon() -> UUID? { client?.advance(.abandon(id: id), epoch: epoch) }
}
