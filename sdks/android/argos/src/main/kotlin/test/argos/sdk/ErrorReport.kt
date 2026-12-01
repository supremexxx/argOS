package test.argos.sdk

import java.util.Collections
import java.util.IdentityHashMap

/**
 * Builds unfiltered error payloads. Messages are never read: the privacy filter
 * would replace them anyway.
 */
internal object ErrorReport {
    const val CAUSE_LIMIT = 8
    const val FRAME_LIMIT = 256

    // Eight causes together hold no more frames than the error itself, which
    // keeps a report within the size of one event.
    const val CAUSE_FRAME_LIMIT = 32

    fun payload(error: Throwable, handled: Boolean): Map<String, Any?> {
        val causes = ArrayList<Any?>()
        val seen: MutableSet<Throwable> = Collections.newSetFromMap(IdentityHashMap())
        seen.add(error)
        var next = error.cause
        while (next != null && causes.size < CAUSE_LIMIT && seen.add(next)) {
            causes.add(mapOf("type" to next.javaClass.name, "frames" to frames(next, CAUSE_FRAME_LIMIT)))
            next = next.cause
        }
        return mapOf(
            "type" to error.javaClass.name,
            "message" to "",
            "handled" to handled,
            "frames" to frames(error, FRAME_LIMIT),
            "causes" to causes,
        )
    }

    private fun frames(error: Throwable, limit: Int): List<Map<String, Any>> = frames(error.stackTrace, limit)

    /** The declaring class as the module, with the method, file and line. */
    fun frames(stack: Array<StackTraceElement>, limit: Int): List<Map<String, Any>> = stack.take(limit).map { element ->
        val frame = LinkedHashMap<String, Any>()
        if (element.className.isNotEmpty()) frame["module"] = element.className
        if (element.methodName.isNotEmpty()) frame["function"] = element.methodName
        element.fileName?.takeIf { it.isNotEmpty() }?.let { frame["file"] = it }
        // Negative numbers mark unknown lines and native methods.
        if (element.lineNumber >= 0) frame["line"] = element.lineNumber
        frame
    }.filter { it.containsKey("module") || it.containsKey("function") || it.containsKey("file") }
}
