package test.argos.sdk

import java.io.File
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test

/** Reads a shared file from the checkout. */
internal fun vectorFile(name: String): Map<*, *> {
    val bytes = File(System.getProperty("argos.vectors")!!, name).readBytes()
    return Json.parse(bytes, maximumDepth = 32)!!.value as Map<*, *>
}

class VectorTest {
    @Test fun privacyMatchesTheReference() = VectorRunner.privacy(vectorFile("privacy.json"))

    @Test fun deliveryMatchesTheReference() = VectorRunner.delivery(vectorFile("delivery.json"))

    @Test fun sessionsMatchTheReference() = VectorRunner.sessions(vectorFile("sessions.json"))

    @Test fun routesMatchTheReference() = VectorRunner.routes(vectorFile("routes.json"))

    @Test fun flowsMatchTheReference() = VectorRunner.flows(vectorFile("flows.json"))

    @Test fun tracesMatchTheReference() = VectorRunner.traces(vectorFile("traces.json"))

    @Test fun remoteConfigurationMatchesTheReference() = VectorRunner.remoteConfiguration(vectorFile("remote-config.json"))
}

class PrivacyLimitTest {
    private fun event(causes: Int): MutableMap<String, Any?> = linkedMapOf(
        "schema_version" to "1.0", "event_id" to "00000000-0000-4000-8000-000000000001",
        "event_type" to "error.handled", "timestamp" to "2026-12-01T10:00:00Z",
        "application" to mapOf("id" to "a", "release" to "1", "build" to "1", "platform" to "android", "environment" to "test"),
        "sdk" to mapOf("name" to "argos.kotlin", "version" to "0"),
        "payload" to mapOf(
            "type" to "E", "message" to CANARY, "handled" to true, "frames" to emptyList<Any>(),
            "causes" to List(causes) { mapOf("type" to CANARY) },
        ),
    )

    @Test fun filteredEventsAreBounded() {
        assertNotNull(PrivacyFilter.filter(event(5_000), PrivacyCatalog()))
        assertNull(PrivacyFilter.filter(event(15_000), PrivacyCatalog()))
        assertNull(PrivacyFilter.filter(event(140_000), PrivacyCatalog()))
    }

    @Test fun nonFiniteNumbersAreRefused() {
        val input = event(0)
        input["payload"] = (input["payload"] as Map<*, *>) +
            ("frames" to listOf(mapOf("function" to "f", "line" to Double.POSITIVE_INFINITY)))
        assertNull(PrivacyFilter.filter(input, PrivacyCatalog()))
    }

    @Test fun familiesNotYetImplementedAreRefused() {
        val input = event(0)
        input["event_type"] = "metrics.value"
        input["payload"] = mapOf("name" to "n")
        assertNull(PrivacyFilter.filter(input, PrivacyCatalog()))
    }

    @Test fun catalogLimits() {
        val full = List(100) { it.toString() }
        PrivacyCatalog(mapOf("payload.type" to full, "payload.category" to listOf("é".repeat(64))))
        for (labels in listOf(full + "x", listOf("é".repeat(65)))) {
            val failure = assertThrows(ArgosConfigurationException::class.java) {
                PrivacyCatalog(mapOf("payload.type" to labels))
            }
            assertEquals(ArgosConfigurationException.Reason.INVALID_CATALOG to "payload.type", failure.reason to failure.detail)
        }
    }
}

class JsonTest {
    private fun parse(text: String) = Json.parse(text.toByteArray(Charsets.UTF_8))

    @Test fun writesAsJsonStringifyDoes() {
        val value = mapOf(
            "a\"\\" to "\b\t\n\u000C\r\u0001\u001f/é😀",
            "n" to listOf(12.0, -0.5, 0.0, false, null),
        )
        val written = Json.encode(value)
        assertEquals(
            "{\"a\\\"\\\\\":\"\\b\\t\\n\\f\\r\\u0001\\u001f/é😀\",\"n\":[12,-0.5,0,false,null]}",
            String(written, Charsets.UTF_8),
        )
        assertEquals(value, parse(String(written, Charsets.UTF_8))!!.value)
    }

