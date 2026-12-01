import Foundation
import Testing
@testable import Argos
#if os(iOS)
import MetricKit
#endif

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")
private let binary = "11111111-2222-3333-4444-555555555555"
private let start = Date(timeIntervalSince1970: 1_796_119_200)

private final class Source: DiagnosticSource, @unchecked Sendable {
    private let lock = NSLock()
    private var receive: (@Sendable ([SystemDiagnostic]) -> Void)?
    private var counts = (started: 0, stopped: 0)

    var started: Int { lock.withLock { counts.started } }
    var stopped: Int { lock.withLock { counts.stopped } }

    func start(_ receive: @escaping @Sendable ([SystemDiagnostic]) -> Void) {
        lock.withLock {
            self.receive = receive
            counts.started += 1
        }
    }

    func stop() { lock.withLock { counts.stopped += 1 } }

    func deliver(_ found: [SystemDiagnostic]) { lock.withLock { receive }?(found) }
}

private final class Device: @unchecked Sendable {
    private let lock = NSLock()
    private var time = start
    let queue = MemoryEventQueue()
    let source = Source()

    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }

    func client(consent: Bool = true, _ change: (inout ArgosConfiguration) -> Void = { _ in }) throws -> ArgosClient {
        var configuration = ArgosConfiguration(application: application, consent: consent, captureSystemDiagnostics: true)
        change(&configuration)
        let client = try ArgosClient(configuration: configuration, queue: queue, now: { self.now }, diagnostics: source)
        client.start()
        return client
    }

    /// A crash of a period that begins now and lasts a minute.
    func crash(_ distinction: String = "1") -> SystemDiagnostic {
        let report = MetricReports.crash([
            .init(binaryName: "Shop", binaryID: binary, offset: 0x1f), .init(binaryName: canary, binaryID: canary, offset: 4)
        ])
        return MetricReports.diagnostic(report, begin: now, end: now + 60, distinction: [distinction])
    }

    func events(_ type: String) throws -> [JSONObject] {
        try queue.due(at: .max, limit: 1_000)
            .map { try #require(JSONValue.parse($0.body)?.object) }
            .filter { $0["event_type"]?.string == type }
    }
}

private func frames(_ event: JSONObject) -> [JSONValue] {
    event["payload"]?.object?["threads"]?.array?.first?.object?["frames"]?.array ?? []
}

@Suite struct SystemDiagnosticTests {
    @Test func nothingFromBeforeConsentIsReportedAndNothingTwice() throws {
        let device = Device()
        let earlier = device.crash("earlier")
        device.advance(10)
        let first = try device.client()
        device.advance(10)
        let later = device.crash("later")
        device.source.deliver([earlier, later])
        device.source.deliver([later])
        first.shutdown()
        // The source holds its client weakly.
        let second = try device.client()
        defer { second.shutdown() }
        device.source.deliver([later])
        #expect(try device.events("crash.native").count == 1)
        // Equal reports of one period are told apart.
        device.source.deliver([device.crash("a"), device.crash("b")])
        #expect(try device.events("crash.native").count == 3)
    }

