package test.argos.sdk

// Port of `protocol/contracts/v1/sessions.mjs`, checked against the shared
// vectors: a pure function of the previous state and one input. Times are Unix
// milliseconds.

/** What survives the process. */
internal data class SessionRecord(
    val id: String,
    val lastActivity: Long,
    val backgroundSince: Long?,
    val crashed: Boolean = false,
)

internal data class SessionState(val foreground: Boolean = false, val session: SessionRecord? = null)

internal enum class SessionInput { LAUNCH, FOREGROUND, BACKGROUND, START, END, SHUTDOWN, CAPTURE, CRASH, WITHDRAW }

/** An event the machine asks the SDK to record. */
internal data class SessionEvent(val type: String, val sessionId: String?, val at: Long, val payload: Map<String, String>)

internal object SessionMachine {
    val endReasons: List<String> = listOf("timeout", "interrupted", "manual", "shutdown")

    data class Rules(val automatic: Boolean = true, val timeout: Long = 30 * 60 * 1000L)

    data class Result(val state: SessionState, val events: List<SessionEvent>)

    /** [newId] is used only by the inputs that can start a session. */
    fun step(from: SessionState, input: SessionInput, now: Long, newId: () -> String, rules: Rules): Result {
        // Withdrawn consent forgets the session without reporting anything.
        if (input == SessionInput.WITHDRAW) return Result(SessionState(), emptyList())
        var foreground = from.foreground
        var session = from.session
        val events = ArrayList<SessionEvent>()
        fun emit(type: String, payload: Map<String, String>, at: Long = now) {
            events.add(SessionEvent(type, session?.id, at, payload))
        }
        fun end(value: String, reason: String, at: Long = now) {
            emit("session.end", mapOf("state" to value, "end_reason" to reason), at)
            session = null
        }
        fun begin() {
            session = SessionRecord(newId(), now, if (foreground) null else now)
            emit("session.start", mapOf("state" to "started"))
        }

        when (input) {
            // Collection begins: a session left by an earlier run was interrupted.
            SessionInput.LAUNCH -> session?.let {
                end(if (it.crashed) "crashed" else "unknown", "interrupted", it.lastActivity)
            }
            SessionInput.FOREGROUND -> if (!foreground) {
                foreground = true
                val since = session?.backgroundSince
                if (rules.automatic && since != null && now - since >= rules.timeout) end("ended", "timeout", since)
                val current = session
                if (current == null) {
                    if (rules.automatic) begin()
                } else if (current.backgroundSince != null) {
                    session = current.copy(backgroundSince = null, lastActivity = now)
                    emit("session.heartbeat", mapOf("state" to "resumed"))
                }
                emit("lifecycle.foreground", mapOf("transition" to "foreground"))
            }
            SessionInput.BACKGROUND -> if (foreground) {
                foreground = false
                session?.let {
                    session = it.copy(backgroundSince = now, lastActivity = now)
                    emit("session.heartbeat", mapOf("state" to "background"))
                }
                emit("lifecycle.background", mapOf("transition" to "background"))
            }
            SessionInput.START -> {
                if (session != null) end("ended", "manual")
                begin()
            }
            SessionInput.END -> if (session != null) end("ended", "manual")
            SessionInput.SHUTDOWN -> if (session != null) end("ended", "shutdown")
            SessionInput.CAPTURE, SessionInput.CRASH -> session = session?.let {
                it.copy(
                    lastActivity = maxOf(it.lastActivity, now),
                    crashed = it.crashed || input == SessionInput.CRASH,
                )
            }
            SessionInput.WITHDRAW -> {}
        }
        return Result(SessionState(foreground, session), events)
    }
}
