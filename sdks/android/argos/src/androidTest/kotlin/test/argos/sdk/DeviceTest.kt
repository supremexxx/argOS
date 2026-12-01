package test.argos.sdk

import android.database.sqlite.SQLiteDatabase
import android.os.Build
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.util.UUID
import java.util.concurrent.TimeUnit
import org.json.JSONArray
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith

private val context get() = InstrumentationRegistry.getInstrumentation().targetContext

/** Reads a shared file packaged with the tests, using the platform's reader. */
private fun vectorFile(name: String): Map<*, *> {
    val assets = InstrumentationRegistry.getInstrumentation().context.assets
    fun convert(value: Any?): Any? = when (value) {
        null, JSONObject.NULL -> null
        is JSONObject -> value.keys().asSequence().associateWith { convert(value.get(it)) }
        is JSONArray -> (0 until value.length()).map { convert(value.get(it)) }
        is Number -> value.toDouble()
        else -> value
    }
    val text = assets.open(name).use { String(it.readBytes(), Charsets.UTF_8) }
    return convert(JSONObject(text)) as Map<*, *>
}

@RunWith(AndroidJUnit4::class)
class DeviceVectorTest {
    @Test fun privacyMatchesTheReference() = VectorRunner.privacy(vectorFile("privacy.json"))

    @Test fun deliveryMatchesTheReference() = VectorRunner.delivery(vectorFile("delivery.json"))

    @Test fun sessionsMatchTheReference() = VectorRunner.sessions(vectorFile("sessions.json"))

    @Test fun routesMatchTheReference() = VectorRunner.routes(vectorFile("routes.json"))

    @Test fun flowsMatchTheReference() = VectorRunner.flows(vectorFile("flows.json"))

    @Test fun tracesMatchTheReference() = VectorRunner.traces(vectorFile("traces.json"))

    @Test fun remoteConfigurationMatchesTheReference() = VectorRunner.remoteConfiguration(vectorFile("remote-config.json"))

    /** The values of this very system must pass the formats the server applies. */
    @Test fun theDeviceContextOfThisSystemIsKept() {
        for ((field, value) in DeviceContext.current()) assertTrue("$field: $value", Formats.isDeviceValue(value, field))
        assertEquals(DeviceContext.fields, DeviceContext.current().keys.toList())
    }
}

@RunWith(AndroidJUnit4::class)
class SqliteQueueTest {
    private val directory = File(context.cacheDir, "argos-tests-" + UUID.randomUUID())
    private val database = File(directory, SqliteEventQueue.DATABASE_NAME)
    private val marker = File(directory, SqliteEventQueue.MARKER_NAME)
    private val queues = ArrayList<SqliteEventQueue>()

    @After fun remove() {
        queues.forEach { it.close() }
        directory.deleteRecursively()
    }

    private fun queue(maximumBytes: Int = EventQueue.DEFAULT_BYTES, open: Boolean = true) =
        SqliteEventQueue(directory, maximumBytes).also {
            queues.add(it)
            if (open) it.open()
        }

    /** Whether any file of the queue holds the text. */
    private fun onDisk(text: String): Boolean =
        directory.walkTopDown().filter { it.isFile }.any { String(it.readBytes(), Charsets.ISO_8859_1).contains(text) }

    @Test fun dropsTheOldest() = QueueContract.dropsTheOldestEventsAndCountsLosses(queue(10))

    @Test fun appliesChanges() = QueueContract.appliesChangesAndCountsEachLossOnce(queue())

    @Test fun limitsAndExpires() = QueueContract.limitsAndExpires(queue())

    @Test fun keepsTheSession() = QueueContract.keepsTheSessionWithItsEvents(queue(10))

    @Test fun keepsNotes() = QueueContract.keepsNotesUntilAPurge(queue())

    @Test fun givesUpTheLeastImportant() = QueueContract.makesRoomAtTheExpenseOfTheLeastImportant(queue(10))

    @Test fun givesUpMany() = QueueContract.makesRoomForALargeEventAtTheExpenseOfMany(queue(800))

    @Test fun aQueueOfAnEarlierVersionIsRead() {
        assertTrue(directory.mkdirs())
        SQLiteDatabase.openOrCreateDatabase(database, null).use {
            it.execSQL(
                "CREATE TABLE events (sequence INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, body BLOB NOT NULL, " +
                    "bytes INTEGER NOT NULL, queued_at INTEGER NOT NULL, attempt INTEGER NOT NULL, next_at INTEGER NOT NULL)",
            )
            it.execSQL(
                "INSERT INTO events (id, body, bytes, queued_at, attempt, next_at) VALUES (?, x'31', 1, 5, 0, 5)",
                arrayOf<Any>(queued(1).id),
            )
            for ((number, type) in listOf(3 to "crash.native", 4 to "error.handled")) {
                val body = "{\"event_type\":\"$type\"}".toByteArray()
                it.execSQL(
                    "INSERT INTO events (id, body, bytes, queued_at, attempt, next_at) VALUES (?, ?, ?, 5, 0, 5)",
                    arrayOf<Any>(queued(number).id, body, body.size),
                )
            }
        }
        val queue = queue()
        assertEquals(
            listOf(Importance.ORDINARY, Importance.REPORT, Importance.REPORT),
            queue.due(10, 10).map { it.importance },
        )
        assertTrue(queue.append(queued(2)))
        assertEquals(4, queue.pending)
    }

