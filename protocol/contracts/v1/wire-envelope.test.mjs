import assert from "node:assert/strict";
import test from "node:test";
import { gzipSync } from "node:zlib";
import good from "../../fixtures/v1/valid-error-envelope.json" with { type: "json" };
import { inspectWireBatch } from "./wire-envelope.mjs";

const base = JSON.stringify(good);
const event = JSON.stringify(good.events[0]);
const batch = (...items) => base.replace(event, () => items.join(","));
const extended = (fields) => event.slice(0, -1) + "," + fields + "}";
const accepted = { envelopeErrors: [], eventErrors: [[]] };
const rejected = code => ({ envelopeErrors: [code], eventErrors: [] });
const eventLimit = 256 * 1024;
const envelopeLimit = 5 * 1024 * 1024;

for (const encoding of ["identity", "gzip"]) {
  const send = text => {
    const bytes = Buffer.from(text);
    return inspectWireBatch(encoding === "gzip" ? gzipSync(bytes) : bytes, encoding);
  };

  test(encoding + " enforces the exact decoded envelope budget, including whitespace", async () => {
    const max = base.padEnd(envelopeLimit, " ");
    assert.deepEqual(await send(max), accepted);
    assert.deepEqual(await send(max + " "), rejected("envelope_too_large"));
  });

  test(encoding + " counts original UTF-8 bytes inside each event independently", async () => {
    const inner = extended('"label":"é😀\\u0061"');
    const padding = " ".repeat(eventLimit - Buffer.byteLength(inner));
    const max = inner.slice(0, -1) + padding + "}";
    assert.equal(Buffer.byteLength(max), eventLimit);
    const overflow = max.slice(0, -1) + " }";
    assert.deepEqual(await send(batch("  " + max + "  ", overflow, event)), {
      envelopeErrors: [], eventErrors: [[], ["event_too_large"], []]
    });
  });

  test(encoding + " detects equivalent escaped keys and numeric overflow in individual events", async () => {
    assert.deepEqual(await send(batch(
      event,
      extended('"extra":{"key":1,"\\u006bey":2}'),
      extended('"extra":[-1e999]')
    )), { envelopeErrors: [], eventErrors: [[], ["duplicate_key"], ["non_finite_number"]] });
    assert.deepEqual(await send(base.replace('"events":', '"events":[],"events":')), rejected("duplicate_key"));
    assert.deepEqual(await send(base.replace('"events":', '"extra":1e999,"events":')), rejected("non_finite_number"));
  });

  test(encoding + " counts both array and object nesting with the event root at level one", async () => {
    function nested(levels) {
      let result = "null";
      for (let i = 0; i < levels; i++) result = i % 2 ? '{"v":' + result + "}" : "[" + result + "]";
      return result;
    }
    assert.deepEqual(await send(batch(extended('"extra":' + nested(9)))), accepted);
    assert.deepEqual(await send(batch(extended('"extra":' + nested(10)))), rejected("nesting_too_deep"));
    assert.deepEqual(await send(base.replace('"events":', '"extra":' + nested(10) + ',"events":')), rejected("nesting_too_deep"));
  });

  test(encoding + " runs family validation for every wire-valid neighbor", async () => {
    const invalidPayload = event.replace('"handled":true', '"handled":false');
    const result = await send(batch(extended('"x":1,"x":2'), invalidPayload, event));
    assert.deepEqual(result.envelopeErrors, []);
    assert.deepEqual(result.eventErrors[0], ["duplicate_key"]);
    assert.match(result.eventErrors[1].join(), /handled/);
    assert.deepEqual(result.eventErrors[2], []);
  });

  test(encoding + " accepts escaped delimiters, sibling keys and minor extensions", async () => {
    const extra = JSON.stringify({ label: 'test " } [ , : \\ 😀', nodes: [{ a: 1 }, { a: 2 }] });
    assert.deepEqual(await send(batch(extended('"extra":' + extra))), accepted);
    assert.deepEqual(await send(base.replace('"events":', '"\\u0065vents":')), accepted);
  });

  test(encoding + " checks event count before validating the events", async () => {
    assert.deepEqual(await send(batch(...Array(100).fill(event))), {
      envelopeErrors: [], eventErrors: Array.from({length: 100}, () => [])
    });
    assert.deepEqual(await send(batch(...Array(101).fill(event))), rejected("too_many_events"));
  });

  test(encoding + " rejects malformed JSON and invalid UTF-8", async () => {
    for (const text of [base + "{}", base + "\u0000", base.slice(0, -1), '{"x":[1,]}',
      batch(extended('"extra":"\\q"')), batch(extended('"extra":NaN')), batch(extended('"extra":01'))]) {
      assert.deepEqual(await send(text), rejected("invalid_json"));
    }
    const marker = Buffer.from(base).indexOf("Synthetic");
    const bytes = Buffer.from(base);
    bytes[marker] = 0xff;
    assert.deepEqual(await send(bytes), rejected("invalid_utf8"));
  });
}

