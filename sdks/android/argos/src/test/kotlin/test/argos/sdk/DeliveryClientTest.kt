package test.argos.sdk

import java.util.Collections
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Answers each envelope from a script, then accepts everything. */
internal class FakeTransport : Transport {
    class Request(val envelope: Map<*, *>, val compressed: Boolean) {
        val ids: List<String> = (envelope["events"] as List<*>).map { (it as Map<*, *>)["event_id"] as String }
    }

    val requests: MutableList<Request> = Collections.synchronizedList(ArrayList())
    private val script: MutableList<(Request) -> Delivery.Response?> = Collections.synchronizedList(ArrayList())

    @Volatile var cancellations = 0

    @Volatile var invalidated = false

    fun then(vararg answers: (Request) -> Delivery.Response?) {
        script.addAll(answers)
    }

    override fun send(body: ByteArray, compressed: Boolean): Delivery.Response? {
        val plain = if (compressed) java.util.zip.GZIPInputStream(body.inputStream()).readBytes() else body
        val request = Request(Json.parse(plain, maximumDepth = 32)!!.value as Map<*, *>, compressed)
        requests.add(request)
        val answer = synchronized(script) { if (script.isEmpty()) null else script.removeAt(0) }
        return if (answer != null) answer(request) else accepted(request)
    }

    override fun cancel() {
        cancellations++
    }

    override fun invalidate() {
        invalidated = true
    }

    companion object {
        fun rows(request: Request, row: Map<String, Any>): Delivery.Response {
            val body = mapOf("envelope_id" to request.envelope["envelope_id"], "results" to request.ids.map { row + ("event_id" to it) })
            return Delivery.Response(200, Json.encode(body))
        }

        fun accepted(request: Request): Delivery.Response = rows(request, mapOf("status" to "accepted", "durable" to true))
    }
}

private fun status(code: Int, retryAfter: String? = null): (FakeTransport.Request) -> Delivery.Response? =
    { Delivery.Response(code, retryAfter = retryAfter) }

class DeliveryClientTest {
    private val transport = FakeTransport()
    private val clients = ArrayList<ArgosClient>()

    @Volatile private var time = 1_796_119_200_000L

    @After fun stop() = clients.forEach { it.shutdown() }

    private fun setup(queue: EventQueue = MemoryEventQueue(), flush: Long = 0, start: Boolean = true): ArgosClient {
        val parts = Parts(queue, transport, flushMilliseconds = flush, now = { time }, random = { 1.0 })
        return ArgosClient(ArgosConfiguration(application, consent = true), parts).also {
            clients.add(it)
            if (start) it.start()
        }
    }

    private fun ArgosClient.log(count: Int) = repeat(count) { captureLog(ArgosSeverity.INFO, CANARY) }

    private fun ArgosClient.send(): ArgosStatus = flush().get(10, TimeUnit.SECONDS)

    private fun advance(seconds: Double) {
        time += (seconds * 1000).toLong()
    }

    @Test fun acknowledgedEventsLeaveTheQueue() {
        val client = setup()
        client.log(3)
        val after = client.send()
        assertEquals(Triple(0, emptyMap<String, Int>(), ArgosState.RUNNING), Triple(after.pending, after.losses, after.state))
        val request = transport.requests.single()
        assertEquals(3, request.ids.size)
        assertTrue(request.compressed)
        assertEquals("1.0", request.envelope["schema_version"])
        assertTrue(Formats.isUuid(request.envelope["envelope_id"] as String))
        assertTrue(Formats.isUtcTimestamp(request.envelope["sent_at"] as String))
    }

    @Test fun aSmallEnvelopeIsNotCompressedAndOneHundredEventsFillABatch() {
        val client = setup()
        client.log(1)
        client.send()
        client.log(250)
        client.send()
        assertEquals(listOf(1, 100, 100, 50), transport.requests.map { it.ids.size })
        assertEquals(listOf(false, true, true, true), transport.requests.map { it.compressed })
    }

    @Test fun aFlushSendsAtMostTwentyRequests() {
        val client = setup()
        client.log(2_100)
        assertEquals(100, client.send().pending)
        assertEquals(20, transport.requests.size)
        assertEquals(0, client.send().pending)
    }

    @Test fun aFailureKeepsTheEventAndBacksOff() {
        val client = setup()
        client.log(1)
        transport.then({ null }, status(500))
        assertEquals(1, client.send().pending)
        // Not due before two seconds, then not before four more.
        advance(1.999)
        client.send()
        assertEquals(1, transport.requests.size)
        advance(0.001)
        assertEquals(1, client.send().pending)
        advance(3.999)
        client.send()
        assertEquals(2, transport.requests.size)
        advance(0.001)
        assertEquals(0, client.send().pending)
        assertEquals(1, transport.requests.flatMap { it.ids }.toSet().size)
    }

    private fun aRequestedWaitHoldsEveryEvent(code: Int) {
        val client = setup()
        client.log(150)
        transport.then(status(code, "60"))
        client.send()
        assertEquals(1, transport.requests.size)
        advance(59.0)
        client.log(1)
        assertEquals(151, client.send().pending)
        assertEquals(1, transport.requests.size)
        advance(1.0)
        assertEquals(0, client.send().pending)
    }

    @Test fun tooManyRequestsHoldEveryEvent() = aRequestedWaitHoldsEveryEvent(429)

    @Test fun anUnavailableServerHoldsEveryEvent() = aRequestedWaitHoldsEveryEvent(503)

