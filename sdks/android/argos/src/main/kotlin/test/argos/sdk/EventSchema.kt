package test.argos.sdk

// The part of `protocol/schemas/v1/telemetry-envelope.schema.json` that applies
// to a filtered error or log event. The filter has already fixed which fields
// exist; this checks their presence, types and formats.

internal object EventSchema {
    private val types = setOf("error.exception", "error.handled", "log.entry")
    private val severities = setOf("debug", "info", "warning", "error", "fatal")
    private val locations = listOf("function", "file", "module", "address", "raw")

    fun accepts(event: Map<String, Any?>): Boolean {
        val type = event["event_type"] as? String ?: return false
        val valid = type in types &&
            text(event["schema_version"], Formats::isVersion) &&
            text(event["event_id"], Formats::isUuid) &&
            text(event["timestamp"], Formats::isUtcTimestamp) &&
            optional(event, "sequence") { text(it, Formats::isUInt64) } &&
            optional(event, "severity") { it in severities } &&
            optional(event, "session_id") { text(it, Formats::isUuid) } &&
            optional(event, "trace_id") { value -> text(value) { Formats.isTraceId(it, 32) } } &&
            optional(event, "span_id") { value -> text(value) { Formats.isTraceId(it, 16) } } &&
            named(event["application"], listOf("id", "release", "build", "platform", "environment")) &&
            named(event["sdk"], listOf("name", "version"))
        val payload = event["payload"] as? Map<*, *>
        if (!valid || payload == null) return false
        if (type == "log.entry") {
            return event.containsKey("severity") && payload["message"] is String &&
                text(payload["category"]) { it.isNotEmpty() && utf8Length(it) <= 128 }
        }
        return error(payload, type == "error.handled")
    }

    private fun error(payload: Map<*, *>, handled: Boolean): Boolean {
        val marked = payload["handled"] as? Boolean ?: return false
        val causes = payload["causes"] as? List<*> ?: return false
        return nonEmpty(payload["type"]) && payload["message"] is String && (!handled || marked) &&
            frames(payload["frames"]) &&
            causes.all { cause ->
                cause is Map<*, *> && nonEmpty(cause["type"]) &&
                    optional(cause, "message") { it is String } && optional(cause, "frames", ::frames)
            }
    }

    private fun frames(value: Any?): Boolean {
        val frames = value as? List<*> ?: return false
        return frames.size <= 256 && frames.all { frame ->
            frame is Map<*, *> && locations.any { frame.containsKey(it) } &&
                locations.all { optional(frame, it, ::nonEmpty) } &&
                listOf("line", "column").all { optional(frame, it, ::isIndex) }
        }
    }

    private fun isIndex(value: Any?): Boolean {
        val number = (value as? Number)?.toDouble() ?: return false
        return number >= 0 && number == Math.rint(number)
    }

    private fun named(value: Any?, keys: List<String>): Boolean =
        value is Map<*, *> && keys.all { nonEmpty(value[it]) }

    private fun text(value: Any?, check: (String) -> Boolean): Boolean = value is String && check(value)

    private fun nonEmpty(value: Any?): Boolean = value is String && value.isNotEmpty()

    private fun optional(map: Map<*, *>, key: String, check: (Any?) -> Boolean): Boolean =
        !map.containsKey(key) || check(map[key])
}
