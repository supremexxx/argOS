import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { fileURLToPath } from "node:url";
import { after, before, test } from "node:test";
import { gzipSync, gunzipSync } from "node:zlib";
import { inspectWireBatch } from "../../protocol/contracts/v1/wire-envelope.mjs";
import { planDelivery } from "../../protocol/contracts/v1/acknowledgment.mjs";
import ack from "../../protocol/fixtures/v1/partial-ack.json" with { type: "json" };
import base from "../../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };
import missing from "../../protocol/fixtures/v1/invalid-missing-event-id.json" with { type: "json" };
import minor from "../../protocol/fixtures/v1/interop-minor-envelope.json" with { type: "json" };
import families from "../../protocol/fixtures/v1/family-examples.json" with { type: "json" };

const peersDir = fileURLToPath(new URL("./peers/", import.meta.url));
const gsonDigest = "dd0ce1b55a3ed2080cb70f9c655850cda86c206862310009dcb5e5c95265a5e0";
const gsonUrl = "https://repo.maven.apache.org/maven2/com/google/code/gson/gson/2.13.2/gson-2.13.2.jar";
const studioJdk = "/Applications/Android Studio.app/Contents/jbr/Contents/Home";
const jdk = process.env.JAVA_HOME || (existsSync(studioJdk) ? studioJdk : "");
const javaTool = name => jdk ? join(jdk, "bin", name) : name;
const peers = {};
let scratch;

function run(command, args, input) {
  return execFileSync(command, args, { input, stdio: ["pipe", "pipe", "pipe"], timeout: 60000, maxBuffer: 6 * 1024 * 1024 });
}

before(async () => {
  scratch = await mkdtemp(join(tmpdir(), "argos-interop-"));
  let jar;
  if (process.env.ARGOS_GSON_JAR) {
    jar = await readFile(process.env.ARGOS_GSON_JAR);
  } else {
    const response = await fetch(gsonUrl, { signal: AbortSignal.timeout(30000) });
    if (!response.ok) throw new Error("Unable to download the Gson test dependency: " + response.status);
    jar = Buffer.from(await response.arrayBuffer());
  }
  assert.equal(createHash("sha256").update(jar).digest("hex"), gsonDigest, "Gson checksum");
  const jarPath = join(scratch, "gson.jar");
  await writeFile(jarPath, jar);
  run(javaTool("javac"), ["--release", "17", "-cp", jarPath, "-d", scratch, join(peersDir, "JvmPeer.java")]);
  run("swiftc", [join(peersDir, "SwiftPeer.swift"), "-o", join(scratch, "swift-peer")]);
  peers.javascript = [process.execPath, join(peersDir, "javascript.mjs")];
  peers.swift = [join(scratch, "swift-peer")];
  peers.jvm = [javaTool("java"), "-cp", scratch + delimiter + jarPath, "JvmPeer"];
});
after(async () => { if (scratch) await rm(scratch, { recursive: true, force: true }); });

function transcode(peer, input, source, target) {
  const [command, ...args] = peers[peer];
  return run(command, [...args, source, target], input);
}

const corpus = {
  ...base,
  events: families.map((example, index) => ({
    ...base.events[0], ...example,
    event_id: "01234567-89ab-4def-8abc-" + String(index + 1).padStart(12, "0")
  }))
};
const mixed = {
  ...base, events: [
    base.events[0], missing.events[0],
    { ...minor.events[0], event_id: "0536c7e6-5970-4071-ade6-ac462c798c30", sequence: "18446744073709551616" },
    minor.events[0]
  ]
};
const cases = [
  { name: "v1.0 families", value: corpus, invalid: [] },
  { name: "v1.1 extensions", value: minor, invalid: [] },
  { name: "mixed batch", value: mixed, invalid: [1, 2] },
  { name: "unsupported major", value: { ...base, schema_version: "2.0" }, rejectBatch: true }
];

async function check(bytes, encoding, fixture) {
  const result = await inspectWireBatch(bytes, encoding);
  if (fixture.rejectBatch) {
    assert.ok(result.envelopeErrors.length > 0, fixture.name);
    assert.deepEqual(result.eventErrors, []);
  } else {
    assert.deepEqual(result.envelopeErrors, [], fixture.name);
    assert.equal(result.eventErrors.length, fixture.value.events.length);
    assert.deepEqual(result.eventErrors.flatMap((errors, i) => errors.length ? [i] : []), fixture.invalid);
  }
  const decoded = encoding === "gzip" ? gunzipSync(bytes) : bytes;
  assert.deepEqual(JSON.parse(decoded.toString("utf8")), fixture.value, fixture.name);
}

const names = ["javascript", "swift", "jvm"];
for (const producer of names) {
  test(producer + " round-trips a partial ACK with the same per-event decisions", () => {
    const body = transcode(producer, Buffer.from(JSON.stringify(ack)), "identity", "identity");
    const entries = [...ack.results, { event_id: base.events[0].event_id }].map(row => ({
      event_id: row.event_id, queuedAt: 0
    }));
    const plan = planDelivery({ envelopeId: ack.envelope_id, entries }, { status: 200, body }, { now: 0 });
    assert.deepEqual(Object.fromEntries(plan.decisions.map(d => [d.event_id, d.action])), {
      "00000000-0000-4000-8000-000000000001": "ack",
      "00000000-0000-4000-8000-000000000002": "ack",
      "00000000-0000-4000-8000-000000000003": "loss",
      "00000000-0000-4000-8000-000000000004": "retry",
      [base.events[0].event_id]: "retry"
    });
  });
  for (const consumer of names.filter(name => name !== producer)) {
    for (const encoding of ["identity", "gzip"]) {
      test(producer + " → " + consumer + " → " + producer + " (" + encoding + ")", async () => {
        for (const fixture of cases) {
          const original = Buffer.from(JSON.stringify(fixture.value));
          const sent = transcode(producer, original, "identity", encoding);
          await check(sent, encoding, fixture);
          const replied = transcode(consumer, sent, encoding, encoding);
          await check(replied, encoding, fixture);
          await check(transcode(producer, replied, encoding, "identity"), "identity", fixture);
        }
      });
    }
  }
  test(producer + " accepts split gzip members and rejects damaged or incomplete gzip", async () => {
    const json = Buffer.from(JSON.stringify(minor));
    const split = json.indexOf(Buffer.from("東京")) + 1;
    const members = Buffer.concat([gzipSync(json.subarray(0, split)), gzipSync(json.subarray(split))]);
    await check(transcode(producer, members, "gzip", "identity"), "identity", cases[1]);
    const whole = gzipSync(json);
    const damaged = Buffer.from(whole);
    damaged[damaged.length - 8] ^= 1;
    for (const invalid of [damaged, whole.subarray(0, -4)]) {
      assert.throws(() => transcode(producer, invalid, "gzip", "identity"), error => error.status === 1);
      assert.deepEqual((await inspectWireBatch(invalid, "gzip")).envelopeErrors, ["invalid_gzip"]);
    }
  });
}
