import Foundation
import Security

/// Sends one envelope. `nil` stands for a network failure, a refused
/// certificate, a timeout or a cancelled request.
protocol Transport: Sendable {
    func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response?
    /// Reads a route of the destination with the collection key.
    func get(_ path: String) async -> Delivery.Response?
    /// Cancels what is in flight. Nothing can be sent afterwards.
    func invalidate()
}

extension Transport {
    func get(_ path: String) async -> Delivery.Response? { nil }
}

/// A validated destination.
struct Destination: Sendable {
    static let path = "/api/ingest/v1/envelopes"
    static let keyPrefix = "argos_ingest_"

    let url: URL
    let origin: String
    /// An address on this destination's server.
    func url(path: String) -> URL {
        var parts = URLComponents(url: url, resolvingAgainstBaseURL: true)!
        parts.path = path
        return parts.url!
    }
    let key: String
    let anchors: [Data]

    init(_ destination: ArgosDestination) throws {
        guard var parts = URLComponents(url: destination.endpoint, resolvingAgainstBaseURL: true),
              parts.scheme?.lowercased() == "https", let host = parts.host, !host.isEmpty,
              parts.user == nil, parts.password == nil else { throw ArgosConfigurationError.invalidEndpoint }
        parts.path = Self.path
        parts.query = nil
        parts.fragment = nil
        guard let url = parts.url else { throw ArgosConfigurationError.invalidEndpoint }
        // The key goes into a header, so only its own alphabet is accepted.
        let secret = destination.collectionKey.dropFirst(Self.keyPrefix.count)
        guard destination.collectionKey.hasPrefix(Self.keyPrefix), !secret.isEmpty,
              secret.allSatisfy({ $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-" || $0 == "_") })
        else { throw ArgosConfigurationError.invalidCollectionKey }
        guard destination.trustedCertificates.allSatisfy({ SecCertificateCreateWithData(nil, $0 as CFData) != nil })
        else { throw ArgosConfigurationError.invalidCertificate }
        self.url = url
        origin = "https://\(host.lowercased()):\(parts.port ?? 443)"
        key = destination.collectionKey
        anchors = destination.trustedCertificates
    }
}

/// HTTPS delivery without redirects, cookies or cache, reading at most 64 KiB
/// of each answer.
final class HTTPSTransport: Transport, @unchecked Sendable {
    private let destination: Destination
    private let session: URLSession
    private let lock = NSLock()
    /// Guarded by `lock`.
    private var closed = false

    init(destination: Destination) {
        self.destination = destination
        let configuration = URLSessionConfiguration.ephemeral
        let seconds = Double(Delivery.timeoutMilliseconds) / 1000
        configuration.timeoutIntervalForRequest = seconds
        configuration.timeoutIntervalForResource = seconds
        configuration.waitsForConnectivity = false
        configuration.httpCookieStorage = nil
        configuration.httpShouldSetCookies = false
        configuration.urlCredentialStorage = nil
        configuration.urlCache = nil
        session = URLSession(configuration: configuration, delegate: SessionGuard(anchors: destination.anchors), delegateQueue: nil)
    }

    /// The session is invalidated only here, once no call can still use it.
    deinit { session.invalidateAndCancel() }

    func invalidate() {
        lock.withLock { closed = true }
        session.getAllTasks { tasks in tasks.forEach { $0.cancel() } }
    }

    func send(_ body: [UInt8], compressed: Bool) async -> Delivery.Response? {
        guard !lock.withLock({ closed }) else { return nil }
        var request = URLRequest(url: destination.url, cachePolicy: .reloadIgnoringLocalCacheData)
        request.httpMethod = "POST"
        request.setValue("Bearer " + destination.key, forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        if compressed { request.setValue("gzip", forHTTPHeaderField: "Content-Encoding") }
        request.httpBody = Data(body)
        return await exchange(request)
    }

    func get(_ path: String) async -> Delivery.Response? {
        guard !lock.withLock({ closed }) else { return nil }
        var request = URLRequest(url: destination.url(path: path), cachePolicy: .reloadIgnoringLocalCacheData)
        request.httpMethod = "GET"
        request.setValue("Bearer " + destination.key, forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        return await exchange(request)
    }

    private func exchange(_ request: URLRequest) async -> Delivery.Response? {
        do {
            let (stream, answer) = try await session.bytes(for: request)
            guard let answer = answer as? HTTPURLResponse else { return nil }
            var response = Delivery.Response(status: answer.statusCode, retryAfter: answer.value(forHTTPHeaderField: "Retry-After"))
            for try await byte in stream {
                // An oversized answer keeps its status and loses its body, so
                // that it acknowledges nothing.
                if response.body.count == Delivery.acknowledgmentBytes {
                    stream.task.cancel()
                    response.body = []
                    break
                }
                response.body.append(byte)
            }
            return response
        } catch {
            return nil
        }
    }
}

/// Decides which certificates and redirects the session accepts.
final class SessionGuard: NSObject, URLSessionTaskDelegate, Sendable {
    private let anchors: [Data]

    init(anchors: [Data]) { self.anchors = anchors }

    /// The task form is the one the asynchronous calls of `URLSession` use: the
    /// session form is never asked about a certificate by `bytes(for:)`.
    func urlSession(_ session: URLSession, task: URLSessionTask, didReceive challenge: URLAuthenticationChallenge,
                    completionHandler: @escaping @Sendable (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        let space = challenge.protectionSpace
        guard !anchors.isEmpty, space.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = space.serverTrust else { return completionHandler(.performDefaultHandling, nil) }
        // Only the supplied authorities count, and the host name is still checked.
        let certificates = anchors.compactMap { SecCertificateCreateWithData(nil, $0 as CFData) }
        guard SecTrustSetAnchorCertificates(trust, certificates as CFArray) == errSecSuccess,
              SecTrustSetAnchorCertificatesOnly(trust, true) == errSecSuccess,
              SecTrustEvaluateWithError(trust, nil) else { return completionHandler(.cancelAuthenticationChallenge, nil) }
        completionHandler(.useCredential, URLCredential(trust: trust))
    }

    /// The collection key stays with its endpoint.
    func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest, completionHandler: @escaping @Sendable (URLRequest?) -> Void) {
        completionHandler(nil)
    }
}
