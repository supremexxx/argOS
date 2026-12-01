package test.argos.sdk

import java.io.ByteArrayOutputStream
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

private const val BUILD = "0123456789abcdef0123456789abcdef01234567"

class AnrTraceTest {
    private val trace = """
        |----- pid 4242 at 2026-12-01 10:00:00 -----
        |"Signal Catcher" daemon prio=10 tid=4 Runnable
        |  at other.Thread.run(Thread.java:1)
        |
        |"main" prio=5 tid=1 Sleeping
        |  | group="main" sCount=1 ucsCount=0 flags=1 obj=0x7 self=0xb4
        |  native: #00 pc 000000000004d1e0  /apex/com.android.runtime/lib64/bionic/libc.so (syscall+32) (BuildId: $BUILD)
        |  native: #01 pc 0000000000012345  /data/app/x/lib/arm64/libshop.so (shop::Cart::pay(int)+140)
        |  native: #02 pc 0000000000000000  /data/app/x/oat/arm64/base.odex (???)
        |  at java.lang.Thread.sleep(Native method)
        |  - sleeping on <0x0a1b> (a java.lang.Object) $CANARY
        |  at java.lang.Thread.sleep(Thread.java:450)
        |  at test.argos.testlab.Lab.block(Lab.kt:42)
        |
        |"Jit thread pool" daemon prio=5 tid=2 Native
        |  at other.Thread.run(Thread.java:2)
    """.trimMargin()

    @Test fun onlyTheMainThreadIsRead() {
        val stack = AnrTrace.mainThread(trace)
        assertEquals(
            listOf(
                mapOf("module" to "libc.so", "address" to "0x4d1e0", "function" to "syscall"),
                mapOf("module" to "libshop.so", "address" to "0x12345", "function" to "shop::Cart::pay(int)"),
                mapOf("module" to "base.odex", "address" to "0x0"),
                mapOf("module" to "java.lang.Thread", "function" to "sleep"),
                mapOf("module" to "java.lang.Thread", "function" to "sleep", "file" to "Thread.java", "line" to 450),
                mapOf("module" to "test.argos.testlab.Lab", "function" to "block", "file" to "Lab.kt", "line" to 42),
            ),
            stack.frames,
        )
        assertEquals(
            listOf(CrashModule("libc.so", BUILD), CrashModule("libshop.so", null), CrashModule("base.odex", null)),
            stack.modules,
        )
    }

    @Test fun aTraceWithoutAMainThreadGivesNothing() {
        assertEquals(emptyList<Any>(), AnrTrace.mainThread("$CANARY\n  at a.B.c(D.java:1)").frames)
    }
}

/** Writes protocol buffer fields. */
private class Message {
    private val output = ByteArrayOutputStream()

    private fun varint(value: Long) {
        var rest = value
        while (rest and 0x7f.toLong().inv() != 0L) {
            output.write((rest.toInt() and 0x7f) or 0x80)
            rest = rest ushr 7
        }
        output.write(rest.toInt())
    }

    fun number(field: Int, value: Long) = apply {
        varint((field shl 3).toLong())
        varint(value)
    }

    fun bytes(field: Int, value: ByteArray) = apply {
        varint(((field shl 3) or 2).toLong())
        varint(value.size.toLong())
        output.write(value)
    }

    fun text(field: Int, value: String) = bytes(field, value.toByteArray())

    fun message(field: Int, value: Message) = bytes(field, value.done())

    fun fixed(field: Int) = apply {
        varint(((field shl 3) or 1).toLong())
        output.write(ByteArray(8))
    }

    fun done(): ByteArray = output.toByteArray()
}

class TombstoneTest {
    private fun frame(offset: Long, function: String, file: String, build: String) =
        Message().number(1, offset).number(2, 99).text(4, function).number(5, 8).text(6, file).text(8, build)

    private fun entry(id: Long, thread: Message) = Message().number(1, id).message(2, thread)

