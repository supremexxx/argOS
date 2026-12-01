package test.argos.sdk

import java.io.IOException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

private class CheckoutError(cause: Throwable? = null) : RuntimeException(CANARY, cause)

private fun capture(catalog: Map<String, List<String>> = emptyMap(), body: (ArgosClient) -> Unit): Map<*, *> {
    val disk = Disk()
    body(client(disk, catalog = catalog))
    val written = disk.written.single()
    assertFalse(String(written, Charsets.UTF_8).contains(CANARY))
    return parsed(written)
}

private fun Map<*, *>.fields(key: String) = this[key] as Map<*, *>

private fun Map<*, *>.items(key: String) = (this[key] as List<*>).map { it as Map<*, *> }

class ErrorTest {
    @Test fun anErrorKeepsItsTypeStackAndCauses() {
        val catalog = mapOf(
            "payload.type" to listOf(CheckoutError::class.java.name),
            "payload.causes[].type" to listOf("java.io.IOException"),
            "payload.frames[].module" to listOf(ErrorTest::class.java.name),
            "payload.frames[].function" to listOf("anErrorKeepsItsTypeStackAndCauses"),
            "payload.frames[].file" to listOf("ErrorTest.kt"),
        )
        val error = CheckoutError(IOException(CANARY))
        val event = capture(catalog) { it.captureError(error) }
        assertEquals("error.handled", event["event_type"])
        val payload = event.fields("payload")
        assertEquals(CheckoutError::class.java.name, payload["type"])
        assertEquals("[redacted]", payload["message"])
        assertEquals(true, payload["handled"])
        val frames = payload.items("frames")
        assertEquals(minOf(error.stackTrace.size, 256), frames.size)
        assertEquals(ErrorTest::class.java.name, frames[0]["module"])
        assertEquals("anErrorKeepsItsTypeStackAndCauses", frames[0]["function"])
        assertEquals("ErrorTest.kt", frames[0]["file"])
        assertEquals(error.stackTrace[0].lineNumber.toDouble(), frames[0]["line"])
        // Unlisted frames are redacted and keep their place.
        assertTrue(frames.any { it["module"] == "[redacted]" })
        val cause = payload.items("causes").single()
        assertEquals("java.io.IOException", cause["type"])
        assertTrue(cause.items("frames").size in 1..32)
    }

    @Test fun anUnhandledErrorWithUnlistedLabelsIsRedacted() {
        val event = capture { it.captureError(CheckoutError(), handled = false) }
        assertEquals("error.exception", event["event_type"])
        assertEquals("[redacted]", event.fields("payload")["type"])
    }

    @Test fun causesAndFramesStayWithinOneEvent() {
        val long = "x".repeat(128)
        val stack = Array(400) { StackTraceElement(long, long, long, it) }
        var error: Throwable = RuntimeException()
        error.stackTrace = stack
        repeat(20) {
            error = RuntimeException(error)
            error.stackTrace = stack
        }
        val catalog = listOf("module", "function", "file").flatMap {
            listOf("payload.frames[].$it" to listOf(long), "payload.causes[].frames[].$it" to listOf(long))
        }.toMap()
        val payload = capture(catalog) { assertNotNull(it.captureError(error)) }.fields("payload")
        assertEquals(256, payload.items("frames").size)
        assertEquals(8, payload.items("causes").size)
        assertEquals(32, payload.items("causes")[0].items("frames").size)
    }

    @Test fun aCircularCauseChainEnds() {
        val first = RuntimeException()
        val second = RuntimeException(first)
        first.initCause(second)
        assertEquals(1, capture { it.captureError(first) }.fields("payload").items("causes").size)
    }

    @Test fun unknownLinesAndFilesAreOmitted() {
        val error = RuntimeException()
        error.stackTrace = arrayOf(StackTraceElement("a.B", "run", null, -2))
        val frame = capture { it.captureError(error) }.fields("payload").items("frames").single()
        assertEquals(setOf("module", "function"), frame.keys)
    }

