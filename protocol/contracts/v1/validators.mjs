// Compiled validators for Node. The browser build replaces this module.
import { createAjv, validatorRefs } from "./schema-compiler.mjs";

const ajv = createAjv();
export const validEnvelope = ajv.getSchema(validatorRefs.validEnvelope);
export const validBatch = ajv.getSchema(validatorRefs.validBatch);
export const validEvent = ajv.getSchema(validatorRefs.validEvent);
export const validAckHeader = ajv.getSchema(validatorRefs.validAckHeader);
export const validAckRow = ajv.getSchema(validatorRefs.validAckRow);
export const validAckId = ajv.getSchema(validatorRefs.validAckId);
