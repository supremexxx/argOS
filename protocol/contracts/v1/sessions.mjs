// SDK-007 and SDK-013: how an SDK follows sessions and the application's life
// cycle. A pure function of the previous state and one input; nothing here reads
// a clock, stores or sends. Times are Unix milliseconds.
export const sessionDefaults = Object.freeze({ timeoutMs: 30 * 60 * 1000 });
// The end reasons an SDK lists in its own catalog.
export const endReasons = Object.freeze(["timeout", "interrupted", "manual", "shutdown"]);

export const emptySessionState = () => ({ foreground: false, session: null });

// `state.session` is what survives the process: its ID, the time of its last
// activity, when it went to the background and whether a crash was saved.
export function sessionStep(state, input, { automatic = true, timeoutMs = sessionDefaults.timeoutMs } = {}) {
  let { foreground, session } = state;
  session = session && { ...session };
  const events = [];
  const { kind, now, id } = input;
  const emit = (type, payload, at = now, sessionId = session?.id) =>
    events.push({ event_type: type, ...(sessionId ? { session_id: sessionId } : {}), at, payload });
  const end = (value, reason, at = now) => {
    emit("session.end", { state: value, end_reason: reason }, at);
    session = null;
  };
  const begin = () => {
    session = { id, lastActivity: now, backgroundSince: foreground ? null : now, crashed: false };
    emit("session.start", { state: "started" });
  };

  switch (kind) {
    // Collection begins: a session left by an earlier run was interrupted.
    case "launch":
      if (session) end(session.crashed ? "crashed" : "unknown", "interrupted", session.lastActivity);
      break;
    case "foreground": {
      if (foreground) break;
      foreground = true;
      const since = session?.backgroundSince ?? null;
      if (automatic && since !== null && now - since >= timeoutMs) end("ended", "timeout", since);
      if (!session) {
        if (automatic) begin();
      } else if (session.backgroundSince !== null) {
        session.backgroundSince = null;
        session.lastActivity = now;
        emit("session.heartbeat", { state: "resumed" });
      }
      emit("lifecycle.foreground", { transition: "foreground" });
      break;
    }
    case "background":
      if (!foreground) break;
      foreground = false;
      if (session) {
        session.backgroundSince = now;
        session.lastActivity = now;
        emit("session.heartbeat", { state: "background" });
      }
      emit("lifecycle.background", { transition: "background" });
      break;
    case "start":
      if (session) end("ended", "manual");
      begin();
      break;
    case "end":
      if (session) end("ended", "manual");
      break;
    case "shutdown":
      if (session) end("ended", "shutdown");
      break;
    // Another event was captured during the session.
    case "capture":
      if (session) session.lastActivity = Math.max(session.lastActivity, now);
      break;
    case "crash":
      if (session) {
        session.crashed = true;
        session.lastActivity = Math.max(session.lastActivity, now);
      }
      break;
    // Withdrawn consent forgets the session without reporting anything.
    case "withdraw":
      return { state: emptySessionState(), events };
    default:
      throw new TypeError("invalid_input");
  }
  return { state: { foreground, session }, events };
}
