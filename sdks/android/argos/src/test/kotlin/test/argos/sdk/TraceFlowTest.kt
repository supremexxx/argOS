package test.argos.sdk

import java.util.UUID
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

/** Identifiers that count up, with the digits that decide sampling at the end. */
private class Identifiers {
    private var count = 0
    private val next = ArrayDeque<String>()

    /** The next identifiers to hand out, as the last twelve hexadecimal digits. */
    fun queue(vararg digits: String) = next.addAll(digits)

    fun make(): UUID {
        count++
        val tail = if (next.isEmpty()) "%012x".format(count) else next.removeFirst()
        return UUID.fromString("00000000-0000-4000-8000-$tail")
    }
}

private class Journey(
    val queue: EventQueue = MemoryEventQueue(),
    val clock: LongArray = longArrayOf(1_796_119_200_000),
    change: (ArgosConfiguration) -> ArgosConfiguration = { it },
) {
    val identifiers = Identifiers()
    val client = ArgosClient(
        change(
            ArgosConfiguration(
                application,
                mapOf(
                    "payload.name" to listOf("checkout", "payment", "tapped"), "payload.route" to listOf("/items/{item}"),
                    "payload.definition" to listOf("onboarding"), "payload.version" to listOf("1"),
                    "payload.step" to listOf("profile", "avatar"),
                ),
                consent = true, captureNetwork = true, captureTraces = true, captureFlows = true,
            ),
        ),
        Parts(queue, now = { clock[0] }, makeId = identifiers::make),
    ).also { it.start() }

    fun events(): List<Map<*, *>> = queue.due(Long.MAX_VALUE, 1000).map { parsed(it.body) }

    fun of(prefix: String): List<Map<*, *>> = events().filter { (it["event_type"] as String).startsWith(prefix) }

    /** Each event as `type`, with the kind of an abandonment or the state of a session. */
    fun names(): List<String> = events().map { event ->
        val payload = event["payload"] as Map<*, *>
        listOfNotNull(event["event_type"], payload["abandon_kind"], payload["state"]).joinToString(":")
    }
}

class TraceTest {
    @Test fun aTraceHoldsItsSpansUnderOneIdentifier() {
        val journey = Journey()
        val root = journey.client.startTrace("checkout")
        val child = root.startSpan("payment")
        assertEquals(root.traceId, child.traceId)
        assertNotEquals(root.spanId, child.spanId)
        assertEquals(listOf(32, 16), listOf(root.traceId.length, root.spanId.length))
        assertEquals("00-${root.traceId}-${root.spanId}-01", root.traceparent)
        assertNotNull(child.end(ArgosSpanStatus.ERROR))
        assertNotNull(root.end(ArgosSpanStatus.OK))
        val events = journey.events()
        assertEquals(listOf("trace.span", "trace.span"), events.map { it["event_type"] })
        assertEquals(listOf(root.traceId, root.traceId), events.map { it["trace_id"] })
        assertEquals(listOf(child.spanId, root.spanId), events.map { it["span_id"] })
        val payloads = events.map { it["payload"] as Map<*, *> }
        assertEquals(listOf("payment", "checkout"), payloads.map { it["name"] })
        assertEquals(listOf("error", "ok"), payloads.map { it["status"] })
        assertEquals(listOf(root.spanId, null), payloads.map { it["parent_span_id"] })
        assertTrue(payloads.all { (it["duration_ms"] as Double) >= 0 })
        assertTrue(journey.queue.due(Long.MAX_VALUE, 10).all { it.importance == Importance.MEASURE })
    }

    @Test fun aSpanEndsOnce() {
        val journey = Journey()
        val span = journey.client.startTrace("checkout")
        assertNotNull(span.end())
        assertNull(span.end(ArgosSpanStatus.ERROR))
        assertEquals(1, journey.events().size)
    }

    @Test fun theDecisionIsTakenAtTheRootAndFollowedByChildren() {
        val journey = Journey { it.copy(traceSampleRate = 0.5) }
        // The trace identifier is the first one drawn, the span identifier the second.
        journey.identifiers.queue("7fffffffffff", "000000000001")
        val kept = journey.client.startTrace("checkout")
        assertTrue(kept.isSampled)
        journey.identifiers.queue("800000000000", "000000000004")
        val dropped = journey.client.startTrace("checkout")
        assertTrue(!dropped.isSampled && dropped.traceparent.endsWith("-00"))
        val child = journey.client.startSpan("payment", dropped)
        assertTrue(!child.isSampled && child.traceId == dropped.traceId)
        assertNull(child.end())
        assertNull(dropped.end())
        assertNotNull(kept.end())
        // What was left out is counted, not queued.
        assertEquals(1, journey.events().size)
        assertEquals(mapOf("sampled_out" to 2), journey.client.status().losses)
    }