    private val tombstone = Message()
        .number(1, 2)
        .text(2, CANARY)
        .fixed(3)
        .number(6, 77)
        .message(10, Message().text(1, CANARY))
        .message(16, entry(5, Message().number(1, 5).message(4, frame(1, CANARY, "/x/other.so", BUILD))))
        .message(
            16,
            entry(
                77,
                Message().number(1, 77).text(2, CANARY).text(7, CANARY)
                    .message(4, frame(0x4d1e0, "abort", "/apex/lib64/bionic/libc.so", BUILD))
                    .message(4, frame(0x12345, "", "/data/app/x/lib/arm64/libshop.so", ""))
                    .message(4, Message().number(1, -1)),
            ),
        )
        .done()

    @Test fun onlyTheFaultingThreadIsRead() {
        val stack = Tombstone.faultingThread(tombstone)
        assertEquals(
            listOf(
                mapOf("address" to "0x4d1e0", "module" to "libc.so", "function" to "abort"),
                mapOf("address" to "0x12345", "module" to "libshop.so"),
                mapOf("address" to "0xffffffffffffffff"),
            ),
            stack.frames,
        )
        assertEquals(listOf(CrashModule("libc.so", BUILD), CrashModule("libshop.so", null)), stack.modules)
    }

    @Test fun aCutTraceKeepsTheFaultingThread() {
        // A later field announces more bytes than remain.
        val cut = tombstone + byteArrayOf(0x82.toByte(), 0x01, 0x7f, 0x00)
        assertEquals(3, Tombstone.faultingThread(cut).frames.size)
        // The damage falls inside the faulting thread: its first frames stay.
        assertEquals(1, Tombstone.faultingThread(damagedThread).frames.size)
    }

    private val damagedThread = Message()
        .number(6, 77)
        .message(
            16,
            entry(
                77,
                Message().number(1, 77)
                    .message(4, frame(0x10, "abort", "/lib/libc.so", BUILD))
                    .fixed(2).number(4, 1).bytes(4, byteArrayOf(0x22, 0x7f)),
            ),
        )
        .done()

    @Test fun damagedBytesAreSurvived() {
        for (length in 0 until tombstone.size) Tombstone.faultingThread(tombstone.copyOf(length))
        val random = java.util.Random(1)
        repeat(5_000) {
            val damaged = tombstone.copyOf()
            repeat(4) { damaged[random.nextInt(damaged.size)] = random.nextInt().toByte() }
            Tombstone.faultingThread(damaged)
        }
        assertEquals(emptyList<Any>(), Tombstone.faultingThread(ByteArray(64) { 0xff.toByte() }).frames)
    }

    @Test fun aLongTraceIsCut() {
        assertEquals(10, Tombstone.read(ByteArray(100).inputStream(), limit = 10).size)
    }
}

private class Source : DiagnosticSource {
    val found = ArrayList<Diagnostic>()
    val remembered = ArrayList<String?>()
    var asked = 0

    override fun since(time: Long): List<Diagnostic> {
        asked++
        return found.filter { it.timestamp > time }
    }

    override fun remember(sessionId: String?) {
        remembered.add(sessionId)
    }
}

private class Device(val queue: EventQueue = MemoryEventQueue()) {
    val source = Source()
    var time = 1_796_119_200_000

    fun client(change: (ArgosConfiguration) -> ArgosConfiguration = { it }): ArgosClient = ArgosClient(
        change(ArgosConfiguration(application, consent = true, captureSystemDiagnostics = true)),
        Parts(queue, now = { time }, diagnostics = source, background = { it.run() }),
    ).also { it.start() }

    fun died(sessionId: String? = null, crashed: Boolean = true, report: CrashReport = native()) {
        source.found.add(Diagnostic(time, sessionId, crashed) { report })
    }

    fun native() = CrashReport(
        type = "crash.native", severity = "fatal", category = "native", source = "exit_info", confidence = "high",
        threads = listOf(
            CrashThread("faulting", listOf(mapOf("module" to "libshop.so", "function" to CANARY, "address" to "0x10"))),
        ),
        modules = listOf(CrashModule("libshop.so", BUILD), CrashModule(CANARY, CANARY)),
    )

    fun events(): List<Map<*, *>> = queue.due(Long.MAX_VALUE, 1000).map { parsed(it.body) }

    fun of(type: String): List<Map<*, *>> = events().filter { it["event_type"] == type }
}

