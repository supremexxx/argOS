// SDK-013: the rules every SDK shares for traces. Identifiers are W3C Trace
// Context ones, drawn by the SDK; nothing here reads a clock or a store.

// A trace is kept when the last twelve hexadecimal digits of its identifier,
// read as a number, are below `rate` times 2^48. The same identifier gives the
// same answer in every process, so that the spans of one trace, and the
// requests that carry it, are all kept or all dropped.
export const sampleDigits = 12;

export function isSampled(traceId, rate) {
  if (!(rate > 0)) return false;
  if (rate >= 1) return true;
  return parseInt(traceId.slice(-sampleDigits), 16) < rate * 2 ** (4 * sampleDigits);
}

// The `traceparent` header value of a span; the flag says whether the trace is kept.
export const traceparent = (traceId, spanId, sampled) => `00-${traceId}-${spanId}-${sampled ? "01" : "00"}`;
