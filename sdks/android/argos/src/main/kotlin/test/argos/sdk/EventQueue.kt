package test.argos.sdk

/** What a full queue gives up first, from the least important. */
internal enum class Importance {
    /** Measures of the network and of performance. */
    MEASURE,
    ORDINARY,

    /** Crashes, hangs and errors. */
    REPORT;

    companion object {
        fun of(eventType: String): Importance = when (eventType.substringBefore('.')) {
            "crash", "error" -> REPORT
            "network", "performance", "trace", "sdk" -> MEASURE
            else -> ORDINARY
        }
    }
}

/** One filtered event waiting for delivery. [queuedAt] starts its retention. */
internal data class PendingEvent(
    val id: String,
    val body: ByteArray,
    val queuedAt: Long,
    val attempt: Int = 0,
    val nextAt: Long = queuedAt,
    val importance: Importance = Importance.ORDINARY,
) {
    override fun equals(other: Any?): Boolean = other is PendingEvent && id == other.id && body.contentEquals(other.body) &&
        queuedAt == other.queuedAt && attempt == other.attempt && nextAt == other.nextAt && importance == other.importance

    override fun hashCode(): Int = id.hashCode()
}

internal sealed class QueueChange {
    /** Removes an event; a code counts it as lost, if it was still there. */
    data class Remove(val id: String, val lossCode: String? = null) : QueueChange()

    /** A null attempt keeps the current one. */
    data class Postpone(val id: String, val until: Long, val attempt: Int? = null) : QueueChange()

    /** Counts events that never reached the queue. */
    data class Lose(val code: String, val count: Int) : QueueChange()
}

/** What a commit does to the stored session. */
internal sealed class SessionUpdate {
    object Keep : SessionUpdate()
    data class Save(val record: SessionRecord?) : SessionUpdate()
}

/**
 * Where filtered events wait, with the session that outlives the process. Only
 * the filter's output reaches [commit]. The client calls these functions one at
 * a time.
 */
internal interface EventQueue {
    /** Prepares the storage. Further calls change nothing. */
    fun open()

    /** Releases the storage. [purge] still works afterwards. */
    fun close()

    /**
     * Adds the events, updates the session and writes the notes, all or nothing.
     * A full queue drops events of the least importance first, the oldest among
     * them, and never one more important than the new event. False when an event
     * cannot be held and was counted as lost.
     */
    fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String> = emptyMap()): Boolean

    fun session(): SessionRecord?

    /** A value the client keeps with the queue. A purge forgets it. */
    fun note(name: String): String?

    /** Events whose next attempt is due, oldest first. */
    fun due(time: Long, limit: Int): List<PendingEvent>

    fun find(ids: List<String>): List<PendingEvent>

    /** Applies every change and its loss count, or none of them. */
    fun apply(changes: List<QueueChange>)

    /** Drops events queued at or before [time]. */
    fun expire(time: Long)

    /**
     * Discards every event, the session and the notes, opened or not. When it
     * throws, they may remain and nothing may be delivered until a later purge
     * succeeds.
     */
    fun purge()

    val pending: Int
    val losses: Map<String, Int>

    companion object {
        const val DEFAULT_BYTES = 10 * 1024 * 1024
    }
}

/** One event, leaving the session as it is. */
internal fun EventQueue.append(event: PendingEvent): Boolean = commit(listOf(event), SessionUpdate.Keep)

/** Bounded queue held in memory; its content is lost with the process. */
internal class MemoryEventQueue(private val maximumBytes: Int = EventQueue.DEFAULT_BYTES) : EventQueue {
    private val events = ArrayList<PendingEvent>()
    private val counts = LinkedHashMap<String, Int>()
    private var bytes = 0
    private var stored: SessionRecord? = null
    private val written = HashMap<String, String>()

    override fun session(): SessionRecord? = stored

    override fun note(name: String): String? = written[name]

    override fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String>): Boolean {
        val held = events.map { add(it) }
        if (session is SessionUpdate.Save) stored = session.record
        written.putAll(notes)
        return false !in held
    }

    override val pending: Int get() = events.size
    override val losses: Map<String, Int> get() = counts.toMap()

    override fun open() {}
    override fun close() {}

    private fun lose(reason: String, number: Int = 1) {
        counts[reason] = (counts[reason] ?: 0) + number
    }

    private fun add(event: PendingEvent): Boolean {
        if (event.body.size > maximumBytes) {
            lose("oversize")
            return false
        }
        var needed = bytes + event.body.size - maximumBytes
        if (needed > 0) {
            // Nothing is dropped when dropping all that may go would not do.
            if (events.filter { it.importance <= event.importance }.sumOf { it.body.size } < needed) {
                lose("queue_full")
                return false
            }
            while (needed > 0) {
                // The first of the least importance, as events are in order of arrival.
                val index = events.indices.minByOrNull { events[it].importance } ?: break
                val size = events.removeAt(index).body.size
                bytes -= size
                needed -= size
                lose("queue_full")
            }
        }
        events.add(event)
        bytes += event.body.size
        return true
    }

    override fun due(time: Long, limit: Int): List<PendingEvent> =
        events.asSequence().filter { it.nextAt <= time }.take(limit).toList()

    override fun find(ids: List<String>): List<PendingEvent> {
        val wanted = ids.toHashSet()
        return events.filter { it.id in wanted }
    }

    override fun apply(changes: List<QueueChange>) {
        for (change in changes) {
            when (change) {
                is QueueChange.Remove -> {
                    val index = events.indexOfFirst { it.id == change.id }
                    if (index < 0) continue
                    bytes -= events.removeAt(index).body.size
                    change.lossCode?.let { lose(it) }
                }
                is QueueChange.Postpone -> {
                    val index = events.indexOfFirst { it.id == change.id }
                    if (index < 0) continue
                    val event = events[index]
                    events[index] = event.copy(nextAt = change.until, attempt = change.attempt ?: event.attempt)
                }
                is QueueChange.Lose -> lose(change.code, change.count)
            }
        }
    }

    override fun expire(time: Long) {
        val expired = events.filter { it.queuedAt <= time }
        if (expired.isEmpty()) return
        events.removeAll { it.queuedAt <= time }
        bytes -= expired.sumOf { it.body.size }
        lose("retention_expired", expired.size)
    }

    override fun purge() {
        events.clear()
        bytes = 0
        stored = null
        written.clear()
    }
}

/**
 * Stands in when the persistent queue cannot be opened. Events are held in
 * memory, and a withdrawal of consent still reaches what is on disk.
 */
internal class FallbackEventQueue(
    private val persistent: EventQueue,
    private val memory: MemoryEventQueue = MemoryEventQueue(),
) : EventQueue by memory {
    override fun purge() {
        memory.purge()
        persistent.purge()
    }
}
