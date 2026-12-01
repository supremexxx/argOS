import Foundation
import SQLite3

/// The persistent queue: one SQLite database in a directory of its own.
/// Removals and their loss counts commit together, and deleted content is
/// overwritten. A marker file keeps a withdrawal of consent pending until the
/// events are really gone.
final class SQLiteEventQueue: EventQueue {
    struct Failure: Error, Equatable {
        /// A SQLite primary result code, or 0 for a file operation.
        let code: Int32
    }

    static let databaseName = "queue.sqlite3"
    static let markerName = "purge-pending"
    private static let busyMilliseconds: Int32 = 1000

    let directory: URL
    private let maximumBytes: Int
    private var database: OpaquePointer?
    private var bytes = 0
    private(set) var pending = 0
    private(set) var losses: [String: Int] = [:]

    init(directory: URL, maximumBytes: Int = MemoryEventQueue.defaultBytes) {
        self.directory = directory
        self.maximumBytes = maximumBytes
    }

    deinit { close() }

    private var databaseURL: URL { directory.appendingPathComponent(Self.databaseName) }
    private var markerURL: URL { directory.appendingPathComponent(Self.markerName) }

    func open() throws {
        guard database == nil else { return }
        do {
            try prepare()
        } catch let failure as Failure where Self.isCorruption(failure) {
            try destroy()
            try prepare()
            try transaction { try count("queue_corrupt", 1) }
            try reload()
        }
        if FileManager.default.fileExists(atPath: markerURL.path) {
            do {
                try erase()
            } catch {
                close()
                throw error
            }
        }
    }

    func close() {
        if let database { sqlite3_close_v2(database) }
        database = nil
    }

    func commit(_ events: [PendingEvent], session: SessionUpdate, notes: [String: String]) throws -> Bool {
        var held = true
        try recovering {
            try transaction {
                var total = bytes
                for event in events {
                    guard event.body.count <= maximumBytes else {
                        try count("oversize", 1)
                        held = false
                        continue
                    }
                    if try !insert(event, after: &total) { held = false }
                }
                if case .save(let record) = session { try store(record) }
                for (name, value) in notes {
                    try run("INSERT OR REPLACE INTO notes (name, value) VALUES (?, ?)", [.text(name), .text(value)])
                }
            }
        }
        try reload()
        return held
    }

    /// How many candidates for eviction are read at a time.
    private static let candidates = 64

    /// False when the event cannot be held.
    private func insert(_ event: PendingEvent, after total: inout Int) throws -> Bool {
        let importance = Value.integer(Int64(event.importance.rawValue))
        var needed = total + event.body.count - maximumBytes
        // The events to give up, chosen before any is deleted: nothing goes when
        // all that may would not make enough room.
        var victims: [(sequence: Int64, bytes: Int64)] = []
        while needed > 0 {
            let found = try rows("SELECT sequence, bytes FROM events WHERE importance <= ? ORDER BY importance, sequence LIMIT ? OFFSET ?",
                                 [importance, .integer(Int64(Self.candidates)), .integer(Int64(victims.count))]) {
                (sequence: $0.integer(0), bytes: $0.integer(1))
            }
            guard !found.isEmpty else {
                try count("queue_full", 1)
                return false
            }
            for candidate in found where needed > 0 {
                victims.append(candidate)
                needed -= Int(candidate.bytes)
            }
        }
        for victim in victims {
            try run("DELETE FROM events WHERE sequence = ?", [.integer(victim.sequence)])
            total -= Int(victim.bytes)
        }
        if !victims.isEmpty { try count("queue_full", victims.count) }
        try run("INSERT INTO events (id, body, bytes, queued_at, attempt, next_at, importance) VALUES (?, ?, ?, ?, ?, ?, ?)", [
            .text(event.id), .blob(event.body), .integer(Int64(event.body.count)),
            .integer(event.queuedAt), .integer(Int64(event.attempt)), .integer(event.nextAt), importance
        ])
        total += event.body.count
        return true
    }

    private func store(_ record: SessionRecord?) throws {
        try run("DELETE FROM session")
        guard let record else { return }
        try run("INSERT INTO session (id, last_activity, background_since, crashed) VALUES (?, ?, ?, ?)", [
            .text(record.id), .integer(record.lastActivity), record.backgroundSince.map { .integer($0) } ?? .null,
            .integer(record.crashed ? 1 : 0)
        ])
    }

    func note(_ name: String) throws -> String? {
        try recovering {
            try rows("SELECT value FROM notes WHERE name = ?", [.text(name)]) { $0.text(0) }.first
        }
    }

    func session() throws -> SessionRecord? {
        try recovering {
            try rows("SELECT id, last_activity, background_since, crashed FROM session LIMIT 1") { row in
                SessionRecord(id: row.text(0), lastActivity: row.integer(1),
                              backgroundSince: row.isNull(2) ? nil : row.integer(2), crashed: row.integer(3) != 0)
            }.first
        }
    }

    private static let columns = "SELECT id, body, queued_at, attempt, next_at, importance FROM events"

