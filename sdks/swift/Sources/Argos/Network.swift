import Foundation

/// Why a request got no usable answer.
public enum ArgosNetworkFailure: String, Sendable, CaseIterable {
    case timeout, dns, connection, tls, cancelled, other

    /// The category of an error of `URLSession`. Its message is not read.
    public init(_ error: any Error) {
        if error is CancellationError {
            self = .cancelled
            return
        }
        let error = error as NSError
        guard error.domain == NSURLErrorDomain else {
            self = .other
            return
        }
        switch URLError.Code(rawValue: error.code) {
        case .timedOut: self = .timeout
        case .cannotFindHost, .dnsLookupFailed: self = .dns
        case .cannotConnectToHost, .networkConnectionLost, .notConnectedToInternet: self = .connection
        case .secureConnectionFailed, .serverCertificateHasBadDate, .serverCertificateUntrusted, .serverCertificateHasUnknownRoot,
             .serverCertificateNotYetValid, .clientCertificateRejected, .clientCertificateRequired: self = .tls
        case .cancelled: self = .cancelled
        default: self = .other
        }
    }
}

/// One request being timed, from `ArgosClient.startRequest`. Only its first end
/// is recorded.
public final class ArgosRequest: @unchecked Sendable {
    private weak var client: ArgosClient?
    private let method: String
    /// Nil when the request is not to be recorded. The address is not kept.
    private let route: String?
    /// The consent under which the request began.
    private let epoch: Int
    /// The trace the request belongs to.
    private let span: ArgosSpan?
    private let started = DispatchTime.now()
    private let lock = NSLock()
    private var ended = false

    init(client: ArgosClient, method: String, route: String?, epoch: Int, span: ArgosSpan?) {
        self.span = span
        self.client = client
        self.method = method
        self.route = route
        self.epoch = epoch
    }

    /// An answer arrived, whatever its status.
    @discardableResult
    public func succeed(status: Int, requestBytes: Int64? = nil, responseBytes: Int64? = nil) -> UUID? {
        end(status: status, failure: nil, requestBytes: requestBytes, responseBytes: responseBytes)
    }

    @discardableResult
    public func fail(_ failure: ArgosNetworkFailure, status: Int? = nil, requestBytes: Int64? = nil,
                     responseBytes: Int64? = nil) -> UUID? {
        end(status: status, failure: failure, requestBytes: requestBytes, responseBytes: responseBytes)
    }

    @discardableResult
    public func fail(_ error: any Error) -> UUID? { fail(ArgosNetworkFailure(error)) }

    private func end(status: Int?, failure: ArgosNetworkFailure?, requestBytes: Int64?, responseBytes: Int64?) -> UUID? {
        let first = lock.withLock {
            defer { ended = true }
            return !ended
        }
        guard first, let route else { return nil }
        let elapsed = DispatchTime.now().uptimeNanoseconds - started.uptimeNanoseconds
        let call = NetworkCall(method: method, route: route, milliseconds: Double(elapsed) / 1_000_000, status: status,
                               failure: failure, requestBytes: requestBytes, responseBytes: responseBytes,
                               traceID: span?.keptTraceID, spanID: span?.keptSpanID)
        return client?.record(call, under: epoch)
    }
}

/// A finished request, with its route already named.
struct NetworkCall: Sendable {
    let method: String
    let route: String
    let milliseconds: Double
    let status: Int?
    let failure: ArgosNetworkFailure?
    let requestBytes: Int64?
    let responseBytes: Int64?
    var traceID: String? = nil
    var spanID: String? = nil

    /// The event type and payload, or nil when neither an answer nor a failure
    /// is described.
    var event: (type: String, payload: JSONObject)? {
        let status = status.flatMap { (100...599).contains($0) ? $0 : nil }
        guard status != nil || failure != nil, milliseconds.isFinite, milliseconds >= 0 else { return nil }
        var payload: JSONObject = [
            "method": .string(method), "route": .string(route), "duration_ms": .number((milliseconds * 1000).rounded() / 1000)
        ]
        if let status { payload.append("status_code", .number(Double(status))) }
        if let failure { payload.append("failure_category", .string(failure.rawValue)) }
        if let requestBytes, requestBytes >= 0 { payload.append("request_bytes", .number(Double(requestBytes))) }
        if let responseBytes, responseBytes >= 0 { payload.append("response_bytes", .number(Double(responseBytes))) }
        return (failure == nil ? "network.request" : "network.failure", payload)
    }
}

/// Records the requests of a `URLSession` from the metrics the system collects.
/// Give it to a session or a task, or call `ArgosClient.capture(_:of:)` from a
/// delegate of your own. It changes nothing in how requests are made.
public final class ArgosNetworkDelegate: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
    private weak var client: ArgosClient?

    public init(client: ArgosClient) {
        self.client = client
    }

    public func urlSession(_ session: URLSession, task: URLSessionTask, didFinishCollecting metrics: URLSessionTaskMetrics) {
        client?.capture(metrics, of: task)
    }
}
