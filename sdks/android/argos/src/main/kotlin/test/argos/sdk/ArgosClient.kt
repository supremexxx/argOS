package test.argos.sdk

import android.content.Context
import java.util.Calendar
import java.util.GregorianCalendar
import java.util.Locale
import java.util.TimeZone
import java.util.UUID
import java.util.concurrent.Executors
import java.util.concurrent.Future
import java.util.concurrent.FutureTask
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

/** What a client is made of; tests replace the parts. */
internal class Parts(
    val queue: EventQueue,
    val transport: Transport? = null,
    val directory: QueueDirectory? = null,
    /** Zero leaves delivery to explicit calls of `flush`. */
    val flushMilliseconds: Long = 0,
    val now: () -> Long = System::currentTimeMillis,
    val makeId: () -> UUID = UUID::randomUUID,
    val random: () -> Double = Math::random,
)

/**
 * Runtime of the SDK: lifecycle, consent, capture and delivery. Every function
 * is safe from any thread, and none throws into the application once the client
 * is created.
 */
public class ArgosClient internal constructor(configuration: ArgosConfiguration, parts: Parts) {
    /**
     * Reports an invalid configuration with [ArgosConfigurationException].
     * Nothing is read or written until [start].
     */
    public constructor(context: Context, configuration: ArgosConfiguration) :
        this(configuration, androidParts(context, configuration))

    private val application = configuration.application
    private val catalog = vocabulary(configuration)
    private val capturesUncaught = configuration.captureUncaughtExceptions
    private val transport = parts.transport
    private val directory = parts.directory
    private val flushMilliseconds = parts.flushMilliseconds
    private val now = parts.now
    private val makeId = parts.makeId
    private val random = parts.random

    // `lock` guards every property below it.
    private val lock = ReentrantLock()
    private var queue = parts.queue
    private var phase = Phase.NEW
    private var consent = configuration.consent

    /** Changes at each withdrawal, so that work in progress is discarded. */
    private var consentEpoch = 0
    private var storageFailures = 0
    private var lastWriteFailed = false
    private var usesFallback = false

    /**
     * A withdrawal that has not yet removed everything. Nothing is written or
     * sent until it has.
     */
    private var purgeRequired = false
    private var suspended = false
    private var compresses = true

    /** Nothing is sent before this time, in Unix milliseconds. */
    private var pausedUntil = 0L
    private var executor: ScheduledExecutorService? = null

    /** A delivery that has not started yet; later calls of `flush` share it. */
    private var queued: FutureTask<ArgosStatus>? = null

    private enum class Phase { NEW, STARTED, STOPPED }

    private class Batch(val events: List<PendingEvent>, val epoch: Int, val attempt: Int)

    // Lifecycle

    /**
     * Opens the queue and starts collection when consent allows it. Further calls
     * change nothing, and a stopped client stays stopped.
     */
    public fun start() {
        lock.withLock {
            if (phase != Phase.NEW) return
            phase = Phase.STARTED
            openQueue()
            if (transport != null) startDelivery(transport)
        }
        if (capturesUncaught) UncaughtExceptions.observe(this)
    }

    /**
     * Stops for good without waiting for the network. A persistent queue keeps
     * its events for a later client.
     */
    public fun shutdown() {
        UncaughtExceptions.forget(this)
        lock.withLock {
            if (phase == Phase.STOPPED) return
            phase = Phase.STOPPED
            transport?.invalidate()
            // Deliveries already asked for still run, and stop at once.
            executor?.shutdown()
            attempt { queue.close() }
            directory?.release()
        }
    }

    public val state: ArgosState get() = lock.withLock { currentState() }

    /** True while captured events are accepted. */
    public val isEnabled: Boolean get() = lock.withLock { collecting }

    /**
     * Withdrawing consent stops collection and discards what is still local,
     * including what an earlier run left on disk.
     */
    public fun setConsent(granted: Boolean) {
        lock.withLock {
            consent = granted
            if (granted) return
            consentEpoch++
            transport?.cancel()
            purgeRequired = true
            purge()
        }
    }

    public fun status(): ArgosStatus = lock.withLock {
        ArgosStatus(currentState(), consent, queue.pending, queue.losses, storageFailures, suspended)
    }