    @Test fun anErrorThatCannotBeReadNeverThrows() {
        val error = object : RuntimeException() {
            override fun getStackTrace(): Array<StackTraceElement> = throw IllegalStateException()
        }
        assertNull(client().captureError(error))
    }

    /** The handler is installed once for the process, so one test covers it. */
    @Test fun anUncaughtExceptionIsSavedThenHandedOn() {
        val seen = ArrayList<Throwable>()
        Thread.setDefaultUncaughtExceptionHandler { _, error -> seen.add(error) }
        val disk = Disk()
        val client = ArgosClient(
            ArgosConfiguration(application, consent = true, captureUncaughtExceptions = true),
            Parts(disk),
        )
        client.start()
        val error = CheckoutError()
        Thread.getDefaultUncaughtExceptionHandler()!!.uncaughtException(Thread.currentThread(), error)
        val event = parsed(disk.written.single())
        assertEquals("error.exception" to "fatal", event["event_type"] to event["severity"])
        assertEquals(false, event.fields("payload")["handled"])
        assertEquals(listOf<Throwable>(error), seen)
        client.shutdown()
        Thread.getDefaultUncaughtExceptionHandler()!!.uncaughtException(Thread.currentThread(), error)
        assertEquals(1, disk.written.size)
        assertEquals(2, seen.size)
    }
}

class DestinationTest {
    private val key = "argos_ingest_abcDEF012-_"

    private fun destination(endpoint: String, collectionKey: String = key, certificates: List<ByteArray> = emptyList()) =
        Destination(ArgosDestination(endpoint, collectionKey, certificates))

    private fun refused(reason: ArgosConfigurationException.Reason, body: () -> Unit) {
        assertEquals(reason, assertThrows(ArgosConfigurationException::class.java) { body() }.reason)
    }

    @Test fun thePathOfTheEndpointIsReplaced() {
        val built = destination("https://Example.test:8444/ignored?token=x#y")
        assertEquals("https://Example.test:8444/api/ingest/v1/envelopes", built.url.toString())
        assertEquals("https://example.test:8444", built.origin)
        assertEquals("https://example.test:443", destination("https://example.test").origin)
    }

    @Test fun onlyPlainHttpsEndpointsAreAccepted() {
        for (endpoint in listOf("http://example.test", "https://user:secret@example.test", "https://", "example.test", "file:///tmp/x", "a b")) {
            refused(ArgosConfigurationException.Reason.INVALID_ENDPOINT) { destination(endpoint) }
        }
    }

    @Test fun onlyCollectionKeysAreAccepted() {
        for (value in listOf("", "argos_ingest_", "argos_abc", "argos_ingest_a b", "argos_ingest_a\r\nX: y", "argos_ingest_é", "$key\n")) {
            refused(ArgosConfigurationException.Reason.INVALID_COLLECTION_KEY) { destination("https://example.test", value) }
        }
    }

    @Test fun certificatesMustBeDer() {
        for (certificate in listOf(ByteArray(0), "not a certificate".toByteArray(), "-----BEGIN CERTIFICATE-----".toByteArray())) {
            refused(ArgosConfigurationException.Reason.INVALID_CERTIFICATE) {
                destination("https://example.test", certificates = listOf(certificate))
            }
        }
    }

    @Test fun eachDestinationHasItsOwnQueue() {
        val root = java.io.File("root")
        val first = QueueDirectory.standard(root, "https://a.test:443", application)
        assertEquals(first, QueueDirectory.standard(root, "https://a.test:443", application.copy(release = "2.0")))
        assertFalse(first == QueueDirectory.standard(root, "https://b.test:443", application))
        assertFalse(first == QueueDirectory.standard(root, "https://a.test:443", application.copy(environment = "production")))
    }

    @Test fun oneClientHoldsAQueueAtATime() {
        val path = java.io.File("claimed")
        val first = QueueDirectory.claim(path)
        refused(ArgosConfigurationException.Reason.QUEUE_IN_USE) { QueueDirectory.claim(path) }
        first.release()
        QueueDirectory.claim(path).release()
        assertNotNull(first)
    }
}
