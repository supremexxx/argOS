// SDK-013: how an SDK follows flows, which are journeys through named steps. A
// pure function of the previous state and one input, like `sessions.mjs`;
// nothing here reads a clock or a store. Times are Unix milliseconds.
export const maxOpenFlows = 20;

export const emptyFlowState = () => ({ flows: [] });

// `state.flows` is what survives the process: for each open flow its
// instance, definition, version, last step, session and last activity. A flow
// that is not closed by the application is reported as abandoned, labelled as
// inferred, with the end of its session or, once the process is gone, its last
// activity.
export function flowStep(state, input) {
  let flows = state.flows.map(flow => ({ ...flow }));
  const events = [];
  const emit = (type, flow, at, extra = {}) => events.push({
    event_type: type, ...(flow.sessionId ? { session_id: flow.sessionId } : {}), at,
    payload: {
      instance_id: flow.id, definition: flow.definition, version: flow.version,
      ...(flow.step === undefined ? {} : { step: flow.step }), ...extra
    }
  });
  const close = (matches, type, at, extra) => {
    for (const flow of flows.filter(matches)) emit(type, flow, at(flow), extra);
    flows = flows.filter(flow => !matches(flow));
  };
  const { kind, now, id } = input;
  const open = () => flows.find(flow => flow.id === id);

  switch (kind) {
    case "start":
      if (flows.length >= maxOpenFlows) return { state, events, refused: true };
      flows.push({
        id, definition: input.definition, version: input.version,
        ...(input.sessionId ? { sessionId: input.sessionId } : {}), lastActivity: now
      });
      emit("flow.start", flows.at(-1), now);
      break;
    case "step": {
      const flow = open();
      if (!flow) break;
      flow.step = input.step;
      flow.lastActivity = Math.max(flow.lastActivity, now);
      emit("flow.step", flow, now);
      break;
    }
    case "complete":
      close(flow => flow.id === id, "flow.complete", () => now);
      break;
    case "abandon":
      close(flow => flow.id === id, "flow.abandon", () => now, { abandon_kind: "explicit" });
      break;
    // The session of these flows ends.
    case "sessionEnd":
      close(flow => flow.sessionId === input.sessionId, "flow.abandon", () => now, { abandon_kind: "inferred" });
      break;
    // Collection begins and flows remain from an earlier run.
    case "launch":
      close(() => true, "flow.abandon", flow => flow.lastActivity, { abandon_kind: "inferred" });
      break;
    case "shutdown":
      close(() => true, "flow.abandon", () => now, { abandon_kind: "inferred" });
      break;
    // Withdrawn consent forgets the flows without reporting anything.
    case "withdraw":
      return { state: emptyFlowState(), events };
    default:
      throw new TypeError("invalid_input");
  }
  return { state: { flows }, events };
}