    // Capture

    /**
     * Records a log entry and returns its event ID, or null when nothing was
     * queued. The message is always redacted: only the severity and a category
     * listed under `payload.category` carry meaning.
     */
    @JvmOverloads
    public fun captureLog(severity: ArgosSeverity, message: String, category: String = DEFAULT_CATEGORY): UUID? =
        capture(null) { event ->
            event["severity"] = severity.name.lowercase(Locale.US)
            event["payload"] = mapOf("category" to category, "message" to message)
            "log.entry"
        }

    /**
     * Records an exception or error with its stack and causes, never a message,
     * and returns its event ID, or null when nothing was queued. List the types
     * under `payload.type` and `payload.causes[].type`, and the classes, methods
     * and files under `payload.frames[].module`, `function` and `file`.
     */
    @JvmOverloads
    public fun captureError(error: Throwable, handled: Boolean = true): UUID? = capture(null) { event ->
        event["payload"] = ErrorReport.payload(error, handled)
        if (handled) "error.handled" else "error.exception"
    }

    /** Saves an exception that is about to end the process. A later run sends it. */
    internal fun captureUncaught(error: Throwable) {
        capture(1000) { event ->
            event["severity"] = "fatal"
            event["payload"] = ErrorReport.payload(error, handled = false)
            "error.exception"
        }
    }

    /**
     * Builds, filters and queues one event. `fill` runs only when collection is
     * on, outside the lock, and returns the event type. With patience, the
     * capture is abandoned rather than waiting longer for the lock.
     */
    private fun capture(patience: Long?, fill: (MutableMap<String, Any?>) -> String): UUID? {
        try {
            val epoch = locked(patience) { if (collecting) consentEpoch else null } ?: return null
            val id = makeId()
            val time = now()
            val event = LinkedHashMap<String, Any?>()
            event["schema_version"] = "1.0"
            event["event_id"] = id.toString()
            event["timestamp"] = timestamp(time)
            event["application"] = application.fields.toMap()
            event["sdk"] = mapOf("name" to SDK_NAME, "version" to SDK_VERSION)
            event["event_type"] = fill(event)
            val clean = PrivacyFilter.filter(event, catalog) ?: return null
            val pending = PendingEvent(id.toString(), Json.encode(clean), time)
            return locked(patience) {
                if (!collecting || consentEpoch != epoch || !ready()) {
                    null
                } else {
                    id.takeIf { attempt { queue.append(pending) } == true }
                }
            }
        } catch (_: Exception) {
            return null
        }
    }

    private fun <T> locked(patience: Long?, body: () -> T): T? {
        if (patience == null) {
            lock.lock()
        } else if (!lock.tryLock(patience, TimeUnit.MILLISECONDS)) {
            return null
        }
        try {
            return body()
        } finally {
            lock.unlock()
        }
    }

    // Queue (the lock is held)

    private fun openQueue() {
        if (purgeRequired) purge()
        try {
            queue.open()
            // Retention also applies to what is never sent.
            queue.expire(now() - Delivery.RETENTION_MILLISECONDS)
        } catch (_: Exception) {
            storageFailures++
            try {
                queue.close()
            } catch (_: Exception) {
                storageFailures++
            }
            queue = FallbackEventQueue(queue)
            usesFallback = true
        }
    }

    private fun purge() {
        if (attempt { queue.purge() } != null) purgeRequired = false
    }

    private fun ready(): Boolean {
        if (purgeRequired) purge()
        return !purgeRequired && attempt { queue.open() } != null
    }

    /** Runs one storage operation and remembers whether it failed. */
    private fun <T : Any> attempt(operation: () -> T): T? = try {
        operation().also { lastWriteFailed = false }
    } catch (_: Exception) {
        storageFailures++
        lastWriteFailed = true
        null
    }

    // Delivery

    private fun startDelivery(transport: Transport) {
        val created = Executors.newSingleThreadScheduledExecutor { work ->
            Thread(work, "argos-delivery").apply {
                isDaemon = true
                priority = Thread.MIN_PRIORITY
            }
        }
        executor = created
        if (flushMilliseconds > 0) {
            // A failure must not end the schedule.
            created.scheduleWithFixedDelay({ deliverSafely(transport) }, 0, flushMilliseconds, TimeUnit.MILLISECONDS)
        }
    }