    @Test fun survivesReopening() {
        val first = queue()
        for (number in 1..3) first.append(queued(number))
        first.apply(listOf(QueueChange.Postpone(queued(1).id, 7000, 3), QueueChange.Remove(queued(2).id, "oversize")))
        first.close()
        val second = queue()
        assertEquals(2, second.pending)
        assertEquals(mapOf("oversize" to 1), second.losses)
        val events = second.find(listOf(queued(1).id, queued(3).id))
        assertEquals(listOf(3 to 7000L, 0 to 1000L), events.map { it.attempt to it.nextAt })
        assertEquals(queued(3).body.toList(), events[1].body.toList())
    }

    private fun purgedContentLeavesTheDisk(open: Boolean) {
        val queue = queue()
        // Enough rows to span several pages.
        for (number in 1..200) queue.append(PendingEvent(queued(number).id, (CANARY + number).repeat(40).toByteArray(), 1))
        assertTrue(onDisk(CANARY))
        if (!open) queue.close()
        queue.purge()
        assertFalse(onDisk(CANARY))
        assertFalse(marker.exists())
        queue.open()
        assertEquals(0, queue.pending)
    }

    @Test fun purgedContentLeavesAnOpenQueue() = purgedContentLeavesTheDisk(true)

    @Test fun purgedContentLeavesAClosedQueue() = purgedContentLeavesTheDisk(false)

    @Test fun deletedEventsAreOverwritten() {
        val queue = queue()
        queue.append(PendingEvent(queued(1).id, CANARY.toByteArray(), 1))
        queue.apply(listOf(QueueChange.Remove(queued(1).id)))
        assertFalse(onDisk(CANARY))
    }

    @Test fun purgingAQueueThatNeverExistedWritesNothing() {
        queue(open = false).purge()
        assertFalse(directory.exists())
    }

    @Test fun anInterruptedPurgeResumesAtTheNextOpening() {
        val first = queue()
        first.append(queued(1))
        first.close()
        assertTrue(marker.createNewFile())
        assertEquals(0, queue().pending)
        assertFalse(marker.exists())
    }

    @Test fun aDamagedDatabaseIsReplacedAndCounted() {
        assertTrue(directory.mkdirs())
        database.writeBytes(ByteArray(8192) { 0x41 })
        val queue = queue()
        assertEquals(mapOf("queue_corrupt" to 1), queue.losses)
        assertTrue(queue.append(queued(1)))
    }

    @Test fun anUnusableDirectoryFails() {
        directory.writeBytes(ByteArray(0))
        assertThrows(Exception::class.java) { queue() }
    }
}

@RunWith(AndroidJUnit4::class)
class ExitDiagnosticsTest {
    @Test fun theSystemAnswersFromAndroid11() {
        assumeTrue(Build.VERSION.SDK_INT >= Build.VERSION_CODES.R)
        val source = ExitDiagnostics(context)
        source.remember(UUID.randomUUID().toString())
        source.remember(null)
        // Whatever ended earlier processes of the tests can be read.
        source.since(0).forEach { assertTrue(it.report().type.startsWith("crash.")) }
        assertEquals(emptyList<Diagnostic>(), source.since(System.currentTimeMillis() + 1000))
    }
}

@RunWith(AndroidJUnit4::class)
class DeviceClientTest {
    private val key = "argos_ingest_abcDEF012"

    // Port 9 of the loopback interface has no listener.
    private val configuration = ArgosConfiguration(
        application.copy(environment = UUID.randomUUID().toString()),
        consent = true,
        destination = ArgosDestination("https://127.0.0.1:9", key),
    )
    private val clients = ArrayList<ArgosClient>()
    private val directory = QueueDirectory.standard(context.noBackupFilesDir, "https://127.0.0.1:9", configuration.application)

    @After fun remove() {
        clients.forEach { it.shutdown() }
        directory.deleteRecursively()
    }

    private fun client(consent: Boolean = true) =
        ArgosClient(context, configuration.copy(consent = consent)).also { clients.add(it) }

    @Test fun theQueueOutlivesItsClientOutsideBackups() {
        val first = client()
        first.start()
        first.captureLog(ArgosSeverity.INFO, CANARY)
        first.captureError(RuntimeException(CANARY))
        assertEquals(2, first.flush().get(30, TimeUnit.SECONDS).pending)
        val refusal = assertThrows(ArgosConfigurationException::class.java) { client() }
        assertEquals(ArgosConfigurationException.Reason.QUEUE_IN_USE, refusal.reason)
        first.shutdown()
        assertTrue(File(directory, SqliteEventQueue.DATABASE_NAME).path.startsWith(context.noBackupFilesDir.path))
        val second = client()
        second.start()
        assertEquals(2 to ArgosState.RUNNING, second.status().pending to second.state)
    }

    @Test fun withdrawingBeforeStartDiscardsAnEarlierQueue() {
        val first = client()
        first.start()
        first.captureLog(ArgosSeverity.INFO, "x")
        first.shutdown()
        val second = client(consent = false)
        second.setConsent(false)
        second.start()
        second.setConsent(true)
        assertEquals(0, second.status().pending)
    }

    @Test fun consentCanBeWithdrawnOnTheMainThreadDuringADelivery() {
        val client = client()
        client.start()
        client.captureLog(ArgosSeverity.INFO, "x")
        val pending = client.flush()
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            client.setConsent(false)
            client.shutdown()
        }
        assertEquals(0, pending.get(30, TimeUnit.SECONDS).pending)
    }

    @Test fun anUnreachableServerGivesNoAnswer() {
        val transport = HttpsTransport(Destination(configuration.destination!!))
        assertNull(transport.send("{}".toByteArray(), false))
        transport.invalidate()
        assertNull(transport.send("{}".toByteArray(), false))
    }
}