    private fun aRefusedKeySuspends(code: Int) {
        val client = setup()
        client.log(1)
        transport.then(status(code))
        val after = client.send()
        assertEquals(Triple(true, ArgosState.DEGRADED, 1), Triple(after.suspended, after.state, after.pending))
        advance(3600.0)
        client.log(1)
        assertEquals(2, client.send().pending)
        assertEquals(1, transport.requests.size)
    }

    @Test fun anUnknownKeySuspendsDelivery() = aRefusedKeySuspends(401)

    @Test fun aForbiddenKeySuspendsDelivery() = aRefusedKeySuspends(403)

    @Test fun aTooLargeBatchIsSplitWithTheSameEvents() {
        val client = setup()
        client.log(4)
        transport.then(status(413), status(413))
        assertEquals(0, client.send().pending)
        val sent = transport.requests.map { it.ids }
        assertEquals(listOf(4, 2, 2, 1, 1), sent.map { it.size })
        assertEquals(sent[0].toSet(), sent.drop(2).flatten().toSet())
    }

    @Test fun aRefusedEnvelopeIsNarrowedToTheOffendingEvent() {
        val queue = MemoryEventQueue()
        val client = setup(queue)
        client.log(4)
        val offending = queue.due(Long.MAX_VALUE, 4).last().id
        val refuse: (FakeTransport.Request) -> Delivery.Response? = {
            if (offending in it.ids) Delivery.Response(400) else FakeTransport.accepted(it)
        }
        repeat(5) { transport.then(refuse) }
        assertEquals(1, client.send().pending)
        assertEquals(offending, queue.due(Long.MAX_VALUE, 4).single().id)
        // It then waits for its expiry.
        advance(3600.0)
        val requests = transport.requests.size
        client.send()
        assertEquals(requests, transport.requests.size)
        advance(7 * 24 * 3600.0)
        val expired = client.send()
        assertEquals(0 to mapOf("retention_expired" to 1), expired.pending to expired.losses)
    }

    @Test fun aPermanentRejectionIsCounted() {
        val client = setup()
        client.log(2)
        transport.then({ FakeTransport.rows(it, mapOf("status" to "rejected_permanent", "code" to "invalid_event")) })
        val after = client.send()
        assertEquals(0 to mapOf("invalid_event" to 2), after.pending to after.losses)
    }

    @Test fun anUnsupportedEncodingFallsBackToPlainJson() {
        val client = setup()
        client.log(10)
        transport.then(status(415))
        assertEquals(0, client.send().pending)
        assertEquals(listOf(true, false), transport.requests.map { it.compressed })
    }

    @Test fun aRedirectHoldsTheEvents() {
        val client = setup()
        client.log(1)
        transport.then(status(307))
        client.send()
        advance(3600.0)
        assertEquals(1, client.send().pending)
        assertEquals(1, transport.requests.size)
    }

    @Test fun nothingIsSentWithoutConsent() {
        val client = setup()
        client.log(1)
        client.setConsent(false)
        client.send()
        client.setConsent(true)
        client.send()
        assertEquals(0, transport.requests.size)
        assertEquals(1, transport.cancellations)
    }

    @Test fun anAnswerThatCrossesAWithdrawalIsIgnored() {
        val client = setup()
        client.log(1)
        transport.then({
            client.setConsent(false)
            client.setConsent(true)
            client.captureLog(ArgosSeverity.INFO, "x")
            Delivery.Response(429, retryAfter = "3600")
        })
        val after = client.send()
        assertEquals(emptyMap<String, Int>() to 1, after.losses to after.pending)
        // The wait asked of the withdrawn request does not hold the new event.
        assertEquals(0, client.send().pending)
    }

    @Test fun callsMadeBeforeADeliveryStartsShareIt() {
        val client = setup()
        client.log(1)
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        transport.then({
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
            FakeTransport.accepted(it)
        })
        val first = client.flush()
        assertTrue(entered.await(10, TimeUnit.SECONDS))
        val second = client.flush()
        val third = client.flush()
        assertTrue(second === third)
        assertTrue(first !== second)
        release.countDown()
        assertEquals(0, third.get(10, TimeUnit.SECONDS).pending)
        assertEquals(1, transport.requests.size)
    }

    @Test fun shutdownCompletesPendingCallsAndSendsNoMore() {
        val client = setup()
        client.log(2)
        client.shutdown()
        assertEquals(2, client.send().pending)
        assertEquals(0, transport.requests.size)
        assertTrue(transport.invalidated)
    }

    @Test fun theTimerDeliversWithoutAnExplicitFlush() {
        val client = setup(flush = 50)
        client.log(1)
        var waited = 0
        while (client.status().pending > 0 && waited++ < 200) Thread.sleep(25)
        assertEquals(0, client.status().pending)
    }

    @Test fun anUnusableQueueFallsBackToMemory() {
        val broken = object : EventQueue by MemoryEventQueue() {
            override fun open(): Unit = throw IllegalStateException()
        }
        val client = setup(broken)
        assertEquals(ArgosState.DEGRADED, client.state)
        client.log(1)
        assertEquals(1, client.status().pending)
        assertEquals(0, client.send().pending)
        assertEquals(1, client.status().storageFailures)
    }

    @Test fun eventsOlderThanSevenDaysExpireAtStart() {
        val queue = MemoryEventQueue()
        queue.append(queued(1, at = time - Delivery.RETENTION_MILLISECONDS))
        val status = setup(queue).status()
        assertEquals(0 to mapOf("retention_expired" to 1), status.pending to status.losses)
    }
}
