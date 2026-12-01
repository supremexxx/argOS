package test.argos.sdk

// Port of `protocol/contracts/v1/flows.mjs`, checked against the shared vectors:
// a pure function of the previous state and one input. Times are Unix
// milliseconds.

/** What survives the process for an open flow. */
internal data class FlowRecord(
    val id: String,
    val definition: String,
    val version: String,
    val step: String?,
    val sessionId: String?,
    val lastActivity: Long,
)

internal data class FlowState(val flows: List<FlowRecord> = emptyList()) {
    /** The form kept with the queue, which the shared vectors also use. */
    fun toMap(): Map<String, Any> = mapOf(
        "flows" to flows.map { flow ->
            val record = linkedMapOf<String, Any>("id" to flow.id, "definition" to flow.definition, "version" to flow.version)
            flow.step?.let { record["step"] = it }
            flow.sessionId?.let { record["sessionId"] = it }
            record["lastActivity"] = flow.lastActivity
            record
        },
    )

    companion object {
        /** Null when the text is not a state this SDK wrote. */
        fun parse(text: String): FlowState? {
            val list = Json.parseObject(text.toByteArray(Charsets.UTF_8))?.get("flows") as? List<*> ?: return null
            if (list.size > FlowMachine.MAXIMUM) return null
            val flows = list.map { value ->
                val map = value as? Map<*, *> ?: return null
                val last = (map["lastActivity"] as? Number)?.toDouble()
                if (last == null || last < 0 || last > 9_007_199_254_740_992.0) return null
                FlowRecord(
                    map["id"] as? String ?: return null, map["definition"] as? String ?: return null,
                    map["version"] as? String ?: return null, map["step"] as? String, map["sessionId"] as? String, last.toLong(),
                )
            }
            return FlowState(flows)
        }
    }
}

internal sealed class FlowInput {
    data class Start(val id: String, val definition: String, val version: String, val sessionId: String?) : FlowInput()
    data class Step(val id: String, val name: String) : FlowInput()
    data class Complete(val id: String) : FlowInput()
    data class Abandon(val id: String) : FlowInput()

    /** The session of these flows ends. */
    data class SessionEnd(val sessionId: String) : FlowInput()

    /** Collection begins and flows remain from an earlier run. */
    object Launch : FlowInput()
    object Shutdown : FlowInput()
    object Withdraw : FlowInput()
}

/** An event the machine asks the SDK to record. */
internal data class FlowEvent(val type: String, val sessionId: String?, val at: Long, val payload: Map<String, String>)

internal object FlowMachine {
    const val MAXIMUM = 20

    class Result(val state: FlowState, val events: List<FlowEvent>, val refused: Boolean = false)

    fun step(from: FlowState, input: FlowInput, now: Long): Result {
        var flows = from.flows
        val events = ArrayList<FlowEvent>()
        fun emit(type: String, flow: FlowRecord, at: Long, kind: String? = null) {
            val payload = linkedMapOf("instance_id" to flow.id, "definition" to flow.definition, "version" to flow.version)
            flow.step?.let { payload["step"] = it }
            kind?.let { payload["abandon_kind"] = it }
            events.add(FlowEvent(type, flow.sessionId, at, payload))
        }
        fun close(type: String, kind: String? = null, matches: (FlowRecord) -> Boolean, at: (FlowRecord) -> Long) {
            for (flow in flows.filter(matches)) emit(type, flow, at(flow), kind)
            flows = flows.filterNot(matches)
        }
        when (input) {
            is FlowInput.Start -> {
                if (flows.size >= MAXIMUM) return Result(from, emptyList(), refused = true)
                val flow = FlowRecord(input.id, input.definition, input.version, null, input.sessionId, now)
                flows = flows + flow
                emit("flow.start", flow, now)
            }
            is FlowInput.Step -> {
                val index = flows.indexOfFirst { it.id == input.id }
                if (index >= 0) {
                    val updated = flows[index].copy(step = input.name, lastActivity = maxOf(flows[index].lastActivity, now))
                    flows = flows.toMutableList().also { it[index] = updated }
                    emit("flow.step", updated, now)
                }
            }
            is FlowInput.Complete -> close("flow.complete", matches = { it.id == input.id }, at = { now })
            is FlowInput.Abandon -> close("flow.abandon", "explicit", { it.id == input.id }, { now })
            is FlowInput.SessionEnd -> close("flow.abandon", "inferred", { it.sessionId == input.sessionId }, { now })
            FlowInput.Launch -> close("flow.abandon", "inferred", { true }, { it.lastActivity })
            FlowInput.Shutdown -> close("flow.abandon", "inferred", { true }, { now })
            FlowInput.Withdraw -> return Result(FlowState(), emptyList())
        }
        return Result(FlowState(flows), events)
    }
}
