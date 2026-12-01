package test.argos.sdk

import android.app.Application
import android.content.Context
import android.os.Build
import android.os.Debug
import android.os.Handler
import android.os.Looper
import java.lang.ref.WeakReference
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
    val device: () -> Map<String, String> = DeviceContext::current,
    /** Starts following the application and returns how to stop. */
    val lifecycle: ((ArgosClient) -> () -> Unit)? = null,
    val diagnostics: DiagnosticSource? = null,
    /** Starts watching the main thread and returns how to stop. */
    val watchdog: ((ArgosClient, Long) -> () -> Unit)? = null,
    /** Runs work that may be long away from the caller. */
    val background: (Runnable) -> Unit = { Thread(it, "argos-diagnostics").apply { isDaemon = true }.start() },
    val performance: PerformanceSource? = null,
    /** When the client began to be made, on the monotonic clock. */
    val began: Long = System.nanoTime(),
)

/**
 * Runtime of the SDK: lifecycle, consent, context, sessions, capture and
 * delivery. Every function is safe from any thread, and none throws into the application once the client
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
    private val readDevice = parts.device
    private val lifecycle = parts.lifecycle
    private val sendsDeviceContext = configuration.deviceContext
    private val tracksLifecycle = configuration.trackLifecycle
    private val sessionRules = SessionMachine.Rules(configuration.automaticSessions, configuration.sessionTimeoutMilliseconds)
    private val diagnostics = parts.diagnostics.takeIf { configuration.captureSystemDiagnostics }
    private val watchdog = parts.watchdog.takeIf { configuration.detectHangs }
    private val hangThreshold = configuration.hangThresholdMilliseconds

    /** The modules the application asked for, and its own limits. */
    private val asked = buildSet {
        if (configuration.captureNetwork) add("network")
        if (configuration.captureTraces) add("traces")
        if (configuration.captureFlows) add("flows")
        if (configuration.capturePerformance) add("performance")
        if (configuration.detectHangs) add("hangs")
        if (configuration.captureSystemDiagnostics) add("diagnostics")
    }
    private val localNetworkLimit = configuration.networkEventsPerMinute
    private val localTraceRate = configuration.traceSampleRate
    private val routes = catalog.values("payload.route")

    /** The server's own origin, whose delivery requests are never recorded. */
    private val ownOrigin = configuration.destination?.let { RequestTarget.parse(it.endpoint)?.origin }
    private val background = parts.background

    /** Null when performance is not measured. */
    private val performance = parts.performance.takeIf { configuration.capturePerformance }

    /** Sessions follow the application, and so do measures and the detection of hangs. */
    private val followsLifecycle = tracksLifecycle || watchdog != null || performance != null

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
    private var stopObserving: (() -> Unit)? = null
    private var stopWatching: (() -> Unit)? = null
    private var rememberedSession: String? = null

    /** The minute in which requests are being counted. */
    private var networkWindow = 0L
    private var networkCount = 0

    /** Events given up that the queue does not know of yet, by reason. */
    private val dropped = LinkedHashMap<String, Int>()

    /** The server's configuration in force, and what it leaves of what the application asked for. */
    private var kept: RemoteConfiguration? = null
    private var effective = EffectiveConfiguration(
        asked, configuration.traceSampleRate, configuration.networkEventsPerMinute, null,
    )

    /** Nothing is read before this, in Unix milliseconds. */
    private var configurationDue = 0L
    private val readsConfiguration = configuration.remoteConfiguration && parts.transport != null
    private val sendsDiagnostics = configuration.sendDiagnostics

    /** Events handed to the queue, and requests that got no answer or an error. */
    private var captured = 0
    private var deliveryFailures = 0

    /** What creating and starting the client took, in nanoseconds. */
    private var initNanoseconds = System.nanoTime() - parts.began

    /**
     * When the server last answered a read of the configuration, and when the
     * counters were last reported, in Unix milliseconds.
     */
    private var configurationSyncedAt: Long? = null
    private var diagnosticsSentAt: Long? = null

    /** What the queue had given up before this run, so that losses are of this run. */
    private var lostAtStart = 0

    /** The open flows, kept with the queue. */
    private var flows = FlowState()

    /** The period in the foreground being measured. */
    private var period: PerformancePeriod? = null
    private var stopFollowing: (() -> Unit)? = null

    /**
     * Where the application is, followed even without consent as it is not
     * collected then.
     */
    private var inForeground = false

    /** The session, once collection has begun and read what an earlier run left. */
    private var sessions: SessionState? = null
    private val breadcrumbs = ArrayList<String>()
    private val attributes = LinkedHashMap<ArgosAttribute, String>()
    private var device: Map<String, String>? = null

    private enum class Phase { NEW, STARTED, STOPPED }

    /** What an event takes from the client when its capture begins. */
    private data class Surroundings(
        val epoch: Int,
        val sessionId: String?,
        val breadcrumbs: List<String>,
        val attributes: Map<ArgosAttribute, String>,
        val device: Map<String, String>?,
    )

    private class Batch(val events: List<PendingEvent>, val epoch: Int, val attempt: Int)

    // Lifecycle

    /**
     * Opens the queue and starts collection when consent allows it. Further calls
     * change nothing, and a stopped client stays stopped.
     */
    public fun start() {
        val began = System.nanoTime()
        lock.withLock {
            if (phase != Phase.NEW) return
            phase = Phase.STARTED
            openQueue()
            if (transport != null) startDelivery(transport)
            loadConfiguration()
            beginSessions()
            initNanoseconds += System.nanoTime() - began
        }
        if (capturesUncaught) UncaughtExceptions.observe(this)
        // Before the lifecycle, so that it knows the activity that starts.
        val detach = performance?.attach()
        lock.withLock { if (phase == Phase.STARTED) stopFollowing = detach else detach?.invoke() }
        if (followsLifecycle) {
            val stop = lifecycle?.invoke(this)
            lock.withLock { if (phase == Phase.STARTED) stopObserving = stop else stop?.invoke() }
        }
        // Made where it is kept, so that a configuration read at the same time cannot make a second.
        lock.withLock {
            if (phase == Phase.STARTED && stopWatching == null && allows("hangs")) stopWatching = watchdog?.invoke(this, hangThreshold)
        }
    }

    /**
     * Stops for good without waiting for the network. A persistent queue keeps
     * its events for a later client.
     */
    public fun shutdown() {
        UncaughtExceptions.forget(this)
        lock.withLock {
            if (phase == Phase.STOPPED) return
            saveLosses()
            endPeriod()
            drive(SessionInput.SHUTDOWN)
            phase = Phase.STOPPED
            stopObserving?.invoke()
            stopObserving = null
            stopWatching?.invoke()
            stopWatching = null
            stopFollowing?.invoke()
            stopFollowing = null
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
            if (granted) {
                beginSessions()
                return
            }
            consentEpoch++
            transport?.cancel()
            sessions = null
            breadcrumbs.clear()
            attributes.clear()
            dropped.clear()
            flows = FlowState()
            forgetConfiguration()
            discardPeriod()
            remember(null)
            purgeRequired = true
            purge()
        }
    }

    // Context and sessions

    /**
     * Remembers a listed name, to join the events captured from now on. The last
     * hundred are kept, in memory. False when it was not kept.
     */
    public fun addBreadcrumb(name: String): Boolean = lock.withLock { collecting && leaveBreadcrumb(name) }

    /**
     * Sets or, with null, removes an attribute of the events captured from now
     * on. The value must be listed under `attributes.<name>`.
     */
    public fun setAttribute(attribute: ArgosAttribute, value: String?): Boolean = lock.withLock {
        when {
            !collecting -> false
            value == null -> {
                attributes.remove(attribute)
                true
            }
            !catalog.allows("attributes." + attribute.name.lowercase(Locale.US), value) -> false
            else -> {
                attributes[attribute] = value
                true
            }
        }
    }

    /**
     * Records that a screen is shown, and leaves a breadcrumb when its name is
     * also listed under `breadcrumbs[].name`.
     */
    public fun captureScreen(name: String): UUID? {
        addBreadcrumb(name)
        return capture(null) { event ->
            event["payload"] = mapOf("screen" to name)
            "navigation.screen"
        }
    }

    /** Ends the current session, if any, and starts another. */
    public fun startSession() {
        lock.withLock { drive(SessionInput.START) }
    }

    public fun endSession() {
        lock.withLock { drive(SessionInput.END) }
    }

    /**
     * Called by the SDK as activities start and stop. A client created after the
     * first activity started learns of the foreground at the next one.
     */
    public fun applicationEnteredForeground() {
        lock.withLock {
            inForeground = true
            enterForeground()
            beginPeriod()
        }
    }

    public fun applicationEnteredBackground() {
        lock.withLock {
            inForeground = false
            endPeriod()
            reportDiagnostics()
            if (!tracksLifecycle || sessions?.foreground != true) return
            leaveBreadcrumb(LIFECYCLE_BREADCRUMBS[1])
            drive(SessionInput.BACKGROUND)
        }
    }

    /** The lock is held. */
    private fun enterForeground() {
        if (!tracksLifecycle || !inForeground || !collecting || sessions?.foreground != false) return
        leaveBreadcrumb(LIFECYCLE_BREADCRUMBS[0])
        drive(SessionInput.FOREGROUND)
    }

    private fun leaveBreadcrumb(name: String): Boolean {
        if (!catalog.allows("breadcrumbs[].name", name)) return false
        breadcrumbs.add(name)
        if (breadcrumbs.size > BREADCRUMB_LIMIT) breadcrumbs.removeAt(0)
        return true
    }

    /**
     * Collection begins: reports the session an earlier run left, then follows
     * this one. The lock is held.
     */
    private fun beginSessions() {
        if (!collecting || sessions != null || !ready()) return
        // Wrapped, as there may be no stored session to read.
        val stored = attempt { listOf(queue.session()) } ?: return
        sessions = SessionState(session = stored.single())
        flows = attempt { listOf(queue.note(FLOWS_NOTE)) }?.single()?.let(FlowState::parse) ?: FlowState()
        val found = findDiagnostics()
        // A confirmed crash of the session's process ends the session as crashed.
        stored.single()?.let { session ->
            found.firstOrNull { it.crashed && it.sessionId == session.id }?.let { crash ->
                sessions = SessionMachine.step(
                    sessions!!, SessionInput.CRASH, crash.timestamp, { "" }, sessionRules,
                ).state
            }
        }
        drive(SessionInput.LAUNCH)
        enterForeground()
        beginPeriod()
        if (found.isNotEmpty()) report(found, consentEpoch)
    }

    // System diagnostics and hangs

    /**
     * What the system recorded since the last report, and never anything from
     * before consent was given. The lock is held.
     */
    private fun findDiagnostics(): List<Diagnostic> {
        val source = diagnostics?.takeIf { allows("diagnostics") }
        if (source == null) {
            // What the system recorded while the reports were switched off is never reported.
            if (diagnostics != null) attempt { queue.commit(emptyList(), SessionUpdate.Keep, mapOf(REPORTED_NOTE to now().toString())) }
            return emptyList()
        }
        return try {
            val since = queue.note(REPORTED_NOTE)?.toLongOrNull() ?: queue.note(CONSENT_NOTE)?.toLongOrNull()
            if (since == null) {
                attempt { queue.commit(emptyList(), SessionUpdate.Keep, mapOf(CONSENT_NOTE to now().toString())) }
                emptyList()
            } else {
                source.since(since).sortedBy { it.timestamp }
            }
        } catch (_: Exception) {
            storageFailures++
            emptyList()
        }
    }

    /** Queues each report with the note that it need not be read again. */
    private fun report(found: List<Diagnostic>, epoch: Int) = background {
        for (diagnostic in found) {
            try {
                val details = diagnostic.report()
                lock.withLock {
                    if (!collecting || consentEpoch != epoch || !ready()) return@background
                    // The report describes an earlier process: nothing of the
                    // present one joins it.
                    val around = Surroundings(epoch, diagnostic.sessionId, emptyList(), emptyMap(), surroundings().device)
                    val event = build(around, diagnostic.timestamp, now()) { fields ->
                        fields["severity"] = details.severity
                        fields["payload"] = details.payload()
                        details.type
                    }?.second
                    // After a failure, nothing newer is noted as read.
                    store(listOfNotNull(event), SessionUpdate.Keep, mapOf(REPORTED_NOTE to diagnostic.timestamp.toString()))
                        ?: return@background
                }
            } catch (_: Exception) {
                lock.withLock { storageFailures++ }
            }
        }
    }

    /**
     * True when the application is known to be in the background, or when the
     * client is too busy to tell.
     */
    internal val isAway: Boolean
        get() = locked(HANG_PATIENCE) { followsLifecycle && lifecycle != null && !inForeground } ?: true

    /** Records that the main thread is not answering, with its stack. */
    internal fun captureHang(stack: Array<StackTraceElement>) {
        if (!lock.withLock { allows("hangs") }) return
        capture(HANG_PATIENCE) { event ->
            event["severity"] = "warning"
            event["payload"] = CrashReport(
                type = "crash.hang",
                severity = "warning",
                category = "hang",
                source = "watchdog",
                confidence = "medium",
                threads = listOf(CrashThread("main", ErrorReport.frames(stack, ErrorReport.FRAME_LIMIT))),
            ).payload()
            "crash.hang"
        }
    }

    private fun remember(sessionId: String?) {
        if (sessionId == rememberedSession) return
        rememberedSession = sessionId
        try {
            diagnostics?.remember(sessionId)
        } catch (_: Exception) {
            storageFailures++
        }
    }

    /**
     * Applies one input to the session and records what it reports, together.
     * The lock is held.
     */
    private fun drive(input: SessionInput) {
        if (!collecting) return
        if (sessions == null) beginSessions()
        val current = sessions ?: return
        if (!ready()) return
        try {
            val time = now()
            val result = SessionMachine.step(current, input, time, { makeId().toString() }, sessionRules)
            sessions = result.state
            // Flows switched off are forgotten without a word.
            var state = if (allows("flows")) flows else FlowState()
            val events = ArrayList<PendingEvent>()
            fun historic(type: String, sessionId: String?, at: Long, payload: Map<String, String>) {
                // An event belongs to the session it reports, even one that ended.
                val around = surroundings().copy(sessionId = sessionId)
                build(around, at, time) { event ->
                    event["payload"] = payload
                    type
                }?.second?.let(events::add)
            }
            fun settle(reported: List<FlowEvent>) = reported.forEach { historic(it.type, it.sessionId, it.at, it.payload) }
            for (reported in result.events) {
                // The flows of a session that ends are abandoned just before it.
                if (reported.type == "session.end" && reported.sessionId != null) {
                    val ended = FlowMachine.step(state, FlowInput.SessionEnd(reported.sessionId), reported.at)
                    state = ended.state
                    settle(ended.events)
                }
                historic(reported.type, reported.sessionId, reported.at, reported.payload)
            }
            // What no session held goes with the run that left it, or with this one.
            val leaving = when (input) {
                SessionInput.LAUNCH -> FlowInput.Launch
                SessionInput.SHUTDOWN -> FlowInput.Shutdown
                else -> null
            }
            if (leaving != null) {
                val left = FlowMachine.step(state, leaving, time)
                state = left.state
                settle(left.events)
            }
            val changed = state != flows
            if (events.isNotEmpty() || result.state.session != current.session || changed) {
                val notes = if (changed) mapOf(FLOWS_NOTE to String(Json.encode(state.toMap()), Charsets.UTF_8)) else emptyMap()
                if (store(events, SessionUpdate.Save(result.state.session), notes) != null) flows = state
            }
            remember(result.state.session?.id)
        } catch (_: Exception) {
            storageFailures++
        }
    }

    public fun status(): ArgosStatus = lock.withLock {
        val losses = LinkedHashMap(queue.losses)
        for ((code, count) in dropped) losses[code] = (losses[code] ?: 0) + count
        ArgosStatus(
            currentState(), consent, queue.pending, losses, storageFailures, suspended, kept?.version ?: 0,
            captured, deliveryFailures, initNanoseconds / 1_000_000.0,
        )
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

    // Performance

    /**
     * Starts to measure when the application is in the foreground and collection
     * is on. The lock is held.
     */
    private fun beginPeriod() {
        val source = performance ?: return
        if (period != null || !inForeground || !collecting || !allows("performance")) return
        try {
            val created = PerformancePeriod(source.uptimeMilliseconds, source.processorMilliseconds)
            source.memory?.let { created.add(PerformanceSample.Memory(it)) }
            period = created
            source.start { sample ->
                if (sample is PerformanceSample.FirstFrame) {
                    captureStartup(sample.millisecondsSinceProcessStart)
                } else {
                    created.add(sample)
                }
            }
        } catch (_: Exception) {
            storageFailures++
        }
    }

    /** Reports the period that ends now. The lock is held. */
    private fun endPeriod() {
        val source = performance ?: return
        val ended = period ?: return
        period = null
        try {
            source.stop()
            if (!collecting || !ready()) return
            source.memory?.let { ended.add(PerformanceSample.Memory(it)) }
            val time = now()
            val around = surroundings()
            val events = ended.measures(source.uptimeMilliseconds, source.processorMilliseconds, source).mapNotNull { measure ->
                build(around, time, time) { fill(it, measure) }?.second
            }
            if (events.isNotEmpty()) store(events, SessionUpdate.Keep)
        } catch (_: Exception) {
            storageFailures++
        }
    }

    /** The lock is held. */
    private fun discardPeriod() {
        if (period == null) return
        period = null
        performance?.stop()
    }

    private fun captureStartup(milliseconds: Long) {
        capture(null) { fill(it, Measure.startup(milliseconds)) }
    }

    private fun fill(event: MutableMap<String, Any?>, measure: Measure): String {
        event["payload"] = measure.payload()
        return measure.type
    }

    // Configuration in force

    /**
     * Reads the server's configuration now, whatever the schedule, and returns the
     * status afterwards. Without the setting, a destination and consent, it reads
     * nothing. Do not wait for it on the main thread.
     */
    public fun refreshConfiguration(): Future<ArgosStatus> = lock.withLock {
        val thread = executor
        if (!collecting || transport == null || thread == null) return@withLock FutureTask { status() }.also { it.run() }
        FutureTask {
            readConfiguration(transport, true)
            status()
        }.also(thread::execute)
    }

    /**
     * The configuration kept with the queue, applied before collection begins so
     * that nothing it switched off starts. The lock is held.
     */
    private fun loadConfiguration() {
        if (!readsConfiguration) return
        val text = attempt { listOf(queue.note(CONFIGURATION_NOTE)) }?.single() ?: return
        RemoteConfiguration.read(text.toByteArray(Charsets.UTF_8))?.let(::use)
    }

    private fun forgetConfiguration() {
        kept = null
        configurationDue = 0
        effective = EffectiveConfiguration(asked, localTraceRate, localNetworkLimit, null)
    }

    /** Makes a document the one in force. The lock is held. */
    private fun use(document: RemoteConfiguration) {
        kept = document
        effective = EffectiveConfiguration(asked, localTraceRate, localNetworkLimit, document)
    }

    /** Starts and stops what the configuration in force allows. The lock is held. */
    private fun reconcile() {
        if (allows("performance")) beginPeriod() else discardPeriod()
        if (!allows("flows") && flows.flows.isNotEmpty()) {
            flows = FlowState()
            val empty = String(Json.encode(flows.toMap()), Charsets.UTF_8)
            attempt { queue.commit(emptyList(), SessionUpdate.Keep, mapOf(FLOWS_NOTE to empty)) }
        }
        if (!allows("hangs")) {
            stopWatching?.invoke()
            stopWatching = null
        } else if (stopWatching == null && watchdog != null && phase == Phase.STARTED) {
            stopWatching = watchdog.invoke(this, hangThreshold)
        }
    }

    /**
     * Asks for the document when it is due, with the same key as deliveries, and
     * keeps it when it is valid and not older than the one in force.
     */
    private fun readConfiguration(transport: Transport, force: Boolean) {
        val epoch = lock.withLock {
            val time = now()
            if (!readsConfiguration || !collecting || suspended || !(force || time >= configurationDue)) return@withLock null
            // Not again at once, whatever the answer.
            configurationDue = time + CONFIGURATION_RETRY
            consentEpoch
        } ?: return
        val response = transport.get(RemoteConfiguration.PATH) ?: return
        lock.withLock {
            if (!collecting || consentEpoch != epoch) return
            val time = now()
            when (response.status) {
                200 -> {
                    configurationDue = time + CONFIGURATION_INTERVAL
                    configurationSyncedAt = time
                    val document = RemoteConfiguration.read(response.body, kept?.version ?: 0) ?: return
                    // The same document again changes nothing.
                    if (document == kept) return
                    val text = String(response.body, Charsets.UTF_8)
                    if (attempt { queue.commit(emptyList(), SessionUpdate.Keep, mapOf(CONFIGURATION_NOTE to text)) } == null) return
                    use(document)
                    reconcile()
                }
                // A server with no document for this project, or no such route.
                404 -> {
                    configurationDue = time + CONFIGURATION_INTERVAL
                    configurationSyncedAt = time
                }
            }
        }
    }

    /**
     * Whether a module is on: the application asked for it and the server's
     * configuration has not switched it off. The lock is held.
     */
    private fun allows(module: String): Boolean = module in effective.modules

    /** The requests allowed a minute, or null when requests are not recorded. The lock is held. */
    private val networkLimit: Int?
        get() = if (allows("network")) effective.networkEventsPerMinute else null

    // Network

    /**
     * Times a request. End it with `succeed` or `fail` once the answer arrived.
     * Only the template listed under `payload.route` that matches the path is
     * recorded, never the address.
     */
    @JvmOverloads
    public fun startRequest(method: String, url: String, span: ArgosSpan? = null): ArgosRequest {
        val (collected, epoch) = lock.withLock { collecting to consentEpoch }
        return ArgosRequest(this, method.uppercase(Locale.US), if (collected) route(url) else null, epoch, span)
    }

    /**
     * Records a request that was timed elsewhere, with its answer's status or why
     * it failed, and returns its event ID, or null when nothing was queued.
     */
    @JvmOverloads
    public fun captureRequest(
        method: String,
        url: String,
        durationMilliseconds: Double,
        status: Int? = null,
        failure: ArgosNetworkFailure? = null,
        requestBytes: Long? = null,
        responseBytes: Long? = null,
        span: ArgosSpan? = null,
    ): UUID? {
        val route = route(url) ?: return null
        return record(
            NetworkCall(
                method.uppercase(Locale.US), route, durationMilliseconds, status, failure, requestBytes, responseBytes,
                span?.ids()?.takeIf { span.isSampled },
            ),
        )
    }

    /**
     * The route to record a request under, or null when it must not be: capture
     * is off, it is not a web request, or it delivers events of this client.
     */
    private fun route(url: String): String? {
        if (lock.withLock { networkLimit } == null) return null
        val target = RequestTarget.parse(url) ?: return null
        if (target.origin == ownOrigin && target.path == Destination.PATH) return null
        return Routes.match(routes, target.path)
    }

    /** With an epoch, records only while the consent it names lasts. */
    internal fun record(call: NetworkCall, epoch: Int? = null): UUID? {
        val admitted = call.isComplete &&
            lock.withLock { collecting && (epoch == null || epoch == consentEpoch) && admitRequest() }
        if (!admitted) return null
        return capture(null) { event ->
            call.ids?.let { (trace, span) ->
                event["trace_id"] = trace
                event["span_id"] = span
            }
            event["payload"] = call.payload()
            call.type
        }
    }

    // Traces

    /**
     * Starts a trace, whose first span this is, and decides once whether the trace
     * is kept. Pass the span to what runs within it, add its `traceparent` to the
     * requests it makes, and end it.
     */
    public fun startTrace(name: String): ArgosSpan = makeSpan(name, null)

    /** Starts a span within another, in the same trace and with the same fate. */
    public fun startSpan(name: String, parent: ArgosSpan): ArgosSpan = makeSpan(name, parent)

    private fun makeSpan(name: String, parent: ArgosSpan?): ArgosSpan {
        val (collected, epoch, recording, rate) = lock.withLock {
            Quadruple(collecting, consentEpoch, collecting && allows("traces"), effective.traceSampleRate)
        }
        val traceId = parent?.traceId ?: makeHex()
        // Outside collection nothing is kept, and downstream is told so.
        val sampled = parent?.isSampled ?: (recording && Tracing.isSampled(traceId, rate))
        return ArgosSpan(this, name, traceId, makeHex().takeLast(16), parent?.spanId, sampled, epoch, recording && collected)
    }

    private data class Quadruple(val first: Boolean, val second: Int, val third: Boolean, val fourth: Double)

    private fun makeHex(): String = makeId().toString().replace("-", "")

    /** A span that ended: queued when its trace is kept, otherwise counted. */
    internal fun record(call: SpanCall, epoch: Int): UUID? {
        val admitted = lock.withLock {
            if (!call.recording || !collecting || epoch != consentEpoch || !allows("traces")) return@withLock null
            if (!call.sampled) dropped[SAMPLED_OUT] = (dropped[SAMPLED_OUT] ?: 0) + 1
            call.sampled
        }
        if (admitted != true) return null
        return capture(null) { event ->
            event["trace_id"] = call.traceId
            event["span_id"] = call.spanId
            event["payload"] = call.payload()
            "trace.span"
        }
    }

    // Flows and events

    /**
     * Starts a flow, a journey through named steps, and returns it, or null when
     * flows are off, collection is, or too many flows are open. List its
     * definition, version and steps under `payload.definition`, `payload.version`
     * and `payload.step`. A flow the application does not end is reported as
     * abandoned, as inferred, when its session ends or the application next starts.
     */
    public fun startFlow(definition: String, version: String): ArgosFlow? = lock.withLock {
        if (!allows("flows") || !collecting) return@withLock null
        val id = makeId().toString()
        val start = FlowInput.Start(id, listed("payload.definition", definition), listed("payload.version", version), sessions?.session?.id)
        commitFlow(start, null)?.let { ArgosFlow(this, id, consentEpoch) }
    }

    /** One step, end or abandonment of a flow, while the consent it began under lasts. */
    internal fun advance(input: FlowInput, epoch: Int): UUID? = lock.withLock {
        commitFlow(if (input is FlowInput.Step) input.copy(name = listed("payload.step", input.name)) else input, epoch)
    }

    /**
     * A label as the privacy filter would keep it. The state of a flow is stored
     * before any event is, so it holds only what the catalog lists. The lock is held.
     */
    private fun listed(path: String, value: String): String = if (catalog.allows(path, value)) value else PrivacyFilter.MARKER

    /**
     * Applies one input to the flows, and queues what it reports with the new
     * state, all or nothing. The lock is held.
     */
    private fun commitFlow(input: FlowInput, epoch: Int?): UUID? {
        if (!collecting || !allows("flows") || (epoch ?: consentEpoch) != consentEpoch || !ready()) return null
        return try {
            val time = now()
            val result = FlowMachine.step(flows, input, time)
            if (result.refused) {
                dropped["flow_limit"] = (dropped["flow_limit"] ?: 0) + 1
                return null
            }
            val built = result.events.mapNotNull { reported ->
                build(surroundings().copy(sessionId = reported.sessionId), reported.at, time) { event ->
                    event["payload"] = reported.payload
                    reported.type
                }
            }
            if (built.isEmpty()) return null
            var update: SessionUpdate = SessionUpdate.Keep
            val current = sessions
            if (current?.session != null) {
                val next = SessionMachine.step(current, SessionInput.CAPTURE, time, { "" }, sessionRules).state
                sessions = next
                update = SessionUpdate.Save(next.session)
            }
            val note = String(Json.encode(result.state.toMap()), Charsets.UTF_8)
            val held = store(built.map { it.second }, update, mapOf(FLOWS_NOTE to note)) ?: return null
            // The state is written whether or not every event could be held.
            flows = result.state
            if (held) built.first().first else null
        } catch (_: Exception) {
            storageFailures++
            null
        }
    }

    /**
     * Records a named event of the application and returns its event ID, or null
     * when nothing was queued. List the name under `payload.name`.
     */
    public fun captureEvent(name: String): UUID? = capture(null) { event ->
        event["payload"] = mapOf("name" to name)
        "custom.event"
    }

    /** Counts one more request in this minute. The lock is held. */
    private fun admitRequest(): Boolean {
        val time = now()
        if (time < networkWindow || time - networkWindow >= 60_000) {
            saveLosses()
            networkWindow = time
            networkCount = 0
        }
        if (networkCount >= (networkLimit ?: 0)) {
            dropped[NETWORK_LOSS] = (dropped[NETWORK_LOSS] ?: 0) + 1
            return false
        }
        networkCount++
        return true
    }

    /** The lock is held. */
    private fun saveLosses() {
        if (dropped.isEmpty() || !collecting || !ready()) return
        val changes = dropped.map { (code, count) -> QueueChange.Lose(code, count) }
        if (attempt { queue.apply(changes) } != null) dropped.clear()
    }

    /** Saves an exception that is about to end the process. A later run sends it. */
    internal fun captureUncaught(error: Throwable) {
        capture(1000, SessionInput.CRASH) { event ->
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
    private fun capture(
        patience: Long?,
        activity: SessionInput = SessionInput.CAPTURE,
        fill: (MutableMap<String, Any?>) -> String,
    ): UUID? {
        try {
            val around = locked(patience) { if (collecting) surroundings() else null } ?: return null
            val time = now()
            val (id, pending) = build(around, time, time, fill) ?: return null
            return locked(patience) {
                if (!collecting || consentEpoch != around.epoch || !ready()) {
                    null
                } else {
                    var update: SessionUpdate = SessionUpdate.Keep
                    val current = sessions
                    if (current?.session != null) {
                        val next = SessionMachine.step(current, activity, time, { "" }, sessionRules).state
                        sessions = next
                        update = SessionUpdate.Save(next.session)
                    }
                    id.takeIf { store(listOf(pending), update) == true }
                }
            }
        } catch (_: Exception) {
            return null
        }
    }

    /** Queues events and counts them. The lock is held. */
    private fun store(events: List<PendingEvent>, session: SessionUpdate, notes: Map<String, String> = emptyMap()): Boolean? {
        val held = attempt { queue.commit(events, session, notes) }
        if (held != null) captured += events.size
        return held
    }

    /**
     * Queues one `sdk.diagnostic` event for each counter, at most once an hour.
     * They belong to no session and are not themselves counted. The lock is held.
     */
    private fun reportDiagnostics() {
        if (!sendsDiagnostics || !collecting || !ready()) return
        try {
            val time = now()
            // Once an hour for the install, not for the process: the time is kept with the queue.
            if (diagnosticsSentAt == null) diagnosticsSentAt = attempt { queue.note(DIAGNOSTICS_NOTE) ?: "" }?.toLongOrNull()
            val sent = diagnosticsSentAt
            if (sent != null && time >= sent && time - sent < DIAGNOSTICS_INTERVAL) return
            val lost = Math.max(0, lostIn(queue.losses) - lostAtStart) + lostIn(dropped)
            val counters = ArrayList<Pair<String, Double>>()
            counters.add("events.captured" to captured.toDouble())
            counters.add("events.lost" to lost.toDouble())
            counters.add("queue.pending" to queue.pending.toDouble())
            counters.add("storage.failures" to storageFailures.toDouble())
            counters.add("delivery.failures" to deliveryFailures.toDouble())
            counters.add("init.ms" to Math.rint(initNanoseconds / 10_000.0) / 100)
            if (readsConfiguration) {
                counters.add("config.version" to (kept?.version ?: 0).toDouble())
                configurationSyncedAt?.let { counters.add("config.sync_age_s" to (Math.max(0L, time - it) / 1000).toDouble()) }
            }
            val alone = Surroundings(consentEpoch, null, emptyList(), emptyMap(), null)
            val events = counters.mapNotNull { (name, value) ->
                build(alone, time, time) { fields ->
                    fields["payload"] = mapOf("name" to name, "value" to value)
                    "sdk.diagnostic"
                }?.second
            }
            // The time is written with the events, so that a failed write does not hold back the next try.
            if (events.isNotEmpty() && attempt { queue.commit(events, SessionUpdate.Keep, mapOf(DIAGNOSTICS_NOTE to time.toString())) } != null) {
                diagnosticsSentAt = time
            }
        } catch (_: Exception) {
            storageFailures++
        }
    }

    /** What was given up, apart from what was chosen not to be kept. */
    private fun lostIn(losses: Map<String, Int>): Int = losses.filter { it.key != SAMPLED_OUT }.values.sum()

    /** The lock is held. */
    private fun surroundings(): Surroundings {
        if (sendsDeviceContext && device == null) device = readDevice()
        return Surroundings(consentEpoch, sessions?.session?.id, breadcrumbs.toList(), attributes.toMap(), device)
    }

    /** The filtered event, ready to be queued, or null when the filter refuses it. */
    private fun build(
        around: Surroundings,
        time: Long,
        queuedAt: Long,
        fill: (MutableMap<String, Any?>) -> String,
    ): Pair<UUID, PendingEvent>? {
        val id = makeId()
        val event = LinkedHashMap<String, Any?>()
        event["schema_version"] = "1.0"
        event["event_id"] = id.toString()
        event["timestamp"] = timestamp(time)
        event["application"] = application.fields.toMap()
        event["sdk"] = mapOf("name" to SDK_NAME, "version" to SDK_VERSION)
        event["event_type"] = fill(event)
        around.sessionId?.let { event["session_id"] = it }
        if (around.breadcrumbs.isNotEmpty()) event["breadcrumbs"] = around.breadcrumbs.map { mapOf("name" to it) }
        if (around.attributes.isNotEmpty()) {
            event["attributes"] = around.attributes.entries.associate { (name, value) -> name.name.lowercase(Locale.US) to value }
        }
        around.device?.let { event["device"] = it }
        val clean = PrivacyFilter.filter(event, catalog) ?: return null
        // Retention counts from the time of queuing, not of the event.
        val importance = Importance.of(event["event_type"] as String)
        return id to PendingEvent(id.toString(), Json.encode(clean), queuedAt, importance = importance)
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
            lostAtStart = lostIn(queue.losses)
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
        saveLosses()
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
        readConfiguration(transport, false)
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
        if (response == null || response.status == 429 || response.status in 500..599) deliveryFailures++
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
        private const val BREADCRUMB_LIMIT = 100
        private val LIFECYCLE_BREADCRUMBS = listOf("app.foreground", "app.background")
        private const val CONSENT_NOTE = "consent_since"
        private const val REPORTED_NOTE = "diagnostics_through"
        private val HANG_THRESHOLDS = 250L..600_000L
        private const val HANG_PATIENCE = 1000L
        private const val NETWORK_LOSS = "rate_limited"
        private const val SAMPLED_OUT = "sampled_out"
        private const val DIAGNOSTICS_NOTE = "diagnostics_sent"
        private const val FLOWS_NOTE = "flows"
        private const val CONFIGURATION_NOTE = "remote_config"
        private const val CONFIGURATION_INTERVAL = 6 * 3600 * 1000L
        private const val DIAGNOSTICS_INTERVAL = 3600 * 1000L
        private const val CONFIGURATION_RETRY = 15 * 60 * 1000L
        private const val YEAR_MILLISECONDS = 366L * 24 * 3600 * 1000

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
            if (configuration.sendDiagnostics) ArgosDiagnostic.NAMES.forEach { allow("payload.name", it) }
            SessionMachine.endReasons.forEach { allow("payload.end_reason", it) }
            if (configuration.trackLifecycle) LIFECYCLE_BREADCRUMBS.forEach { allow("breadcrumbs[].name", it) }
            if (configuration.deviceContext) DeviceContext.fields.forEach { allow("device", it) }
            if (configuration.capturePerformance) {
                Measure.metrics.forEach { allow("payload.metric", it) }
                Measure.units.forEach { allow("payload.unit", it) }
                Measure.methods.forEach { allow("payload.method", it) }
            }
            if (configuration.captureNetwork) {
                ArgosNetworkFailure.values().forEach { allow("payload.failure_category", it.name.lowercase(Locale.US)) }
            }
            // What the SDK itself writes in a crash report.
            if (configuration.captureSystemDiagnostics || configuration.detectHangs) {
                listOf("native", "anr", "hang", "termination").forEach { allow("payload.category", it) }
                listOf("exit_info", "watchdog").forEach { allow("payload.source", it) }
                listOf("main", "faulting").forEach { allow("payload.threads[].id", it) }
                // Identifiers read from the binaries by the system.
                allow("build_ids", "hex")
            }
            val catalog = PrivacyCatalog(vocabulary)
            if (configuration.sessionTimeoutMilliseconds !in 1000..YEAR_MILLISECONDS) {
                throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_SESSION_TIMEOUT)
            }
            if (configuration.hangThresholdMilliseconds !in HANG_THRESHOLDS) {
                throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_HANG_THRESHOLD)
            }
            if (!(configuration.traceSampleRate in 0.0..1.0)) {
                throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_SAMPLE_RATE)
            }
            if (configuration.networkEventsPerMinute !in 1..6000) {
                throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_NETWORK_LIMIT)
            }
            return catalog
        }

        private fun androidParts(context: Context, configuration: ArgosConfiguration): Parts {
            val began = System.nanoTime()
            // Checked first, so that a refused configuration claims no queue.
            vocabulary(configuration)
            val lifecycle = (context.applicationContext as? Application)?.let { host ->
                { client: ArgosClient ->
                    val observer = LifecycleObserver(host, client)
                    observer.start()
                    observer::stop
                }
            }
            val performance = (context.applicationContext as? Application)
                ?.takeIf { configuration.capturePerformance }?.let(::AndroidPerformance)
            val diagnostics = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                ExitDiagnostics(context.applicationContext)
            } else {
                null
            }
            val watchdog = { client: ArgosClient, threshold: Long -> watchMainThread(client, threshold) }
            val destination = configuration.destination?.let(::Destination)
                ?: return Parts(
                    MemoryEventQueue(), lifecycle = lifecycle, diagnostics = diagnostics, watchdog = watchdog,
                    performance = performance, began = began,
                )
            // Files that Android does not restore onto another device.
            val root = context.applicationContext.noBackupFilesDir
            val directory = QueueDirectory.claim(QueueDirectory.standard(root, destination.origin, configuration.application))
            return Parts(
                SqliteEventQueue(directory.path),
                HttpsTransport(destination),
                directory,
                Delivery.FLUSH_MILLISECONDS,
                lifecycle = lifecycle,
                diagnostics = diagnostics,
                watchdog = watchdog,
                performance = performance,
                began = began,
            )
        }

        private fun watchMainThread(client: ArgosClient, threshold: Long): () -> Unit {
            val main = Looper.getMainLooper()
            val handler = Handler(main)
            val watched = WeakReference(client)
            val watchdog = Watchdog({ handler.post(it) }, threshold) {
                // Read first, while the thread is still blocked.
                val stack = main.thread.stackTrace
                // A debugger stops threads, and a background application is idle.
                val current = watched.get()
                if (current != null && !Debug.isDebuggerConnected() && !current.isAway) current.captureHang(stack)
            }
            watchdog.start()
            return watchdog::stop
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
