/// Where filtered events wait. Only the filter's output reaches `append`. The
/// client calls these methods one at a time.
protocol EventQueue: Sendable {
    /// False when the event cannot be held and was counted as lost.
    mutating func append(_ event: [UInt8]) throws -> Bool
    mutating func purge() throws
    var pending: Int { get }
    var losses: [String: Int] { get }
}

/// Bounded queue held in memory; its content is lost with the process.
struct MemoryEventQueue: EventQueue {
    static let defaultBytes = 10 * 1024 * 1024

    let maximumBytes: Int
    private(set) var events: [[UInt8]] = []
    private(set) var losses: [String: Int] = [:]
    private var bytes = 0

    init(maximumBytes: Int = defaultBytes) { self.maximumBytes = maximumBytes }

    var pending: Int { events.count }

    mutating func append(_ event: [UInt8]) -> Bool {
        guard event.count <= maximumBytes else {
            losses["oversize", default: 0] += 1
            return false
        }
        // The oldest events make room for new ones.
        while bytes + event.count > maximumBytes {
            bytes -= events.removeFirst().count
            losses["queue_full", default: 0] += 1
        }
        events.append(event)
        bytes += event.count
        return true
    }

    mutating func purge() {
        events.removeAll()
        bytes = 0
    }
}
