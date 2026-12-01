package test.argos.sdk

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail

internal const val CANARY = "SYNTHETIC_PRIVATE_CANARY"

internal val application = ArgosApplication(id = "example.test", release = "1.0", build = "1", environment = "test")

internal fun queued(number: Int, bytes: Int = 4, at: Long = 1000): PendingEvent = PendingEvent(
    "00000000-0000-4000-8000-" + number.toString().padStart(12, '0'),
    ByteArray(bytes) { ('0' + number % 10).code.toByte() },
    at,
)

/** A parsed vector file: objects as maps, numbers as doubles. */
internal typealias Fields = Map<*, *>

/**
 * Runs the shared vectors. The host tests read them with the SDK's own reader;
 * the device tests read them with `org.json`, so that the expectations do not
 * depend on the reader under test.
 */
internal object VectorRunner {
    private fun cases(file: Fields): List<Fields> = (file["cases"] as List<*>).map { it as Fields }

    fun privacy(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 260)
        for (case in cases) {
            val name = case["name"] as String
            assertTrue(name, case["family"] in listOf("error", "crash", "log", "session", "lifecycle", "navigation", "network", "performance", "trace", "flow", "custom", "sdk"))
            val catalog = PrivacyCatalog(
                (case["catalog"] as Fields).entries.associate { (path, labels) ->
                    path as String to (labels as List<*>).map { it as String }
                },
            )
            val clean = PrivacyFilter.filter(case["event"], catalog)
            val expected = case["expected"]
            if (expected == null) {
                assertNull(name, clean)
                continue
            }
            assertEquals(name, expected, clean)
            val written = Json.encode(clean)
            assertFalse(name, String(written, Charsets.UTF_8).contains(CANARY))
            // Filtering is stable, and what is written reads back unchanged.
            assertEquals(name, expected, PrivacyFilter.filter(clean, catalog))
            assertEquals(name, expected, Json.parse(written)?.value)
        }
    }

    fun routes(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 30)
        for (case in cases) {
            val name = case["name"] as String
            val templates = (case["templates"] as List<*>).map { it as String }
            val path = case["path"] as String
            assertEquals(name, case["route"], Routes.match(templates, path))
            assertEquals(name, case["route"], Routes.match(templates.reversed(), path))
        }
    }

    fun remoteConfiguration(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 45)
        for (case in cases) {
            val name = case["name"] as String
            val want = case["want"] as Fields
            val local = case["local"] as Fields
            val read = RemoteConfiguration.read((case["text"] as String).toByteArray(Charsets.UTF_8), long(case["keptVersion"]).toInt())
            assertEquals(name, want["accepted"], read != null)
            val expected = case["effective"] as Fields?
            if (read == null || expected == null) continue
            assertEquals(name, want["version"], read.version.toDouble())
            val modules = local["modules"] as Fields
            val asked = RemoteConfiguration.modules.filter { modules[it] == true }.toSet()
            val effective = EffectiveConfiguration(
                asked, local["traceSampleRate"] as Double, long(local["networkEventsPerMinute"]).toInt(), read,
            )
            val on = expected["modules"] as Fields
            assertEquals(name, RemoteConfiguration.modules.filter { on[it] == true }.toSet(), effective.modules)
            assertEquals(name, expected["traceSampleRate"], effective.traceSampleRate)
            assertEquals(name, expected["networkEventsPerMinute"], effective.networkEventsPerMinute.toDouble())
        }
    }

    fun flows(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 13)
        for (case in cases) {
            val name = case["name"] as String
            var state = FlowState()
            for (step in (case["steps"] as List<*>).map { it as Fields }) {
                val input = step["input"] as Fields
                val kind = input["kind"] as String
                val id = input["id"] as String? ?: ""
                val machine = when (kind) {
                    "start" -> FlowInput.Start(id, input["definition"] as String, input["version"] as String, input["sessionId"] as String?)
                    "step" -> FlowInput.Step(id, input["step"] as String)
                    "complete" -> FlowInput.Complete(id)
                    "abandon" -> FlowInput.Abandon(id)
                    "sessionEnd" -> FlowInput.SessionEnd(input["sessionId"] as String)
                    "launch" -> FlowInput.Launch
                    "shutdown" -> FlowInput.Shutdown
                    else -> FlowInput.Withdraw
                }
                val result = FlowMachine.step(state, machine, long(input["now"]))
                state = result.state
                val events = result.events.map { event ->
                    buildMap<String, Any> {
                        put("event_type", event.type)
                        event.sessionId?.let { put("session_id", it) }
                        put("at", event.at.toDouble())
                        put("payload", event.payload)
                    }
                }
                assertEquals("$name at $kind", step["events"], events)
                // Numbers are read back as the shared files give them.
                assertEquals("$name at $kind", step["state"], Json.parseObject(Json.encode(state.toMap())))
                assertEquals("$name at $kind", step["refused"] == true, result.refused)
            }
        }
    }

    fun traces(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 14)
        for (case in cases) {
            val name = case["name"] as String
            when (case["kind"]) {
                "sampling" -> assertEquals(
                    name, case["sampled"], Tracing.isSampled(case["traceId"] as String, (case["rate"] as Double?) ?: Double.NaN),
                )
                else -> assertEquals(
                    name, case["text"],
                    Tracing.traceparent(case["traceId"] as String, case["spanId"] as String, case["sampled"] as Boolean),
                )
            }
        }
    }

    fun sessions(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 20)
        for (case in cases) {
            val name = case["name"] as String
            val rules = SessionMachine.Rules(case["automatic"] as Boolean, long(case["timeoutMs"]))
            var state = SessionState()
            for (step in (case["steps"] as List<*>).map { it as Fields }) {
                val input = step["input"] as Fields
                val kind = input["kind"] as String
                val result = SessionMachine.step(
                    state, SessionInput.valueOf(kind.uppercase(java.util.Locale.US)), long(input["now"]),
                    { input["id"] as String? ?: "missing" }, rules,
                )
                state = result.state
                val events = result.events.map { event ->
                    buildMap<String, Any> {
                        put("event_type", event.type)
                        event.sessionId?.let { put("session_id", it) }
                        put("at", event.at.toDouble())
                        put("payload", event.payload)
                    }
                }
                assertEquals("$name at $kind", step["events"], events)
                val session = state.session?.let {
                    mapOf(
                        "id" to it.id, "lastActivity" to it.lastActivity.toDouble(),
                        "backgroundSince" to it.backgroundSince?.toDouble(), "crashed" to it.crashed,
                    )
                }
                assertEquals("$name at $kind", step["state"], mapOf("foreground" to state.foreground, "session" to session))
            }
        }
    }

    fun delivery(file: Fields) {
        val cases = cases(file)
        assertTrue("every case is read", cases.size >= 100)
        for (case in cases) {
            val name = case["name"] as String
            val snapshot = case["snapshot"] as Fields
            val request = Delivery.Snapshot(
                snapshot["envelopeId"] as String,
                (snapshot["entries"] as List<*>).map { it as Fields }
                    .map { Delivery.Entry(it["event_id"] as String, long(it["queuedAt"])) },
            )
            val response = (case["response"] as Fields?)?.let {
                val body = (it["body"] as String? ?: "") + " ".repeat((it["pad"] as Double? ?: 0.0).toInt())
                Delivery.Response(long(it["status"]).toInt(), body.toByteArray(Charsets.UTF_8), it["retryAfter"] as String?)
            }
            val run = {
                Delivery.plan(
                    request, response, long(case["attempt"]).toInt(), long(case["now"]), case["random"] as Double,
                )
            }
            val error = case["error"] as String?
            if (error != null) {
                try {
                    run()
                    fail("$name: expected $error")
                } catch (failure: Delivery.Failure) {
                    assertEquals(name, error, failure.code)
                }
                continue
            }
            val expected = case["expected"] as Fields
            val decisions = (expected["decisions"] as List<*>).map { it as Fields }.map { decision ->
                Delivery.Decision(
                    decision["event_id"] as String,
                    Delivery.Action.values().single { it.code == decision["action"] },
                    decision["code"] as String?,
                    decision["retryAt"]?.let(::long),
                    decision["expiresAt"]?.let(::long),
                )
            }
            val batches = (expected["batches"] as List<*>).map { batch -> (batch as List<*>).map { it as String } }
            assertEquals(name, Delivery.Plan(decisions, batches), run())
        }
    }

    private fun long(value: Any?): Long = (value as Double).toLong()
}

