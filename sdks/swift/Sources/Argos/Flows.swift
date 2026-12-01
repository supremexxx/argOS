// Port of `protocol/contracts/v1/flows.mjs`, checked against the shared
// vectors: a pure function of the previous state and one input. Times are Unix
// milliseconds.

/// What survives the process for an open flow.
struct FlowRecord: Sendable, Equatable {
    let id: String
    let definition: String
    let version: String
    var step: String?
    let sessionID: String?
    var lastActivity: Int64
}

struct FlowState: Sendable, Equatable {
    var flows: [FlowRecord] = []

    /// The form kept with the queue, which the shared vectors also use.
    var json: JSONValue {
        .object(["flows": .array(flows.map { flow in
            var object: JSONObject = ["id": .string(flow.id), "definition": .string(flow.definition), "version": .string(flow.version)]
            if let step = flow.step { object.append("step", .string(step)) }
            if let session = flow.sessionID { object.append("sessionId", .string(session)) }
            object.append("lastActivity", .number(Double(flow.lastActivity)))
            return .object(object)
        })])
    }

    /// Nil when the text is not a state this SDK wrote.
    init?(text: String) {
        guard let list = JSONValue.parse(Array(text.utf8))?.object?["flows"]?.array, list.count <= FlowMachine.maximum else { return nil }
        for value in list {
            guard let object = value.object, let id = object["id"]?.string, let definition = object["definition"]?.string,
                  let version = object["version"]?.string, case .number(let last)? = object["lastActivity"], last >= 0,
                  last <= 9_007_199_254_740_992 else { return nil }
            flows.append(FlowRecord(id: id, definition: definition, version: version, step: object["step"]?.string,
                                    sessionID: object["sessionId"]?.string, lastActivity: Int64(last)))
        }
    }

    init(flows: [FlowRecord] = []) { self.flows = flows }
}

enum FlowInput: Sendable {
    case start(id: String, definition: String, version: String, sessionID: String?)
    case step(id: String, name: String)
    case complete(id: String)
    case abandon(id: String)
    /// The session of these flows ends.
    case sessionEnd(sessionID: String)
    /// Collection begins and flows remain from an earlier run.
    case launch
    case shutdown
    case withdraw
}

/// An event the machine asks the SDK to record.
struct FlowEvent: Sendable, Equatable {
    let type: String
    let sessionID: String?
    let at: Int64
    let payload: JSONObject
}

enum FlowMachine {
    static let maximum = 20

    static func step(_ state: FlowState, _ input: FlowInput, now: Int64) -> (state: FlowState, events: [FlowEvent], refused: Bool) {
        var flows = state.flows
        var events: [FlowEvent] = []
        func emit(_ type: String, _ flow: FlowRecord, _ at: Int64, kind: String? = nil) {
            var payload: JSONObject = ["instance_id": .string(flow.id), "definition": .string(flow.definition), "version": .string(flow.version)]
            if let step = flow.step { payload.append("step", .string(step)) }
            if let kind { payload.append("abandon_kind", .string(kind)) }
            events.append(FlowEvent(type: type, sessionID: flow.sessionID, at: at, payload: payload))
        }
        func close(_ type: String, kind: String? = nil, where matches: (FlowRecord) -> Bool, at: (FlowRecord) -> Int64) {
            for flow in flows where matches(flow) { emit(type, flow, at(flow), kind: kind) }
            flows.removeAll(where: matches)
        }
        switch input {
        case let .start(id, definition, version, sessionID):
            guard flows.count < maximum else { return (state, [], true) }
            let flow = FlowRecord(id: id, definition: definition, version: version, step: nil, sessionID: sessionID, lastActivity: now)
            flows.append(flow)
            emit("flow.start", flow, now)
        case let .step(id, name):
            guard let index = flows.firstIndex(where: { $0.id == id }) else { break }
            flows[index].step = name
            flows[index].lastActivity = max(flows[index].lastActivity, now)
            emit("flow.step", flows[index], now)
        case .complete(let id):
            close("flow.complete", where: { $0.id == id }, at: { _ in now })
        case .abandon(let id):
            close("flow.abandon", kind: "explicit", where: { $0.id == id }, at: { _ in now })
        case .sessionEnd(let sessionID):
            close("flow.abandon", kind: "inferred", where: { $0.sessionID == sessionID }, at: { _ in now })
        case .launch:
            close("flow.abandon", kind: "inferred", where: { _ in true }, at: { $0.lastActivity })
        case .shutdown:
            close("flow.abandon", kind: "inferred", where: { _ in true }, at: { _ in now })
        case .withdraw:
            return (FlowState(), [], false)
        }
        return (FlowState(flows: flows), events, false)
    }
}
