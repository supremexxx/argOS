package test.argos.sdk

import java.io.IOException
import java.io.InterruptedIOException
import java.net.ConnectException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.util.concurrent.CancellationException
import javax.net.ssl.SSLHandshakeException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

private const val ADDRESS = "https://user:$CANARY@shop.test/items/42?token=$CANARY#$CANARY"

private class Traffic(change: (ArgosConfiguration) -> ArgosConfiguration = { it }) {
    val queue = MemoryEventQueue()
    var time = 1_796_119_200_000
    val client = ArgosClient(
        change(
            ArgosConfiguration(
                application, mapOf("payload.route" to listOf("/items/{item}", "/missing")), consent = true, captureNetwork = true,
            ),
        ),
        Parts(queue, now = { time }),
    ).also { it.start() }

    fun capture(url: String = ADDRESS) = client.captureRequest("GET", url, 1.0, status = 200)

    fun events(): List<Map<*, *>> = queue.due(Long.MAX_VALUE, 1000).map { parsed(it.body) }
}

class NetworkTest {
    @Test fun aRequestIsRecordedUnderItsTemplateOnly() {
        val traffic = Traffic()
        assertNotNull(traffic.client.captureRequest("post", ADDRESS, 12.5, status = 201, requestBytes = 3, responseBytes = 0))
        val event = traffic.events().single()
        assertEquals("network.request", event["event_type"])
        assertEquals(
            mapOf<String, Any>(
                "method" to "POST", "route" to "/items/{item}", "duration_ms" to 12.5, "status_code" to 201.0,
                "request_bytes" to 3.0, "response_bytes" to 0.0,
            ),
            event["payload"],
        )
        val stored = traffic.queue.due(Long.MAX_VALUE, 10).single()
        val text = String(stored.body, Charsets.UTF_8)
        assertTrue(CANARY !in text && "shop.test" !in text)
        assertEquals(Importance.MEASURE, stored.importance)
    }

    @Test fun aTimedRequestEndsOnce() {
        val traffic = Traffic()
        val request = traffic.client.startRequest("GET", "https://shop.test/other/$CANARY")
        assertNotNull(request.fail(SocketTimeoutException(CANARY)))
        assertNull(request.succeed(200))
        assertNull(request.fail(ArgosNetworkFailure.OTHER))
        val payload = traffic.events().single()["payload"] as Map<*, *>
        assertEquals(listOf("timeout", "/[redacted]", null), listOf(payload["failure_category"], payload["route"], payload["status_code"]))
    }

    @Test fun aRequestBelongsToTheConsentItBeganUnder() {
        val traffic = Traffic()
        val spanning = traffic.client.startRequest("GET", ADDRESS)
        traffic.client.setConsent(false)
        val without = traffic.client.startRequest("GET", ADDRESS)
        traffic.client.setConsent(true)
        assertNull(spanning.succeed(200))
        assertNull(without.succeed(200))
        assertNotNull(traffic.client.startRequest("GET", ADDRESS).succeed(200))
        assertEquals(1, traffic.events().size)
    }

    @Test fun failuresAreNamedFromTheKindOfException() {
        val expected = listOf(
            SocketTimeoutException() to ArgosNetworkFailure.TIMEOUT, UnknownHostException() to ArgosNetworkFailure.DNS,
            SSLHandshakeException("x") to ArgosNetworkFailure.TLS, ConnectException() to ArgosNetworkFailure.CONNECTION,
            CancellationException() to ArgosNetworkFailure.CANCELLED, InterruptedException() to ArgosNetworkFailure.CANCELLED,
            InterruptedIOException() to ArgosNetworkFailure.OTHER, IOException("timeout") to ArgosNetworkFailure.OTHER,
        )
        for ((error, failure) in expected) assertEquals(error.javaClass.name, failure, ArgosNetworkFailure.of(error))
    }

