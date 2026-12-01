import { validBatch, validEnvelope, validEvent } from "./validators.mjs";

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
  const structuralErrors = errors(validEnvelope, value);
  return structuralErrors.length ? structuralErrors : value.events.flatMap(parentErrors);
}

export function validateTelemetryEvent(value) {
  const structuralErrors = errors(validEvent, value);
  return structuralErrors.length ? structuralErrors : parentErrors(value);
}

export function inspectBatch(value) {
  const envelopeErrors = errors(validBatch, value);
  return {
    envelopeErrors,
    eventErrors: envelopeErrors.length ? [] : value.events.map(validateTelemetryEvent)
  };
}
