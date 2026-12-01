import Foundation
import SQLite3
import Testing
@testable import Argos

/// A directory removed when the test ends.
final class Scratch: Sendable {
    let url = FileManager.default.temporaryDirectory.appendingPathComponent("argos-tests-" + UUID().uuidString)
    deinit { try? FileManager.default.removeItem(at: url) }
}

func queued(_ number: Int, bytes: Int = 4, at time: Int64 = 1_000) -> PendingEvent {
    PendingEvent(id: String(format: "00000000-0000-4000-8000-%012d", number),
                 body: Array(repeating: UInt8(ascii: "0") + UInt8(number % 10), count: bytes), queuedAt: time)
}

enum QueueKind: String, CaseIterable, Sendable {
    case memory, sqlite

    func make(_ scratch: Scratch, maximumBytes: Int = MemoryEventQueue.defaultBytes) throws -> any EventQueue {
        let queue: any EventQueue = switch self {
        case .memory: MemoryEventQueue(maximumBytes: maximumBytes)
        case .sqlite: SQLiteEventQueue(directory: scratch.url, maximumBytes: maximumBytes)
        }
        try queue.open()
        return queue
    }
}

/// Both queues keep the same contract.
@Suite struct QueueContractTests {
    @Test(arguments: QueueKind.allCases)
    func dropsTheOldestEventsAndCountsLosses(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch, maximumBytes: 10)
        for number in 1...3 { #expect(try queue.append(queued(number))) }
        #expect(try queue.due(at: 1_000, limit: 10) == [queued(2), queued(3)])
        #expect(try !queue.append(queued(4, bytes: 11)))
        #expect(queue.losses == ["queue_full": 1, "oversize": 1])
        try queue.purge()
        #expect(queue.pending == 0)
        #expect(queue.losses == ["queue_full": 1, "oversize": 1])
        #expect(try queue.append(queued(5, bytes: 10)))
    }

