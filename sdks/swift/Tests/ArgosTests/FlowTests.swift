import Foundation
import Testing
@testable import Argos

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

@Suite struct FlowVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("flows.json").count >= 13)
    }

    @Test(arguments: Vectors.cases("flows.json"))
    func theMachineMatchesTheReference(vector: Vector) throws {
        var state = FlowState()
        for value in try #require(vector["steps"]?.array) {
            let step = try #require(value.object)
            let input = try #require(step["input"]?.object)
            let id = input["id"]?.string ?? ""
            let machine: FlowInput = switch try #require(input["kind"]?.string) {
            case "start": .start(id: id, definition: try #require(input["definition"]?.string),
                                 version: try #require(input["version"]?.string), sessionID: input["sessionId"]?.string)
            case "step": .step(id: id, name: try #require(input["step"]?.string))
            case "complete": .complete(id: id)
            case "abandon": .abandon(id: id)
            case "sessionEnd": .sessionEnd(sessionID: try #require(input["sessionId"]?.string))
            case "launch": .launch
            case "shutdown": .shutdown
            default: .withdraw
            }
            let result = FlowMachine.step(state, machine, now: Int64(try #require(input["now"]?.number)))
            state = result.state
            #expect(JSONValue.array(result.events.map(json)) == step["events"])
            #expect(state.json == step["state"])
            #expect(result.refused == (step["refused"] == .bool(true)))
        }
    }

    private func json(_ event: FlowEvent) -> JSONValue {
        var object: JSONObject = ["event_type": .string(event.type)]
        if let session = event.sessionID { object.append("session_id", .string(session)) }
        object.append("at", .number(Double(event.at)))
        object.append("payload", .object(event.payload))
        return .object(object)
    }

    @Test func aStateSurvivesBeingWrittenAndRead() throws {
        let state = FlowState(flows: [
            FlowRecord(id: "a", definition: "d", version: "1", step: "s", sessionID: "x", lastActivity: 5),
            FlowRecord(id: "b", definition: "é", version: "2", step: nil, sessionID: nil, lastActivity: 0)
        ])
        let text = String(decoding: state.json.encoded(), as: UTF8.self)
        #expect(FlowState(text: text) == state)
        for damaged in ["", "{", "[]", "{\"flows\":{}}", "{\"flows\":[{}]}", "{\"flows\":[{\"id\":1}]}",
                        "{\"flows\":[{\"id\":\"a\",\"definition\":\"d\",\"version\":\"1\",\"lastActivity\":-1}]}"] {
            #expect(FlowState(text: damaged) == nil)
        }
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
    let queue: any EventQueue
    let clock: Clock

    init(_ change: (inout ArgosConfiguration) -> Void = { _ in }, queue: any EventQueue = MemoryEventQueue(), clock: Clock = Clock()) throws {
        var configuration = ArgosConfiguration(application: application, consent: true, captureFlows: true)
        configuration.catalog = ["payload.definition": ["onboarding"], "payload.version": ["1"], "payload.step": ["profile", "avatar"],
                                 "payload.name": ["tapped"]]
        change(&configuration)
        self.queue = queue
        self.clock = clock
        client = try ArgosClient(configuration: configuration, queue: queue, now: { clock.now })
        client.start()
    }

    func events() throws -> [JSONObject] {
        try queue.due(at: .max, limit: 1_000).map { try #require(JSONValue.parse($0.body)?.object) }
    }

    /// Each event as `type`, with the kind of an abandonment or the state of a session.
    func names() throws -> [String] {
        try events().map { event in
            let payload = event["payload"]?.object
            return [event["event_type"]?.string, payload?["abandon_kind"]?.string, payload?["state"]?.string].compactMap { $0 }.joined(separator: ":")
        }
    }
}

@Suite struct FlowTests {
    @Test func aFlowRunsThroughItsStepsInItsSession() throws {
        let recorder = try Recorder()
        recorder.client.applicationEnteredForeground()
        let flow = try #require(recorder.client.startFlow("onboarding", version: "1"))
        #expect(flow.step("profile") != nil)
        #expect(flow.step("avatar") != nil)
        #expect(flow.complete() != nil)
        #expect(flow.complete() == nil && flow.step("profile") == nil)
        let events = try recorder.events().filter { ($0["event_type"]?.string ?? "").hasPrefix("flow.") }
        #expect(events.map { $0["event_type"]?.string } == ["flow.start", "flow.step", "flow.step", "flow.complete"])
        let session = try #require(try recorder.events().first { $0["event_type"]?.string == "session.start" }?["session_id"])
        #expect(events.allSatisfy { $0["session_id"] == session })
        let payloads = events.compactMap { $0["payload"]?.object }
        #expect(payloads.allSatisfy { $0["instance_id"] == .string(flow.instanceID) && $0["definition"] == .string("onboarding") })
        #expect(payloads.map { $0["step"]?.string } == [nil, "profile", "avatar", "avatar"])
    }

    @Test func aFlowAbandonedByTheApplicationSaysSo() throws {
        let recorder = try Recorder()
        let flow = try #require(recorder.client.startFlow("onboarding", version: "1"))
        #expect(flow.abandon() != nil)
        #expect(try recorder.names() == ["flow.start", "flow.abandon:explicit"])
    }

    @Test func theEndOfASessionAbandonsItsFlowsJustBeforeIt() throws {
        let recorder = try Recorder()
        recorder.client.applicationEnteredForeground()
        _ = try #require(recorder.client.startFlow("onboarding", version: "1"))
        recorder.client.endSession()
        let names = try recorder.names()
        #expect(names.suffix(2) == ["flow.abandon:inferred", "session.end:ended"])
    }

    @Test func aFlowLeftByAnEarlierRunIsAbandonedAtItsLastActivityAndSession() throws {
        let queue = MemoryEventQueue()
        let clock = Clock()
        let first = try Recorder(queue: queue, clock: clock)
        first.client.applicationEnteredForeground()
        let flow = try #require(first.client.startFlow("onboarding", version: "1"))
        clock.advance(5)
        flow.step("profile")
        let session = try #require(try first.events().first { $0["event_type"]?.string == "session.start" }?["session_id"])
        // The process dies: nothing is shut down.
        clock.advance(3600)
        let second = try Recorder(queue: queue, clock: clock)
        let abandoned = try #require(try second.events().last { $0["event_type"]?.string == "flow.abandon" })
        #expect(abandoned["session_id"] == session)
        #expect(abandoned["payload"]?.object?["abandon_kind"] == .string("inferred"))
        #expect(abandoned["payload"]?.object?["step"] == .string("profile"))
        #expect(abandoned["timestamp"]?.string == ArgosClient.timestamp(clock.now.addingTimeInterval(-3600)))
        let names = try second.names()
        #expect(names.firstIndex(of: "flow.abandon:inferred")! < names.firstIndex(of: "session.end:unknown")!)
        // Reported once.
        _ = try Recorder(queue: queue, clock: clock)
        #expect(try second.names().filter { $0.hasPrefix("flow.abandon") }.count == 1)
    }

    @Test func aFlowWithoutASessionIsAbandonedAtTheNextLaunch() throws {
        let queue = MemoryEventQueue()
        let first = try Recorder({ $0.automaticSessions = false; $0.trackLifecycle = false }, queue: queue)
        _ = try #require(first.client.startFlow("onboarding", version: "1"))
        let second = try Recorder({ $0.automaticSessions = false; $0.trackLifecycle = false }, queue: queue)
        let abandoned = try #require(try second.events().last { $0["event_type"]?.string == "flow.abandon" })
        #expect(abandoned["session_id"] == nil)
    }

    @Test func shuttingDownAbandonsTheOpenFlows() throws {
        let recorder = try Recorder()
        _ = try #require(recorder.client.startFlow("onboarding", version: "1"))
        recorder.client.shutdown()
        #expect(try recorder.names().last == "flow.abandon:inferred")
    }

    @Test func withdrawingConsentForgetsEveryFlow() throws {
        let queue = MemoryEventQueue()
        let recorder = try Recorder(queue: queue)
        let flow = try #require(recorder.client.startFlow("onboarding", version: "1"))
        recorder.client.setConsent(false)
        #expect(flow.step("profile") == nil)
        recorder.client.setConsent(true)
        #expect(flow.step("profile") == nil)
        #expect(queue.note("flows") == nil)
        #expect(try recorder.names().allSatisfy { !$0.hasPrefix("flow.") })
        _ = try Recorder(queue: queue)
        #expect(try recorder.names().allSatisfy { !$0.hasPrefix("flow.") })
    }

    @Test func theNumberOfOpenFlowsIsLimited() throws {
        let recorder = try Recorder()
        let flows = (0..<FlowMachine.maximum).compactMap { _ in recorder.client.startFlow("onboarding", version: "1") }
        #expect(flows.count == FlowMachine.maximum)
        #expect(recorder.client.startFlow("onboarding", version: "1") == nil)
        #expect(recorder.client.status().losses == ["flow_limit": 1])
        #expect(flows[0].complete() != nil)
        #expect(recorder.client.startFlow("onboarding", version: "1") != nil)
    }

    @Test func nothingIsRecordedUnlessAsked() throws {
        let recorder = try Recorder { $0.captureFlows = false }
        #expect(recorder.client.startFlow("onboarding", version: "1") == nil)
        #expect(try recorder.events().filter { ($0["event_type"]?.string ?? "").hasPrefix("flow.") }.isEmpty)
    }

    @Test func aFailedWriteLeavesTheFlowsAsTheyWere() throws {
        final class Failing: EventQueue, @unchecked Sendable {
            let memory = MemoryEventQueue()
            var failing = false
            struct Failure: Error {}
            var pending: Int { memory.pending }
            var losses: [String: Int] { memory.losses }
            func open() throws {}
            func close() {}
            func commit(_ events: [PendingEvent], session: SessionUpdate, notes: [String: String]) throws -> Bool {
                if failing { throw Failure() }
                return try memory.commit(events, session: session, notes: notes)
            }
            func session() throws -> SessionRecord? { memory.session() }
            func note(_ name: String) throws -> String? { memory.note(name) }
            func due(at time: Int64, limit: Int) throws -> [PendingEvent] { memory.due(at: time, limit: limit) }
            func find(_ ids: [String]) throws -> [PendingEvent] { memory.find(ids) }
            func apply(_ changes: [QueueChange]) throws { memory.apply(changes) }
            func expire(queuedAtOrBefore time: Int64) throws { memory.expire(queuedAtOrBefore: time) }
            func purge() throws { try memory.purge() }
        }
        let queue = Failing()
        let recorder = try Recorder(queue: queue)
        let flow = try #require(recorder.client.startFlow("onboarding", version: "1"))
        queue.failing = true
        #expect(flow.step("profile") == nil)
        queue.failing = false
        // The step that was lost never happened: the flow still ends well.
        #expect(flow.complete() != nil)
        let steps = try recorder.events().compactMap { $0["payload"]?.object?["step"]?.string }
        #expect(steps.isEmpty)
    }

    @Test func unlistedLabelsNeverReachTheQueueNotEvenInTheStateOfAFlow() throws {
        let queue = MemoryEventQueue()
        let recorder = try Recorder(queue: queue)
        let flow = try #require(recorder.client.startFlow("not listed " + canary, version: canary))
        #expect(flow.step("step " + canary) != nil)
        let note = try #require(queue.note("flows"))
        #expect(!note.contains(canary) && note.contains("[redacted]"))
        let text = try recorder.queue.due(at: .max, limit: 100).map { String(decoding: $0.body, as: UTF8.self) }.joined()
        #expect(!text.contains(canary))
        // A long label costs nothing: it is not kept either.
        #expect(flow.step(String(repeating: "x", count: 1_000_000)) != nil)
        #expect(try #require(queue.note("flows")).utf8.count < 2_000)
    }

    @Test func aDamagedStateIsNotTrusted() {
        let big = "{\"flows\":[{\"id\":\"a\",\"definition\":\"d\",\"version\":\"1\",\"lastActivity\":1e30}]}"
        #expect(FlowState(text: big) == nil)
        let many = (0...FlowMachine.maximum).map { "{\"id\":\"\($0)\",\"definition\":\"d\",\"version\":\"1\",\"lastActivity\":1}" }
        #expect(FlowState(text: "{\"flows\":[\(many.joined(separator: ","))]}") == nil)
    }

    @Test func aNamedEventIsRecordedWhenListed() throws {
        let recorder = try Recorder()
        #expect(recorder.client.captureEvent("tapped") != nil)
        #expect(recorder.client.captureEvent("not listed " + canary) != nil)
        let names = try recorder.events().compactMap { $0["payload"]?.object?["name"]?.string }
        #expect(names == ["tapped", "[redacted]"])
        recorder.client.setConsent(false)
        #expect(recorder.client.captureEvent("tapped") == nil)
    }
}
