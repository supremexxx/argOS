import { gunzipSync, gzipSync } from "node:zlib";
import { readFileSync } from "node:fs";

const [source, target] = process.argv.slice(2);
const bytes = readFileSync(0);
const json = source === "gzip" ? gunzipSync(bytes, { maxOutputLength: 5 * 1024 * 1024 }) : bytes;
const value = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(json));
const encoded = Buffer.from(JSON.stringify(value));
process.stdout.write(target === "gzip" ? gzipSync(encoded) : encoded);
