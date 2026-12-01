package test.argos.sdk

import java.util.UUID
import java.util.concurrent.Executors
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

/** A queue that records every write and can be told to fail. */
internal class Disk : EventQueue by MemoryEventQueue() {
    val written = ArrayList<ByteArray>()
    var broken = false

    /** Deletions fail while writes still work. */
    var keeps = false
    var purges = 0

    override val pending: Int get() = written.size

    override fun commit(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String>): Boolean {
        check(!broken)
        written.addAll(events.map { it.body })
        return true
    }

    override fun purge() {
        check(!broken && !keeps)
        written.clear()
        purges++
    }
}

internal fun client(
    queue: EventQueue = Disk(),
    consent: Boolean = true,
    catalog: Map<String, List<String>> = emptyMap(),
    start: Boolean = true,
): ArgosClient = ArgosClient(ArgosConfiguration(application, catalog, consent), Parts(queue)).also { if (start) it.start() }

internal fun parsed(bytes: ByteArray): Map<*, *> = Json.parseObject(bytes)!!

class ClientTest {
    @Test fun lifecycle() {
        val client = client(start = false)
        assertEquals(ArgosState.UNINITIALIZED, client.state)
        assertFalse(client.isEnabled)
        assertNull(client.captureLog(ArgosSeverity.INFO, "x"))
        client.start()
        client.start()
        assertEquals(ArgosState.RUNNING, client.state)
        assertNotNull(client.captureLog(ArgosSeverity.INFO, "x"))
        client.setConsent(false)
        assertEquals(ArgosState.DISABLED, client.state)
        assertFalse(client.isEnabled)
        client.setConsent(true)
        assertEquals(ArgosState.RUNNING, client.state)
        client.shutdown()
        client.start()
        client.setConsent(true)
        assertEquals(ArgosState.STOPPED, client.state)
        assertNull(client.captureLog(ArgosSeverity.INFO, "x"))
    }

    @Test fun consentIsOffByDefaultAndNoErrorIsRead() {
        val disk = Disk()
        val client = ArgosClient(ArgosConfiguration(application), Parts(disk))
        client.start()
        var read = false
        val error = object : RuntimeException() {
            override fun getStackTrace(): Array<StackTraceElement> {
                read = true
                return super.getStackTrace()
            }
        }
        assertEquals(ArgosState.DISABLED, client.state)
        assertNull(client.captureError(error))
        assertFalse(read)
        assertEquals(0, disk.written.size)
    }

    @Test fun onlyFilteredEventsAreWritten() {
        val disk = Disk()
        val client = client(disk, catalog = mapOf("payload.category" to listOf("checkout")))
        val first = client.captureLog(ArgosSeverity.WARNING, CANARY, "checkout")!!
        client.captureLog(ArgosSeverity.INFO, CANARY, CANARY)
        client.captureLog(ArgosSeverity.DEBUG, CANARY)
        assertEquals(3, disk.written.size)
        assertFalse(disk.written.any { String(it, Charsets.UTF_8).contains(CANARY) })
        val events = disk.written.map(::parsed)
        assertEquals(first.toString(), events[0]["event_id"])
        assertEquals(listOf("checkout", "[redacted]", "app"), events.map { (it["payload"] as Map<*, *>)["category"] })
        assertEquals(listOf("warning", "info", "debug"), events.map { it["severity"] })
        assertEquals("android", (events[0]["application"] as Map<*, *>)["platform"])
        assertEquals("argos.kotlin", (events[0]["sdk"] as Map<*, *>)["name"])
    }

    /** The Node reference validates the same file in its own tests. */
    @Test fun aCapturedEventMatchesTheSharedExample() {
        val disk = Disk()
        val client = ArgosClient(
            ArgosConfiguration(application, consent = true),
            Parts(disk, now = { 1_796_119_200_250 }, makeId = { UUID.fromString("0000000A-0000-4000-8000-00000000000B") }),
        )
        client.start()
        client.captureLog(ArgosSeverity.INFO, CANARY)
        assertEquals(vectorFile("kotlin-log.json"), parsed(disk.written.single()))
    }

    @Test fun withdrawingConsentPurges() {
        val disk = Disk()
        val client = client(disk)
        client.captureLog(ArgosSeverity.INFO, "x")
        client.setConsent(false)
        assertEquals(0, disk.written.size)
        assertEquals(1, disk.purges)
        assertEquals(0, client.status().pending)
    }

    @Test fun aCaptureOverlappingAWithdrawalIsDiscarded() {
        val disk = Disk()
        val client = client(disk)
        val error = object : RuntimeException() {
            override fun getStackTrace(): Array<StackTraceElement> {
                client.setConsent(false)
                client.setConsent(true)
                return emptyArray()
            }
        }
        assertNull(client.captureError(error))
        assertEquals(0, disk.written.size)
        assertNotNull(client.captureLog(ArgosSeverity.INFO, "x"))
    }

    @Test fun storageFailuresDegradeWithoutThrowing() {
        val disk = Disk()
        val client = client(disk)
        disk.broken = true
        assertNull(client.captureLog(ArgosSeverity.ERROR, "x"))
        assertEquals(ArgosState.DEGRADED, client.state)
        assertTrue(client.isEnabled)
        disk.broken = false
        assertNotNull(client.captureLog(ArgosSeverity.ERROR, "x"))
        assertEquals(ArgosState.RUNNING, client.state)
        disk.broken = true
        client.setConsent(false)
        assertEquals(ArgosState.DISABLED, client.state)
        assertEquals(2, client.status().storageFailures)
        // Nothing is accepted until the withdrawn events are really gone.
        client.setConsent(true)
        assertNull(client.captureLog(ArgosSeverity.ERROR, "x"))
        assertEquals(ArgosState.DEGRADED, client.state)
        disk.broken = false
        assertNotNull(client.captureLog(ArgosSeverity.ERROR, "x"))
        assertEquals(1, disk.written.size)
        assertEquals(ArgosState.RUNNING, client.state)
    }

    @Test fun nothingIsAddedWhileWithdrawnEventsRemain() {
        val disk = Disk()
        val client = client(disk)
        client.captureLog(ArgosSeverity.INFO, "x")
        disk.keeps = true
        client.setConsent(false)
        client.setConsent(true)
        assertNull(client.captureLog(ArgosSeverity.INFO, "x"))
        assertEquals(1, disk.written.size)
        assertEquals(ArgosState.DEGRADED, client.state)
        disk.keeps = false
        assertNotNull(client.captureLog(ArgosSeverity.INFO, "x"))
        assertEquals(1, disk.written.size)
        assertEquals(1, disk.purges)
    }

    @Test fun concurrentCapturesAreAllQueued() {
        val client = client(MemoryEventQueue())
        val pool = Executors.newFixedThreadPool(8)
        val ids = (1..500).map { pool.submit<UUID?> { client.captureLog(ArgosSeverity.INFO, "x") } }.map { it.get() }
        pool.shutdown()
        assertEquals(500, ids.filterNotNull().toSet().size)
        assertEquals(500, client.status().pending)
    }

    @Test fun invalidApplicationFieldsAreReported() {
        for (value in listOf("", "é".repeat(65))) {
            val failure = assertThrows(ArgosConfigurationException::class.java) {
                ArgosClient(ArgosConfiguration(application.copy(build = value)), Parts(MemoryEventQueue()))
            }
            assertEquals(ArgosConfigurationException.Reason.INVALID_APPLICATION_FIELD to "build", failure.reason to failure.detail)
        }
    }
}
