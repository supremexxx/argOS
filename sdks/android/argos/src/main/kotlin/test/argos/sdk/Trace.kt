package test.argos.sdk

import java.util.Locale
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean

/** How a span ended. */
public enum class ArgosSpanStatus { UNSET, OK, ERROR }

internal object Tracing {
    /**
     * A trace is kept when the last twelve hexadecimal digits of its identifier,
     * read as a number, are below [rate] times 2^48: the same identifier gives the
     * same answer everywhere.
     */
    fun isSampled(traceId: String, rate: Double): Boolean {
        if (!(rate > 0)) return false
        if (rate >= 1) return true
        val digits = traceId.takeLast(12).toLongOrNull(16) ?: return false
        return digits.toDouble() < rate * 281_474_976_710_656.0
    }

    fun traceparent(traceId: String, spanId: String, sampled: Boolean): String =
        "00-$traceId-$spanId-${if (sampled) "01" else "00"}"
}

/**
 * A span, from [ArgosClient.startTrace] or [ArgosClient.startSpan]. The application
 * passes it where it wants a trace to continue, and adds [traceparent] to its
 * requests. Only its first end is recorded.
 */
public class ArgosSpan internal constructor(
    private val client: ArgosClient,
    private val name: String,
    public val traceId: String,
    public val spanId: String,
    private val parentId: String?,
    /** Whether the trace is kept. A child follows its parent. */
    public val isSampled: Boolean,
    /** The consent under which the span began, and whether it is recorded. */
    private val epoch: Int,
    private val recording: Boolean,
) {
    private val started = System.nanoTime()
    private val ended = AtomicBoolean()

    /** The `traceparent` header value for requests made within this span. */
    public val traceparent: String get() = Tracing.traceparent(traceId, spanId, isSampled)

    /** A span within this one. */
    public fun startSpan(name: String): ArgosSpan = client.startSpan(name, this)

    /** Ends the span and returns its event ID, or null when nothing was queued. */
    @JvmOverloads
    public fun end(status: ArgosSpanStatus = ArgosSpanStatus.UNSET): UUID? {
        if (!ended.compareAndSet(false, true)) return null
        val milliseconds = (System.nanoTime() - started) / 1_000_000.0
        return client.record(SpanCall(name, traceId, spanId, parentId, isSampled, recording, milliseconds, status), epoch)
    }

    internal fun ids(): Pair<String, String> = traceId to spanId
}

/** A finished span. */
internal class SpanCall(
    private val name: String,
    val traceId: String,
    val spanId: String,
    private val parentId: String?,
    val sampled: Boolean,
    val recording: Boolean,
    private val milliseconds: Double,
    private val status: ArgosSpanStatus,
) {
    fun payload(): Map<String, Any> {
        val payload = linkedMapOf<String, Any>(
            "name" to name, "duration_ms" to Math.round(milliseconds * 1000) / 1000.0,
            "status" to status.name.lowercase(Locale.US),
        )
        parentId?.let { payload["parent_span_id"] = it }
        return payload
    }
}

/**
 * A flow, from [ArgosClient.startFlow]. Close it with [complete] or [abandon]; a
 * flow left open is reported as abandoned, as inferred, once its session ends or
 * the application next starts.
 */
public class ArgosFlow internal constructor(
    private val client: ArgosClient,
    public val instanceId: String,
    private val epoch: Int,
) {
    /** Reaches a step. A step can be repeated, to go back. */
    public fun step(name: String): UUID? = client.advance(FlowInput.Step(instanceId, name), epoch)

    public fun complete(): UUID? = client.advance(FlowInput.Complete(instanceId), epoch)

    public fun abandon(): UUID? = client.advance(FlowInput.Abandon(instanceId), epoch)
}
