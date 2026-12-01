package test.argos.sdk

/** What a platform observes while the application is in the foreground. */
internal sealed class PerformanceSample {
    /** A frame that took [milliseconds]; it is slow beyond [budget]. */
    data class Frame(val milliseconds: Double, val budget: Double) : PerformanceSample()

    /** The memory the process holds, in bytes. */
    data class Memory(val bytes: Long) : PerformanceSample()

    object MemoryWarning : PerformanceSample()

    /** The first frame of this process, so long after its creation. */
    data class FirstFrame(val millisecondsSinceProcessStart: Long) : PerformanceSample()
}

internal interface PerformanceSource {
    /** How frames and memory are measured, as written in the events. */
    val frameMethod: String
    val memoryMethod: String

    /** Null when the system gives no memory warning that can be counted. */
    val warningMethod: String?

    /** Processor time the process has used. */
    val processorMilliseconds: Long

    /** A monotonic clock. */
    val uptimeMilliseconds: Long
    val memory: Long?

    /** Begins to follow the application, and returns how to stop following. */
    fun attach(): () -> Unit

    /** Observes until [stop], and never calls [observe] before returning. */
    fun start(observe: (PerformanceSample) -> Unit)

    fun stop()
}

/** One value to report. */
internal data class Measure(
    val type: String,
    val metric: String,
    val value: Double,
    val unit: String,
    val method: String,
    val milliseconds: Long,
) {
    fun payload(): Map<String, Any> = linkedMapOf(
        "metric" to metric, "value" to value, "unit" to unit, "method" to method, "period_ms" to milliseconds, "coverage" to 1,
    )

    companion object {
        val metrics = listOf("startup.cold", "frames.slow", "frames.frozen", "memory.peak", "memory.warnings", "cpu.usage")
        val units = listOf("ms", "%", "bytes", "1")
        const val STARTUP_METHOD = "process_to_first_frame"
        const val PROCESSOR_METHOD = "process_time"
        const val FRAME_METHOD = "frame_metrics"
        const val MEMORY_METHOD = "resident_set"
        const val WARNING_METHOD = "trim_memory"
        val methods = listOf(STARTUP_METHOD, PROCESSOR_METHOD, FRAME_METHOD, MEMORY_METHOD, WARNING_METHOD)

        fun startup(milliseconds: Long): Measure =
            Measure("performance.startup", "startup.cold", milliseconds.toDouble(), "ms", STARTUP_METHOD, milliseconds)
    }
}

/** Gathers one period in the foreground. Safe from any thread. */
internal class PerformancePeriod(private val started: Long, private val processorAtStart: Long) {
    private var frames = 0
    private var slow = 0
    private var frozen = 0
    private var peak: Long? = null
    private var warnings = 0

    @Synchronized
    fun add(sample: PerformanceSample) {
        when (sample) {
            is PerformanceSample.Frame -> {
                frames++
                if (sample.milliseconds > sample.budget) slow++
                if (sample.milliseconds > FROZEN) frozen++
            }
            is PerformanceSample.Memory -> peak = maxOf(peak ?: 0, sample.bytes)
            PerformanceSample.MemoryWarning -> warnings++
            // Reported at once, not with the period.
            is PerformanceSample.FirstFrame -> {}
        }
    }

    /** What the period says when it ends now. */
    @Synchronized
    fun measures(uptime: Long, processor: Long, source: PerformanceSource): List<Measure> {
        val milliseconds = uptime - started
        if (milliseconds < SHORTEST) return emptyList()
        val output = ArrayList<Measure>()
        fun add(type: String, metric: String, value: Double, unit: String, method: String) {
            val rounded = Math.round(value * 100) / 100.0
            output.add(Measure("performance.$type", metric, rounded, unit, method, milliseconds))
        }
        if (frames > 0) {
            add("render", "frames.slow", slow * 100.0 / frames, "%", source.frameMethod)
            add("render", "frames.frozen", frozen * 100.0 / frames, "%", source.frameMethod)
        }
        peak?.let { add("memory", "memory.peak", it.toDouble(), "bytes", source.memoryMethod) }
        source.warningMethod?.let { add("memory", "memory.warnings", warnings.toDouble(), "1", it) }
        val used = maxOf(0, processor - processorAtStart)
        add("cpu", "cpu.usage", used * 100.0 / milliseconds, "%", Measure.PROCESSOR_METHOD)
        return output
    }

    companion object {
        /** A shorter period says too little. */
        const val SHORTEST = 1000L

        /** A frame is frozen beyond this many milliseconds. */
        const val FROZEN = 700.0
    }
}
