import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { validateTelemetryEnvelope } from "../protocol/contracts/v1/telemetry-envelope.mjs";
import fixture from "../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };

const expected = (await readFile(new URL("../.nvmrc", import.meta.url), "utf8")).trim();
assert.equal(process.versions.node, expected, "Use the version pinned in .nvmrc");
assert.deepEqual(validateTelemetryEnvelope(fixture), []);
console.log("Pinned Node and executable telemetry schema verified.");
