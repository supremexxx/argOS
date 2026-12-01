// Port of `protocol/contracts/v1/sessions.mjs`, checked against the shared
// vectors: a pure function of the previous state and one input. Times are Unix
// milliseconds.

/// What survives the process.
struct SessionRecord: Sendable, Equatable {
    let id: String
    var lastActivity: Int64
    var backgroundSince: Int64?
    var crashed = false
}

struct SessionState: Sendable, Equatable {
    var foreground = false
    var session: SessionRecord?
}

enum SessionInput: String, Sendable {
    case launch, foreground, background, start, end, shutdown, capture, crash, withdraw
}

/// An event the machine asks the SDK to record.
struct SessionEvent: Sendable, Equatable {
    let type: String
    let sessionID: String?
    let at: Int64
    let payload: [String: String]
}

enum SessionMachine {
    static let endReasons = ["timeout", "interrupted", "manual", "shutdown"]

    struct Rules: Sendable {
        var automatic = true
        var timeout: Int64 = 30 * 60 * 1000
    }

    /// `newID` is used only by the inputs that can start a session.
    static func step(_ state: SessionState, _ input: SessionInput, now: Int64, newID: () -> String,
                     rules: Rules) -> (state: SessionState, events: [SessionEvent]) {
        var state = state
        var events: [SessionEvent] = []
        func emit(_ type: String, _ payload: [String: String], at: Int64) {
            events.append(SessionEvent(type: type, sessionID: state.session?.id, at: at, payload: payload))
        }
        func end(_ value: String, _ reason: String, at: Int64) {
            emit("session.end", ["state": value, "end_reason": reason], at: at)
            state.session = nil
        }
        func begin() {
            state.session = SessionRecord(id: newID(), lastActivity: now, backgroundSince: state.foreground ? nil : now)
            emit("session.start", ["state": "started"], at: now)
        }

        switch input {
        case .launch:
            // Collection begins: a session left by an earlier run was interrupted.
            if let session = state.session { end(session.crashed ? "crashed" : "unknown", "interrupted", at: session.lastActivity) }
        case .foreground:
            if state.foreground { break }
            state.foreground = true
            if rules.automatic, let since = state.session?.backgroundSince, now - since >= rules.timeout {
                end("ended", "timeout", at: since)
            }
            if state.session == nil {
                if rules.automatic { begin() }
            } else if state.session?.backgroundSince != nil {
                state.session?.backgroundSince = nil
                state.session?.lastActivity = now
                emit("session.heartbeat", ["state": "resumed"], at: now)
            }
            emit("lifecycle.foreground", ["transition": "foreground"], at: now)
        case .background:
            if !state.foreground { break }
            state.foreground = false
            if state.session != nil {
                state.session?.backgroundSince = now
                state.session?.lastActivity = now
                emit("session.heartbeat", ["state": "background"], at: now)
            }
            emit("lifecycle.background", ["transition": "background"], at: now)
        case .start:
            if state.session != nil { end("ended", "manual", at: now) }
            begin()
        case .end:
            if state.session != nil { end("ended", "manual", at: now) }
        case .shutdown:
            if state.session != nil { end("ended", "shutdown", at: now) }
        case .capture, .crash:
            if let last = state.session?.lastActivity {
                state.session?.lastActivity = max(last, now)
                if input == .crash { state.session?.crashed = true }
            }
        case .withdraw:
            // Withdrawn consent forgets the session without reporting anything.
            state = SessionState()
        }
        return (state, events)
    }
}
