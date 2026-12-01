package test.argos.sdk

// Port of `protocol/contracts/v1/acknowledgment.mjs`: pure decisions about one
// request. Nothing here sends or stores. Times are Unix milliseconds.

internal object Delivery {
    const val TIMEOUT_MILLISECONDS = 15_000L
    const val FLUSH_MILLISECONDS = 30_000L
    const val RETENTION_MILLISECONDS = 7 * 24 * 3600 * 1000L
    const val ACKNOWLEDGMENT_BYTES = 64 * 1024
    const val BATCH_EVENTS = 100
    private const val SAFE_INTEGER = 9_007_199_254_740_991L

    data class Entry(val eventId: String, val queuedAt: Long)

    /** The events of one request, taken from the queue of one project and key. */
    data class Snapshot(val envelopeId: String, val entries: List<Entry>)

    /** An HTTP answer. A transport failure or timeout has no response. */
    class Response(val status: Int, val body: ByteArray = ByteArray(0), val retryAfter: String? = null)

    enum class Action(val code: String) {
        ACK("ack"), LOSS("loss"), RETRY("retry"), ISOLATE("isolate"), SPLIT("split"), HOLD("hold"),
        AWAIT_EXPIRY("await_expiry"), SUSPEND_KEY("suspend_key"), CHECK_ENCODING("check_encoding"),
    }

    data class Decision(
        val eventId: String,
        val action: Action,
        val code: String? = null,
        val retryAt: Long? = null,
        val expiresAt: Long? = null,
    )

    /** [batches] are the groups of event IDs to send after a request that was too large. */
    data class Plan(val decisions: List<Decision>, val batches: List<List<String>>)

    class Failure(val code: String) : IllegalArgumentException(code)

    private class Row(val status: String, val code: String?)

    fun plan(snapshot: Snapshot, response: Response?, attempt: Int, now: Long, random: Double): Plan {
        val safe = -SAFE_INTEGER..SAFE_INTEGER
        if (!Formats.isUuid(snapshot.envelopeId) || snapshot.entries.size !in 1..BATCH_EVENTS || now !in safe ||
            attempt < 0 || snapshot.entries.any { !Formats.isUuid(it.eventId) || it.queuedAt !in safe }
        ) {
            throw Failure("invalid_snapshot")
        }
        if (!(random >= 0 && random <= 1)) throw Failure("invalid_jitter")

        val seen = HashSet<String>()
        val repeated = snapshot.entries.filter { !seen.add(it.eventId) }.map { it.eventId }.toHashSet()
        val rows = if (response?.status == 200) rows(response.body, snapshot.envelopeId) else emptyMap()
        val nominal = minOf(300_000, 2000 shl minOf(attempt, 8)).toDouble()
        var delay = Math.ceil(nominal * (0.5 + random / 2))
        if (response != null && (response.status == 429 || response.status == 503)) {
            delay = maxOf(delay, retryAfterMilliseconds(response.retryAfter, now))
        }

        val decisions = snapshot.entries.map { entry ->
            val id = entry.eventId
            val (action, code) = if (id in repeated) {
                Action.ISOLATE to null
            } else {
                decide(response?.status, rows[id], snapshot.entries.size == 1)
            }
            if (action == Action.ACK || action == Action.LOSS) return@map Decision(id, action, code)
            val expiresAt = entry.queuedAt + RETENTION_MILLISECONDS
            when {
                expiresAt <= now -> Decision(id, Action.LOSS, "retention_expired")
                action != Action.RETRY -> Decision(id, action, expiresAt = expiresAt)
                now + delay >= expiresAt -> Decision(id, Action.AWAIT_EXPIRY, expiresAt = expiresAt)
                else -> Decision(id, action, retryAt = now + delay.toLong(), expiresAt = expiresAt)
            }
        }
        val ids = decisions.filter { it.action == Action.SPLIT }.map { it.eventId }
        return Plan(decisions, halves(ids))
    }

    fun halves(ids: List<String>): List<List<String>> {
        val middle = (ids.size + 1) / 2
        return listOf(ids.take(middle), ids.drop(middle)).filter { it.isNotEmpty() }
    }

