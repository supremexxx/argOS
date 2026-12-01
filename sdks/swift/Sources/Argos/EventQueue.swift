/// One filtered event waiting for delivery.
struct PendingEvent: Sendable, Equatable {
    let id: String
    let body: [UInt8]
    /// Unix milliseconds; retention counts from here.
    let queuedAt: Int64
    var attempt = 0
    var nextAt: Int64

    init(id: String, body: [UInt8], queuedAt: Int64) {
        self.id = id
        self.body = body
        self.queuedAt = queuedAt
        nextAt = queuedAt
    }
}

enum QueueChange: Sendable, Equatable {
    /// Removes an event; a code counts it as lost. Nothing is counted when the
    /// event is no longer there.
    case remove(id: String, lossCode: String? = nil)
    /// A nil attempt keeps the current one.
    case postpone(id: String, until: Int64, attempt: Int? = nil)
}

/// Where filtered events wait. Only the filter's output reaches `append`. The
/// client calls these methods one at a time.
protocol EventQueue: AnyObject {
    /// Prepares the storage. Further calls change nothing.
    func open() throws
    /// Releases the storage. `purge` still works afterwards.
    func close()
    /// False when the event cannot be held and was counted as lost.
    func append(_ event: PendingEvent) throws -> Bool
    /// Events whose next attempt is due, oldest first.
    func due(at time: Int64, limit: Int) throws -> [PendingEvent]
    func find(_ ids: [String]) throws -> [PendingEvent]
    /// Applies every change and its loss count, or none of them.
    func apply(_ changes: [QueueChange]) throws
    /// Drops events queued at or before `time`.
    func expire(queuedAtOrBefore time: Int64) throws
    /// Discards every event, opened or not. When it throws, events may remain
    /// and nothing may be delivered until a later purge succeeds.
    func purge() throws
    var pending: Int { get }
    var losses: [String: Int] { get }
}

/// Bounded queue held in memory; its content is lost with the process.
final class MemoryEventQueue: EventQueue {
    static let defaultBytes = 10 * 1024 * 1024

    let maximumBytes: Int
    private(set) var events: [PendingEvent] = []
    private(set) var losses: [String: Int] = [:]
    private var bytes = 0

    init(maximumBytes: Int = defaultBytes) { self.maximumBytes = maximumBytes }

    var pending: Int { events.count }

    func open() {}
    func close() {}

    func append(_ event: PendingEvent) throws -> Bool {
        guard event.body.count <= maximumBytes else {
            losses["oversize", default: 0] += 1
            return false
        }
        // The oldest events make room for new ones.
        while bytes + event.body.count > maximumBytes {
            bytes -= events.removeFirst().body.count
            losses["queue_full", default: 0] += 1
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
    func append(_ event: PendingEvent) throws -> Bool { try memory.append(event) }
    func due(at time: Int64, limit: Int) -> [PendingEvent] { memory.due(at: time, limit: limit) }
    func find(_ ids: [String]) -> [PendingEvent] { memory.find(ids) }
    func apply(_ changes: [QueueChange]) { memory.apply(changes) }
    func expire(queuedAtOrBefore time: Int64) { memory.expire(queuedAtOrBefore: time) }
    func purge() throws {
        try memory.purge()
        try persistent.purge()
    }
}
