package test.argos.sdk

// Port of `protocol/contracts/v1/privacy.mjs`, checked against the shared
// vectors. Only the paths described here may reach storage. The error, crash,
// log, session, lifecycle, navigation, network, performance, trace, flow and
// custom families are implemented; every other family is refused.

/**
 * The labels allowed through the filter, listed by field path as in the protocol
 * privacy contract. Values come from reviewed build constants.
 */
internal class PrivacyCatalog(values: Map<String, List<String>> = emptyMap()) {
    private val allowed: Map<String, Set<String>> = values.mapValues { (path, labels) ->
        if (labels.size > VALUES_PER_PATH || labels.any { utf8Length(it) > BYTES_PER_VALUE } ||
            (path == "device" && !DeviceContext.fields.containsAll(labels)) ||
            (path == "build_ids" && labels.any { it != "hex" })
        ) {
            throw ArgosConfigurationException(ArgosConfigurationException.Reason.INVALID_CATALOG, path)
        }
        labels.toHashSet()
    }

    /** The listed labels of a path. */
    fun values(path: String): Collection<String> = allowed[path].orEmpty()

    /** Matches the whole value, code unit for code unit. */
    fun allows(path: String, value: String): Boolean = allowed[path]?.contains(value) == true

    companion object {
        const val VALUES_PER_PATH = 100
        const val BYTES_PER_VALUE = 128
    }
}

internal fun utf8Length(text: String): Int = text.toByteArray(Charsets.UTF_8).size

internal object PrivacyFilter {
    const val MARKER = "[redacted]"
    const val EVENT_BYTES = 256 * 1024
    private const val NODE_LIMIT = 256 * 1024
    private const val BUILD_ID_PATH = "payload.modules[].build_id"

    private sealed class Rule {
        /** A field with a constrained type, checked again on the output. */
        object Checked : Rule()

        /** Free text kept only when the catalog lists it. */
        object Label : Rule()

        /** Free text that is always replaced. */
        object Hidden : Rule()
        object Address : Rule()

        /** A known method, or `OTHER`. */
        object Method : Rule()

        /** A listed route, without query or fragment. */
        object Route : Rule()
        class Items(val element: Rule) : Rule()
        class Fields(val fields: List<Pair<String, Rule>>) : Rule()
    }

    private val frame = Rule.Fields(
        listOf(
            "function" to Rule.Label, "file" to Rule.Label, "module" to Rule.Label, "address" to Rule.Address,
            "raw" to Rule.Hidden, "line" to Rule.Checked, "column" to Rule.Checked,
        ),
    )
    private val error = Rule.Fields(
        listOf(
            "type" to Rule.Label, "message" to Rule.Hidden, "handled" to Rule.Checked, "frames" to Rule.Items(frame),
            "causes" to Rule.Items(
                Rule.Fields(listOf("type" to Rule.Label, "message" to Rule.Hidden, "frames" to Rule.Items(frame))),
            ),
        ),
    )
    private val families = mapOf(
        "error" to error,
        "log" to Rule.Fields(listOf("category" to Rule.Label, "message" to Rule.Hidden)),
        "session" to Rule.Fields(listOf("state" to Rule.Checked, "end_reason" to Rule.Label)),
        "lifecycle" to Rule.Fields(listOf("transition" to Rule.Checked)),
        "navigation" to Rule.Fields(listOf("screen" to Rule.Label)),
        "network" to Rule.Fields(
            listOf(
                "method" to Rule.Method, "route" to Rule.Route, "duration_ms" to Rule.Checked, "status_code" to Rule.Checked,
                "failure_category" to Rule.Label, "request_bytes" to Rule.Checked, "response_bytes" to Rule.Checked,
            ),
        ),
        "trace" to Rule.Fields(
            listOf(
                "name" to Rule.Label, "duration_ms" to Rule.Checked, "status" to Rule.Checked, "parent_span_id" to Rule.Checked,
            ),
        ),
        "flow" to Rule.Fields(
            listOf(
                "instance_id" to Rule.Checked, "definition" to Rule.Label, "version" to Rule.Label, "step" to Rule.Label,
                "abandon_kind" to Rule.Checked,
            ),
        ),
        "custom" to Rule.Fields(listOf("name" to Rule.Label)),
        "sdk" to Rule.Fields(listOf("name" to Rule.Label, "value" to Rule.Checked)),
        "performance" to Rule.Fields(
            listOf(
                "metric" to Rule.Label, "value" to Rule.Checked, "unit" to Rule.Label, "method" to Rule.Label,
                "period_ms" to Rule.Checked, "coverage" to Rule.Checked,
            ),
        ),
        "crash" to Rule.Fields(
            listOf(
                "category" to Rule.Label, "source" to Rule.Label, "confidence" to Rule.Checked,
                "threads" to Rule.Items(Rule.Fields(listOf("id" to Rule.Label, "frames" to Rule.Items(frame)))),
                "modules" to Rule.Items(Rule.Fields(listOf("name" to Rule.Label, "build_id" to Rule.Label))),
            ),
        ),
    )
    private val common: List<Pair<String, Rule>> = listOf(
        "schema_version" to Rule.Checked, "event_id" to Rule.Checked, "event_type" to Rule.Checked,
        "timestamp" to Rule.Checked, "sequence" to Rule.Checked, "severity" to Rule.Checked,
        "trace_id" to Rule.Checked, "span_id" to Rule.Checked, "session_id" to Rule.Checked,
        "application" to Rule.Fields(
            listOf("id", "release", "build", "platform", "environment").map { it to Rule.Label },
        ),
        "sdk" to Rule.Fields(listOf("name" to Rule.Label, "version" to Rule.Label)),
    )
    private val attributeKeys = listOf("phase", "source", "reason")
    private val methods = setOf("GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE", "CONNECT")

