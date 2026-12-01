package test.argos.sdk

// The part of `protocol/schemas/v1/telemetry-envelope.schema.json` that applies
// to a filtered event of an implemented family. The filter has already fixed which fields
// exist; this checks their presence, types and formats.

internal object EventSchema {
    private val sessionStates = mapOf(
        "session.start" to setOf("started"),
        "session.heartbeat" to setOf("active", "background", "resumed", "unknown"),
        "session.end" to setOf("ended", "crashed", "unknown"),
    )
    private val crashes = setOf("crash.fatal", "crash.native", "crash.anr", "crash.hang", "crash.termination")
    private val confidences = setOf("low", "medium", "high")
    private val types = setOf("error.exception", "error.handled", "log.entry", "navigation.screen") +
        sessionStates.keys + setOf("lifecycle.foreground", "lifecycle.background") + crashes +
        setOf("network.request", "network.failure") + listOf("startup", "render", "memory", "cpu").map { "performance.$it" }
    private val method = Regex("[A-Z]+")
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
            return event.containsKey("severity") && payload["message"] is String && text(payload["category"], ::isName)
        }
        sessionStates[type]?.let { states ->
            return event.containsKey("session_id") && text(payload["state"]) { it in states } &&
                optional(payload, "end_reason", ::nonEmpty)
        }
        if (type.startsWith("lifecycle.")) return payload["transition"] == type.removePrefix("lifecycle.")
        if (type == "navigation.screen") return text(payload["screen"], ::isName)
        if (type in crashes) return crash(payload)
        if (type.startsWith("network.")) return network(payload, type == "network.request")
        if (type.startsWith("performance.")) return measure(payload)
        return error(payload, type == "error.handled")
    }

    private fun network(payload: Map<*, *>, answered: Boolean): Boolean =
        payload.containsKey(if (answered) "status_code" else "failure_category") &&
            text(payload["method"], method::matches) &&
            text(payload["route"], Routes::isRoute) &&
            number(payload["duration_ms"]) { it >= 0 } &&
            optional(payload, "status_code") { value -> number(value) { it >= 100 && it <= 599 && it == Math.rint(it) } } &&
            optional(payload, "failure_category", ::nonEmpty) &&
            optional(payload, "request_bytes", ::isIndex) &&
            optional(payload, "response_bytes", ::isIndex)

    private fun measure(payload: Map<*, *>): Boolean =
        text(payload["metric"], ::isName) && number(payload["value"]) && nonEmpty(payload["unit"]) &&
            nonEmpty(payload["method"]) && number(payload["period_ms"]) { it >= 0 } &&
            number(payload["coverage"]) { it >= 0 && it <= 1 }

    private fun number(value: Any?, check: (Double) -> Boolean = { true }): Boolean =
        value is Number && check(value.toDouble())

    private fun crash(payload: Map<*, *>): Boolean =
        nonEmpty(payload["category"]) && nonEmpty(payload["source"]) && payload["confidence"] in confidences &&
            optional(payload, "threads") { threads ->
                threads is List<*> && threads.all { it is Map<*, *> && nonEmpty(it["id"]) && optional(it, "frames", ::frames) }
            } &&
            optional(payload, "modules") { modules ->
                modules is List<*> && modules.all { it is Map<*, *> && nonEmpty(it["name"]) && optional(it, "build_id", ::nonEmpty) }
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

    /** A logical name of at most 128 bytes. */
    private fun isName(value: String): Boolean = value.isNotEmpty() && utf8Length(value) <= 128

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
