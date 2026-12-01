import Foundation
import Testing
@testable import Argos
#if canImport(UIKit)
import UIKit
#endif

@Suite struct SessionVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("sessions.json").count >= 20)
    }

    @Test(arguments: Vectors.cases("sessions.json"))
    func theMachineMatchesTheReference(vector: Vector) throws {
        guard case .bool(let automatic)? = vector["automatic"] else {
            Issue.record("no rule")
            return
        }
        let rules = SessionMachine.Rules(automatic: automatic, timeout: Int64(try #require(vector["timeoutMs"]?.number)))
        var state = SessionState()
        for value in try #require(vector["steps"]?.array) {
            let step = try #require(value.object)
            let input = try #require(step["input"]?.object)
            let kind = try #require(input["kind"]?.string)
            let identifier = input["id"]?.string
            let result = SessionMachine.step(state, try #require(SessionInput(rawValue: kind)),
                                             now: Int64(try #require(input["now"]?.number)),
                                             newID: { identifier ?? "missing" }, rules: rules)
            state = result.state
            #expect(JSONValue.array(result.events.map(json)) == step["events"])
            #expect(json(state) == step["state"])
        }
    }

    private func json(_ event: SessionEvent) -> JSONValue {
        var object: JSONObject = ["event_type": .string(event.type)]
        if let session = event.sessionID { object.append("session_id", .string(session)) }
        object.append("at", .number(Double(event.at)))
        object.append("payload", .object(JSONObject(event.payload.map { (key: $0.key, value: .string($0.value)) })))
        return .object(object)
    }

    private func json(_ state: SessionState) -> JSONValue {
        let session: JSONValue = state.session.map { session in
            .object([
                "id": .string(session.id), "lastActivity": .number(Double(session.lastActivity)),
                "backgroundSince": session.backgroundSince.map { .number(Double($0)) } ?? .null,
                "crashed": .bool(session.crashed)
            ])
        } ?? .null
        return .object(["foreground": .bool(state.foreground), "session": session])
    }
}

private final class Clock: @unchecked Sendable {
    private let lock = NSLock()
    private var time = Date(timeIntervalSince1970: 1_796_119_200)
    var now: Date { lock.withLock { time } }
    func advance(_ seconds: TimeInterval) { lock.withLock { time += seconds } }
}

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private struct Recorder {
    let client: ArgosClient
    let queue: any EventQueue
    let clock: Clock

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }, queue: any EventQueue = MemoryEventQueue(),
         clock: Clock = Clock(), observes: Bool = false, start: Bool = true) throws {
        var configuration = ArgosConfiguration(application: application, consent: true)
        change(&configuration)
        self.queue = queue
        self.clock = clock
        client = try ArgosClient(configuration: configuration, queue: queue, observesLifecycle: observes, now: { clock.now })
        if start { client.start() }
    }

    func events() throws -> [JSONObject] {
        try queue.due(at: .max, limit: 1_000).map { try #require(JSONValue.parse($0.body)?.object) }
    }

    /// Each event as `type` or `type:state:reason`.
    func names() throws -> [String] {
        try events().map { event in
            let payload = event["payload"]?.object
            return [event["event_type"]?.string, payload?["state"]?.string, payload?["end_reason"]?.string].compactMap { $0 }.joined(separator: ":")
        }
    }
}

private func crumbs(_ event: JSONObject) -> [String] {
    event["breadcrumbs"]?.array?.compactMap { $0.object?["name"]?.string } ?? []
}