class SystemDiagnosticTest {
    @Test fun nothingFromBeforeConsentIsReportedAndNothingTwice() {
        val device = Device()
        device.died()
        device.time += 1000
        device.client().shutdown()
        assertEquals(emptyList<Any>(), device.of("crash.native"))

        device.time += 1000
        device.died()
        device.time += 1000
        device.client().shutdown()
        device.client().shutdown()
        assertEquals(1, device.of("crash.native").size)
    }

    @Test fun aReportKeepsOnlyListedNamesAndWellFormedBuildIdentifiers() {
        val device = Device()
        val listed = { it: ArgosConfiguration -> it.copy(catalog = mapOf("payload.modules[].name" to listOf("libshop.so"))) }
        device.client(listed).shutdown()
        device.time += 1000
        device.died()
        device.client(listed)
        val event = device.of("crash.native").single()
        assertEquals("fatal", event["severity"])
        val payload = event["payload"] as Map<*, *>
        assertEquals(listOf("native", "exit_info", "high"), listOf(payload["category"], payload["source"], payload["confidence"]))
        assertEquals(
            listOf(mapOf("name" to "libshop.so", "build_id" to BUILD), mapOf("name" to "[redacted]", "build_id" to "[redacted]")),
            payload["modules"],
        )
        val thread = (payload["threads"] as List<*>).single() as Map<*, *>
        assertEquals("faulting", thread["id"])
        assertEquals("[redacted]", ((thread["frames"] as List<*>).single() as Map<*, *>)["function"])
        assertTrue(device.events().none { CANARY in it.toString() })
    }

    @Test fun aConfirmedCrashEndsItsSessionAsCrashed() {
        val device = Device()
        val first = device.client()
        first.applicationEnteredForeground()
        val session = device.source.remembered.last()
        assertNotNull(session)
        // The process dies: nothing is shut down.
        device.time += 5000
        device.died(session)
        device.time += 5000
        device.client()
        val end = device.of("session.end").single()
        assertEquals("crashed", (end["payload"] as Map<*, *>)["state"])
        assertEquals(session, end["session_id"])
        assertEquals(session, device.of("crash.native").single()["session_id"])
        assertNull(device.of("crash.native").single()["breadcrumbs"])
    }

    @Test fun otherEndsLeaveTheSessionUnknown() {
        for (other in listOf(false, true)) {
            val device = Device()
            val first = device.client()
            first.applicationEnteredForeground()
            val session = device.source.remembered.last()
            device.time += 5000
            // A termination of the session, or a crash of another one.
            if (other) {
                device.died("00000000-0000-4000-8000-000000000009")
            } else {
                device.died(session, crashed = false)
            }
            device.client()
            assertEquals("unknown", (device.of("session.end").single()["payload"] as Map<*, *>)["state"])
        }
    }

    @Test fun withdrawalForgetsTheSessionAndWhatCameBefore() {
        val device = Device()
        val client = device.client()
        client.applicationEnteredForeground()
        client.setConsent(false)
        assertNull(device.source.remembered.last())
        device.time += 1000
        device.died()
        device.time += 1000
        client.setConsent(true)
        client.shutdown()
        device.client()
        assertEquals(emptyList<Any>(), device.of("crash.native"))
    }

    @Test fun aReportThatCannotBeReadDoesNotHideTheNext() {
        val device = Device()
        device.client().shutdown()
        device.time += 1000
        device.source.found.add(Diagnostic(device.time, null, true) { error(CANARY) })
        device.time += 1000
        device.died()
        val client = device.client()
        assertEquals(1, device.of("crash.native").size)
        assertEquals(1, client.status().storageFailures)
    }

    @Test fun aReportThatCouldNotBeQueuedIsReadAgain() {
        val memory = MemoryEventQueue()
        var refusals = 0
        val queue = object : EventQueue by memory {
            override fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String>): Boolean {
                if (refusals > 0 && events.isNotEmpty() && "diagnostics_through" in notes) {
                    refusals--
                    error(CANARY)
                }
                return memory.commit(events, session, notes)
            }
        }
        val device = Device(queue)
        device.client().shutdown()
        device.time += 1000
        device.died()
        device.time += 1000
        device.died()
        refusals = 1
        device.client().shutdown()
        assertEquals(0, device.of("crash.native").size)
        device.client()
        assertEquals(2, device.of("crash.native").size)
    }

    @Test fun aCrashThatNamesNoSessionMarksNone() {
        val device = Device()
        device.client().applicationEnteredForeground()
        device.time += 5000
        device.died(null)
        device.client()
        assertEquals("unknown", (device.of("session.end").single()["payload"] as Map<*, *>)["state"])
        assertNull(device.of("crash.native").single()["session_id"])
    }

    @Test fun theSystemIsNotAskedUnlessWanted() {
        val device = Device()
        device.client { it.copy(captureSystemDiagnostics = false) }.applicationEnteredForeground()
        assertEquals(0, device.source.asked)
        assertEquals(emptyList<Any>(), device.source.remembered)
    }
}