    @Test func aReportKeepsOnlyListedNamesAndWellFormedBuildIdentifiers() throws {
        let device = Device()
        let client = try device.client {
            $0.catalog = [
                "payload.modules[].name": ["Shop"], "payload.threads[].frames[].module": ["Shop"], "breadcrumbs[].name": ["open"]
            ]
        }
        defer { client.shutdown() }
        client.addBreadcrumb("open")
        device.advance(5)
        let crash = device.crash()
        device.source.deliver([crash])
        let event = try #require(try device.events("crash.native").first)
        #expect(event["severity"] == .string("fatal"))
        #expect(event["timestamp"] == .string(ArgosClient.timestamp(crash.end)))
        // It describes an earlier moment: nothing of this session joins it.
        #expect(event["session_id"] == nil)
        #expect(event["breadcrumbs"] == nil)
        let payload = try #require(event["payload"]?.object)
        #expect(payload["category"] == .string("native"))
        #expect(payload["source"] == .string("metrickit"))
        #expect(payload["confidence"] == .string("high"))
        #expect(payload["modules"] == .array([
            .object(["name": .string("Shop"), "build_id": .string(binary)]),
            .object(["name": .string("[redacted]"), "build_id": .string("[redacted]")])
        ]))
        #expect(payload["threads"]?.array?.first?.object?["id"] == .string("faulting"))
        #expect(frames(event).first == .object(["module": .string("Shop"), "address": .string("0x1f")]))
        let queued = device.queue.due(at: .max, limit: 100).map { String(decoding: $0.body, as: UTF8.self) }
        #expect(queued.allSatisfy { !$0.contains(canary) })
    }

    @Test func withdrawalForgetsWhatCameBefore() throws {
        let device = Device()
        let client = try device.client()
        defer { client.shutdown() }
        let crash = device.crash()
        client.setConsent(false)
        device.source.deliver([crash])
        device.advance(10)
        client.setConsent(true)
        device.source.deliver([crash])
        #expect(try device.events("crash.native").isEmpty)
        device.advance(10)
        device.source.deliver([device.crash()])
        #expect(try device.events("crash.native").count == 1)
    }

    @Test func theSystemIsAskedOnceConsentIsGiven() throws {
        let device = Device()
        let first = try device.client()
        first.shutdown()
        device.advance(10)
        let crash = device.crash()
        // A later run learns the stored choice only after it started.
        let client = try device.client(consent: false)
        defer { client.shutdown() }
        #expect(device.source.started == 1)
        client.setConsent(true)
        #expect(device.source.started == 2)
        device.source.deliver([crash])
        #expect(try device.events("crash.native").count == 1)
        client.setConsent(false)
        #expect(device.source.stopped == 2)
        client.setConsent(true)
        #expect(device.source.started == 3)
    }

    @Test func nothingIsReportedWithoutConsent() throws {
        let device = Device()
        let client = try device.client(consent: false)
        defer { client.shutdown() }
        device.advance(10)
        device.source.deliver([device.crash()])
        #expect(device.queue.pending == 0)
        #expect(device.queue.note("consent_since") == nil)
    }

    @Test func theRememberedReportsAreBounded() throws {
        let device = Device()
        let client = try device.client()
        defer { client.shutdown() }
        device.source.deliver((0..<(ArgosClient.reportedLimit + 5)).map { device.crash("\($0)") })
        #expect(device.queue.note("diagnostics_seen")?.split(separator: " ").count == ArgosClient.reportedLimit)
    }

    @Test func theSystemIsFollowedOnlyWhenWantedAndUntilShutdown() throws {
        let device = Device()
        _ = try device.client { $0.captureSystemDiagnostics = false }
        #expect(device.source.started == 0)
        let client = try device.client()
        client.start()
        #expect(device.source.started == 1)
        client.shutdown()
        #expect(device.source.stopped == 1)
        device.advance(10)
        device.source.deliver([device.crash()])
        #expect(try device.events("crash.native").isEmpty)
    }
}

@Suite struct MetricReportTests {
    private struct Node {
        let name: String
        var samples = 0
        var children: [Node] = []
    }

    private func path(_ roots: [Node]) -> [String] {
        MetricReports.path(roots, samples: \.samples, children: \.children).map(\.name)
    }

    @Test func theMostFrequentPathIsFollowed() {
        let tree = [
            Node(name: "rare", samples: 1),
            Node(name: "inner", samples: 5, children: [
                Node(name: "first", samples: 2, children: [Node(name: "outer")]), Node(name: "second", samples: 2)
            ])
        ]
        #expect(path(tree) == ["inner", "first", "outer"])
        #expect(path([]).isEmpty)
    }

