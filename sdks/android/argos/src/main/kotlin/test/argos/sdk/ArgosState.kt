package test.argos.sdk

/** The states of the public SDK contract. */
public enum class ArgosState { UNINITIALIZED, INITIALIZING, RUNNING, DEGRADED, DISABLED, STOPPED }

public enum class ArgosSeverity { DEBUG, INFO, WARNING, ERROR, FATAL }

/** Counters about the SDK itself. It never holds event content. */
public data class ArgosStatus(
    val state: ArgosState,
    val consent: Boolean,
    val pending: Int,
    /** Lost events by reason. */
    val losses: Map<String, Int>,
    val storageFailures: Int,
    /** The server refused the collection key; sending resumes with a new client. */
    val suspended: Boolean,
    /** The version of the server's configuration in force, or 0 for none. */
    val configurationVersion: Int = 0,
    /** Events handed to the queue since the client started, whether or not it could keep them. */
    val captured: Int = 0,
    /** Requests to the server that got no answer or an error. */
    val deliveryFailures: Int = 0,
    /** What creating and starting the client took, in milliseconds. */
    val initializationMilliseconds: Double = 0.0,
)