class HangTest {
    @Test fun hangsFollowTheForegroundWithoutSessions() {
        var observed: ArgosClient? = null
        val client = ArgosClient(
            ArgosConfiguration(application, consent = true, trackLifecycle = false, detectHangs = true),
            Parts(
                MemoryEventQueue(),
                lifecycle = { followed ->
                    observed = followed
                    ({})
                },
                watchdog = { _, _ -> ({}) },
            ),
        )
        client.start()
        assertEquals(client, observed)
        assertTrue(client.isAway)
        client.applicationEnteredForeground()
        assertFalse(client.isAway)
        client.applicationEnteredBackground()
        assertTrue(client.isAway)
        assertEquals(0, client.status().pending)
    }

    @Test fun aHangIsAnEstimateWithItsStack() {
        val device = Device()
        val client = device.client {
            it.copy(detectHangs = true, catalog = mapOf("payload.threads[].frames[].function" to listOf("pay")))
        }
        client.captureHang(
            arrayOf(StackTraceElement("shop.Cart", "pay", "Cart.kt", 3), StackTraceElement("shop.Cart", CANARY, null, -1)),
        )
        val event = device.of("crash.hang").single()
        assertEquals("warning", event["severity"])
        val payload = event["payload"] as Map<*, *>
        assertEquals(listOf("hang", "watchdog", "medium"), listOf(payload["category"], payload["source"], payload["confidence"]))
        val thread = (payload["threads"] as List<*>).single() as Map<*, *>
        assertEquals("main", thread["id"])
        assertEquals(listOf("pay", "[redacted]"), (thread["frames"] as List<*>).map { (it as Map<*, *>)["function"] })
    }

    @Test fun theThresholdIsBounded() {
        for (threshold in listOf(0L, 249L, 600_001L)) {
            val failure = assertThrows(ArgosConfigurationException::class.java) {
                Device().client { it.copy(hangThresholdMilliseconds = threshold) }
            }
            assertEquals(ArgosConfigurationException.Reason.INVALID_HANG_THRESHOLD, failure.reason)
        }
    }

    @Test fun eachSilenceIsReportedOnce() {
        val asked = LinkedBlockingQueue<Runnable>()
        val reports = LinkedBlockingQueue<Boolean>()
        val watchdog = Watchdog({ asked.add(it) }, 100) { reports.add(true) }
        watchdog.start()
        try {
            repeat(2) {
                val first = asked.poll(5, TimeUnit.SECONDS)!!
                assertNotNull(reports.poll(5, TimeUnit.SECONDS))
                // Still blocked: nothing more is asked or reported.
                assertNull(reports.poll(400, TimeUnit.MILLISECONDS))
                assertTrue(asked.isEmpty())
                first.run()
            }
        } finally {
            watchdog.stop()
        }
    }

    /** A silence little longer than the threshold must not fall between two questions. */
    @Test fun anAnsweringThreadIsSoonAskedAgain() {
        val asked = LinkedBlockingQueue<Boolean>()
        val watchdog = Watchdog({ asked.add(true); it.run() }, 1000) {}
        watchdog.start()
        Thread.sleep(900)
        watchdog.stop()
        assertTrue("${asked.size} questions", asked.size >= 3)
    }

    @Test fun aThreadThatAnswersIsNotReported() {
        val reports = LinkedBlockingQueue<Boolean>()
        val watchdog = Watchdog({ it.run() }, 100) { reports.add(true) }
        watchdog.start()
        assertNull(reports.poll(500, TimeUnit.MILLISECONDS))
        watchdog.stop()
    }
}