    private func tree(depth: Int, attributed: Bool = true) -> Data {
        var frame = ""
        for level in (0..<depth).reversed() {
            frame = #"{"binaryUUID":"\#(binary)","binaryName":"Shop","offsetIntoBinaryTextSegment":\#(level),"address":7,"sampleCount":1,"subFrames":[\#(frame)]}"#
        }
        let other = #"{"threadAttributed":false,"callStackRootFrames":[{"binaryName":"Other","offsetIntoBinaryTextSegment":1}]}"#
        return Data(#"{"callStackPerThread":true,"callStacks":[\#(other),{"threadAttributed":\#(attributed),"callStackRootFrames":[\#(frame)]}]}"#.utf8)
    }

    @Test func theAttributedThreadOfAnEarlierTreeIsRead() {
        let frames = MetricReports.frames(ofTree: tree(depth: 3))
        #expect(frames == (0..<3).map { .init(binaryName: "Shop", binaryID: binary, offset: UInt64($0)) })
        #expect(MetricReports.frames(ofTree: tree(depth: 3, attributed: false)).map(\.binaryName) == ["Other"])
    }

    @Test func deepAndUnreadableTreesAreSurvived() {
        // Deeper than a report holds, read away from the caller's stack.
        #expect(MetricReports.frames(ofTree: tree(depth: 1_000)).count == ErrorReport.frameLimit)
        #expect(MetricReports.frames(ofTree: tree(depth: 5_000)).isEmpty)
        #expect(MetricReports.frames(ofTree: Data(canary.utf8)).isEmpty)
        #expect(MetricReports.frames(ofTree: Data(#"{"callStacks":[]}"#.utf8)).isEmpty)
    }

    @Test func aReportWithoutFramesKeepsItsKind() {
        let report = MetricReports.hang([])
        #expect(report.type == "crash.hang")
        #expect(report.threads.isEmpty)
        #expect(report.modules.isEmpty)
    }
}

#if os(iOS)
/// Reports of the interface of iOS 27, rebuilt by decoding them.
@Suite struct ReportedDiagnosticTests {
    @available(iOS 27.0, *)
    private func report(_ content: String) throws -> DiagnosticReport {
        let tree = """
        {"callStackPerThread":true,"binaryInfo":[{"uuid":"\(binary)","name":"Shop"}],"callStackThreads":[
          {"threadAttributed":false,"rootFrames":[{"offsetIntoBinaryTextSegment":99,"subFrames":[]}]},
          {"threadAttributed":true,"rootFrames":[{"binaryUUID":"\(binary)","offsetIntoBinaryTextSegment":16,"sampleCount":3,
            "subFrames":[{"binaryUUID":"\(binary)","offsetIntoBinaryTextSegment":32,"sampleCount":3,"subFrames":[]}]}]}]}
        """
        let environment = """
        {"regionFormat":"\(canary)","osVersion":{"platform":"iPhone OS","number":"27.0","buildNumber":"1"},"deviceType":"x",
         "platformArchitecture":"arm64","lowPowerModeEnabled":false,"isTestFlightApp":false,"applicationVersion":"1",
         "applicationBuildVersion":"1","bundleIdentifier":"\(canary)","signpostData":[],"states":[],"pid":4}
        """
        let text = #"{"timeRange":{"begin":0,"end":60},"environment":\#(environment),\#(content.replacingOccurrences(of: "TREE", with: tree))}"#
        return try JSONDecoder().decode(DiagnosticReport.self, from: Data(text.utf8))
    }

    @Test func aCrashKeepsPositionsAndNoReason() throws {
        guard #available(iOS 27.0, *) else { return }
        let crash = try report(#""crashDiagnostic":{"signal":11,"terminationReason":"\#(canary)","virtualMemoryRegionInfo":"\#(canary)","callStackTree":TREE}"#)
        let diagnostic = try #require(ReportedDiagnosticSource.diagnostic(crash))
        #expect(diagnostic.report.type == "crash.native")
        #expect(diagnostic.begin == crash.timeRange.start)
        #expect(diagnostic.end == crash.timeRange.end)
        #expect(diagnostic.report.threads.first?.frames == [16, 32].map {
            .object(["module": .string("Shop"), "address": .string("0x" + String($0, radix: 16))])
        })
        #expect(diagnostic.report.modules == [.init(name: "Shop", buildID: binary)])
        #expect(!String(decoding: JSONValue.object(diagnostic.report.payload).encoded(), as: UTF8.self).contains(canary))
        #expect(ReportedDiagnosticSource.diagnostic(crash)?.fingerprint == diagnostic.fingerprint)
    }

