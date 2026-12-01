package test.argos.sdk

import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private class Answers : Transport {
    private val answers = ArrayDeque<Delivery.Response?>()

    fun answer(vararg given: Delivery.Response?) = answers.addAll(given)

    override fun send(body: ByteArray, compressed: Boolean): Delivery.Response? = null

    override fun get(path: String): Delivery.Response? = answers.removeFirstOrNull()

    override fun cancel() {}

    override fun invalidate() {}
}

private class Counting(
    remote: Boolean = false,
    val queue: MemoryEventQueue = MemoryEventQueue(),
    val clock: LongArray = longArrayOf(1_796_119_200_000),
    change: (ArgosConfiguration) -> ArgosConfiguration = { it },
) {
    val server = Answers()
    val client = ArgosClient(
        change(
            ArgosConfiguration(
                application, consent = true, trackLifecycle = false, automaticSessions = false,
                remoteConfiguration = remote, sendDiagnostics = true,
            ),
        ),
        Parts(queue, transport = if (remote) server else null, now = { clock[0] }),
    ).also { it.start() }

    /** The counters waiting in the queue, by name. */
    fun counters(): Map<String, Double> {
        val found = LinkedHashMap<String, Double>()
        for (event in queue.due(Long.MAX_VALUE, 10_000).map { parsed(it.body) }) {
            if (event["event_type"] != "sdk.diagnostic") continue
            assertNull(event["session_id"])
            val payload = event["payload"] as Map<*, *>
            found[payload["name"] as String] = (payload["value"] as Number).toDouble()
        }
        return found
    }
}

class SelfDiagnosticsTest {
    @Test fun nothingIsSentUnlessTheApplicationAsksForIt() {
        val counting = Counting { it.copy(sendDiagnostics = false) }
        counting.client.captureLog(ArgosSeverity.INFO, "x")
        counting.client.applicationEnteredBackground()
        assertTrue(counting.counters().isEmpty())
    }

    @Test fun eachCounterIsOneEventWhenTheApplicationGoesToTheBackground() {
        val counting = Counting()
        repeat(3) { counting.client.captureLog(ArgosSeverity.INFO, "x") }
        counting.client.applicationEnteredBackground()
        val counters = counting.counters()
        assertEquals(
            setOf("events.captured", "events.lost", "queue.pending", "storage.failures", "delivery.failures", "init.ms"),
            counters.keys,
        )
        assertEquals(3.0, counters["events.captured"]!!, 0.0)
        assertEquals(3.0, counters["queue.pending"]!!, 0.0)
        assertEquals(0.0, counters["events.lost"]!!, 0.0)
        assertEquals(0.0, counters["storage.failures"]!!, 0.0)
        assertEquals(0.0, counters["delivery.failures"]!!, 0.0)
        assertTrue(counters["init.ms"]!! >= 0.0)
    }

    @Test fun theCountersThemselvesAreNotCounted() {
        val counting = Counting()
        counting.client.captureLog(ArgosSeverity.INFO, "x")
        counting.client.applicationEnteredBackground()
        assertEquals(1, counting.client.status().captured)
        assertEquals(1 + 6, counting.client.status().pending)
    }

    @Test fun theyAreSentAtMostOnceAnHour() {
        val counting = Counting()
        counting.client.applicationEnteredBackground()
        counting.clock[0] += 59 * 60 * 1000L
        counting.client.applicationEnteredBackground()
        assertEquals(6, counting.client.status().pending)
        counting.clock[0] += 61 * 1000L
        counting.client.captureLog(ArgosSeverity.INFO, "x")
        counting.client.applicationEnteredBackground()
        assertEquals(6 + 1 + 6, counting.client.status().pending)
    }

    @Test fun nothingIsSentWithoutConsent() {
        val counting = Counting { it.copy(consent = false) }
        counting.client.applicationEnteredBackground()
        assertEquals(0, counting.client.status().pending)
        counting.client.setConsent(true)
        counting.client.setConsent(false)
        counting.client.applicationEnteredBackground()
        assertEquals(0, counting.client.status().pending)
    }

    @Test fun theConfigurationCountersAppearOnlyWithTheRemoteConfiguration() {
        val off = Counting()
        off.client.applicationEnteredBackground()
        assertNull(off.counters()["config.version"])
        val counting = Counting(remote = true)
        counting.client.applicationEnteredBackground()
        // Nothing was read yet: there is a version, and no age to report.
        var counters = counting.counters()
        assertEquals(0.0, counters["config.version"]!!, 0.0)
        assertNull(counters["config.sync_age_s"])
        counting.server.answer(Delivery.Response(200, """{"schema_version":"1.0","version":3}""".toByteArray()))
        counting.client.refreshConfiguration().get(10, TimeUnit.SECONDS)
        counting.clock[0] += 3690 * 1000L
        counting.client.applicationEnteredBackground()
        counters = counting.counters()
        assertEquals(3.0, counters["config.version"]!!, 0.0)
        assertEquals(3690.0, counters["config.sync_age_s"]!!, 0.0)
    }

    @Test fun aMissingDocumentStillCountsAsASynchronization() {
        val counting = Counting(remote = true)
        counting.server.answer(Delivery.Response(404, ByteArray(0)))
        counting.client.refreshConfiguration().get(10, TimeUnit.SECONDS)
        counting.clock[0] += 30 * 1000L
        counting.client.applicationEnteredBackground()
        assertEquals(30.0, counting.counters()["config.sync_age_s"]!!, 0.0)
    }

    @Test fun whatWasChosenNotToBeKeptIsNotLost() {
        val counting = Counting { it.copy(captureTraces = true, traceSampleRate = 0.0) }
        counting.client.startTrace("checkout").end()
        counting.client.applicationEnteredBackground()
        assertEquals(1, counting.client.status().losses["sampled_out"])
        assertEquals(0.0, counting.counters()["events.lost"]!!, 0.0)
    }

    @Test fun theHourHoldsForTheInstallAndNotOnlyForTheProcess() {
        val first = Counting()
        first.client.applicationEnteredBackground()
        first.client.shutdown()
        val second = Counting(queue = first.queue, clock = first.clock)
        first.clock[0] += 1800 * 1000L
        second.client.applicationEnteredBackground()
        assertEquals(6, second.client.status().pending)
        first.clock[0] += 1801 * 1000L
        second.client.applicationEnteredBackground()
        assertEquals(12, second.client.status().pending)
    }

    @Test fun lossesAreOfThisRunAndNotOfEveryRunBefore() {
        val queue = MemoryEventQueue()
        queue.apply(listOf(QueueChange.Lose("queue_full", 5)))
        val counting = Counting(queue = queue)
        counting.client.applicationEnteredBackground()
        assertEquals(0.0, counting.counters()["events.lost"]!!, 0.0)
    }

    @Test fun theStatusTellsHowLongStartingTook() {
        val counting = Counting()
        val milliseconds = counting.client.status().initializationMilliseconds
        assertTrue(milliseconds > 0 && milliseconds < 5000)
    }

    @Test fun theyGiveWayFirstWhenTheQueueIsFull() {
        assertEquals(Importance.MEASURE, Importance.of("sdk.diagnostic"))
    }
}