    /**
     * Sends what is due on the SDK's thread; the result is the status afterwards.
     * Calls made before a delivery starts share it. Nothing is sent without a
     * destination or consent, and events waiting for a retry stay queued. Do not
     * wait for the result on the main thread.
     */
    public fun flush(): Future<ArgosStatus> = lock.withLock {
        queued?.let { return it }
        val thread = executor
        if (!collecting || transport == null || thread == null) {
            return FutureTask { status() }.also { it.run() }
        }
        val task = FutureTask {
            lock.withLock { queued = null }
            deliverSafely(transport)
            status()
        }
        queued = task
        thread.execute(task)
        task
    }

    private fun deliverSafely(transport: Transport) {
        try {
            deliver(transport)
        } catch (_: Exception) {
            lock.withLock { storageFailures++ }
        }
    }

    private fun deliver(transport: Transport) {
        // Groups left to send after a request that was too large or refused.
        val groups = ArrayList<List<String>>()
        repeat(REQUESTS_PER_FLUSH) {
            val batch = lock.withLock { nextBatch(groups) } ?: return
            val envelopeId = makeId().toString()
            var body = envelope(envelopeId, batch.events)
            var compressed = false
            if (lock.withLock { compresses } && body.size > COMPRESSION_THRESHOLD) {
                body = Gzip.compress(body)
                compressed = true
            }
            // A withdrawal may have happened while the envelope was built.
            if (!lock.withLock { collecting && consentEpoch == batch.epoch }) return
            val response = transport.send(body, compressed)
            val more = lock.withLock { settle(batch, envelopeId, response, compressed) } ?: return
            groups.addAll(more)
        }
    }

    private fun nextBatch(groups: MutableList<List<String>>): Batch? {
        if (!collecting || suspended || !ready()) return null
        val time = now()
        if (attempt { queue.expire(time - Delivery.RETENTION_MILLISECONDS) } == null || time < pausedUntil) return null
        while (true) {
            val group = if (groups.isEmpty()) null else groups.removeAt(0)
            val found = attempt {
                if (group != null) queue.find(group) else queue.due(time, Delivery.BATCH_EVENTS)
            } ?: return null
            var bytes = 0
            val events = found.take(Delivery.BATCH_EVENTS).takeWhile {
                bytes += it.body.size
                bytes <= BATCH_BYTES
            }
            if (events.isNotEmpty()) return Batch(events, consentEpoch, events.maxOf { it.attempt })
            if (groups.isEmpty()) return null
        }
    }

    private fun envelope(id: String, events: List<PendingEvent>): ByteArray {
        val output = java.io.ByteArrayOutputStream()
        val header = "{\"schema_version\":\"1.0\",\"envelope_id\":\"$id\",\"sent_at\":\"${timestamp(now())}\",\"events\":["
        output.write(header.toByteArray(Charsets.UTF_8))
        events.forEachIndexed { index, event ->
            if (index > 0) output.write(','.code)
            output.write(event.body)
        }
        output.write("]}".toByteArray(Charsets.UTF_8))
        return output.toByteArray()
    }