    @Test func aHangIsConfirmedByTheSystem() throws {
        guard #available(iOS 27.0, *) else { return }
        let hang = try report(#""hangDiagnostic":{"hangDuration":{"value":3,"unit":"s"},"callStackTree":TREE}"#)
        let diagnostic = try #require(ReportedDiagnosticSource.diagnostic(hang))
        #expect(diagnostic.report.type == "crash.hang")
        #expect(diagnostic.report.confidence == "high")
        #expect(diagnostic.report.threads.first?.id == "main")
    }
}
#endif

/// A watched thread that answers only when told to.
private final class Silent: @unchecked Sendable {
    private let lock = NSLock()
    private var asked: [@Sendable () -> Void] = []
    private var reports = 0
    private var posts = 0

    var questions: Int { lock.withLock { posts } }
    var count: Int { lock.withLock { reports } }
    var waiting: Int { lock.withLock { asked.count } }
    func post(_ task: @escaping @Sendable () -> Void) {
        lock.withLock {
            asked.append(task)
            posts += 1
        }
    }
    func blocked() { lock.withLock { reports += 1 } }

    func answer() {
        let tasks = lock.withLock {
            defer { asked.removeAll() }
            return asked
        }
        tasks.forEach { $0() }
    }
}

private func eventually(_ condition: () -> Bool) async throws {
    for _ in 0..<500 where !condition() { try await Task.sleep(nanoseconds: 10_000_000) }
    #expect(condition())
}

@Suite struct HangTests {
    @Test func eachSilenceIsReportedOnce() async throws {
        let thread = Silent()
        let watchdog = Watchdog(threshold: 0.1, post: { thread.post($0) }, blocked: { thread.blocked() })
        watchdog.start()
        defer { watchdog.stop() }
        for round in 1...2 {
            try await eventually { thread.count == round }
            // Still blocked: nothing more is asked or reported.
            try await Task.sleep(nanoseconds: 400_000_000)
            #expect(thread.count == round)
            #expect(thread.waiting == 1)
            thread.answer()
        }
    }

    /// A silence little longer than the threshold must not fall between two questions.
    @Test func anAnsweringThreadIsSoonAskedAgain() async throws {
        let thread = Silent()
        let watchdog = Watchdog(threshold: 1, post: { task in
            thread.post(task)
            thread.answer()
        }, blocked: { thread.blocked() })
        watchdog.start()
        defer { watchdog.stop() }
        try await Task.sleep(nanoseconds: 900_000_000)
        #expect(thread.questions >= 3)
    }

    @Test func aThreadThatAnswersIsNotReported() async throws {
        let thread = Silent()
        let watchdog = Watchdog(threshold: 0.5, post: { $0() }, blocked: { thread.blocked() })
        watchdog.start()
        try await Task.sleep(nanoseconds: 1_200_000_000)
        watchdog.stop()
        #expect(thread.count == 0)
    }

    @Test func aHangIsAnEstimateWithoutAStack() throws {
        let queue = MemoryEventQueue()
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application, consent: true, detectHangs: true),
                                     queue: queue)
        client.start()
        client.captureHang()
        let stored = try #require(queue.events.first)
        let event = try #require(JSONValue.parse(stored.body)?.object)
        #expect(event["event_type"] == .string("crash.hang"))
        #expect(event["severity"] == .string("warning"))
        let payload = try #require(event["payload"]?.object)
        #expect(payload["category"] == .string("hang"))
        #expect(payload["source"] == .string("watchdog"))
        #expect(payload["confidence"] == .string("medium"))
        #expect(frames(event).isEmpty)
    }

    @Test(arguments: [0, 0.249, 600.001, Double.nan, .infinity])
    func theThresholdIsBounded(threshold: Double) {
        #expect(throws: ArgosConfigurationError.invalidHangThreshold) {
            try ArgosClient(configuration: ArgosConfiguration(application: application, hangThreshold: threshold))
        }
    }

    /// The test thread is not the main one, which can then be blocked.
    @Test func theBlockedMainThreadIsReported() async throws {
        let queue = MemoryEventQueue()
        let client = try ArgosClient(
            configuration: ArgosConfiguration(application: application, consent: true, trackLifecycle: false,
                                              detectHangs: true, hangThreshold: 0.25),
            queue: queue, watchesMainThread: true)
        client.start()
        defer { client.shutdown() }
        guard !Watchdog.isDebugged else { return }
        await MainActor.run { Thread.sleep(forTimeInterval: 1) }
        // Other tests may hold the main thread too.
        try await eventually { client.status().pending >= 1 }
    }
}
