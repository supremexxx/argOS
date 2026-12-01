// The one description of the compiled validators. Node compiles them at load;
// the browser build turns the same description into source code.
import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import telemetry from "../../schemas/v1/telemetry-envelope.schema.json" with { type: "json" };
import acknowledgment from "../../schemas/v1/acknowledgment.schema.json" with { type: "json" };
import { customFormats } from "./formats.mjs";

export const validatorRefs = Object.freeze({
  validEnvelope: telemetry.$id,
  validBatch: telemetry.$id + "#/$defs/batch",
  validEvent: telemetry.$id + "#/$defs/event",
  validAckHeader: acknowledgment.$id + "#/$defs/header",
  validAckRow: acknowledgment.$id + "#/$defs/result",
  validAckId: acknowledgment.$id + "#/$defs/id"
});

export function createAjv(options = {}) {
  const ajv = new Ajv2020({ ownProperties: true, ...options });
  addFormats(ajv);
  for (const [name, check] of Object.entries(customFormats)) ajv.addFormat(name, check);
  ajv.addSchema(telemetry);
  ajv.addSchema(acknowledgment);
  return ajv;
}