    @Test(arguments: QueueKind.allCases)
    func appliesChangesAndCountsEachLossOnce(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch)
        for number in 1...4 { _ = try queue.append(queued(number)) }
        let changes: [QueueChange] = [
            .remove(id: queued(1).id), .remove(id: queued(2).id, lossCode: "invalid_event"),
            .postpone(id: queued(3).id, until: 5_000, attempt: 2), .postpone(id: queued(4).id, until: 9_000)
        ]
        try queue.apply(changes)
        try queue.apply(changes)
        #expect(queue.pending == 2)
        #expect(queue.losses == ["invalid_event": 1])
        #expect(try queue.due(at: 4_999, limit: 10).isEmpty)
        let due = try queue.due(at: 5_000, limit: 10)
        #expect(due.map(\.id) == [queued(3).id])
        #expect(due.first?.attempt == 2)
        let found = try queue.find([queued(4).id, queued(1).id])
        #expect(found.map(\.id) == [queued(4).id])
        #expect(found.first?.attempt == 0)
        #expect(found.first?.nextAt == 9_000)
    }

    @Test(arguments: QueueKind.allCases)
    func keepsTheSessionWithItsEvents(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch, maximumBytes: 10)
        #expect(try queue.session() == nil)
        var record = SessionRecord(id: queued(9).id, lastActivity: 5, backgroundSince: nil)
        #expect(try queue.commit([queued(1), queued(2)], session: .save(record)))
        #expect(try queue.session() == record)
        record.backgroundSince = 7
        record.crashed = true
        #expect(try !queue.commit([queued(3, bytes: 11), queued(4)], session: .save(record)))
        #expect(try queue.session() == record)
        try queue.commit([], session: .keep)
        #expect(try queue.session() == record)
        #expect(queue.pending == 2)
        try queue.commit([], session: .save(nil))
        #expect(try queue.session() == nil)
        try queue.commit([], session: .save(record))
        try queue.purge()
        try queue.open()
        #expect(try queue.session() == nil)
    }

    @Test(arguments: QueueKind.allCases)
    func makesRoomAtTheExpenseOfTheLeastImportant(kind: QueueKind) throws {
        let scratch = Scratch()
        // The queue holds two events of four bytes.
        let queue = try kind.make(scratch, maximumBytes: 10)
        func add(_ number: Int, _ importance: Importance, bytes: Int = 4) throws -> Bool {
            let event = queued(number, bytes: bytes)
            return try queue.append(PendingEvent(id: event.id, body: event.body, queuedAt: event.queuedAt, importance: importance))
        }
        func held() throws -> [String] { try queue.due(at: 1_000, limit: 10).map(\.id) }
        #expect(try add(1, .report))
        #expect(try add(2, .measure))
        #expect(try add(3, .ordinary))
        #expect(try held() == [queued(1).id, queued(3).id])
        // A measure gives way to everything else.
        #expect(try !add(4, .measure))
        #expect(try add(5, .report))
        #expect(try held() == [queued(1).id, queued(5).id])
        #expect(try add(6, .report))
        #expect(try held() == [queued(5).id, queued(6).id])
        #expect(try queue.due(at: 1_000, limit: 1).first?.importance == .report)
        #expect(queue.losses == ["queue_full": 4])
        // Nothing goes when everything that may would not make enough room.
        try queue.purge()
        try queue.open()
        #expect(try add(7, .measure))
        #expect(try add(8, .report))
        #expect(try !add(9, .measure, bytes: 8))
        #expect(try held() == [queued(7).id, queued(8).id])
        #expect(queue.losses == ["queue_full": 5])
    }

    @Test(arguments: QueueKind.allCases)
    func makesRoomForALargeEventAtTheExpenseOfMany(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch, maximumBytes: 800)
        for number in 1...200 {
            let event = queued(number)
            _ = try queue.append(PendingEvent(id: event.id, body: event.body, queuedAt: 1_000,
                                              importance: number.isMultiple(of: 100) ? .report : .measure))
        }
        let large = queued(201, bytes: 600)
        #expect(try queue.append(PendingEvent(id: large.id, body: large.body, queuedAt: 1_000, importance: .report)))
        // The 150 oldest measures went, and neither report.
        let held = try queue.due(at: 1_000, limit: 300).map(\.id)
        #expect(held == ([100] + Array(152...201)).map { queued($0).id })
        #expect(queue.pending == 51)
        #expect(queue.losses == ["queue_full": 150])
    }

    @Test(arguments: QueueKind.allCases)
    func keepsNotesUntilAPurge(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch)
        #expect(try queue.note("consent_since") == nil)
        try queue.commit([queued(1)], session: .keep, notes: ["consent_since": "5", "diagnostics_seen": "a"])
        try queue.commit([], session: .keep, notes: ["diagnostics_seen": "a b"])
        queue.close()
        try queue.open()
        #expect(try queue.note("consent_since") == "5")
        #expect(try queue.note("diagnostics_seen") == "a b")
        try queue.purge()
        try queue.open()
        #expect(try queue.note("consent_since") == nil)
    }

    @Test(arguments: QueueKind.allCases)
    func limitsAndExpires(kind: QueueKind) throws {
        let scratch = Scratch()
        let queue = try kind.make(scratch)
        for number in 1...5 { _ = try queue.append(queued(number, at: Int64(number))) }
        #expect(try queue.due(at: 10, limit: 2).map(\.queuedAt) == [1, 2])
        try queue.expire(queuedAtOrBefore: 3)
        #expect(queue.pending == 2)
        #expect(queue.losses == ["retention_expired": 3])
    }
}

@Suite struct SQLiteQueueTests {
    private func marker(_ scratch: Scratch) -> String { scratch.url.appendingPathComponent(SQLiteEventQueue.markerName).path }
    private func database(_ scratch: Scratch) -> URL { scratch.url.appendingPathComponent(SQLiteEventQueue.databaseName) }

    /// Every byte the queue holds on disk.
    private func disk(_ scratch: Scratch) -> Data {
        let files = (try? FileManager.default.contentsOfDirectory(at: scratch.url, includingPropertiesForKeys: nil)) ?? []
        return files.reduce(into: Data()) { $0.append((try? Data(contentsOf: $1)) ?? Data()) }
    }

