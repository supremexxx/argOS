package test.argos.sdk

/**
 * Static metadata of the application build. The values pass the privacy filter
 * as written, so use build constants only.
 */
public data class ArgosApplication(
    val id: String,
    val release: String,
    val build: String,
    val environment: String,
    val platform: String = "android",
) {
    internal val fields: List<Pair<String, String>>
        get() = listOf("id" to id, "release" to release, "build" to build, "platform" to platform, "environment" to environment)
}

/** Where events are delivered. */
public class ArgosDestination(
    /** An HTTPS URL of the ingestion server. Its path is ignored. */
    public val endpoint: String,
    /** A collection key of the project, which can only send events. */
    public val collectionKey: String,
    /**
     * DER certificates of a private authority. When any is given, only these
     * authorities are trusted for the endpoint.
     */
    public val trustedCertificates: List<ByteArray> = emptyList(),
)

public data class ArgosConfiguration(
    val application: ArgosApplication,
    /**
     * Labels allowed through the privacy filter, by field path. At most 100
     * values of 128 UTF-8 bytes per path. Never fill it from user data.
     */
    val catalog: Map<String, List<String>> = emptyMap(),
    /** Collection stays off until this is true or `setConsent(true)` is called. */
    val consent: Boolean = false,
    /** Without a destination, events stay in memory and nothing is sent. */
    val destination: ArgosDestination? = null,
    /** Reports the exceptions that no thread catches. */
    val captureUncaughtExceptions: Boolean = false,
    /**
     * Adds the name and version of the system and the model of the device to
     * every event. The server keeps them only if its catalog allows it.
     */
    val deviceContext: Boolean = false,
    /**
     * Reports when the application enters the foreground or the background, and
     * leaves a breadcrumb for it.
     */
    val trackLifecycle: Boolean = true,
    /**
     * Starts a session with the foreground, and another after
     * [sessionTimeoutMilliseconds] in the background. Without it, only
     * `startSession` starts one.
     */
    val automaticSessions: Boolean = true,
    val sessionTimeoutMilliseconds: Long = 30 * 60 * 1000L,
    /**
     * Reports the native crashes, unresponsiveness and terminations that Android
     * recorded, from Android 11, at the next start.
     */
    val captureSystemDiagnostics: Boolean = false,
    /**
     * Reports, as an estimate, a main thread that does not answer for
     * [hangThresholdMilliseconds], with its stack.
     */
    val detectHangs: Boolean = false,
    val hangThresholdMilliseconds: Long = 5000,
    /**
     * Records the requests given to `startRequest` or `captureRequest`, under the
     * route templates listed in the catalog under `payload.route`.
     */
    val captureNetwork: Boolean = false,
    /** How many requests are recorded in a minute; the others are counted as lost. */
    val networkEventsPerMinute: Int = 600,
    /**
     * Reports the cold start, and for each period in the foreground the slow and
     * frozen frames, the memory and the processor use. Starts and frames are
     * measured from Android 7.
     */
    val capturePerformance: Boolean = false,
    /**
     * Records the spans started with `startTrace` and `startSpan`. A new trace is
     * kept with the probability [traceSampleRate], from 0 to 1.
     */
    val captureTraces: Boolean = false,
    val traceSampleRate: Double = 1.0,
    /** Records the flows started with `startFlow`. */
    val captureFlows: Boolean = false,
    /**
     * Reads the configuration the server gives this project's SDKs, which can only
     * switch modules off and lower limits.
     */
    val remoteConfiguration: Boolean = false,
    /**
     * Reports counters about the SDK itself, as `sdk.diagnostic` events, when the
     * application goes to the background and at most once an hour. List their
     * names under `payload.name`; [ArgosDiagnostic.NAMES] has them all.
     */
    val sendDiagnostics: Boolean = false,
)

/** The counters sent when `sendDiagnostics` is on, as the `payload.name` of an `sdk.diagnostic` event. */
public object ArgosDiagnostic {
    @JvmField
    public val NAMES: List<String> = listOf(
        "events.captured", "events.lost", "queue.pending", "storage.failures", "delivery.failures", "init.ms",
        "config.version", "config.sync_age_s",
    )
}

/** The attribute names the protocol allows. */
public enum class ArgosAttribute { PHASE, SOURCE, REASON }

public class ArgosConfigurationException(
    public val reason: Reason,
    /** The application field or catalog path at fault. */
    public val detail: String? = null,
) : IllegalArgumentException(if (detail == null) reason.name else "${reason.name}: $detail") {
    public enum class Reason {
        /** An application field is empty or longer than 128 UTF-8 bytes. */
        INVALID_APPLICATION_FIELD,

        /** A catalog path lists more than 100 values or a value over 128 UTF-8 bytes. */
        INVALID_CATALOG,

        /** The endpoint is not an HTTPS URL with a host and without credentials. */
        INVALID_ENDPOINT,
        INVALID_COLLECTION_KEY,

        /** A trusted certificate is not valid DER. */
        INVALID_CERTIFICATE,

        /** Another client of this process already uses the queue of this destination. */
        QUEUE_IN_USE,

        /** The session timeout is not from one second to a year. */
        INVALID_SESSION_TIMEOUT,

        /** The hang threshold is not from a quarter of a second to ten minutes. */
        INVALID_HANG_THRESHOLD,

        /** The network limit is not from one to six thousand a minute. */
        INVALID_NETWORK_LIMIT,

        /** The trace sample rate is not a number from 0 to 1. */
        INVALID_SAMPLE_RATE,
    }
}
