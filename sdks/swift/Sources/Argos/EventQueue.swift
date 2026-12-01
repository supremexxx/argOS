/// What a full queue gives up first.
enum Importance: Int, Sendable {
    /// Measures of the network and of performance.
    case measure = 0
    case ordinary = 1
    /// Crashes, hangs and errors.
    case report = 2

    init(eventType: String) {
        switch eventType.prefix(while: { $0 != "." }) {
        case "crash", "error": self = .report
        case "network", "performance", "trace", "sdk": self = .measure
        default: self = .ordinary
        }
    }
}

/// One filtered event waiting for delivery.
struct PendingEvent: Sendable, Equatable {
    let id: String
    let body: [UInt8]
    /// Unix milliseconds; retention counts from here.
    let queuedAt: Int64
    let importance: Importance
    var attempt = 0
    var nextAt: Int64

    init(id: String, body: [UInt8], queuedAt: Int64, importance: Importance = .ordinary) {
        self.id = id
        self.body = body
        self.queuedAt = queuedAt
        self.importance = importance
        nextAt = queuedAt
    }
}

enum QueueChange: Sendable, Equatable {
    /// Removes an event; a code counts it as lost. Nothing is counted when the
    /// event is no longer there.
    case remove(id: String, lossCode: String? = nil)
    /// A nil attempt keeps the current one.
    case postpone(id: String, until: Int64, attempt: Int? = nil)
    /// Counts events that never reached the queue.
    case lose(code: String, count: Int)
}

/// What a commit does to the stored session.
enum SessionUpdate: Sendable, Equatable {
    case keep
    case save(SessionRecord?)
}

/// Where filtered events wait, with the session that outlives the process. Only
/// the filter's output reaches `commit`. The client calls these methods one at a
/// time.
protocol EventQueue: AnyObject {
    /// Prepares the storage. Further calls change nothing.
    func open() throws
    /// Releases the storage. `purge` still works afterwards.
    func close()
    /// Adds the events, updates the session and writes the notes, all or
    /// nothing. A full queue drops events of the least importance first, the
    /// oldest among them, and never one more important than the new event. False
    /// when an event cannot be held and was counted as lost.
    @discardableResult
    func commit(_ events: [PendingEvent], session: SessionUpdate, notes: [String: String]) throws -> Bool
    func session() throws -> SessionRecord?
    /// A value the client keeps with the queue. A purge forgets it.
    func note(_ name: String) throws -> String?
    /// Events whose next attempt is due, oldest first.
    func due(at time: Int64, limit: Int) throws -> [PendingEvent]
    func find(_ ids: [String]) throws -> [PendingEvent]
    /// Applies every change and its loss count, or none of them.
    func apply(_ changes: [QueueChange]) throws
    /// Drops events queued at or before `time`.
    func expire(queuedAtOrBefore time: Int64) throws
    /// Discards every event, the session and the notes, opened or not. When it
    /// throws, they may remain and nothing may be delivered until a later purge
    /// succeeds.
    func purge() throws
    var pending: Int { get }
    var losses: [String: Int] { get }
}

extension EventQueue {
    @discardableResult
    func commit(_ events: [PendingEvent], session: SessionUpdate) throws -> Bool {
        try commit(events, session: session, notes: [:])
    }

    /// One event, leaving the session as it is.
    @discardableResult
    func append(_ event: PendingEvent) throws -> Bool { try commit([event], session: .keep) }
}

/// Bounded queue held in memory; its content is lost with the process.
final class MemoryEventQueue: EventQueue {
    static let defaultBytes = 10 * 1024 * 1024

    let maximumBytes: Int
    private(set) var events: [PendingEvent] = []
    private(set) var losses: [String: Int] = [:]
    private var bytes = 0
    private var stored: SessionRecord?
    private var notes: [String: String] = [:]

    init(maximumBytes: Int = defaultBytes) { self.maximumBytes = maximumBytes }