    private object Refusal : RuntimeException() {
        private fun readResolve(): Any = Refusal
        override fun fillInStackTrace(): Throwable = this
    }

    private class Walk(val catalog: PrivacyCatalog) {
        var nodes = 1

        fun project(input: Any?, rule: Rule.Fields, path: String): LinkedHashMap<String, Any?> {
            val source = input as? Map<*, *> ?: throw Refusal
            val output = LinkedHashMap<String, Any?>()
            for ((key, child) in rule.fields) {
                if (source.containsKey(key)) {
                    output[key] = keep(source[key], child, if (path.isEmpty()) key else "$path.$key")
                }
            }
            return output
        }

        private fun keep(input: Any?, rule: Rule, path: String): Any {
            if (++nodes > NODE_LIMIT || input == null) throw Refusal
            return when (rule) {
                is Rule.Items -> {
                    val list = input as? List<*> ?: throw Refusal
                    if (list.size > NODE_LIMIT / 2) throw Refusal
                    list.map { keep(it, rule.element, "$path[]") }
                }
                is Rule.Fields -> project(input, rule, path)
                Rule.Checked -> when {
                    input is Boolean -> input
                    input is Number && !input.toDouble().isNaN() && !input.toDouble().isInfinite() -> input
                    input is String && input.length <= NODE_LIMIT -> input
                    else -> throw Refusal
                }
                Rule.Method -> {
                    val text = input as? String ?: throw Refusal
                    if (text in methods) text else "OTHER"
                }
                Rule.Route -> {
                    val text = input as? String ?: throw Refusal
                    val route = text.takeWhile { it != '?' && it != '#' }
                    if (Routes.isRoute(route) && catalog.allows(path, route)) route else Routes.UNMATCHED
                }
                Rule.Label, Rule.Hidden, Rule.Address -> {
                    val text = input as? String ?: throw Refusal
                    val kept = (rule == Rule.Label && catalog.allows(path, text)) ||
                        (path == BUILD_ID_PATH && catalog.allows("build_ids", "hex") && Formats.isBuildId(text)) ||
                        (rule == Rule.Address && Formats.isAddress(text))
                    if (kept) text else MARKER
                }
            }
        }
    }

    /** A new, filtered, schema-valid event, or null when it must not be kept. */
    fun filter(event: Any?, catalog: PrivacyCatalog): Map<String, Any?>? {
        val input = event as? Map<*, *> ?: return null
        val type = input["event_type"] as? String ?: return null
        if (type.length > 64) return null
        val payload = families[type.substringBefore('.')] ?: return null
        return try {
            val clean = Walk(catalog).project(input, Rule.Fields(common + ("payload" to payload)), "")
            if (input.containsKey("attributes")) {
                val attributes = input["attributes"] as? Map<*, *> ?: return null
                val kept = LinkedHashMap<String, Any?>()
                for (key in attributeKeys) {
                    val value = attributes[key]
                    if (value is String && catalog.allows("attributes.$key", value)) kept[key] = value
                }
                if (kept.isNotEmpty()) clean["attributes"] = kept
            }
            if (input.containsKey("breadcrumbs")) {
                val breadcrumbs = input["breadcrumbs"] as? List<*> ?: return null
                if (breadcrumbs.size > 100) return null
                val kept = ArrayList<Any?>()
                for (breadcrumb in breadcrumbs) {
                    val name = when (breadcrumb) {
                        is Map<*, *> -> breadcrumb["name"]
                        is List<*> -> null
                        else -> return null
                    }
                    if (name is String && catalog.allows("breadcrumbs[].name", name)) kept.add(mapOf("name" to name))
                }
                if (kept.isNotEmpty()) clean["breadcrumbs"] = kept
            }
            val device = input["device"]
            if (device is Map<*, *>) {
                // A value outside its format is left out; it never refuses the event.
                val kept = LinkedHashMap<String, Any?>()
                for (key in DeviceContext.fields) {
                    val value = device[key]
                    if (catalog.allows("device", key) && value is String && Formats.isDeviceValue(value, key)) kept[key] = value
                }
                if (kept.isNotEmpty()) clean["device"] = kept
            }
            clean.takeIf { EventSchema.accepts(it) && Json.encode(it).size <= EVENT_BYTES }
        } catch (_: Refusal) {
            null
        }
    }
}
