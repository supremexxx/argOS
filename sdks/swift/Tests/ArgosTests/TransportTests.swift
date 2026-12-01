import Foundation
import Testing
import zlib
@testable import Argos

/// Reads one gzip member back.
func inflate(_ input: [UInt8]) -> [UInt8] {
    var stream = z_stream()
    guard inflateInit2_(&stream, 31, zlibVersion(), Int32(MemoryLayout<z_stream>.size)) == Z_OK else { return [] }
    defer { inflateEnd(&stream) }
    var output = [UInt8](repeating: 0, count: 6 * 1024 * 1024)
    let status = input.withUnsafeBufferPointer { source in
        output.withUnsafeMutableBufferPointer { target in
            stream.next_in = UnsafeMutablePointer(mutating: source.baseAddress)
            stream.avail_in = uInt(source.count)
            stream.next_out = target.baseAddress
            stream.avail_out = uInt(target.count)
            return zlib.inflate(&stream, Z_FINISH)
        }
    }
    return status == Z_STREAM_END ? Array(output.prefix(output.count - Int(stream.avail_out))) : []
}

private let key = "argos_ingest_abcDEF012-_"

private func destination(_ endpoint: String, key collectionKey: String = key, certificates: [Data] = []) throws -> Destination {
    try Destination(ArgosDestination(endpoint: try #require(URL(string: endpoint)), collectionKey: collectionKey, trustedCertificates: certificates))
}

@Suite struct TransportTests {
    @Test func compressionRoundTrips() throws {
        for input in [[UInt8](), Array("hello".utf8), (0..<200_000).map { UInt8($0 % 251) }] {
            let compressed = try #require(Gzip.compress(input))
            #expect(compressed.starts(with: [0x1F, 0x8B]))
            #expect(inflate(compressed) == input)
        }
    }

    @Test func thePathOfTheEndpointIsReplaced() throws {
        let built = try destination("https://Example.test:8444/ignored?token=x#y")
        #expect(built.url.absoluteString == "https://Example.test:8444/api/ingest/v1/envelopes")
        #expect(built.origin == "https://example.test:8444")
        #expect(try destination("https://example.test").origin == "https://example.test:443")
    }

    @Test(arguments: ["http://example.test", "https://user:secret@example.test", "https://", "example.test", "file:///tmp/x"])
    func onlyPlainHTTPSEndpointsAreAccepted(endpoint: String) {
        #expect(throws: ArgosConfigurationError.invalidEndpoint) { try destination(endpoint) }
    }

    @Test(arguments: ["", "argos_ingest_", "argos_abc", "argos_ingest_a b", "argos_ingest_a\r\nX: y", "argos_ingest_é"])
    func onlyCollectionKeysAreAccepted(value: String) {
        #expect(throws: ArgosConfigurationError.invalidCollectionKey) { try destination("https://example.test", key: value) }
    }

    @Test func certificatesMustBeDER() {
        #expect(throws: ArgosConfigurationError.invalidCertificate) {
            try destination("https://example.test", certificates: [Data("not a certificate".utf8)])
        }
    }

    /// `bytes(for:)` asks only the task form about a certificate. With the
    /// session form alone, a supplied authority is silently ignored.
    @Test func theCertificateAndRedirectDecisionsAreVisibleToTheSession() {
        let delegate = SessionGuard(anchors: [])
        #expect(delegate.responds(to: NSSelectorFromString("URLSession:task:didReceiveChallenge:completionHandler:")))
        #expect(delegate.responds(to: NSSelectorFromString("URLSession:task:willPerformHTTPRedirection:newRequest:completionHandler:")))
    }

    @Test func anUnreachableServerGivesNoAnswer() async throws {
        // Port 9 of the loopback interface has no listener.
        let transport = HTTPSTransport(destination: try destination("https://127.0.0.1:9"))
        #expect(await transport.send(Array("{}".utf8), compressed: false) == nil)
        transport.invalidate()
        #expect(await transport.send(Array("{}".utf8), compressed: false) == nil)
    }

    @Test func eachDestinationHasItsOwnQueue() throws {
        var application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")
        let first = try QueueDirectory.standard(origin: "https://a.test:443", application: application)
        application.release = "2.0"
        #expect(try QueueDirectory.standard(origin: "https://a.test:443", application: application) == first)
        #expect(try QueueDirectory.standard(origin: "https://b.test:443", application: application) != first)
        application.environment = "production"
        #expect(try QueueDirectory.standard(origin: "https://a.test:443", application: application) != first)
    }

    @Test func oneClientHoldsAQueueAtATime() throws {
        let configuration = ArgosConfiguration(
            application: ArgosApplication(id: "queue-claim.test", release: "1", build: "1", environment: UUID().uuidString),
            destination: ArgosDestination(endpoint: try #require(URL(string: "https://127.0.0.1:9")), collectionKey: key))
        let first = try ArgosClient(configuration: configuration)
        #expect(throws: ArgosConfigurationError.queueInUse) { try ArgosClient(configuration: configuration) }
        first.shutdown()
        try ArgosClient(configuration: configuration).shutdown()
    }
}
