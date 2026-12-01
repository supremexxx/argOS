package test.argos.sdk

/** A crash or hang report, before the privacy filter. */
internal data class CrashReport(
    /** The event type, such as `crash.native`. */
    val type: String,
    val severity: String,
    val category: String,
    val source: String,
    val confidence: String,
    /** The faulting or blocked thread first. */
    val threads: List<CrashThread> = emptyList(),
    val modules: List<CrashModule> = emptyList(),
) {
    fun payload(): Map<String, Any> = mapOf(
        "category" to category,
        "source" to source,
        "confidence" to confidence,
        "threads" to threads.map { mapOf("id" to it.id, "frames" to it.frames) },
        "modules" to modules.map { module ->
            if (module.buildId == null) mapOf("name" to module.name) else mapOf("name" to module.name, "build_id" to module.buildId)
        },
    )
}

internal data class CrashThread(val id: String, val frames: List<Map<String, Any>>)

internal data class CrashModule(val name: String, val buildId: String?)

/** What the system recorded about an earlier process. */
internal class Diagnostic(
    val timestamp: Long,
    /** The session of the dead process, when it was remembered. */
    val sessionId: String?,
    /** Whether the session ended because of it. */
    val crashed: Boolean,
    /** Reads the details, which may be long. */
    val report: () -> CrashReport,
)

internal interface DiagnosticSource {
    /** What was recorded after [time], in Unix milliseconds. */
    fun since(time: Long): List<Diagnostic>

    /** Attaches a session to this process, so that a later report can name it. */
    fun remember(sessionId: String?)
}