    /**
     * Applies the decisions for one answer and returns the groups to send next,
     * or null when this delivery must stop.
     */
    private fun settle(batch: Batch, envelopeId: String, response: Delivery.Response?, compressed: Boolean): List<List<String>>? {
        // Consent may have been withdrawn while the request was in flight.
        if (!collecting || consentEpoch != batch.epoch) return null
        val time = now()
        val snapshot = Delivery.Snapshot(envelopeId, batch.events.map { Delivery.Entry(it.id, it.queuedAt) })
        val plan = attempt { Delivery.plan(snapshot, response, batch.attempt, time, random()) } ?: return null
        val changes = ArrayList<QueueChange>()
        val isolated = ArrayList<String>()
        for (decision in plan.decisions) {
            val id = decision.eventId
            val hold = QueueChange.Postpone(id, decision.expiresAt ?: time)
            when (decision.action) {
                Delivery.Action.ACK -> changes.add(QueueChange.Remove(id))
                Delivery.Action.LOSS -> changes.add(QueueChange.Remove(id, decision.code))
                Delivery.Action.RETRY ->
                    changes.add(QueueChange.Postpone(id, decision.retryAt ?: time, batch.attempt + 1))
                Delivery.Action.SUSPEND_KEY -> suspended = true
                Delivery.Action.SPLIT -> {}
                // Sent again as plain JSON from now on.
                Delivery.Action.CHECK_ENCODING -> if (compressed) compresses = false else changes.add(hold)
                Delivery.Action.ISOLATE -> if (batch.events.size > 1) isolated.add(id) else changes.add(hold)
                Delivery.Action.HOLD, Delivery.Action.AWAIT_EXPIRY -> changes.add(hold)
            }
        }
        if (attempt { queue.apply(changes) } == null) return null
        // An unreachable or overloaded server gets no further request now, and
        // after 429 or 503 none before the retry it asked for.
        val status = response?.status ?: return null
        if (status == 429 || status == 503) pausedUntil = plan.decisions.mapNotNull { it.retryAt }.maxOrNull() ?: pausedUntil
        if (status == 429 || status in 500..599) return null
        // A refused envelope is narrowed until the offending event is alone.
        return plan.batches + Delivery.halves(isolated)
    }

    // State

    private val collecting: Boolean get() = phase == Phase.STARTED && consent

    private fun currentState(): ArgosState = when {
        phase == Phase.NEW -> ArgosState.UNINITIALIZED
        phase == Phase.STOPPED -> ArgosState.STOPPED
        !consent -> ArgosState.DISABLED
        lastWriteFailed || usesFallback || purgeRequired || suspended -> ArgosState.DEGRADED
        else -> ArgosState.RUNNING
    }

    internal companion object {
        const val SDK_NAME = "argos.kotlin"
        const val SDK_VERSION = "0.0.0-development"
        const val DEFAULT_CATEGORY = "app"
        const val BATCH_BYTES = 4 * 1024 * 1024 + 512 * 1024
        const val REQUESTS_PER_FLUSH = 20
        private const val COMPRESSION_THRESHOLD = 1024

        /** Validates the application and catalog, adding the build constants. */
        fun vocabulary(configuration: ArgosConfiguration): PrivacyCatalog {
            val vocabulary = LinkedHashMap(configuration.catalog)
            fun allow(path: String, value: String) {
                val values = vocabulary[path].orEmpty()
                if (value !in values) vocabulary[path] = values + value
            }
            // The application and SDK identity are constants of this build.
            for ((name, value) in configuration.application.fields) {
                if (value.isEmpty() || utf8Length(value) > PrivacyCatalog.BYTES_PER_VALUE) {
                    throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_APPLICATION_FIELD, name)
                }
                allow("application.$name", value)
            }
            allow("sdk.name", SDK_NAME)
            allow("sdk.version", SDK_VERSION)
            allow("payload.category", DEFAULT_CATEGORY)
            return PrivacyCatalog(vocabulary)
        }

        private fun androidParts(context: Context, configuration: ArgosConfiguration): Parts {
            // Checked first, so that a refused configuration claims no queue.
            vocabulary(configuration)
            val destination = configuration.destination?.let(::Destination) ?: return Parts(MemoryEventQueue())
            // Files that Android does not restore onto another device.
            val root = context.applicationContext.noBackupFilesDir
            val directory = QueueDirectory.claim(QueueDirectory.standard(root, destination.origin, configuration.application))
            return Parts(
                SqliteEventQueue(directory.path),
                HttpsTransport(destination),
                directory,
                Delivery.FLUSH_MILLISECONDS,
            )
        }

        fun timestamp(milliseconds: Long): String {
            val calendar = GregorianCalendar(TimeZone.getTimeZone("UTC"), Locale.US)
            calendar.timeInMillis = milliseconds
            return String.format(
                Locale.US, "%04d-%02d-%02dT%02d:%02d:%02d.%03dZ",
                calendar.get(Calendar.YEAR), calendar.get(Calendar.MONTH) + 1, calendar.get(Calendar.DAY_OF_MONTH),
                calendar.get(Calendar.HOUR_OF_DAY), calendar.get(Calendar.MINUTE), calendar.get(Calendar.SECOND),
                calendar.get(Calendar.MILLISECOND),
            )
        }
    }
}
