package test.argos.sdk

/**
 * Port of `protocol/contracts/v1/remote-config.mjs`, checked against the shared
 * vectors. What a server's document says; it can only switch modules off and
 * lower limits.
 */
internal data class RemoteConfiguration(
    val version: Int,
    val off: Set<String>,
    val traceSampleRate: Double?,
    val networkEventsPerMinute: Int?,
) {
    companion object {
        const val PATH = "/api/ingest/v1/config"
        const val DOCUMENT_BYTES = 16 * 1024

        /** The modules the server may switch off. */
        val modules = listOf("network", "performance", "traces", "flows", "hangs", "diagnostics")

        /**
         * What a document says, or null when it must be ignored: it is too large, is
         * not JSON or is ambiguous, names no supported major version or no version
         * number, or is older than the one already kept. A field of the wrong type is
         * ignored on its own, and so are unknown fields.
         */
        fun read(bytes: ByteArray, keptVersion: Int = 0): RemoteConfiguration? {
            if (bytes.size > DOCUMENT_BYTES) return null
            val document = Json.parseObject(bytes) ?: return null
            val schema = document["schema_version"] as? String ?: return null
            if (!Formats.isVersion(schema)) return null
            val number = (document["version"] as? Number)?.toDouble() ?: return null
            if (number != Math.rint(number) || number < 1 || number > Int.MAX_VALUE || number.toInt() < keptVersion) return null
            val switches = document["modules"] as? Map<*, *>
            val off = if (switches == null) emptySet() else modules.filter { switches[it] == false }.toSet()
            val rate = (document["trace_sample_rate"] as? Number)?.toDouble()?.takeIf { it in 0.0..1.0 }
            val limit = (document["network_events_per_minute"] as? Number)?.toDouble()
                ?.takeIf { it == Math.rint(it) && it >= 1 && it <= 6000 }?.toInt()
            return RemoteConfiguration(number.toInt(), off, rate, limit)
        }
    }
}

/**
 * What is in force: what the application asked for, narrowed by the server's
 * document and never widened by it.
 */
internal data class EffectiveConfiguration(
    /** The modules that are on. */
    val modules: Set<String>,
    val traceSampleRate: Double,
    val networkEventsPerMinute: Int,
) {
    constructor(asked: Set<String>, traceSampleRate: Double, networkEventsPerMinute: Int, remote: RemoteConfiguration?) : this(
        asked - (remote?.off ?: emptySet()),
        minOf(traceSampleRate, remote?.traceSampleRate ?: 1.0),
        minOf(networkEventsPerMinute, remote?.networkEventsPerMinute ?: 6000),
    )
}
