// SDK-012: how an SDK names the route of a request. Only a template that the
// integration declares is ever recorded, never the path itself.
export const unmatchedRoute = "/[redacted]";

// The route format of the event schema.
const route = /^\/(?!\/)[^?#\\\s]*$/;
// A whole segment such as `{item}` stands for any segment that is not empty.
const parameter = /^\{[^{}]+\}$/;

// At the first segment where only one of two matching templates has fixed text,
// that one wins. Templates that differ only in parameter names are ordered by
// their UTF-8 bytes, so that the order of the list never matters.
function precedes(first, second) {
  for (let i = 0; i < first.segments.length; i++) {
    const a = parameter.test(first.segments[i]);
    if (a !== parameter.test(second.segments[i])) return !a;
  }
  const encoder = new TextEncoder();
  return Buffer.compare(encoder.encode(first.template), encoder.encode(second.template)) < 0;
}

// `path` is the percent-encoded path of the address, which may still carry its
// query and fragment. Segments are compared as written.
export function matchRoute(templates, path) {
  const parts = (path.split(/[?#]/, 1)[0] || "/").split("/");
  let best;
  for (const template of templates) {
    if (!route.test(template)) continue;
    const segments = template.split("/");
    const matches = segments.length === parts.length &&
      segments.every((segment, i) => parameter.test(segment) ? parts[i] !== "" : segment === parts[i]);
    if (matches && (!best || precedes({ template, segments }, best))) best = { template, segments };
  }
  return best?.template ?? unmatchedRoute;
}
