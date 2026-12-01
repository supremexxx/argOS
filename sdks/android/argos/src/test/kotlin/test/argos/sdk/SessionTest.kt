package test.argos.sdk

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

private val device = mapOf("os_name" to "Android", "os_version" to "16", "model" to "Test Device")

private class Recorder(
    change: (ArgosConfiguration) -> ArgosConfiguration = { it },
    val queue: EventQueue = MemoryEventQueue(),
    private val clock: LongArray = longArrayOf(1_796_119_200_000),
    lifecycle: ((ArgosClient) -> () -> Unit)? = null,
) {
    var deviceReads = 0
    val client = ArgosClient(
        change(ArgosConfiguration(application, consent = true)),
        Parts(
            queue,
            now = { clock[0] },
            device = {
                deviceReads++
                device
            },
            lifecycle = lifecycle,
        ),
    ).also { it.start() }

    fun advance(seconds: Long) {
        clock[0] += seconds * 1000
    }

    fun later(seconds: Long): LongArray = longArrayOf(clock[0] + seconds * 1000)

    val now: Long get() = clock[0]

    fun events(): List<Map<*, *>> = queue.due(Long.MAX_VALUE, 1000).map { parsed(it.body) }

    /** Each event as `type` or `type:state:reason`. */
    fun names(): List<String> = events().map { event ->
        val payload = event["payload"] as Map<*, *>
        listOfNotNull(event["event_type"], payload["state"], payload["end_reason"]).joinToString(":")
    }
}

private fun Map<*, *>.crumbs(): List<Any?> = (this["breadcrumbs"] as List<*>?).orEmpty().map { (it as Map<*, *>)["name"] }

class ContextTest {
    @Test fun listedBreadcrumbsJoinLaterEventsAndTheLastHundredStay() {
        val names = List(98) { "step$it" }
        val recorder = Recorder({ it.copy(catalog = mapOf("breadcrumbs[].name" to names)) })
        assertFalse(recorder.client.addBreadcrumb(CANARY))
        names.forEach { assertTrue(recorder.client.addBreadcrumb(it)) }
        listOf("step0", "step1", "step2").forEach { assertTrue(recorder.client.addBreadcrumb(it)) }
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        val kept = recorder.events().last().crumbs()
        assertEquals(listOf<Any>(100, "step1", "step2"), listOf(kept.size, kept.first(), kept.last()))
    }

    @Test fun onlyListedAttributeValuesAreKept() {
        val recorder = Recorder({
            it.copy(catalog = mapOf("attributes.phase" to listOf("checkout"), "attributes.source" to listOf("cache")))
        })
        assertTrue(recorder.client.setAttribute(ArgosAttribute.PHASE, "checkout"))
        assertTrue(recorder.client.setAttribute(ArgosAttribute.SOURCE, "cache"))
        assertFalse(recorder.client.setAttribute(ArgosAttribute.REASON, CANARY))
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        assertTrue(recorder.client.setAttribute(ArgosAttribute.SOURCE, null))
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        assertEquals(
            listOf(mapOf("phase" to "checkout", "source" to "cache"), mapOf("phase" to "checkout")),
            recorder.events().map { it["attributes"] },
        )
    }

    @Test fun aScreenIsAnEventAndABreadcrumb() {
        val recorder = Recorder({
            it.copy(catalog = mapOf("payload.screen" to listOf("Cart"), "breadcrumbs[].name" to listOf("Cart")))
        })
        recorder.client.captureScreen("Cart")
        recorder.client.captureScreen(CANARY)
        val events = recorder.events()
        assertEquals(listOf("Cart", "[redacted]"), events.map { (it["payload"] as Map<*, *>)["screen"] })
        assertEquals(listOf(listOf("Cart"), listOf("Cart")), events.map { it.crumbs() })
    }

    @Test fun withdrawingConsentForgetsTheContext() {
        val recorder = Recorder({
            it.copy(catalog = mapOf("breadcrumbs[].name" to listOf("open"), "attributes.phase" to listOf("read")))
        })
        recorder.client.addBreadcrumb("open")
        recorder.client.setAttribute(ArgosAttribute.PHASE, "read")
        recorder.client.setConsent(false)
        assertFalse(recorder.client.addBreadcrumb("open"))
        assertFalse(recorder.client.setAttribute(ArgosAttribute.PHASE, "read"))
        recorder.client.setConsent(true)
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        val event = recorder.events().last()
        assertEquals(null to null, event["breadcrumbs"] to event["attributes"])
    }

    @Test fun deviceContextIsReadAndSentOnlyWhenAskedFor() {
        val silent = Recorder({ it.copy(catalog = mapOf("device" to DeviceContext.fields)) })
        silent.client.captureLog(ArgosSeverity.INFO, "x")
        assertNull(silent.events().single()["device"])
        assertEquals(0, silent.deviceReads)
        val telling = Recorder({ it.copy(deviceContext = true) })
        telling.client.captureLog(ArgosSeverity.INFO, "x")
        telling.client.captureLog(ArgosSeverity.INFO, "x")
        assertEquals(listOf(device, device), telling.events().map { it["device"] })
        assertEquals(1, telling.deviceReads)
    }

    @Test fun theCatalogNamesOnlyKnownDeviceFields() {
        val failure = assertThrows(ArgosConfigurationException::class.java) {
            Recorder({ it.copy(catalog = mapOf("device" to listOf("name"))) })
        }
        assertEquals(ArgosConfigurationException.Reason.INVALID_CATALOG to "device", failure.reason to failure.detail)
    }
}

