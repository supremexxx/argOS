package test.argos.sdk

import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.URI
import java.net.URL
import java.security.KeyStore
import java.security.cert.Certificate
import java.security.cert.CertificateFactory
import java.util.Timer
import java.util.TimerTask
import java.util.zip.GZIPOutputStream
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.TrustManagerFactory

/**
 * Sends one envelope. Null stands for a network failure, a refused certificate,
 * a timeout or a cancelled request.
 */
internal interface Transport {
    fun send(body: ByteArray, compressed: Boolean): Delivery.Response?

    /** Reads a route of the destination with the collection key. */
    fun get(path: String): Delivery.Response? = null

    /** Cancels what is in flight, from any thread and without blocking. */
    fun cancel()

    /** Cancels what is in flight. Nothing can be sent afterwards. */
    fun invalidate()
}

internal object Gzip {
    fun compress(input: ByteArray): ByteArray {
        val output = ByteArrayOutputStream()
        GZIPOutputStream(output).use { it.write(input) }
        return output.toByteArray()
    }
}

/** A validated destination. */
internal class Destination(settings: ArgosDestination) {
    val url: URL
    val origin: String

    /** An address on this destination's server. */
    fun url(path: String): URL = URL(url.protocol, url.host, url.port, path)

    val key: String = settings.collectionKey
    val anchors: List<Certificate>

    init {
        fun refuse(reason: ArgosConfigurationException.Reason): Nothing = throw ArgosConfigurationException(reason)
        val endpoint = try {
            URI(settings.endpoint).parseServerAuthority()
        } catch (_: Exception) {
            refuse(ArgosConfigurationException.Reason.INVALID_ENDPOINT)
        }
        val host = endpoint.host
        if (!"https".equals(endpoint.scheme, ignoreCase = true) || host.isNullOrEmpty() || endpoint.rawUserInfo != null) {
            refuse(ArgosConfigurationException.Reason.INVALID_ENDPOINT)
        }
        // The key goes into a header, so only its own alphabet is accepted.
        if (!collectionKey.matches(key)) refuse(ArgosConfigurationException.Reason.INVALID_COLLECTION_KEY)
        anchors = settings.trustedCertificates.map { der ->
            try {
                require(der.isNotEmpty() && der[0] == SEQUENCE)
                CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(der))
            } catch (_: Exception) {
                refuse(ArgosConfigurationException.Reason.INVALID_CERTIFICATE)
            }
        }
        url = URL("https", host, endpoint.port, PATH)
        origin = "https://${host.lowercase()}:${if (endpoint.port < 0) 443 else endpoint.port}"
    }

    companion object {
        const val PATH = "/api/ingest/v1/envelopes"
        private const val SEQUENCE: Byte = 0x30
        private val collectionKey = Regex("argos_ingest_[A-Za-z0-9_-]+")
    }
}

/**
 * HTTPS delivery without redirects or cache, reading at most 64 KiB of each
 * answer.
 */
internal class HttpsTransport(private val destination: Destination) : Transport {
    private val authorities: SSLSocketFactory? = destination.anchors.takeIf { it.isNotEmpty() }?.let(::trusting)
    private val timer = Timer("argos-timeout", true)
    private val lock = Any()

    // `lock` guards the two properties below.
    private var active: HttpsURLConnection? = null
    private var closed = false

    /** Only the supplied authorities count; the host name is still checked. */
    private fun trusting(anchors: List<Certificate>): SSLSocketFactory {
        val store = KeyStore.getInstance(KeyStore.getDefaultType())
        store.load(null, null)
        anchors.forEachIndexed { index, certificate -> store.setCertificateEntry("argos-$index", certificate) }
        val trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
        trust.init(store)
        val context = SSLContext.getInstance("TLS")
        context.init(null, trust.trustManagers, null)
        return context.socketFactory
    }

    override fun send(body: ByteArray, compressed: Boolean): Delivery.Response? =
        exchange(destination.url, "POST", body, compressed)

    override fun get(path: String): Delivery.Response? = exchange(destination.url(path), "GET", null, false)

    private fun exchange(url: URL, method: String, body: ByteArray?, compressed: Boolean): Delivery.Response? {
        var connection: HttpsURLConnection? = null
        var deadline: TimerTask? = null
        return try {
            val opened = url.openConnection() as HttpsURLConnection
            connection = opened
            synchronized(lock) {
                if (closed) return null
                active = opened
                deadline = disconnectAfter(opened, Delivery.TIMEOUT_MILLISECONDS)
            }
            authorities?.let { opened.sslSocketFactory = it }
            // The collection key stays with its endpoint.
            opened.instanceFollowRedirects = false
            opened.connectTimeout = Delivery.TIMEOUT_MILLISECONDS.toInt()
            opened.readTimeout = Delivery.TIMEOUT_MILLISECONDS.toInt()
            opened.useCaches = false
            opened.requestMethod = method
            opened.setRequestProperty("Authorization", "Bearer " + destination.key)
            if (body == null) {
                opened.setRequestProperty("Accept", "application/json")
            } else {
                opened.doOutput = true
                opened.setRequestProperty("Content-Type", "application/json")
                if (compressed) opened.setRequestProperty("Content-Encoding", "gzip")
                opened.setFixedLengthStreamingMode(body.size)
                opened.outputStream.use { it.write(body) }
            }
            val status = opened.responseCode
            if (status < 0) return null
            val stream = if (status < 400) opened.inputStream else opened.errorStream
            Delivery.Response(status, stream?.use(::bounded) ?: ByteArray(0), opened.getHeaderField("Retry-After"))
        } catch (_: Exception) {
            null
        } finally {
            deadline?.cancel()
            synchronized(lock) { if (active === connection) active = null }
            connection?.disconnect()
        }
    }

    /** An oversized answer loses its body, so that it acknowledges nothing. */
    private fun bounded(stream: InputStream): ByteArray {
        val output = ByteArrayOutputStream()
        val chunk = ByteArray(4096)
        while (true) {
            val read = stream.read(chunk)
            if (read < 0) return output.toByteArray()
            if (output.size() + read > Delivery.ACKNOWLEDGMENT_BYTES) return ByteArray(0)
            output.write(chunk, 0, read)
        }
    }

    // Closing a connection may touch the network, which Android forbids on the
    // main thread, so it happens on the timer's thread.
    private fun disconnectAfter(connection: HttpsURLConnection, milliseconds: Long): TimerTask {
        val task = object : TimerTask() {
            override fun run() = connection.disconnect()
        }
        timer.schedule(task, milliseconds)
        return task
    }

    override fun cancel() {
        synchronized(lock) {
            val connection = active ?: return
            if (!closed) disconnectAfter(connection, 0)
        }
    }

    override fun invalidate() {
        synchronized(lock) {
            if (closed) return
            active?.let { disconnectAfter(it, 0) }
            closed = true
            // Lets the pending disconnection run, then ends the thread.
            timer.schedule(
                object : TimerTask() {
                    override fun run() = timer.cancel()
                },
                0,
            )
        }
    }
}