test("GZIP checks framing, integrity and complete consumption", async () => {
  const valid = gzipSync(base);
  const damaged = Buffer.from(valid);
  damaged[damaged.length - 8] ^= 1;
  for (const body of [Buffer.alloc(0), Buffer.from(base), valid.subarray(0, -1),
    damaged, Buffer.concat([valid, Buffer.from([0, 0])])]) {
    assert.deepEqual(await inspectWireBatch(body, "gzip"), rejected("invalid_gzip"));
  }
  const split = Math.floor(base.length / 2);
  const members = Buffer.concat([gzipSync(base.slice(0, split)), gzipSync(base.slice(split))]);
  assert.deepEqual(await inspectWireBatch(members, "gzip"), accepted);
  const over = Buffer.concat([gzipSync(base.padEnd(envelopeLimit, " ")), gzipSync(" ")]);
  assert.deepEqual(await inspectWireBatch(over, "gzip"), rejected("envelope_too_large"));
});

test("streamed bodies enforce transmitted limits and stop reading on overflow", async () => {
  for (const [encoding, limit, error] of [
    ["identity", envelopeLimit, "envelope_too_large"],
    ["gzip", envelopeLimit + 64 * 1024, "compressed_body_too_large"]
  ]) {
    let closed = false;
    async function* body() {
      try {
        yield Buffer.alloc(limit);
        yield Buffer.alloc(1);
        assert.fail("read beyond transmitted limit");
      } finally {
        closed = true;
      }
    }
    assert.deepEqual(await inspectWireBatch(body(), encoding), rejected(error));
    assert.ok(closed);
  }
});

test("the GZIP input budget allows valid framing overhead and has an inclusive cap", async () => {
  const stored = gzipSync(base.padEnd(envelopeLimit, " "), { level: 0 });
  assert.ok(stored.length > envelopeLimit);
  assert.deepEqual(await inspectWireBatch(stored, "gzip"), accepted);
  const cap = envelopeLimit + 64 * 1024;
  assert.deepEqual(await inspectWireBatch(Buffer.alloc(cap), "gzip"), rejected("invalid_gzip"));
  assert.deepEqual(await inspectWireBatch(Buffer.alloc(cap + 1), "gzip"), rejected("compressed_body_too_large"));
});

test("byte streams preserve split UTF-8 and gzip headers", async () => {
  for (const encoding of ["identity", "gzip"]) {
    const plain = Buffer.from(batch(extended('"extra":"é😀"')));
    const wire = encoding === "gzip" ? gzipSync(plain) : plain;
    async function* chunks() {
      for (let i = 0; i < wire.length; i++) yield wire.subarray(i, i + 1);
    }
    assert.deepEqual(await inspectWireBatch(chunks(), encoding), accepted);
  }
});

test("only declared native encodings and byte bodies are accepted", async () => {
  assert.deepEqual(await inspectWireBatch(Buffer.from(base), "br"), rejected("unsupported_encoding"));
  assert.deepEqual(await inspectWireBatch(base), rejected("invalid_body"));
  assert.deepEqual(await inspectWireBatch(gzipSync(base)), rejected("invalid_utf8"));
});