    private fun decide(status: Int?, row: Row?, singleton: Boolean): Pair<Action, String?> = when {
        status == 200 -> when (row?.status) {
            "accepted", "duplicate" -> Action.ACK to row.status
            "rejected_permanent" -> Action.LOSS to row.code
            else -> Action.RETRY to null
        }
        status == 400 || status == 422 -> Action.ISOLATE to null
        status == 401 || status == 403 -> Action.SUSPEND_KEY to null
        status == 413 -> if (singleton) Action.LOSS to "oversize" else Action.SPLIT to null
        status == 415 -> Action.CHECK_ENCODING to null
        status == null || status == 429 || status in 500..599 -> Action.RETRY to null
        else -> Action.HOLD to null
    }

    /**
     * Valid rows by event ID. An ID that appears twice maps to null, so it cannot
     * authorize a removal.
     */
    private fun rows(body: ByteArray, envelopeId: String): Map<String, Row?> {
        if (body.size > ACKNOWLEDGMENT_BYTES) return emptyMap()
        val header = Json.parseObject(body) ?: return emptyMap()
        val results = header["results"] as? List<*> ?: return emptyMap()
        if (header["envelope_id"] != envelopeId || results.size > BATCH_EVENTS) return emptyMap()
        val byId = HashMap<String, Row?>()
        for (result in results) {
            val fields = result as? Map<*, *> ?: continue
            val id = fields["event_id"] as? String ?: continue
            if (!Formats.isUuid(id)) continue
            byId[id] = if (byId.containsKey(id)) null else row(fields)
        }
        return byId
    }

    private val rowFields = setOf("event_id", "status", "durable", "code")
    private val permanentCodes = setOf("id_conflict", "invalid_event", "oversize")

    private fun row(fields: Map<*, *>): Row? {
        if (!rowFields.containsAll(fields.keys)) return null
        val status = fields["status"] as? String ?: return null
        val durable = fields.containsKey("durable")
        val code = fields["code"] as? String
        val valid = when (status) {
            "accepted", "duplicate" -> fields["durable"] == true && !fields.containsKey("code")
            "rejected_permanent" -> !durable && code in permanentCodes
            "retryable" -> !durable && !fields.containsKey("code")
            else -> false
        }
        return if (valid) Row(status, code) else null
    }

    /** Delta seconds or an IMF-fixdate; anything else counts as no wait. */
    fun retryAfterMilliseconds(header: String?, now: Long): Double {
        val value = header?.trim { it.isWhitespace() || it == '\uFEFF' } ?: return 0.0
        if (value.isEmpty()) return 0.0
        if (value.all { it in '0'..'9' }) return value.toDouble() * 1000
        val date = httpDateMilliseconds(value) ?: return 0.0
        return maxOf(0.0, (date - now).toDouble())
    }

    private val httpDate = Regex(
        "(Sun|Mon|Tue|Wed|Thu|Fri|Sat), ([0-9]{2}) (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) " +
            "([0-9]{4}) ([0-9]{2}):([0-9]{2}):([0-9]{2}) GMT",
    )
    private val months = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
    private val weekdays = listOf("Thu", "Fri", "Sat", "Sun", "Mon", "Tue", "Wed")

    /** `Sun, 06 Nov 1994 08:49:37 GMT`, with the weekday that matches the date. */
    private fun httpDateMilliseconds(value: String): Long? {
        val parts = httpDate.matchEntire(value)?.groupValues ?: return null
        val day = parts[2].toInt()
        val month = months.indexOf(parts[3]) + 1
        val year = parts[4].toInt()
        val hour = parts[5].toInt()
        val minute = parts[6].toInt()
        val second = parts[7].toInt()
        if (hour > 23 || minute > 59 || second > 59 || day !in 1..Formats.daysIn(month, year)) return null
        // Days since 1970-01-01 in the proleptic Gregorian calendar.
        val shifted = (if (month <= 2) year - 1 else year).toLong()
        val era = Math.floorDiv(shifted, 400L)
        val yearOfEra = shifted - era * 400
        val dayOfYear = (153 * ((month + 9) % 12) + 2) / 5 + day - 1
        val days = era * 146_097 + yearOfEra * 365 + yearOfEra / 4 - yearOfEra / 100 + dayOfYear - 719_468
        if (parts[1] != weekdays[(((days % 7) + 7) % 7).toInt()]) return null
        return (days * 86_400 + hour * 3600 + minute * 60 + second) * 1000
    }
}
