package test.argos.sdk

import android.database.Cursor
import android.database.DatabaseErrorHandler
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteDatabaseCorruptException
import java.io.File
import java.io.IOException

/**
 * The persistent queue: one SQLite database in a directory of its own. Removals
 * and their loss counts commit together, and deleted content is overwritten. A
 * marker file keeps a withdrawal of consent pending until the events are really
 * gone.
 */
internal class SqliteEventQueue(
    private val directory: File,
    private val maximumBytes: Int = EventQueue.DEFAULT_BYTES,
) : EventQueue {
    private var database: SQLiteDatabase? = null
    private var bytes = 0L
    override var pending: Int = 0
        private set
    override var losses: Map<String, Int> = emptyMap()
        private set

    private val databaseFile = File(directory, DATABASE_NAME)
    private val marker = File(directory, MARKER_NAME)

    override fun open() {
        if (database != null) return
        try {
            prepare()
        } catch (_: SQLiteDatabaseCorruptException) {
            replace()
        }
        if (marker.exists()) {
            try {
                erase()
            } catch (failure: Exception) {
                close()
                throw failure
            }
        }
    }

    override fun close() {
        database?.close()
        database = null
    }

    override fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String>): Boolean {
        var held = true
        recovering {
            transaction {
                var total = bytes
                for (event in events) {
                    if (event.body.size > maximumBytes) {
                        count("oversize", 1)
                        held = false
                    } else {
                        val after = insert(event, total)
                        if (after == null) held = false else total = after
                    }
                }
                if (session is SessionUpdate.Save) store(session.record)
                for ((name, value) in notes) {
                    opened().execSQL("INSERT OR REPLACE INTO notes (name, value) VALUES (?, ?)", arrayOf<Any>(name, value))
                }
            }
        }
        reload()
        return held
    }

    /** Returns the bytes held afterwards, or null when the event cannot be held. */
    private fun insert(event: PendingEvent, held: Long): Long? {
        var total = held
        var needed = total + event.body.size - maximumBytes
        // The events to give up, chosen before any is deleted: nothing goes when
        // all that may would not make enough room.
        val victims = ArrayList<Pair<Long, Long>>()
        while (needed > 0) {
            val found = rows(
                "SELECT sequence, bytes FROM events WHERE importance <= CAST(? AS INTEGER) ORDER BY importance, sequence " +
                    "LIMIT $CANDIDATES OFFSET ${victims.size}",
                arrayOf(event.importance.ordinal.toString()),
            ) { it.getLong(0) to it.getLong(1) }
            if (found.isEmpty()) {
                count("queue_full", 1)
                return null
            }
            for (candidate in found) {
                if (needed <= 0) break
                victims.add(candidate)
                needed -= candidate.second
            }
        }
        for ((sequence, size) in victims) {
            opened().execSQL("DELETE FROM events WHERE sequence = ?", arrayOf<Any>(sequence))
            total -= size
        }
        if (victims.isNotEmpty()) count("queue_full", victims.size)
        opened().execSQL(
            "INSERT INTO events (id, body, bytes, queued_at, attempt, next_at, importance) VALUES (?, ?, ?, ?, ?, ?, ?)",
            arrayOf<Any>(
                event.id, event.body, event.body.size, event.queuedAt, event.attempt, event.nextAt, event.importance.ordinal,
            ),
        )
        return total + event.body.size
    }

    private fun store(record: SessionRecord?) {
        opened().execSQL("DELETE FROM session")
        if (record == null) return
        opened().execSQL(
            "INSERT INTO session (id, last_activity, background_since, crashed) VALUES (?, ?, ?, ?)",
            arrayOf<Any?>(record.id, record.lastActivity, record.backgroundSince, if (record.crashed) 1 else 0),
        )
    }

    override fun note(name: String): String? = recovering {
        rows("SELECT value FROM notes WHERE name = ?", arrayOf(name)) { it.getString(0) }.firstOrNull()
    }

    override fun session(): SessionRecord? = recovering {
        rows("SELECT id, last_activity, background_since, crashed FROM session LIMIT 1") {
            SessionRecord(it.getString(0), it.getLong(1), if (it.isNull(2)) null else it.getLong(2), it.getInt(3) != 0)
        }.firstOrNull()
    }

    override fun due(time: Long, limit: Int): List<PendingEvent> = recovering {
        rows("$COLUMNS WHERE next_at <= ? ORDER BY sequence LIMIT $limit", arrayOf(time.toString()), ::event)
    }

    override fun find(ids: List<String>): List<PendingEvent> = recovering {
        ids.flatMap { rows("$COLUMNS WHERE id = ?", arrayOf(it), ::event) }
    }

    private fun event(row: Cursor): PendingEvent =
        PendingEvent(
            row.getString(0), row.getBlob(1), row.getLong(2), row.getInt(3), row.getLong(4),
            Importance.values().getOrElse(row.getInt(5)) { Importance.ORDINARY },
        )

    override fun apply(changes: List<QueueChange>) {
        recovering {
            transaction {
                for (change in changes) {
                    when (change) {
                        is QueueChange.Remove -> {
                            val removed = opened().delete("events", "id = ?", arrayOf(change.id))
                            if (removed > 0) change.lossCode?.let { count(it, 1) }
                        }
                        is QueueChange.Lose -> count(change.code, change.count)
                        is QueueChange.Postpone -> opened().execSQL(
                            "UPDATE events SET next_at = ?, attempt = COALESCE(?, attempt) WHERE id = ?",
                            arrayOf<Any?>(change.until, change.attempt, change.id),
                        )
                    }
                }
            }
        }
        reload()
    }

    override fun expire(time: Long) {
        recovering {
            transaction {
                val expired = opened().delete("events", "queued_at <= ?", arrayOf(time.toString()))
                if (expired > 0) count("retention_expired", expired)
            }
        }
        reload()
    }

    override fun purge() {
        val wasOpen = database != null
        // Nothing was ever written here.
        if (!wasOpen && !directory.exists()) return
        // Recorded first, so that an interrupted purge resumes at the next open.
        val marked = mark()
        try {
            if (wasOpen) {
                erase()
            } else {
                prepare()
                try {
                    erase()
                } finally {
                    close()
                }
            }
        } catch (_: Exception) {
            // A database that refuses the deletion is removed as a whole.
            try {
                destroy()
                if (wasOpen) prepare()
            } catch (failure: Exception) {
                if (!marked) mark()
                close()
                throw failure
            }
        }
    }

    private fun mark(): Boolean = try {
        marker.createNewFile() || marker.exists()
    } catch (_: IOException) {
        false
    }

    /** Deletes every event of the open database, then the marker. */
    private fun erase() {
        transaction {
            opened().execSQL("DELETE FROM events")
            opened().execSQL("DELETE FROM session")
            opened().execSQL("DELETE FROM notes")
        }
        reload()
        delete(marker)
    }

    /** Removes the database files and the marker. */
    private fun destroy() {
        close()
        for (suffix in listOf("", "-journal", "-wal", "-shm")) delete(File(directory, DATABASE_NAME + suffix))
        delete(marker)
        bytes = 0
        pending = 0
    }

    private fun delete(file: File) {
        if (file.exists() && !file.delete()) throw IOException("cannot delete a queue file")
    }

    private fun prepare() {
        if (!directory.isDirectory && !directory.mkdirs()) throw IOException("cannot create the queue directory")
        // The default handler deletes a damaged database without a trace; this
        // queue replaces it itself and counts the loss.
        val keep = DatabaseErrorHandler { }
        val opened = SQLiteDatabase.openDatabase(databaseFile.path, null, SQLiteDatabase.CREATE_IF_NECESSARY, keep)
        database = opened
        try {
            opened.disableWriteAheadLogging()
            pragma("auto_vacuum = FULL")
            // Android's default journal keeps old content after a commit.
            pragma("journal_mode = TRUNCATE")
            pragma("synchronous = FULL")
            pragma("secure_delete = ON")
            opened.execSQL(
                "CREATE TABLE IF NOT EXISTS events (sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, " +
                    "body BLOB NOT NULL, bytes INTEGER NOT NULL, queued_at INTEGER NOT NULL, attempt INTEGER NOT NULL, " +
                    "next_at INTEGER NOT NULL, importance INTEGER NOT NULL DEFAULT 1)",
            )
            addImportance()
            opened.execSQL("CREATE INDEX IF NOT EXISTS events_importance ON events (importance, sequence, bytes)")
            opened.execSQL("CREATE TABLE IF NOT EXISTS losses (reason TEXT PRIMARY KEY, count INTEGER NOT NULL)")
            opened.execSQL(
                "CREATE TABLE IF NOT EXISTS session (id TEXT NOT NULL, last_activity INTEGER NOT NULL, " +
                    "background_since INTEGER, crashed INTEGER NOT NULL)",
            )
            opened.execSQL("CREATE TABLE IF NOT EXISTS notes (name TEXT PRIMARY KEY, value TEXT NOT NULL)")
            reload()
        } catch (failure: Exception) {
            close()
            throw failure
        }
    }

    /**
     * A queue written by an earlier version has no importance: its crashes and
     * errors are recognized by their type, as written by this SDK.
     */
    private fun addImportance() {
        if (rows("PRAGMA table_info(events)") { it.getString(1) }.any { it == "importance" }) return
        transaction {
            opened().execSQL("ALTER TABLE events ADD COLUMN importance INTEGER NOT NULL DEFAULT 1")
            for (family in listOf("crash", "error")) {
                opened().execSQL(
                    "UPDATE events SET importance = ? WHERE instr(body, ?) > 0",
                    arrayOf<Any>(Importance.REPORT.ordinal, "\"event_type\":\"$family.".toByteArray(Charsets.UTF_8)),
                )
            }
        }
    }

    private fun replace() {
        destroy()
        prepare()
        transaction { count("queue_corrupt", 1) }
        reload()
    }

    /**
     * A database found corrupt while in use is replaced; the failed operation is
     * still reported.
     */
    private fun <T> recovering(operation: () -> T): T = try {
        operation()
    } catch (failure: SQLiteDatabaseCorruptException) {
        replace()
        throw failure
    }

    private fun opened(): SQLiteDatabase = database ?: throw IOException("the queue is closed")

    private fun pragma(statement: String) {
        opened().rawQuery("PRAGMA $statement", null).use { it.moveToFirst() }
    }

    private fun reload() {
        val totals = rows("SELECT COUNT(*), COALESCE(SUM(bytes), 0) FROM events") { it.getInt(0) to it.getLong(1) }.first()
        pending = totals.first
        bytes = totals.second
        losses = rows("SELECT reason, count FROM losses") { it.getString(0) to it.getInt(1) }.toMap()
    }

    // An upsert would need a newer SQLite than Android 6 carries.
    private fun count(reason: String, number: Int) {
        opened().execSQL("INSERT OR IGNORE INTO losses (reason, count) VALUES (?, 0)", arrayOf<Any>(reason))
        opened().execSQL("UPDATE losses SET count = count + ? WHERE reason = ?", arrayOf<Any>(number, reason))
    }

    private fun transaction(body: () -> Unit) {
        val database = opened()
        database.beginTransaction()
        try {
            body()
            database.setTransactionSuccessful()
        } finally {
            database.endTransaction()
        }
    }

    private fun <T> rows(sql: String, arguments: Array<String>? = null, read: (Cursor) -> T): List<T> =
        opened().rawQuery(sql, arguments).use { cursor ->
            val output = ArrayList<T>(cursor.count)
            while (cursor.moveToNext()) output.add(read(cursor))
            output
        }

    companion object {
        const val DATABASE_NAME = "queue.sqlite3"
        const val MARKER_NAME = "purge-pending"

        /** How many candidates for eviction are read at a time. */
        private const val CANDIDATES = 64
        private const val COLUMNS = "SELECT id, body, queued_at, attempt, next_at, importance FROM events"
    }
}
