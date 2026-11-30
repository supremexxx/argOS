import { readFileSync } from "node:fs";
import { catalogPaths, createPrivacyPolicy } from "../protocol/contracts/v1/privacy.mjs";

const PROJECT = /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/;
const paths = new Set(catalogPaths);

function fail(reason) { throw new Error(`invalid privacy catalog: ${reason}`); }
function isObject(value) { return value !== null && typeof value === "object" && !Array.isArray(value); }

// The file is trusted server configuration: one catalog per project UUID.
// A project without an entry keeps the redact-everything default.
export function loadPrivacyPolicies(file) {
  let config;
  try { config = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(readFileSync(file))); }
  catch { fail("unreadable file or invalid JSON"); }
  if (!isObject(config)) fail("expected an object keyed by project UUID");
  return new Map(Object.entries(config).map(([project, catalog]) => {
    if (!PROJECT.test(project)) fail("expected lowercase project UUID keys");
    if (!isObject(catalog)) fail(`project ${project} needs an object of field paths`);
    const unknown = Object.keys(catalog).find(path => !paths.has(path));
    if (unknown !== undefined) fail(`unknown field path ${JSON.stringify(unknown)}`);
    try { return [project, createPrivacyPolicy(catalog)]; }
    catch { fail(`project ${project} needs lists of at most 100 strings of 128 bytes`); }
  }));
}