    @Test fun addressesAreReadWithoutTheirSecrets() {
        fun read(url: String) = RequestTarget.parse(url)?.let { it.origin to it.path }
        assertEquals("https://shop.test:443" to "/a", read("HTTPS://Shop.test/a?b=1"))
        assertEquals("http://shop.test:80" to "", read("http://shop.test"))
        assertEquals("http://shop.test:80" to "", read("http://shop.test?x=/a"))
        assertEquals("https://shop.test:8443" to "/a%20b/", read("https://a:b@shop.test:8443/a%20b/#c"))
        assertEquals("https://[::1]:443" to "/a", read("https://[::1]/a"))
        assertEquals("https://[::1]:81" to "/", read("https://[::1]:81/"))
        for (other in listOf("", "/items", "file:///items", "ftp://shop.test/a", "https:///a", "mailto:a@shop.test")) {
            assertNull(other, read(other))
        }
    }

    @Test fun nothingIsRecordedUnlessAsked() {
        val traffic = Traffic { it.copy(captureNetwork = false) }
        assertNull(traffic.capture())
        assertNull(traffic.client.startRequest("GET", ADDRESS).succeed(200))
        assertEquals(emptyList<Any>(), traffic.events())
        assertEquals(emptyMap<String, Int>(), traffic.client.status().losses)
    }

    @Test fun requestsThatDeliverToTheServerAreIgnored() {
        val traffic = Traffic {
            it.copy(destination = ArgosDestination("https://argos.test:8443", "argos_ingest_abcDEF012"))
        }
        assertNull(traffic.capture("https://ARGOS.test:8443/api/ingest/v1/envelopes?x=1"))
        assertNotNull(traffic.capture("https://argos.test:8443/items/1"))
        assertNotNull(traffic.capture("https://argos.test/api/ingest/v1/envelopes"))
    }

    @Test fun incompleteRequestsAreRefused() {
        val traffic = Traffic()
        val client = traffic.client
        assertNull(client.captureRequest("GET", ADDRESS, 1.0))
        assertNull(client.captureRequest("GET", ADDRESS, 1.0, status = 42))
        assertNull(client.captureRequest("GET", ADDRESS, -1.0, status = 200))
        assertNull(client.captureRequest("GET", ADDRESS, Double.POSITIVE_INFINITY, status = 200))
        assertNull(client.captureRequest("GET", ADDRESS, Double.NaN, status = 200))
        assertEquals(emptyList<Any>(), traffic.events())
    }

    @Test fun requestsOverTheLimitOfAMinuteAreCountedAsLost() {
        val traffic = Traffic { it.copy(networkEventsPerMinute = 2) }
        assertNotNull(traffic.capture())
        assertNotNull(traffic.capture())
        assertNull(traffic.capture())
        assertNull(traffic.capture())
        assertEquals(mapOf("rate_limited" to 2), traffic.client.status().losses)
        // Counted in the queue when the next minute begins.
        traffic.time += 60_000
        assertNotNull(traffic.capture())
        assertEquals(mapOf("rate_limited" to 2), traffic.queue.losses)
        assertEquals(mapOf("rate_limited" to 2), traffic.client.status().losses)
        // Other events are not limited.
        assertNotNull(traffic.client.captureLog(ArgosSeverity.INFO, "x"))
    }

    @Test fun lossesAreSavedAtShutdownAndForgottenWithConsent() {
        val saved = Traffic { it.copy(networkEventsPerMinute = 1) }
        repeat(3) { saved.capture() }
        saved.client.shutdown()
        assertEquals(mapOf("rate_limited" to 2), saved.queue.losses)
        val forgotten = Traffic { it.copy(networkEventsPerMinute = 1) }
        repeat(3) { forgotten.capture() }
        forgotten.client.setConsent(false)
        assertEquals(emptyMap<String, Int>(), forgotten.client.status().losses)
        assertNull(forgotten.capture())
    }

    @Test fun theLimitIsBounded() {
        for (limit in listOf(0, 6001)) {
            val failure = assertThrows(ArgosConfigurationException::class.java) { Traffic { it.copy(networkEventsPerMinute = limit) } }
            assertEquals(ArgosConfigurationException.Reason.INVALID_NETWORK_LIMIT, failure.reason)
        }
    }
}