    func due(at time: Int64, limit: Int) throws -> [PendingEvent] {
        try recovering {
            try rows(Self.columns + " WHERE next_at <= ? ORDER BY sequence LIMIT ?", [.integer(time), .integer(Int64(limit))], Self.event)
        }
    }

    func find(_ ids: [String]) throws -> [PendingEvent] {
        try recovering {
            try ids.flatMap { try rows(Self.columns + " WHERE id = ?", [.text($0)], Self.event) }
        }
    }

    private static func event(_ row: Row) -> PendingEvent {
        var event = PendingEvent(id: row.text(0), body: row.blob(1), queuedAt: row.integer(2),
                                 importance: Importance(rawValue: Int(row.integer(5))) ?? .ordinary)
        event.attempt = Int(row.integer(3))
        event.nextAt = row.integer(4)
        return event
    }

    func apply(_ changes: [QueueChange]) throws {
        try recovering {
            try transaction {
                for change in changes {
                    switch change {
                    case let .remove(id, code):
                        try run("DELETE FROM events WHERE id = ?", [.text(id)])
                        if let code, sqlite3_changes(database) > 0 { try count(code, 1) }
                    case let .lose(code, number):
                        try count(code, number)
                    case let .postpone(id, time, attempt):
                        try run("UPDATE events SET next_at = ?, attempt = COALESCE(?, attempt) WHERE id = ?",
                                [.integer(time), attempt.map { .integer(Int64($0)) } ?? .null, .text(id)])
                    }
                }
            }
        }
        try reload()
    }

    func expire(queuedAtOrBefore time: Int64) throws {
        try recovering {
            try transaction {
                try run("DELETE FROM events WHERE queued_at <= ?", [.integer(time)])
                let expired = Int(sqlite3_changes(database))
                if expired > 0 { try count("retention_expired", expired) }
            }
        }
        try reload()
    }

    func purge() throws {
        let wasOpen = database != nil
        // Nothing was ever written here.
        if !wasOpen, !FileManager.default.fileExists(atPath: directory.path) { return }
        // Recorded first, so that an interrupted purge resumes at the next open.
        let marked = FileManager.default.createFile(atPath: markerURL.path, contents: nil)
        do {
            if wasOpen {
                try erase()
            } else {
                try prepare()
                defer { close() }
                try erase()
            }
        } catch {
            // A database that refuses the deletion is removed as a whole.
            do {
                try destroy()
                if wasOpen { try prepare() }
            } catch {
                if !marked { _ = FileManager.default.createFile(atPath: markerURL.path, contents: nil) }
                close()
                throw error
            }
        }
    }

    /// Deletes every event of the open database, then the marker.
    private func erase() throws {
        try transaction {
            try run("DELETE FROM events")
            try run("DELETE FROM session")
            try run("DELETE FROM notes")
        }
        try run("PRAGMA wal_checkpoint(TRUNCATE)")
        try reload()
        if FileManager.default.fileExists(atPath: markerURL.path) { try file { try FileManager.default.removeItem(at: markerURL) } }
    }

    /// Removes the database files and the marker.
    private func destroy() throws {
        close()
        for suffix in ["", "-wal", "-shm", "-journal"] {
            let url = directory.appendingPathComponent(Self.databaseName + suffix)
            if FileManager.default.fileExists(atPath: url.path) { try file { try FileManager.default.removeItem(at: url) } }
        }
        if FileManager.default.fileExists(atPath: markerURL.path) { try file { try FileManager.default.removeItem(at: markerURL) } }
        bytes = 0
        pending = 0
    }

    private func file(_ operation: () throws -> Void) throws {
        do { try operation() } catch { throw Failure(code: 0) }
    }

    private func prepare() throws {
        try file {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
            // Queued reports are not restored onto another device.
            var url = directory
            var values = URLResourceValues()
            values.isExcludedFromBackup = true
            try url.setResourceValues(values)
        }
        var handle: OpaquePointer?
        var flags = SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_FULLMUTEX
        #if os(iOS)
        // Readable in the background once the device has been unlocked.
        flags |= SQLITE_OPEN_FILEPROTECTION_COMPLETEUNTILFIRSTUSERAUTHENTICATION
        #endif
        let result = sqlite3_open_v2(databaseURL.path, &handle, flags, nil)
        guard result == SQLITE_OK else {
            sqlite3_close_v2(handle)
            throw Failure(code: result & 0xFF)
        }
        database = handle
        do {
            sqlite3_busy_timeout(handle, Self.busyMilliseconds)
            try run("PRAGMA auto_vacuum = FULL")
            try run("PRAGMA journal_mode = WAL")
            try run("PRAGMA synchronous = FULL")
            try run("PRAGMA secure_delete = ON")
            try run("""
                CREATE TABLE IF NOT EXISTS events (
                    sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, body BLOB NOT NULL,
                    bytes INTEGER NOT NULL, queued_at INTEGER NOT NULL, attempt INTEGER NOT NULL, next_at INTEGER NOT NULL,
                    importance INTEGER NOT NULL DEFAULT 1)
                """)
            try addImportance()
            try run("CREATE INDEX IF NOT EXISTS events_importance ON events (importance, sequence, bytes)")
            try run("CREATE TABLE IF NOT EXISTS losses (reason TEXT PRIMARY KEY, count INTEGER NOT NULL)")
            try run("CREATE TABLE IF NOT EXISTS session (id TEXT NOT NULL, last_activity INTEGER NOT NULL, background_since INTEGER, crashed INTEGER NOT NULL)")
            try run("CREATE TABLE IF NOT EXISTS notes (name TEXT PRIMARY KEY, value TEXT NOT NULL)")
            try reload()
        } catch {
            close()
            throw error
        }
    }