    @Test func aQueueOfAnEarlierVersionIsRead() throws {
        let scratch = Scratch()
        try FileManager.default.createDirectory(at: scratch.url, withIntermediateDirectories: true)
        var handle: OpaquePointer?
        #expect(sqlite3_open(database(scratch).path, &handle) == SQLITE_OK)
        let statements = """
            CREATE TABLE events (sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, body BLOB NOT NULL,
                bytes INTEGER NOT NULL, queued_at INTEGER NOT NULL, attempt INTEGER NOT NULL, next_at INTEGER NOT NULL);
            INSERT INTO events (id, body, bytes, queued_at, attempt, next_at) VALUES ('\(queued(1).id)', x'31', 1, 5, 0, 5);
            INSERT INTO events (id, body, bytes, queued_at, attempt, next_at)
                VALUES ('\(queued(3).id)', CAST('{"event_type":"crash.native"}' AS BLOB), 29, 5, 0, 5);
            INSERT INTO events (id, body, bytes, queued_at, attempt, next_at)
                VALUES ('\(queued(4).id)', CAST('{"event_type":"error.handled"}' AS BLOB), 30, 5, 0, 5);
            """
        #expect(sqlite3_exec(handle, statements, nil, nil, nil) == SQLITE_OK)
        sqlite3_close(handle)
        let queue = SQLiteEventQueue(directory: scratch.url)
        try queue.open()
        #expect(try queue.due(at: 10, limit: 10).map(\.importance) == [.ordinary, .report, .report])
        #expect(try queue.append(queued(2)))
        #expect(queue.pending == 4)
    }

    @Test func survivesReopening() throws {
        let scratch = Scratch()
        let first = SQLiteEventQueue(directory: scratch.url)
        try first.open()
        for number in 1...3 { _ = try first.append(queued(number)) }
        try first.apply([.postpone(id: queued(1).id, until: 7_000, attempt: 3), .remove(id: queued(2).id, lossCode: "oversize")])
        first.close()
        let second = SQLiteEventQueue(directory: scratch.url)
        try second.open()
        #expect(second.pending == 2)
        #expect(second.losses == ["oversize": 1])
        let events = try second.find([queued(1).id, queued(3).id])
        #expect(events.map(\.attempt) == [3, 0])
        #expect(events.map(\.nextAt) == [7_000, 1_000])
        #expect(events.map(\.body) == [queued(1).body, queued(3).body])
    }

    @Test(arguments: [true, false])
    func purgedContentLeavesTheDisk(open: Bool) throws {
        let scratch = Scratch()
        let queue = SQLiteEventQueue(directory: scratch.url)
        try queue.open()
        let secret = PendingEvent(id: queued(1).id, body: Array(canary.utf8), queuedAt: 1)
        _ = try queue.append(secret)
        #expect(disk(scratch).range(of: Data(canary.utf8)) != nil)
        if !open { queue.close() }
        try queue.purge()
        #expect(disk(scratch).range(of: Data(canary.utf8)) == nil)
        #expect(!FileManager.default.fileExists(atPath: marker(scratch)))
        try queue.open()
        #expect(queue.pending == 0)
    }

    @Test func purgingAQueueThatNeverExistedWritesNothing() throws {
        let scratch = Scratch()
        try SQLiteEventQueue(directory: scratch.url).purge()
        #expect(!FileManager.default.fileExists(atPath: scratch.url.path))
    }

    @Test func anInterruptedPurgeResumesAtTheNextOpening() throws {
        let scratch = Scratch()
        let first = SQLiteEventQueue(directory: scratch.url)
        try first.open()
        _ = try first.append(queued(1))
        first.close()
        #expect(FileManager.default.createFile(atPath: marker(scratch), contents: nil))
        let second = SQLiteEventQueue(directory: scratch.url)
        try second.open()
        #expect(second.pending == 0)
        #expect(!FileManager.default.fileExists(atPath: marker(scratch)))
    }

    @Test func aDamagedDatabaseIsReplacedAndCounted() throws {
        let scratch = Scratch()
        try FileManager.default.createDirectory(at: scratch.url, withIntermediateDirectories: true)
        try Data(repeating: 0x41, count: 8_192).write(to: database(scratch))
        let queue = SQLiteEventQueue(directory: scratch.url)
        try queue.open()
        #expect(queue.losses == ["queue_corrupt": 1])
        #expect(try queue.append(queued(1)))
    }

    @Test func anUnusableDirectoryFails() throws {
        let scratch = Scratch()
        try Data().write(to: scratch.url)
        #expect(throws: SQLiteEventQueue.Failure.self) { try SQLiteEventQueue(directory: scratch.url).open() }
    }

    @Test func theQueueIsNotBackedUp() throws {
        let scratch = Scratch()
        try SQLiteEventQueue(directory: scratch.url).open()
        let values = try URL(fileURLWithPath: scratch.url.path).resourceValues(forKeys: [.isExcludedFromBackupKey])
        #expect(values.isExcludedFromBackup == true)
    }
}