class SessionClientTest {
    @Test fun aSessionFollowsTheApplication() {
        val recorder = Recorder()
        assertEquals(emptyList<String>(), recorder.names())
        recorder.client.applicationEnteredForeground()
        recorder.client.applicationEnteredForeground()
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        recorder.advance(60)
        recorder.client.applicationEnteredBackground()
        recorder.advance(60)
        recorder.client.applicationEnteredForeground()
        assertEquals(
            listOf(
                "session.start:started", "lifecycle.foreground", "log.entry", "session.heartbeat:background",
                "lifecycle.background", "session.heartbeat:resumed", "lifecycle.foreground",
            ),
            recorder.names(),
        )
        val events = recorder.events()
        assertEquals(1, events.map { it["session_id"] }.toSet().size)
        assertEquals(listOf("app.foreground"), events[0].crumbs())
        assertEquals(listOf("app.foreground", "app.background"), events[3].crumbs())
    }

    @Test fun aLongAbsenceStartsAnotherSessionDatedFromTheDeparture() {
        val recorder = Recorder({ it.copy(sessionTimeoutMilliseconds = 60_000) })
        recorder.client.applicationEnteredForeground()
        recorder.advance(10)
        recorder.client.applicationEnteredBackground()
        val departure = ArgosClient.timestamp(recorder.now)
        recorder.advance(60)
        recorder.client.applicationEnteredForeground()
        val events = recorder.events()
        assertEquals(
            listOf("session.end:ended:timeout", "session.start:started", "lifecycle.foreground"),
            recorder.names().takeLast(3),
        )
        val end = events[events.size - 3]
        assertEquals(departure, end["timestamp"])
        assertEquals(events.first()["session_id"], end["session_id"])
        assertNotEquals(end["session_id"], events.last()["session_id"])
    }

    private fun aSessionLeftByAnEarlierRunIsReported(crashed: Boolean) {
        // The queue stands for the disk that outlives the first process.
        val queue = MemoryEventQueue()
        val first = Recorder(queue = queue)
        first.client.applicationEnteredForeground()
        first.advance(30)
        if (crashed) {
            first.client.captureUncaught(IllegalStateException())
        } else {
            first.client.captureLog(ArgosSeverity.INFO, "x")
        }
        val activity = ArgosClient.timestamp(first.now)
        val session = first.events().first()["session_id"]
        val second = Recorder(queue = queue, clock = first.later(3600))
        val end = second.events().last()
        assertEquals("session.end:${if (crashed) "crashed" else "unknown"}:interrupted", second.names().last())
        assertEquals(session to activity, end["session_id"] to end["timestamp"])
        assertNull(queue.session())
    }

    @Test fun aSessionCutByACrashIsReportedAsCrashed() = aSessionLeftByAnEarlierRunIsReported(true)

    @Test fun anInterruptedSessionIsReportedAsUnknown() = aSessionLeftByAnEarlierRunIsReported(false)

    @Test fun consentGrantedInTheForegroundStartsASessionAndWithdrawalForgetsIt() {
        val recorder = Recorder({ it.copy(consent = false) })
        recorder.client.applicationEnteredForeground()
        recorder.client.startSession()
        assertEquals(emptyList<String>(), recorder.names())
        recorder.client.setConsent(true)
        assertEquals(listOf("session.start:started", "lifecycle.foreground"), recorder.names())
        recorder.client.setConsent(false)
        assertNull(recorder.queue.session())
        recorder.client.setConsent(true)
        assertEquals(listOf("session.start:started", "lifecycle.foreground"), recorder.names())
    }

    @Test fun manualSessionsAndShutdown() {
        val queue = MemoryEventQueue()
        val recorder = Recorder({ it.copy(automaticSessions = false) }, queue = queue)
        recorder.client.applicationEnteredForeground()
        recorder.client.captureLog(ArgosSeverity.INFO, "x")
        recorder.client.startSession()
        recorder.client.endSession()
        recorder.client.startSession()
        recorder.client.shutdown()
        assertEquals(
            listOf(
                "lifecycle.foreground", "log.entry", "session.start:started", "session.end:ended:manual",
                "session.start:started", "session.end:ended:shutdown",
            ),
            recorder.names(),
        )
    }

    @Test fun withoutLifecycleTrackingNothingIsReportedByItself() {
        var observed = false
        val recorder = Recorder({ it.copy(trackLifecycle = false) }, lifecycle = {
            observed = true
            return@Recorder {}
        })
        recorder.client.applicationEnteredForeground()
        recorder.client.applicationEnteredBackground()
        assertEquals(emptyList<String>(), recorder.names())
        assertFalse(observed)
        recorder.client.startSession()
        assertEquals(listOf("session.start:started"), recorder.names())
    }

    @Test fun theObserverLivesAsLongAsTheClient() {
        val calls = ArrayList<String>()
        val recorder = Recorder(lifecycle = { client ->
            calls.add("start")
            client.applicationEnteredForeground()
            val stop: () -> Unit = { calls.add("stop") }
            stop
        })
        assertEquals(listOf("session.start:started", "lifecycle.foreground"), recorder.names())
        recorder.client.shutdown()
        recorder.client.shutdown()
        assertEquals(listOf("start", "stop"), calls)
    }

    @Test fun anImpossibleTimeoutIsReported() {
        for (value in listOf(0L, 999L, -1L, 400L * 24 * 3600 * 1000)) {
            val failure = assertThrows(ArgosConfigurationException::class.java) {
                Recorder({ it.copy(sessionTimeoutMilliseconds = value) })
            }
            assertEquals(ArgosConfigurationException.Reason.INVALID_SESSION_TIMEOUT, failure.reason)
        }
    }
}