/** What every queue must do. The memory and SQLite queues both run it. */
internal object QueueContract {
    private fun assertEvents(expected: List<PendingEvent>, actual: List<PendingEvent>) = assertEquals(expected, actual)

    fun dropsTheOldestEventsAndCountsLosses(queue: EventQueue) {
        // The queue holds at most ten bytes.
        for (number in 1..3) assertTrue(queue.append(queued(number)))
        assertEvents(listOf(queued(2), queued(3)), queue.due(1000, 10))
        assertFalse(queue.append(queued(4, bytes = 11)))
        assertEquals(mapOf("queue_full" to 1, "oversize" to 1), queue.losses)
        queue.purge()
        assertEquals(0, queue.pending)
        assertEquals(mapOf("queue_full" to 1, "oversize" to 1), queue.losses)
        assertTrue(queue.append(queued(5, bytes = 10)))
    }

    fun appliesChangesAndCountsEachLossOnce(queue: EventQueue) {
        for (number in 1..4) queue.append(queued(number))
        val changes = listOf(
            QueueChange.Remove(queued(1).id),
            QueueChange.Remove(queued(2).id, "invalid_event"),
            QueueChange.Postpone(queued(3).id, 5000, 2),
            QueueChange.Postpone(queued(4).id, 9000),
        )
        queue.apply(changes)
        queue.apply(changes)
        assertEquals(2, queue.pending)
        assertEquals(mapOf("invalid_event" to 1), queue.losses)
        assertEquals(emptyList<PendingEvent>(), queue.due(4999, 10))
        val due = queue.due(5000, 10).single()
        assertEquals(queued(3).id to 2, due.id to due.attempt)
        val found = queue.find(listOf(queued(4).id, queued(1).id)).single()
        assertEquals(listOf<Any>(queued(4).id, 0, 9000L), listOf<Any>(found.id, found.attempt, found.nextAt))
        assertArrayEquals(queued(4).body, found.body)
        assertNotNull(found)
    }