    @Test fun aRateOfZeroKeepsNothingAndOneKeepsEverything() {
        assertNull(Journey { it.copy(traceSampleRate = 0.0) }.client.startTrace("checkout").end())
        val all = Journey { it.copy(traceSampleRate = 1.0) }
        all.identifiers.queue("ffffffffffff", "000000000001")
        assertNotNull(all.client.startTrace("checkout").end())
    }

    @Test fun theRateIsBounded() {
        for (rate in listOf(-0.1, 1.1, Double.NaN)) {
            val failure = assertThrows(ArgosConfigurationException::class.java) { Journey { it.copy(traceSampleRate = rate) } }
            assertEquals(ArgosConfigurationException.Reason.INVALID_SAMPLE_RATE, failure.reason)
        }
    }

    @Test fun nothingIsRecordedUnlessAskedForOrWithoutConsent() {
        val off = Journey { it.copy(captureTraces = false) }
        val span = off.client.startTrace("checkout")
        assertTrue(!span.isSampled && span.traceparent.endsWith("-00"))
        assertNull(span.end())
        assertEquals(emptyList<Any>(), off.events())
        val journey = Journey()
        val spanning = journey.client.startTrace("checkout")
        journey.client.setConsent(false)
        val without = journey.client.startTrace("checkout")
        journey.client.setConsent(true)
        assertFalse(without.isSampled)
        assertNull(spanning.end())
        assertNull(without.end())
        assertEquals(emptyList<Any>(), journey.events())
        assertEquals(emptyMap<String, Int>(), journey.client.status().losses)
    }

    @Test fun aRequestCanCarryTheTraceItBelongsTo() {
        val journey = Journey()
        val span = journey.client.startTrace("checkout")
        val url = "https://shop.test/items/1"
        assertNotNull(journey.client.startRequest("GET", url, span).succeed(200))
        assertNotNull(journey.client.captureRequest("GET", url, 10.0, status = 200, span = span))
        assertNotNull(journey.client.captureRequest("GET", url, 10.0, status = 200))
        val events = journey.events()
        assertEquals(listOf(span.traceId, span.traceId, null), events.map { it["trace_id"] })
        assertEquals(listOf(span.spanId, span.spanId, null), events.map { it["span_id"] })
    }

    @Test fun unlistedNamesAreRedacted() {
        val journey = Journey()
        journey.client.startTrace("not listed $CANARY").end()
        val text = String(journey.queue.due(Long.MAX_VALUE, 1).single().body, Charsets.UTF_8)
        assertTrue(CANARY !in text && "[redacted]" in text)
    }
}

class FlowTest {
    @Test fun aFlowRunsThroughItsStepsInItsSession() {
        val journey = Journey()
        journey.client.applicationEnteredForeground()
        val flow = journey.client.startFlow("onboarding", "1")!!
        assertNotNull(flow.step("profile"))
        assertNotNull(flow.step("avatar"))
        assertNotNull(flow.complete())
        assertNull(flow.complete())
        assertNull(flow.step("profile"))
        val events = journey.of("flow.")
        assertEquals(listOf("flow.start", "flow.step", "flow.step", "flow.complete"), events.map { it["event_type"] })
        val session = journey.of("session.start").single()["session_id"]
        assertTrue(events.all { it["session_id"] == session })
        val payloads = events.map { it["payload"] as Map<*, *> }
        assertTrue(payloads.all { it["instance_id"] == flow.instanceId && it["definition"] == "onboarding" })
        assertEquals(listOf(null, "profile", "avatar", "avatar"), payloads.map { it["step"] })
    }

    @Test fun aFlowAbandonedByTheApplicationSaysSo() {
        val journey = Journey()
        assertNotNull(journey.client.startFlow("onboarding", "1")!!.abandon())
        assertEquals(listOf("flow.start", "flow.abandon:explicit"), journey.names())
    }

    @Test fun theEndOfASessionAbandonsItsFlowsJustBeforeIt() {
        val journey = Journey()
        journey.client.applicationEnteredForeground()
        journey.client.startFlow("onboarding", "1")!!
        journey.client.endSession()
        assertEquals(listOf("flow.abandon:inferred", "session.end:ended"), journey.names().takeLast(2))
    }

    @Test fun aFlowLeftByAnEarlierRunIsAbandonedAtItsLastActivityAndSession() {
        val queue = MemoryEventQueue()
        val clock = longArrayOf(1_796_119_200_000)
        val first = Journey(queue, clock)
        first.client.applicationEnteredForeground()
        val flow = first.client.startFlow("onboarding", "1")!!
        clock[0] += 5000
        flow.step("profile")
        val session = first.of("session.start").single()["session_id"]
        // The process dies: nothing is shut down.
        val activity = clock[0]
        clock[0] += 3_600_000
        val second = Journey(queue, clock)
        val abandoned = second.of("flow.abandon").single()
        assertEquals(session, abandoned["session_id"])
        assertEquals("inferred", (abandoned["payload"] as Map<*, *>)["abandon_kind"])
        assertEquals("profile", (abandoned["payload"] as Map<*, *>)["step"])
        assertEquals(ArgosClient.timestamp(activity), abandoned["timestamp"])
        val names = second.names()
        assertTrue(names.indexOf("flow.abandon:inferred") < names.indexOf("session.end:unknown"))
        // Reported once.
        Journey(queue, clock)
        assertEquals(1, second.of("flow.abandon").size)
    }