    @Test fun unpairedSurrogatesAreEscaped() {
        assertArrayEquals("\"\\ud800a\\udc00\"".toByteArray(), Json.encode("\uD800a\uDC00"))
        assertEquals("\uD800A", parse("\"\\ud800\\u0041\"")!!.value)
    }

    @Test fun keepsCanonicallyEquivalentTextApart() {
        assertEquals(2, (parse("{\"é\":1,\"e\u0301\":2}")!!.value as Map<*, *>).size)
    }

    @Test fun aNullValueIsNotAFailure() {
        assertNotNull(parse("null"))
        assertNull(parse("null")!!.value)
    }

    @Test fun refusesInvalidText() {
        val invalid = listOf(
            "", "{", "[1,]", "{\"a\":1,}", "{\"a\" 1}", "{a:1}", "01", "1.", ".5", "+1", "1e", "NaN", "Infinity", "1e999",
            "tru", "nulls", "\"open", "\"\\x\"", "\"\\u12\"", "\"\\ud800\\u12\"", "\"a\u0001b\"", "{\"a\":1,\"a\":2}",
            "{\"\\ud800\":1}", "1 2", "[] x", "'a'",
        )
        for (text in invalid) assertNull(text, parse(text))
    }

    @Test fun refusesInvalidBytes() {
        val invalid = listOf(
            byteArrayOf(-17, -69, -65, 0x31), byteArrayOf(0x22, -1, 0x22),
            byteArrayOf(0x22, -64, -81, 0x22), byteArrayOf(0x22, -19, -96, -128, 0x22),
        )
        for (bytes in invalid) assertNull(bytes.joinToString(), Json.parse(bytes))
    }

    @Test fun boundsNesting() {
        fun nested(depth: Int) = parse("[".repeat(depth) + "]".repeat(depth))
        assertNotNull(nested(10))
        assertNull(nested(11))
        assertNull(nested(100_000))
    }
}

class HttpDateTest {
    @Test fun httpDates() {
        val now = 784_111_000_000
        assertEquals(777_000.0, Delivery.retryAfterMilliseconds("Sun, 06 Nov 1994 08:49:37 GMT", now), 0.0)
        assertEquals(1_000.0, Delivery.retryAfterMilliseconds("Tue, 29 Feb 2028 00:00:00 GMT", 1_835_395_199_000), 0.0)
        assertEquals(0.0, Delivery.retryAfterMilliseconds("Sun, 06 Nov 1994 08:49:60 GMT", now), 0.0)
        assertEquals(0.0, Delivery.retryAfterMilliseconds(null, now), 0.0)
    }

    @Test fun timestamps() {
        for ((milliseconds, text) in listOf(
            0L to "1970-01-01T00:00:00.000Z",
            951_827_696_789 to "2000-02-29T12:34:56.789Z",
            -500L to "1969-12-31T23:59:59.500Z",
        )) {
            assertEquals(text, ArgosClient.timestamp(milliseconds))
            assertEquals(true, Formats.isUtcTimestamp(text))
        }
    }
}

class MemoryQueueTest {
    @Test fun dropsTheOldest() = QueueContract.dropsTheOldestEventsAndCountsLosses(MemoryEventQueue(10))

    @Test fun appliesChanges() = QueueContract.appliesChangesAndCountsEachLossOnce(MemoryEventQueue())

    @Test fun limitsAndExpires() = QueueContract.limitsAndExpires(MemoryEventQueue())

    @Test fun keepsTheSession() = QueueContract.keepsTheSessionWithItsEvents(MemoryEventQueue(10))

    @Test fun keepsNotes() = QueueContract.keepsNotesUntilAPurge(MemoryEventQueue())

    @Test fun givesUpTheLeastImportant() = QueueContract.makesRoomAtTheExpenseOfTheLeastImportant(MemoryEventQueue(10))

    @Test fun givesUpMany() = QueueContract.makesRoomForALargeEventAtTheExpenseOfMany(MemoryEventQueue(800))
}
