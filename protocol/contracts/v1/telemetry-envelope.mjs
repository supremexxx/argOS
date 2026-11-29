import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import schema from "../../schemas/v1/telemetry-envelope.schema.json" with { type: "json" };

const ajv = new Ajv2020({ ownProperties: true });
addFormats(ajv);
ajv.addFormat("name-128-bytes", value => Buffer.byteLength(value, "utf8") <= 128);
ajv.addFormat("uint64-decimal", value =>
  /^(0|[1-9][0-9]{0,19})$/.test(value) &&
  (value.length < 20 || value <= "18446744073709551615"));
ajv.addSchema(schema);
const batch = ajv.getSchema(schema.$id + "#/$defs/batch");
const event = ajv.getSchema(schema.$id + "#/$defs/event");
const envelope = ajv.getSchema(schema.$id);

function errors(validate, value) {
  if (validate(value)) return [];
  // Instance paths can contain user-provided attribute names. Only report
  // locations in the checked-in schema and its static required field names.
  return validate.errors.map(error => error.keyword === "required"
    ? `missing required field: ${error.params.missingProperty}`
    : `validation failed at ${error.schemaPath}`);
}

function parentErrors(item) {
  return item.event_type === "trace.span" && item.payload.parent_span_id === item.span_id
    ? ["parent_span_id must differ from span_id"]
    : [];
}

export function validateTelemetryEnvelope(value) {
  const structuralErrors = errors(envelope, value);
  return structuralErrors.length ? structuralErrors : value.events.flatMap(parentErrors);
}

export function validateTelemetryEvent(value) {
  const structuralErrors = errors(event, value);
  return structuralErrors.length ? structuralErrors : parentErrors(value);
}

export function inspectBatch(value) {
  const envelopeErrors = errors(batch, value);
  return {
    envelopeErrors,
    eventErrors: envelopeErrors.length ? [] : value.events.map(validateTelemetryEvent)
  };
}