    func session() -> SessionRecord? { stored }
    func note(_ name: String) -> String? { notes[name] }

    func commit(_ events: [PendingEvent], session: SessionUpdate, notes written: [String: String]) throws -> Bool {
        let held = events.map { add($0) }
        if case .save(let record) = session { stored = record }
        notes.merge(written) { $1 }
        return !held.contains(false)
    }

    var pending: Int { events.count }

    func open() {}
    func close() {}

    private func add(_ event: PendingEvent) -> Bool {
        guard event.body.count <= maximumBytes else {
            losses["oversize", default: 0] += 1
            return false
        }
        var needed = bytes + event.body.count - maximumBytes
        if needed > 0 {
            // Nothing is dropped when dropping all that may go would not do.
            let spare = events.reduce(0) { $1.importance.rawValue <= event.importance.rawValue ? $0 + $1.body.count : $0 }
            guard spare >= needed else {
                losses["queue_full", default: 0] += 1
                return false
            }
            while needed > 0 {
                // The first of the least importance, as events are in order of arrival.
                guard let index = events.indices.min(by: { events[$0].importance.rawValue < events[$1].importance.rawValue })
                else { break }
                let size = events.remove(at: index).body.count
                bytes -= size
                needed -= size
                losses["queue_full", default: 0] += 1
            }
        }
        events.append(event)
        bytes += event.body.count
        return true
    }

    func due(at time: Int64, limit: Int) -> [PendingEvent] {
        Array(events.lazy.filter { $0.nextAt <= time }.prefix(limit))
    }

    func find(_ ids: [String]) -> [PendingEvent] {
        let wanted = Set(ids)
        return events.filter { wanted.contains($0.id) }
    }

    func apply(_ changes: [QueueChange]) {
        for change in changes {
            switch change {
            case let .remove(id, code):
                guard let index = events.firstIndex(where: { $0.id == id }) else { continue }
                bytes -= events.remove(at: index).body.count
                if let code { losses[code, default: 0] += 1 }
            case let .postpone(id, time, attempt):
                guard let index = events.firstIndex(where: { $0.id == id }) else { continue }
                events[index].nextAt = time
                if let attempt { events[index].attempt = attempt }
            case let .lose(code, count):
                losses[code, default: 0] += count
            }
        }
    }

    func expire(queuedAtOrBefore time: Int64) {
        let expired = events.filter { $0.queuedAt <= time }
        guard !expired.isEmpty else { return }
        events.removeAll { $0.queuedAt <= time }
        bytes -= expired.reduce(0) { $0 + $1.body.count }
        losses["retention_expired", default: 0] += expired.count
    }

    func purge() throws {
        events.removeAll()
        bytes = 0
        stored = nil
        notes.removeAll()
    }
}

/// Stands in when the persistent queue cannot be opened. Events are held in
/// memory, and a withdrawal of consent still reaches what is on disk.
final class FallbackEventQueue: EventQueue {
    private let memory = MemoryEventQueue()
    private let persistent: any EventQueue

    init(for persistent: any EventQueue) { self.persistent = persistent }

    var pending: Int { memory.pending }
    var losses: [String: Int] { memory.losses }
    func open() {}
    func close() {}
    func commit(_ events: [PendingEvent], session: SessionUpdate, notes: [String: String]) throws -> Bool {
        try memory.commit(events, session: session, notes: notes)
    }
    func session() -> SessionRecord? { memory.session() }
    func note(_ name: String) -> String? { memory.note(name) }
    func due(at time: Int64, limit: Int) -> [PendingEvent] { memory.due(at: time, limit: limit) }
    func find(_ ids: [String]) -> [PendingEvent] { memory.find(ids) }
    func apply(_ changes: [QueueChange]) { memory.apply(changes) }
    func expire(queuedAtOrBefore time: Int64) { memory.expire(queuedAtOrBefore: time) }
    func purge() throws {
        try memory.purge()
        try persistent.purge()
    }
}
