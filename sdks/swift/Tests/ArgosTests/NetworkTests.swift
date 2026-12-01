import Foundation
import Network
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

@Suite struct RouteVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("routes.json").count >= 30)
    }

    @Test(arguments: Vectors.cases("routes.json"))
    func theMatchEqualsTheReference(vector: Vector) throws {
        let templates = try #require(vector["templates"]?.array).compactMap(\.string)
        let path = try #require(vector["path"]?.string)
        let expected = try #require(vector["route"]?.string)
        #expect(Routes.match(templates, path).isExactly(expected))
        #expect(Routes.match(templates.reversed(), path).isExactly(expected))
    }
}

private final class Clock: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_796_119_200)
    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
}

private struct Recorder {
    let client: ArgosClient
    let queue = MemoryEventQueue()
    let clock = Clock()

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }) throws {
        var configuration = ArgosConfiguration(application: application, consent: true, captureNetwork: true)
        configuration.catalog = ["payload.route": ["/items/{item}", "/missing"]]
        change(&configuration)
        let clock = clock
        client = try ArgosClient(configuration: configuration, queue: queue, now: { clock.now })
        client.start()
    }

    func events() throws -> [JSONObject] {
        try queue.events.map { try #require(JSONValue.parse($0.body)?.object) }
    }
}

private let address = URL(string: "https://user:\(canary)@shop.test/items/42?token=\(canary)#\(canary)")!

