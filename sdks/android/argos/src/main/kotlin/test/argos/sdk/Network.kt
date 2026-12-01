package test.argos.sdk

import java.net.SocketException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.util.Locale
import java.util.UUID
import java.util.concurrent.CancellationException
import java.util.concurrent.atomic.AtomicBoolean
import javax.net.ssl.SSLException

/** Why a request got no usable answer. */
public enum class ArgosNetworkFailure {
    TIMEOUT, DNS, CONNECTION, TLS, CANCELLED, OTHER;

    public companion object {
        /** The category of an exception of the platform. Its message is not read. */
        @JvmStatic
        public fun of(error: Throwable): ArgosNetworkFailure = when (error) {
            is SocketTimeoutException -> TIMEOUT
            is UnknownHostException -> DNS
            is SSLException -> TLS
            // Refused, unreachable and reset connections.
            is SocketException -> CONNECTION
            is CancellationException, is InterruptedException -> CANCELLED
            else -> OTHER
        }
    }
}

/**
 * One request being timed, from [ArgosClient.startRequest]. Only its first end
 * is recorded.
 */
public class ArgosRequest internal constructor(
    private val client: ArgosClient,
    private val method: String,
    /** Null when the request is not to be recorded. The address is not kept. */
    private val route: String?,
    /** The consent under which the request began. */
    private val epoch: Int,
    /** The trace the request belongs to. */
    private val span: ArgosSpan? = null,
) {
    private val started = System.nanoTime()
    private val ended = AtomicBoolean()

    /** An answer arrived, whatever its status. */
    @JvmOverloads
    public fun succeed(status: Int, requestBytes: Long? = null, responseBytes: Long? = null): UUID? =
        end(status, null, requestBytes, responseBytes)

    @JvmOverloads
    public fun fail(
        failure: ArgosNetworkFailure,
        status: Int? = null,
        requestBytes: Long? = null,
        responseBytes: Long? = null,
    ): UUID? = end(status, failure, requestBytes, responseBytes)

    public fun fail(error: Throwable): UUID? = fail(ArgosNetworkFailure.of(error))

    private fun end(status: Int?, failure: ArgosNetworkFailure?, requestBytes: Long?, responseBytes: Long?): UUID? {
        if (!ended.compareAndSet(false, true) || route == null) return null
        val milliseconds = (System.nanoTime() - started) / 1_000_000.0
        return client.record(
            NetworkCall(method, route, milliseconds, status, failure, requestBytes, responseBytes, span?.ids()?.takeIf { span.isSampled }),
            epoch,
        )
    }
}

/** A finished request, with its route already named. */
internal class NetworkCall(
    private val method: String,
    private val route: String,
    private val milliseconds: Double,
    private val status: Int?,
    private val failure: ArgosNetworkFailure?,
    private val requestBytes: Long?,
    private val responseBytes: Long?,
    /** The trace and span the request belongs to. */
    val ids: Pair<String, String>? = null,
) {
    /** Whether an answer or a failure is described. */
    val isComplete: Boolean
        get() = (answered != null || failure != null) && milliseconds >= 0 && !milliseconds.isInfinite()

    private val answered: Int? get() = status?.takeIf { it in 100..599 }

    val type: String get() = if (failure == null) "network.request" else "network.failure"

    fun payload(): Map<String, Any> {
        val payload = linkedMapOf<String, Any>(
            "method" to method, "route" to route, "duration_ms" to Math.round(milliseconds * 1000) / 1000.0,
        )
        answered?.let { payload["status_code"] = it }
        failure?.let { payload["failure_category"] = it.name.lowercase(Locale.US) }
        requestBytes?.takeIf { it >= 0 }?.let { payload["request_bytes"] = it }
        responseBytes?.takeIf { it >= 0 }?.let { payload["response_bytes"] = it }
        return payload
    }
}

/** Where a request goes. Credentials, query and fragment are left behind. */
internal class RequestTarget(val origin: String, val path: String) {
    companion object {
        /** Null for anything but a web address. */
        fun parse(url: String): RequestTarget? {
            val separator = url.indexOf("://")
            if (separator <= 0) return null
            val scheme = url.substring(0, separator).lowercase(Locale.US)
            if (scheme != "http" && scheme != "https") return null
            val rest = url.substring(separator + 3)
            val end = rest.indexOfFirst { it == '/' || it == '?' || it == '#' }.let { if (it < 0) rest.length else it }
            val authority = rest.substring(0, end).substringAfterLast('@')
            // An IPv6 address is written between brackets, with its own colons.
            val colon = authority.indexOf(':', startIndex = maxOf(authority.lastIndexOf(']'), 0))
            val host = if (colon < 0) authority else authority.substring(0, colon)
            if (host.isEmpty()) return null
            val port = if (colon < 0) null else authority.substring(colon + 1).toIntOrNull()
            val path = rest.substring(end).takeWhile { it != '?' && it != '#' }
            return RequestTarget("$scheme://${host.lowercase(Locale.US)}:${port ?: if (scheme == "https") 443 else 80}", path)
        }
    }
}