    /// A queue written by an earlier version has no importance: its crashes and
    /// errors are recognized by their type, as written by this SDK.
    private func addImportance() throws {
        guard try rows("SELECT 1 FROM pragma_table_info('events') WHERE name = 'importance'", [], { _ in () }).isEmpty else { return }
        try transaction {
            try run("ALTER TABLE events ADD COLUMN importance INTEGER NOT NULL DEFAULT 1")
            for family in ["crash", "error"] {
                try run("UPDATE events SET importance = ? WHERE instr(body, ?) > 0", [
                    .integer(Int64(Importance.report.rawValue)), .blob(Array("\"event_type\":\"\(family).".utf8))
                ])
            }
        }
    }

    private static func isCorruption(_ failure: Failure) -> Bool {
        failure.code == SQLITE_CORRUPT || failure.code == SQLITE_NOTADB
    }

    /// A database found corrupt while in use is replaced; the failed operation
    /// is still reported.
    private func recovering<T>(_ operation: () throws -> T) throws -> T {
        do {
            return try operation()
        } catch let failure as Failure where Self.isCorruption(failure) {
            try destroy()
            try prepare()
            try transaction { try count("queue_corrupt", 1) }
            try reload()
            throw failure
        }
    }

    private func reload() throws {
        let totals = try rows("SELECT COUNT(*), COALESCE(SUM(bytes), 0) FROM events") { ($0.integer(0), $0.integer(1)) }
        pending = Int(totals.first?.0 ?? 0)
        bytes = Int(totals.first?.1 ?? 0)
        losses = Dictionary(uniqueKeysWithValues: try rows("SELECT reason, count FROM losses") { ($0.text(0), Int($0.integer(1))) })
    }

    private func count(_ reason: String, _ number: Int) throws {
        try run("INSERT INTO losses (reason, count) VALUES (?, ?) ON CONFLICT (reason) DO UPDATE SET count = count + excluded.count",
                [.text(reason), .integer(Int64(number))])
    }

    private func transaction(_ body: () throws -> Void) throws {
        try run("BEGIN IMMEDIATE")
        do {
            try body()
            try run("COMMIT")
        } catch {
            try? run("ROLLBACK")
            throw error
        }
    }

    // MARK: - Statements

    private enum Value {
        case null
        case integer(Int64)
        case text(String)
        case blob([UInt8])
    }

    private struct Row {
        let statement: OpaquePointer
        func integer(_ column: Int32) -> Int64 { sqlite3_column_int64(statement, column) }
        func isNull(_ column: Int32) -> Bool { sqlite3_column_type(statement, column) == SQLITE_NULL }
        func text(_ column: Int32) -> String {
            sqlite3_column_text(statement, column).map { String(cString: $0) } ?? ""
        }
        func blob(_ column: Int32) -> [UInt8] {
            guard let start = sqlite3_column_blob(statement, column) else { return [] }
            return Array(UnsafeRawBufferPointer(start: start, count: Int(sqlite3_column_bytes(statement, column))))
        }
    }

    private func run(_ sql: String, _ values: [Value] = []) throws {
        _ = try rows(sql, values) { _ in () }
    }

    private func rows<T>(_ sql: String, _ values: [Value] = [], _ read: (Row) -> T) throws -> [T] {
        guard let database else { throw Failure(code: SQLITE_MISUSE) }
        var prepared: OpaquePointer?
        let result = sqlite3_prepare_v2(database, sql, -1, &prepared, nil)
        guard result == SQLITE_OK, let statement = prepared else { throw Failure(code: result & 0xFF) }
        defer { sqlite3_finalize(statement) }
        // SQLite copies each bound value before the call returns.
        let transient = unsafeBitCast(-1, to: sqlite3_destructor_type.self)
        for (offset, value) in values.enumerated() {
            let index = Int32(offset + 1)
            let bound = switch value {
            case .null: sqlite3_bind_null(statement, index)
            case .integer(let number): sqlite3_bind_int64(statement, index, number)
            case .text(let text): sqlite3_bind_text(statement, index, text, -1, transient)
            case .blob(let bytes): bytes.withUnsafeBytes { sqlite3_bind_blob(statement, index, $0.baseAddress, Int32($0.count), transient) }
            }
            guard bound == SQLITE_OK else { throw Failure(code: bound & 0xFF) }
        }
        var output: [T] = []
        while true {
            switch sqlite3_step(statement) {
            case SQLITE_ROW: output.append(read(Row(statement: statement)))
            case SQLITE_DONE: return output
            case let code: throw Failure(code: code & 0xFF)
            }
        }
    }
}