@Suite struct NetworkTests {
    @Test func aRequestIsRecordedUnderItsTemplateOnly() throws {
        let recorder = try Recorder()
        #expect(recorder.client.captureRequest(method: "post", url: address, duration: 0.0125, status: 201,
                                               requestBytes: 3, responseBytes: 0) != nil)
        let event = try #require(try recorder.events().first)
        #expect(event["event_type"] == .string("network.request"))
        #expect(event["payload"] == .object([
            "method": .string("POST"), "route": .string("/items/{item}"), "duration_ms": .number(12.5),
            "status_code": .number(201), "request_bytes": .number(3), "response_bytes": .number(0)
        ]))
        let text = String(decoding: try #require(recorder.queue.events.first).body, as: UTF8.self)
        #expect(!text.contains(canary) && !text.contains("shop.test"))
        #expect(recorder.queue.events.first?.importance == .measure)
    }

    @Test func aTimedRequestEndsOnce() throws {
        let recorder = try Recorder()
        let request = recorder.client.startRequest(url: URL(string: "https://shop.test/other/\(canary)")!)
        #expect(request.fail(URLError(.timedOut)) != nil)
        #expect(request.succeed(status: 200) == nil)
        #expect(request.fail(.other) == nil)
        let payload = try #require(try recorder.events().first?["payload"]?.object)
        #expect(payload["failure_category"] == .string("timeout"))
        #expect(payload["route"] == .string("/[redacted]"))
        #expect(payload["status_code"] == nil)
        #expect(recorder.queue.events.count == 1)
    }

    @Test func aRequestBelongsToTheConsentItBeganUnder() throws {
        let recorder = try Recorder()
        let spanning = recorder.client.startRequest(url: address)
        recorder.client.setConsent(false)
        let without = recorder.client.startRequest(url: address)
        recorder.client.setConsent(true)
        #expect(spanning.succeed(status: 200) == nil)
        #expect(without.succeed(status: 200) == nil)
        #expect(recorder.client.startRequest(url: address).succeed(status: 200) != nil)
        #expect(recorder.queue.events.count == 1)
    }

    @Test(arguments: [
        (URLError.Code.timedOut, ArgosNetworkFailure.timeout), (.cannotFindHost, .dns), (.dnsLookupFailed, .dns),
        (.cannotConnectToHost, .connection), (.notConnectedToInternet, .connection), (.networkConnectionLost, .connection),
        (.secureConnectionFailed, .tls), (.serverCertificateUntrusted, .tls), (.cancelled, .cancelled), (.badURL, .other)
    ])
    func failuresAreNamedFromTheErrorCode(code: URLError.Code, failure: ArgosNetworkFailure) {
        #expect(ArgosNetworkFailure(URLError(code)) == failure)
    }

    @Test func otherErrorsAreNotGuessed() {
        #expect(ArgosNetworkFailure(CancellationError()) == .cancelled)
        #expect(ArgosNetworkFailure(NSError(domain: canary, code: NSURLErrorTimedOut)) == .other)
    }

    @Test func nothingIsRecordedUnlessAsked() throws {
        let recorder = try Recorder { $0.captureNetwork = false }
        #expect(recorder.client.captureRequest(url: address, duration: 1, status: 200) == nil)
        #expect(recorder.client.startRequest(url: address).succeed(status: 200) == nil)
        #expect(recorder.queue.events.isEmpty)
        #expect(recorder.client.status().losses.isEmpty)
    }

    @Test func requestsToTheServerOfTheClientAndOtherSchemesAreIgnored() throws {
        let recorder = try Recorder {
            $0.destination = ArgosDestination(endpoint: URL(string: "https://argos.test:8443")!,
                                              collectionKey: "argos_ingest_abcDEF012")
        }
        func capture(_ text: String) -> UUID? {
            recorder.client.captureRequest(url: URL(string: text)!, duration: 1, status: 200)
        }
        #expect(capture("https://ARGOS.test:8443/api/ingest/v1/envelopes?x=1") == nil)
        #expect(capture("file:///items/1") == nil)
        #expect(capture("mailto:someone@example.test") == nil)
        #expect(capture("https://argos.test:8443/items/1") != nil)
        #expect(capture("https://argos.test/api/ingest/v1/envelopes") != nil)
    }

    @Test func incompleteRequestsAreRefused() throws {
        let recorder = try Recorder()
        #expect(recorder.client.captureRequest(url: address, duration: 1) == nil)
        #expect(recorder.client.captureRequest(url: address, duration: 1, status: 42) == nil)
        #expect(recorder.client.captureRequest(url: address, duration: -1, status: 200) == nil)
        #expect(recorder.client.captureRequest(url: address, duration: .infinity, status: 200) == nil)
        #expect(recorder.queue.events.isEmpty)
    }

    @Test func requestsOverTheLimitOfAMinuteAreCountedAsLost() throws {
        let recorder = try Recorder { $0.networkEventsPerMinute = 2 }
        func capture() -> UUID? { recorder.client.captureRequest(url: address, duration: 1, status: 200) }
        #expect(capture() != nil)
        #expect(capture() != nil)
        #expect(capture() == nil)
        #expect(capture() == nil)
        #expect(recorder.client.status().losses == ["rate_limited": 2])
        // Counted in the queue when the next minute begins.
        recorder.clock.advance(60)
        #expect(capture() != nil)
        #expect(recorder.queue.losses == ["rate_limited": 2])
        #expect(recorder.client.status().losses == ["rate_limited": 2])
        // Other events are not limited.
        #expect(recorder.client.captureLog(.info, "x") != nil)
    }

    @Test func lossesAreSavedAtShutdownAndForgottenWithConsent() throws {
        let saved = try Recorder { $0.networkEventsPerMinute = 1 }
        for _ in 0..<3 { saved.client.captureRequest(url: address, duration: 1, status: 200) }
        saved.client.shutdown()
        #expect(saved.queue.losses == ["rate_limited": 2])
        let forgotten = try Recorder { $0.networkEventsPerMinute = 1 }
        for _ in 0..<3 { forgotten.client.captureRequest(url: address, duration: 1, status: 200) }
        forgotten.client.setConsent(false)
        #expect(forgotten.client.status().losses.isEmpty)
        #expect(forgotten.client.captureRequest(url: address, duration: 1, status: 200) == nil)
    }

    @Test(arguments: [0, 6_001])
    func theLimitIsBounded(limit: Int) {
        #expect(throws: ArgosConfigurationError.invalidNetworkLimit) {
            try ArgosClient(configuration: ArgosConfiguration(application: application, networkEventsPerMinute: limit))
        }
    }
}

/// A server on the loopback interface that answers one status to everything.
private final class Server: @unchecked Sendable {
    private let listener: NWListener

    init(status: String) async throws {
        listener = try NWListener(using: .tcp, on: .any)
        listener.newConnectionHandler = { connection in
            connection.start(queue: .global())
            connection.receive(minimumIncompleteLength: 1, maximumLength: 65_536) { _, _, _, _ in
                let answer = "HTTP/1.1 \(status)\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello"
                connection.send(content: Data(answer.utf8), completion: .contentProcessed { _ in connection.cancel() })
            }
        }
        await withCheckedContinuation { (ready: CheckedContinuation<Void, Never>) in
            listener.stateUpdateHandler = { [listener] state in
                guard case .ready = state else { return }
                listener.stateUpdateHandler = nil
                ready.resume()
            }
            listener.start(queue: .global())
        }
    }

