package test.argos.sdk

import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Answers each read of the configuration from a script. */
private class Server : Transport {
    private val answers = ArrayDeque<Delivery.Response?>()
    val requests = ArrayList<String>()

    fun answer(vararg given: Delivery.Response?) = answers.addAll(given)

    override fun send(body: ByteArray, compressed: Boolean): Delivery.Response? = null

    override fun get(path: String): Delivery.Response? {
        requests.add(path)
        return answers.removeFirstOrNull()
    }

    override fun cancel() {}

    override fun invalidate() {}
}

private fun document(version: Int, changes: String = "") =
    Delivery.Response(200, """{"schema_version":"1.0","version":$version$changes}""".toByteArray())

private class Stub : PerformanceSource {
    override val frameMethod = Measure.FRAME_METHOD
    override val memoryMethod = Measure.MEMORY_METHOD
    override val warningMethod: String? = Measure.WARNING_METHOD
    override val processorMilliseconds = 0L
    override val uptimeMilliseconds = 0L
    override val memory: Long? = null
    var started = 0
    var stopped = 0

    override fun attach(): () -> Unit = {}

    override fun start(observe: (PerformanceSample) -> Unit) {
        started++
    }

    override fun stop() {
        stopped++
    }
}

private class Reader(
    val queue: EventQueue = MemoryEventQueue(),
    val server: Server = Server(),
    val clock: LongArray = longArrayOf(1_796_119_200_000),
    val stub: Stub = Stub(),
    change: (ArgosConfiguration) -> ArgosConfiguration = { it },
) {
    val client = ArgosClient(
        change(
            ArgosConfiguration(
                application,
                mapOf("payload.name" to listOf("checkout"), "payload.route" to listOf("/items/{item}")),
                consent = true, captureNetwork = true, captureTraces = true, remoteConfiguration = true,
            ),
        ),
        Parts(queue, transport = server, now = { clock[0] }, performance = stub),
    ).also { it.start() }

    fun request(): Any? = client.captureRequest("GET", "https://shop.test/items/1", 10.0, status = 200)

    fun refresh() = client.refreshConfiguration().get(10, TimeUnit.SECONDS)

    fun flush() = client.flush().get(10, TimeUnit.SECONDS)
}

class RemoteConfigurationTest {
    @Test fun aDocumentSwitchesModulesOffAndLowersLimits() {
        val reader = Reader()
        reader.server.answer(document(3, ""","modules":{"network":false},"trace_sample_rate":0"""))
        assertEquals(3, reader.refresh().configurationVersion)
        assertEquals(listOf("/api/ingest/v1/config"), reader.server.requests)
        assertNull(reader.request())
        assertNull(reader.client.startTrace("checkout").end())
    }

    @Test fun aLimitIsLoweredAndNeverRaised() {
        val lowered = Reader { it.copy(networkEventsPerMinute = 5) }
        lowered.server.answer(document(1, ""","network_events_per_minute":2"""))
        lowered.refresh()
        assertEquals(2, List(3) { lowered.request() }.count { it != null })
        val wider = Reader { it.copy(networkEventsPerMinute = 2) }
        wider.server.answer(document(1, ""","network_events_per_minute":6000"""))
        wider.refresh()
        assertEquals(2, List(3) { wider.request() }.count { it != null })
    }

    @Test fun aDocumentNeverSwitchesAnythingOn() {
        val reader = Reader { it.copy(captureTraces = false, captureNetwork = false) }
        reader.server.answer(document(1, ""","modules":{"traces":true,"network":true}"""))
        reader.refresh()
        assertNull(reader.client.startTrace("checkout").end())
        assertNull(reader.request())
    }

    @Test fun theDocumentIsKeptAndAppliedBeforeAnyNewRead() {
        val queue = MemoryEventQueue()
        val first = Reader(queue)
        first.server.answer(document(4, ""","modules":{"network":false}"""))
        first.refresh()
        first.client.shutdown()
        val second = Reader(queue)
        assertEquals(4, second.client.status().configurationVersion)
        assertNull(second.request())
        assertEquals(emptyList<String>(), second.server.requests)
    }

    @Test fun aDocumentThatIsInvalidOlderOrAbsentChangesNothing() {
        val reader = Reader()
        reader.server.answer(document(5, ""","modules":{"network":false}"""))
        reader.refresh()
        val ignored = listOf(
            document(4), Delivery.Response(200, "{".toByteArray()), Delivery.Response(404, ByteArray(0)),
            Delivery.Response(500, ByteArray(0)), Delivery.Response(200, """{"schema_version":"2.0","version":9}""".toByteArray()), null,
        )
        for (answer in ignored) {
            reader.server.answer(answer)
            assertEquals(5, reader.refresh().configurationVersion)
        }
        assertNull(reader.request())
        // A newer one without restrictions lifts them.
        reader.server.answer(document(6))
        reader.refresh()
        assertNotNull(reader.request())
    }