    @Test fun aFlowWithoutASessionIsAbandonedAtTheNextLaunch() {
        val queue = MemoryEventQueue()
        val plain = { it: ArgosConfiguration -> it.copy(automaticSessions = false, trackLifecycle = false) }
        Journey(queue, change = plain).client.startFlow("onboarding", "1")!!
        val abandoned = Journey(queue, change = plain).of("flow.abandon").single()
        assertNull(abandoned["session_id"])
    }

    @Test fun shuttingDownAbandonsTheOpenFlows() {
        val journey = Journey()
        journey.client.startFlow("onboarding", "1")!!
        journey.client.shutdown()
        assertEquals("flow.abandon:inferred", journey.names().last())
    }

    @Test fun withdrawingConsentForgetsEveryFlow() {
        val queue = MemoryEventQueue()
        val journey = Journey(queue)
        val flow = journey.client.startFlow("onboarding", "1")!!
        journey.client.setConsent(false)
        assertNull(flow.step("profile"))
        journey.client.setConsent(true)
        assertNull(flow.step("profile"))
        assertNull(queue.note("flows"))
        assertEquals(emptyList<Any>(), journey.of("flow."))
        Journey(queue)
        assertEquals(emptyList<Any>(), journey.of("flow."))
    }

    @Test fun theNumberOfOpenFlowsIsLimited() {
        val journey = Journey()
        val flows = List(FlowMachine.MAXIMUM) { journey.client.startFlow("onboarding", "1") }
        assertTrue(flows.all { it != null })
        assertNull(journey.client.startFlow("onboarding", "1"))
        assertEquals(mapOf("flow_limit" to 1), journey.client.status().losses)
        assertNotNull(flows[0]!!.complete())
        assertNotNull(journey.client.startFlow("onboarding", "1"))
    }

    @Test fun nothingIsRecordedUnlessAsked() {
        val journey = Journey { it.copy(captureFlows = false) }
        assertNull(journey.client.startFlow("onboarding", "1"))
        assertEquals(emptyList<Any>(), journey.of("flow."))
    }

    @Test fun aFailedWriteLeavesTheFlowsAsTheyWere() {
        val memory = MemoryEventQueue()
        var failing = false
        val queue = object : EventQueue by memory {
            override fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String>): Boolean {
                check(!failing)
                return memory.commit(events, session, notes)
            }
        }
        val journey = Journey(queue)
        val flow = journey.client.startFlow("onboarding", "1")!!
        failing = true
        assertNull(flow.step("profile"))
        failing = false
        // The step that was lost never happened: the flow still ends well.
        assertNotNull(flow.complete())
        assertEquals(emptyList<Any>(), journey.of("flow.step"))
    }

    @Test fun unlistedLabelsNeverReachTheQueueNotEvenInTheStateOfAFlow() {
        val queue = MemoryEventQueue()
        val journey = Journey(queue)
        val flow = journey.client.startFlow("not listed $CANARY", CANARY)!!
        assertNotNull(flow.step("step $CANARY"))
        val note = queue.note("flows")!!
        assertTrue(CANARY !in note && "[redacted]" in note)
        assertTrue(journey.events().none { CANARY in it.toString() })
        // A long label costs nothing: it is not kept either.
        assertNotNull(flow.step("x".repeat(1_000_000)))
        assertTrue(queue.note("flows")!!.length < 2_000)
    }

    @Test fun aDamagedStateIsNotTrusted() {
        val big = """{"flows":[{"id":"a","definition":"d","version":"1","lastActivity":1e30}]}"""
        assertNull(FlowState.parse(big))
        val many = (0..FlowMachine.MAXIMUM).joinToString(",") { """{"id":"$it","definition":"d","version":"1","lastActivity":1}""" }
        assertNull(FlowState.parse("""{"flows":[$many]}"""))
    }

    @Test fun aNamedEventIsRecordedWhenListed() {
        val journey = Journey()
        assertNotNull(journey.client.captureEvent("tapped"))
        assertNotNull(journey.client.captureEvent("not listed $CANARY"))
        assertEquals(listOf("tapped", "[redacted]"), journey.events().map { (it["payload"] as Map<*, *>)["name"] })
        journey.client.setConsent(false)
        assertNull(journey.client.captureEvent("tapped"))
    }
}