    deinit { listener.cancel() }

    var port: UInt16 { listener.port?.rawValue ?? 0 }
}

/// Real requests of `URLSession`, recorded from the metrics of the system.
@Suite struct NetworkDelegateTests {
    private func recorded(_ recorder: Recorder, _ count: Int) async throws -> [JSONObject] {
        for _ in 0..<500 where recorder.client.status().pending < count { try await Task.sleep(nanoseconds: 10_000_000) }
        return try recorder.events().compactMap { $0["payload"]?.object }
    }

    @Test func answersAndFailuresOfRealRequestsAreRecorded() async throws {
        let recorder = try Recorder()
        let found = try await Server(status: "200 OK")
        let missing = try await Server(status: "404 Not Found")
        let delegate = ArgosNetworkDelegate(client: recorder.client)
        let session = URLSession(configuration: .ephemeral)
        defer { session.invalidateAndCancel() }
        _ = try await session.data(from: URL(string: "http://127.0.0.1:\(found.port)/items/7?token=\(canary)")!, delegate: delegate)
        _ = try await recorded(recorder, 1)
        _ = try await session.data(from: URL(string: "http://127.0.0.1:\(missing.port)/missing")!, delegate: delegate)
        _ = try await recorded(recorder, 2)
        // Nothing listens on this port.
        _ = try? await session.data(from: URL(string: "http://127.0.0.1:9/items/\(canary)")!, delegate: delegate)
        let payloads = try await recorded(recorder, 3)
        #expect(payloads.map { $0["route"]?.string } == ["/items/{item}", "/missing", "/items/{item}"])
        #expect(payloads.map { $0["status_code"]?.number } == [200, 404, nil])
        #expect(payloads.map { $0["failure_category"]?.string } == [nil, nil, "connection"])
        #expect(payloads.first?["response_bytes"] == .number(5))
        #expect(payloads.allSatisfy { ($0["duration_ms"]?.number ?? -1) > 0 })
        #expect(recorder.queue.events.allSatisfy { !String(decoding: $0.body, as: UTF8.self).contains(canary) })
    }

    /// Keeps what the system collected, to hand it over later.
    private final class Keeper: NSObject, URLSessionTaskDelegate, @unchecked Sendable {
        private let lock = NSLock()
        private var kept: (URLSessionTaskMetrics, URLSessionTask)?
        var collected: (URLSessionTaskMetrics, URLSessionTask)? { lock.withLock { kept } }
        func urlSession(_ session: URLSession, task: URLSessionTask, didFinishCollecting metrics: URLSessionTaskMetrics) {
            lock.withLock { kept = (metrics, task) }
        }
    }

    @Test func aTaskThatBeganBeforeCollectionIsIgnored() async throws {
        let recorder = try Recorder()
        recorder.client.setConsent(false)
        let server = try await Server(status: "200 OK")
        let keeper = Keeper()
        _ = try await URLSession.shared.data(from: URL(string: "http://127.0.0.1:\(server.port)/missing")!, delegate: keeper)
        for _ in 0..<500 where keeper.collected == nil { try await Task.sleep(nanoseconds: 10_000_000) }
        let (metrics, task) = try #require(keeper.collected)
        recorder.client.setConsent(true)
        #expect(recorder.client.capture(metrics, of: task) == nil)
        #expect(recorder.queue.events.isEmpty)
    }

    @Test func aDelegateOfTheSessionOrOfTheTaskWorksToo() async throws {
        let recorder = try Recorder()
        let server = try await Server(status: "204 No Content")
        let url = URL(string: "http://127.0.0.1:\(server.port)/missing")!
        let session = URLSession(configuration: .ephemeral, delegate: ArgosNetworkDelegate(client: recorder.client), delegateQueue: nil)
        defer { session.invalidateAndCancel() }
        _ = try await session.data(from: url)
        _ = try await recorded(recorder, 1)
        await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in
            let task = URLSession.shared.dataTask(with: url) { _, _, _ in done.resume() }
            task.delegate = ArgosNetworkDelegate(client: recorder.client)
            task.resume()
        }
        #expect(try await recorded(recorder, 2).count == 2)
    }
}