    @Test fun theServerIsAskedAtTheFirstDeliveryThenOnceInSixHours() {
        val reader = Reader()
        reader.server.answer(document(1), document(2))
        reader.flush()
        reader.flush()
        assertEquals(1, reader.server.requests.size)
        reader.clock[0] += 6 * 3600 * 1000 - 1
        reader.flush()
        assertEquals(1, reader.server.requests.size)
        reader.clock[0] += 2
        reader.flush()
        assertEquals(2, reader.server.requests.size)
        assertEquals(2, reader.client.status().configurationVersion)
    }

    @Test fun aFailureIsTriedAgainSoonerButNotAtOnce() {
        val reader = Reader()
        reader.server.answer(null, document(1))
        reader.flush()
        reader.flush()
        assertEquals(1, reader.server.requests.size)
        reader.clock[0] += 15 * 60 * 1000 + 1
        reader.flush()
        assertEquals(2, reader.server.requests.size)
        assertEquals(1, reader.client.status().configurationVersion)
    }

    @Test fun nothingIsReadUnlessAskedForOrWithConsent() {
        val off = Reader { it.copy(remoteConfiguration = false) }
        off.refresh()
        off.flush()
        assertEquals(emptyList<String>(), off.server.requests)
        val without = Reader { it.copy(consent = false) }
        without.refresh()
        assertEquals(emptyList<String>(), without.server.requests)
        val none = ArgosClient(ArgosConfiguration(application, consent = true, remoteConfiguration = true), Parts(MemoryEventQueue()))
        none.start()
        assertEquals(0, none.refreshConfiguration().get(10, TimeUnit.SECONDS).configurationVersion)
    }

    @Test fun withdrawingConsentForgetsTheDocument() {
        val queue = MemoryEventQueue()
        val reader = Reader(queue)
        reader.server.answer(document(2, ""","modules":{"network":false}"""))
        reader.refresh()
        reader.client.setConsent(false)
        assertNull(queue.note("remote_config"))
        reader.client.setConsent(true)
        assertEquals(0, reader.client.status().configurationVersion)
        assertNotNull(reader.request())
    }

    @Test fun aDocumentThatArrivesAfterAWithdrawalIsDiscarded() {
        var client: ArgosClient? = null
        val slow = object : Transport {
            override fun send(body: ByteArray, compressed: Boolean): Delivery.Response? = null

            override fun get(path: String): Delivery.Response? {
                client?.setConsent(false)
                client?.setConsent(true)
                return document(9, ""","modules":{"network":false}""")
            }

            override fun cancel() {}

            override fun invalidate() {}
        }
        client = ArgosClient(
            ArgosConfiguration(application, consent = true, captureNetwork = true, remoteConfiguration = true),
            Parts(MemoryEventQueue(), transport = slow),
        ).also { it.start() }
        assertEquals(0, client.refreshConfiguration().get(10, TimeUnit.SECONDS).configurationVersion)
    }

    @Test fun flowsSwitchedOffAreForgottenWithoutAWord() {
        val queue = MemoryEventQueue()
        val reader = Reader(queue) { it.copy(captureFlows = true) }
        val flow = reader.client.startFlow("onboarding", "1")!!
        reader.server.answer(document(1, ""","modules":{"flows":false}"""))
        reader.refresh()
        assertNull(flow.step("profile"))
        assertNull(flow.complete())
        assertNull(reader.client.startFlow("onboarding", "1"))
        reader.client.shutdown()
        Reader(queue) { it.copy(captureFlows = true) }.client.shutdown()
        val names = queue.due(Long.MAX_VALUE, 100).map { parsed(it.body)["event_type"] as String }
        assertEquals(listOf("flow.start"), names.filter { it.startsWith("flow.") })
    }

    @Test fun aRequestInADroppedTraceCarriesNoIdentifiers() {
        val reader = Reader { it.copy(traceSampleRate = 0.0) }
        val span = reader.client.startTrace("checkout")
        reader.client.captureRequest("GET", "https://shop.test/items/1", 10.0, status = 200, span = span)
        val event = parsed(reader.queue.due(Long.MAX_VALUE, 10).single().body)
        assertNull(event["trace_id"])
        assertNull(event["span_id"])
    }

    @Test fun aDocumentStopsWhatItSwitchesOff() {
        val stub = Stub()
        val reader = Reader(stub = stub) { it.copy(trackLifecycle = false, capturePerformance = true) }
        reader.client.applicationEnteredForeground()
        assertEquals(1, stub.started)
        reader.server.answer(document(1, ""","modules":{"performance":false}"""))
        reader.refresh()
        assertEquals(1, stub.stopped)
        reader.client.applicationEnteredBackground()
        reader.client.applicationEnteredForeground()
        assertEquals(1, stub.started)
        // Lifting the restriction measures again.
        reader.server.answer(document(2))
        reader.refresh()
        assertTrue(stub.started == 2)
    }
}
