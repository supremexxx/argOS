package test.argos.sdk

import android.annotation.SuppressLint
import android.annotation.TargetApi
import android.app.ActivityManager
import android.app.ActivityManager.RunningAppProcessInfo
import android.app.Application
import android.app.ApplicationExitInfo
import android.content.Context
import android.os.Build

/**
 * The reasons Android recorded for the deaths of this application's processes,
 * from Android 11. Only the main process reads them, so that processes sharing a
 * queue do not report them twice. Descriptions are never read.
 */
// `RequiresApi` would add a dependency; the only caller checks the version.
@SuppressLint("UseRequiresApi")
@TargetApi(Build.VERSION_CODES.R)
internal class ExitDiagnostics(private val context: Context) : DiagnosticSource {
    private val activities = context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager

    override fun since(time: Long): List<Diagnostic> {
        if (Application.getProcessName() != context.applicationInfo.processName) return emptyList()
        return activities.getHistoricalProcessExitReasons(context.packageName, 0, LIMIT)
            .filter { it.timestamp > time }
            .mapNotNull(::diagnostic)
    }

    override fun remember(sessionId: String?) {
        activities.setProcessStateSummary(sessionId?.toByteArray(Charsets.UTF_8))
    }

    private fun diagnostic(exit: ApplicationExitInfo): Diagnostic? {
        val session = exit.processStateSummary?.toString(Charsets.UTF_8)?.takeIf(Formats::isUuid)
        fun found(crashed: Boolean, report: () -> CrashReport) = Diagnostic(exit.timestamp, session, crashed, report)
        return when (exit.reason) {
            ApplicationExitInfo.REASON_CRASH_NATIVE -> found(true) {
                // The description of the crash exists from Android 12.
                val stack = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                    trace(exit)?.let(Tombstone::faultingThread)
                } else {
                    null
                }
                report("crash.native", "fatal", "native", "faulting", stack)
            }
            ApplicationExitInfo.REASON_ANR -> found(true) {
                val stack = trace(exit)?.let { AnrTrace.mainThread(String(it, Charsets.UTF_8)) }
                report("crash.anr", "error", "anr", "main", stack)
            }
            // The system ends background processes as a matter of course.
            ApplicationExitInfo.REASON_LOW_MEMORY,
            ApplicationExitInfo.REASON_SIGNALED,
            ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE,
            ApplicationExitInfo.REASON_INITIALIZATION_FAILURE,
            -> if (exit.importance <= RunningAppProcessInfo.IMPORTANCE_FOREGROUND_SERVICE) {
                // The system's reason is certain, its meaning for the application is not.
                found(false) { report("crash.termination", "error", "termination", "main", null, "medium") }
            } else {
                null
            }
            // Uncaught exceptions are saved by the SDK itself, and the other
            // reasons are ordinary ends.
            else -> null
        }
    }

    private fun report(
        type: String,
        severity: String,
        category: String,
        thread: String,
        stack: Stack?,
        confidence: String = "high",
    ) = CrashReport(
        type = type,
        severity = severity,
        category = category,
        source = "exit_info",
        confidence = confidence,
        threads = if (stack == null || stack.frames.isEmpty()) emptyList() else listOf(CrashThread(thread, stack.frames)),
        modules = stack?.modules.orEmpty(),
    )

    private fun trace(exit: ApplicationExitInfo): ByteArray? = try {
        exit.traceInputStream?.use { Tombstone.read(it) }
    } catch (_: java.io.IOException) {
        null
    }

    private companion object {
        const val LIMIT = 16
    }
}
