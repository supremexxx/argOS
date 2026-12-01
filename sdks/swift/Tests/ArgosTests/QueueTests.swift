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