    fun keepsTheSessionWithItsEvents(queue: EventQueue) {
        // The queue holds at most ten bytes.
        assertNull(queue.session())
        val record = SessionRecord(queued(9).id, 5, null)
        assertTrue(queue.commit(listOf(queued(1), queued(2)), SessionUpdate.Save(record)))
        assertEquals(record, queue.session())
        val later = record.copy(backgroundSince = 7, crashed = true)
        assertFalse(queue.commit(listOf(queued(3, bytes = 11), queued(4)), SessionUpdate.Save(later)))
        assertEquals(later, queue.session())
        queue.commit(emptyList(), SessionUpdate.Keep)
        assertEquals(later, queue.session())
        assertEquals(2, queue.pending)
        queue.commit(emptyList(), SessionUpdate.Save(null))
        assertNull(queue.session())
        queue.commit(emptyList(), SessionUpdate.Save(record))
        queue.purge()
        queue.open()
        assertNull(queue.session())
    }

    fun makesRoomAtTheExpenseOfTheLeastImportant(queue: EventQueue) {
        // The queue holds at most ten bytes: two events of four.
        fun add(number: Int, importance: Importance, bytes: Int = 4) =
            queue.append(queued(number, bytes).copy(importance = importance))
        fun held() = queue.due(1000, 10).map { it.id }
        assertTrue(add(1, Importance.REPORT))
        assertTrue(add(2, Importance.MEASURE))
        assertTrue(add(3, Importance.ORDINARY))
        assertEquals(listOf(queued(1).id, queued(3).id), held())
        // A measure gives way to everything else.
        assertFalse(add(4, Importance.MEASURE))
        assertTrue(add(5, Importance.REPORT))
        assertEquals(listOf(queued(1).id, queued(5).id), held())
        assertTrue(add(6, Importance.REPORT))
        assertEquals(listOf(queued(5).id, queued(6).id), held())
        assertEquals(Importance.REPORT, queue.due(1000, 1).single().importance)
        assertEquals(mapOf("queue_full" to 4), queue.losses)
        // Nothing goes when everything that may would not make enough room.
        queue.purge()
        queue.open()
        assertTrue(add(7, Importance.MEASURE))
        assertTrue(add(8, Importance.REPORT))
        assertFalse(add(9, Importance.MEASURE, bytes = 8))
        assertEquals(listOf(queued(7).id, queued(8).id), held())
        assertEquals(mapOf("queue_full" to 5), queue.losses)
    }

    fun makesRoomForALargeEventAtTheExpenseOfMany(queue: EventQueue) {
        // The queue holds at most 800 bytes.
        for (number in 1..200) {
            val importance = if (number % 100 == 0) Importance.REPORT else Importance.MEASURE
            queue.append(queued(number).copy(importance = importance))
        }
        assertTrue(queue.append(queued(201, bytes = 600).copy(importance = Importance.REPORT)))
        // The 150 oldest measures went, and neither report.
        val held = queue.due(1000, 300).map { it.id }
        assertEquals((listOf(100) + (152..201)).map { queued(it).id }, held)
        assertEquals(mapOf("queue_full" to 150), queue.losses)
    }

    fun keepsNotesUntilAPurge(queue: EventQueue) {
        assertNull(queue.note("consent_since"))
        queue.commit(listOf(queued(1)), SessionUpdate.Keep, mapOf("consent_since" to "5", "diagnostics_through" to "6"))
        queue.commit(emptyList(), SessionUpdate.Keep, mapOf("diagnostics_through" to "7"))
        queue.close()
        queue.open()
        assertEquals("5" to "7", queue.note("consent_since") to queue.note("diagnostics_through"))
        queue.purge()
        queue.open()
        assertNull(queue.note("consent_since"))
    }

    fun limitsAndExpires(queue: EventQueue) {
        for (number in 1..5) queue.append(queued(number, at = number.toLong()))
        assertEquals(listOf(1L, 2L), queue.due(10, 2).map { it.queuedAt })
        queue.expire(3)
        assertEquals(2, queue.pending)
        assertEquals(mapOf("retention_expired" to 3), queue.losses)
    }
}