@Suite struct ContextTests {
    @Test func listedBreadcrumbsJoinLaterEventsAndTheLastHundredStay() throws {
        let names = (0..<100).map { "step\($0)" }
        let recorder = try Recorder { $0.catalog = ["breadcrumbs[].name": Array(names.prefix(98))] }
        #expect(!recorder.client.addBreadcrumb(canary))
        for name in names.prefix(98) { #expect(recorder.client.addBreadcrumb(name)) }
        for name in ["step0", "step1", "step2"] { #expect(recorder.client.addBreadcrumb(name)) }
        recorder.client.captureLog(.info, "x")
        let kept = crumbs(try #require(try recorder.events().last))
        #expect(kept.count == 100)
        #expect(kept.first == "step1")
        #expect(kept.last == "step2")
    }

    @Test func onlyListedAttributeValuesAreKept() throws {
        let recorder = try Recorder { $0.catalog = ["attributes.phase": ["checkout"], "attributes.source": ["cache"]] }
        #expect(recorder.client.setAttribute(.phase, "checkout"))
        #expect(recorder.client.setAttribute(.source, "cache"))
        #expect(!recorder.client.setAttribute(.reason, canary))
        recorder.client.captureLog(.info, "x")
        #expect(recorder.client.setAttribute(.source, nil))
        recorder.client.captureLog(.info, "x")
        let events = try recorder.events()
        #expect(events[0]["attributes"] == .object(["phase": .string("checkout"), "source": .string("cache")]))
        #expect(events[1]["attributes"] == .object(["phase": .string("checkout")]))
    }

    @Test func aScreenIsAnEventAndABreadcrumb() throws {
        let recorder = try Recorder { $0.catalog = ["payload.screen": ["Cart"], "breadcrumbs[].name": ["Cart"]] }
        recorder.client.captureScreen("Cart")
        recorder.client.captureScreen(canary)
        let events = try recorder.events()
        #expect(events.map { $0["payload"]?.object?["screen"]?.string } == ["Cart", "[redacted]"])
        #expect(events.map(crumbs) == [["Cart"], ["Cart"]])
    }

    @Test func withdrawingConsentForgetsTheContext() throws {
        let recorder = try Recorder { $0.catalog = ["breadcrumbs[].name": ["open"], "attributes.phase": ["read"]] }
        recorder.client.addBreadcrumb("open")
        recorder.client.setAttribute(.phase, "read")
        recorder.client.setConsent(false)
        #expect(!recorder.client.addBreadcrumb("open"))
        #expect(!recorder.client.setAttribute(.phase, "read"))
        recorder.client.setConsent(true)
        recorder.client.captureLog(.info, "x")
        let event = try #require(try recorder.events().last)
        #expect(event["breadcrumbs"] == nil)
        #expect(event["attributes"] == nil)
    }

    @Test func deviceContextIsSentOnlyWhenAskedFor() throws {
        let silent = try Recorder { $0.catalog = ["device": ["os_name", "os_version", "model"]] }
        silent.client.captureLog(.info, "x")
        #expect(try silent.events().first?["device"] == nil)
        let telling = try Recorder { $0.deviceContext = true }
        telling.client.captureLog(.info, "x")
        let device = try #require(try telling.events().first?["device"]?.object)
        #expect(Set(device.members.map(\.key)) == Set(DeviceContext.fields))
        for (field, value) in DeviceContext.current() {
            #expect(Formats.isDeviceValue(value, field: field), "\(field): \(value)")
            #expect(device[field]?.string == value)
        }
    }
}

@Suite struct SessionClientTests {
    @Test func aSessionFollowsTheApplication() throws {
        let recorder = try Recorder()
        #expect(try recorder.names().isEmpty)
        recorder.client.applicationEnteredForeground()
        recorder.client.applicationEnteredForeground()
        recorder.client.captureLog(.info, "x")
        recorder.clock.advance(60)
        recorder.client.applicationEnteredBackground()
        recorder.clock.advance(60)
        recorder.client.applicationEnteredForeground()
        #expect(try recorder.names() == [
            "session.start:started", "lifecycle.foreground", "log.entry", "session.heartbeat:background",
            "lifecycle.background", "session.heartbeat:resumed", "lifecycle.foreground"
        ])
        let events = try recorder.events()
        let session = try #require(events.first?["session_id"]?.string)
        #expect(events.allSatisfy { $0["session_id"]?.string == session })
        #expect(crumbs(events[0]) == ["app.foreground"])
        #expect(crumbs(events[3]) == ["app.foreground", "app.background"])
    }

    @Test func aLongAbsenceStartsAnotherSessionDatedFromTheDeparture() throws {
        let recorder = try Recorder { $0.sessionTimeout = 60 }
        recorder.client.applicationEnteredForeground()
        recorder.clock.advance(10)
        recorder.client.applicationEnteredBackground()
        let departure = ArgosClient.timestamp(recorder.clock.now)
        recorder.clock.advance(60)
        recorder.client.applicationEnteredForeground()
        let events = try recorder.events()
        #expect(try recorder.names().suffix(3) == ["session.end:ended:timeout", "session.start:started", "lifecycle.foreground"])
        let end = events[events.count - 3]
        #expect(end["timestamp"]?.string == departure)
        #expect(end["session_id"] == events.first?["session_id"])
        #expect(events.last?["session_id"] != end["session_id"])
    }

    @Test(arguments: [true, false])
    func aSessionLeftByAnEarlierRunIsReported(crashed: Bool) throws {
        let scratch = Scratch()
        let clock = Clock()
        let first = try Recorder(queue: SQLiteEventQueue(directory: scratch.url), clock: clock)
        first.client.applicationEnteredForeground()
        clock.advance(30)
        if crashed {
            first.client.captureUncaught(NSException(name: NSExceptionName("x"), reason: nil))
        } else {
            first.client.captureLog(.info, "x")
        }
        let activity = ArgosClient.timestamp(clock.now)
        let session = try first.events().first?["session_id"]
        // The process dies without shutting the client down.
        first.queue.close()
        clock.advance(3_600)
        let second = try Recorder(queue: SQLiteEventQueue(directory: scratch.url), clock: clock)
        let end = try #require(try second.events().last)
        #expect(try second.names().last == "session.end:\(crashed ? "crashed" : "unknown"):interrupted")
        #expect(end["session_id"] == session)
        #expect(end["timestamp"]?.string == activity)
        #expect(try second.queue.session() == nil)
    }

    @Test func consentGrantedInTheForegroundStartsASessionAndWithdrawalForgetsIt() throws {
        let recorder = try Recorder { $0.consent = false }
        recorder.client.applicationEnteredForeground()
        recorder.client.startSession()
        #expect(try recorder.names().isEmpty)
        recorder.client.setConsent(true)
        #expect(try recorder.names() == ["session.start:started", "lifecycle.foreground"])
        recorder.client.setConsent(false)
        #expect(try recorder.queue.session() == nil)
        recorder.client.setConsent(true)
        #expect(try recorder.names() == ["session.start:started", "lifecycle.foreground"])
    }

    @Test func manualSessionsAndShutdown() throws {
        let recorder = try Recorder { $0.automaticSessions = false }
        recorder.client.applicationEnteredForeground()
        recorder.client.captureLog(.info, "x")
        recorder.client.startSession()
        recorder.client.endSession()
        recorder.client.startSession()
        recorder.client.shutdown()
        let kept = try #require(recorder.queue as? MemoryEventQueue)
        let names = try kept.events.map { try #require(JSONValue.parse($0.body)?.object?["event_type"]?.string) }
        #expect(names == ["lifecycle.foreground", "log.entry", "session.start", "session.end", "session.start", "session.end"])
        #expect(try recorder.names().last == "session.end:ended:shutdown")
    }

    @Test func withoutLifecycleTrackingNothingIsReportedByItself() throws {
        let recorder = try Recorder { $0.trackLifecycle = false }
        recorder.client.applicationEnteredForeground()
        recorder.client.applicationEnteredBackground()
        #expect(try recorder.names().isEmpty)
        recorder.client.startSession()
        #expect(try recorder.names() == ["session.start:started"])
    }

    @Test(arguments: [0.0, 0.5, -1, .infinity, .nan, 400 * 24 * 3_600])
    func anImpossibleTimeoutIsReported(seconds: Double) {
        #expect(throws: ArgosConfigurationError.invalidSessionTimeout) {
            try ArgosClient(configuration: ArgosConfiguration(application: application, sessionTimeout: seconds))
        }
    }

    #if canImport(UIKit)
    @Test @MainActor func theNotificationsOfUIKitAreFollowed() throws {
        let recorder = try Recorder(observes: true)
        let center = NotificationCenter.default
        center.post(name: UIApplication.didBecomeActiveNotification, object: nil)
        center.post(name: UIApplication.didEnterBackgroundNotification, object: nil)
        center.post(name: UIApplication.willEnterForegroundNotification, object: nil)
        let names = try recorder.names().filter { $0.hasPrefix("lifecycle.") }
        #expect(names == ["lifecycle.foreground", "lifecycle.background", "lifecycle.foreground"])
        recorder.client.shutdown()
        // A stopped client no longer listens.
        let kept = try #require(recorder.queue as? MemoryEventQueue)
        let stopped = kept.pending
        center.post(name: UIApplication.didEnterBackgroundNotification, object: nil)
        #expect(kept.pending == stopped)
        #expect(try recorder.names().last == "session.end:ended:shutdown")
    }
    #endif
}
