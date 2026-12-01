// Builds unfiltered capture data. Nothing here may be persisted or sent before
// the privacy filter has run.
export const SDK = Object.freeze({ name: "argos.javascript", version: "0.0.0-development" });
const MAX_FRAMES = 256;
const MAX_CAUSES = 8;
const V8 = /^\s*at (?:async )?(?:(.+?) \()?((?:[^()]|\([^()]*\))+?):(\d+):(\d+)\)?$/;
const GECKO = /^(.*?)@(.+?):(\d+):(\d+)$/;

// Paths under the application root become relative, so that a catalog can list
// them and they do not carry the machine's directory layout.
function relative(file, root) {
  const path = file.startsWith("file://") ? file.slice(7) : file;
  if (!root) return path;
  const prefix = root.endsWith("/") ? root : root + "/";
  return path.startsWith(prefix) ? path.slice(prefix.length) : path;
}

export function parseStack(stack, root) {
  const frames = [];
  if (typeof stack !== "string") return frames;
  for (const line of stack.split("\n")) {
    const match = V8.exec(line) ?? GECKO.exec(line);
    if (!match) continue;
    const [, name, file, row, column] = match;
    frames.push({ ...(name ? { function: name } : {}), file: relative(file, root), line: Number(row), column: Number(column) });
    if (frames.length === MAX_FRAMES) break;
  }
  return frames;
}

function describe(value, root) {
  const object = value !== null && typeof value === "object";
  const name = object && typeof value.name === "string" && value.name ? value.name : object ? "Error" : "NonError";
  const message = object ? value.message : value;
  return { type: name, message: typeof message === "string" ? message : "", frames: parseStack(object ? value.stack : undefined, root) };
}

function envelope(type, { application, id, time }) {
  return { schema_version: "1.0", event_id: id, event_type: type, timestamp: new Date(time).toISOString(), application: { ...application }, sdk: { ...SDK } };
}

export function logEvent(severity, message, { category, ...context }) {
  return { ...envelope("log.entry", context), severity, payload: { category, message: typeof message === "string" ? message : "" } };
}

export function errorEvent(error, { handled, application, root, id, time }) {
  const causes = [];
  const seen = new Set([error]);
  for (let cause = error?.cause; cause !== undefined && cause !== null && !seen.has(cause) && causes.length < MAX_CAUSES; cause = cause.cause) {
    seen.add(cause);
    causes.push(describe(cause, root));
  }
  return { ...envelope(handled ? "error.handled" : "error.exception", { application, id, time }), payload: { ...describe(error, root), handled, causes } };
}
