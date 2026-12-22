import assert from "node:assert/strict";
import { createHash, createHmac } from "node:crypto";
import test from "node:test";
import { onRequest } from "../cloud-functions/objects/[key].js";
import { handleIntegrated, handleObject } from "../src/objects.js";

const token = "test_".repeat(8);
const bytes = Uint8Array.of(0, 127, 128, 254, 255);
const digest = (body) => createHash("sha256").update(body).digest("hex");
const key = digest(bytes);

function context(method, body, id = key) {
  return {
    request: new Request(`https://example.test/objects/${id}`, {
      method,
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/octet-stream" },
      body,
    }),
    params: { key: id },
    env: { MEMOS_BLOB_TOKEN: token },
  };
}

test("integrated Blob authenticates the origin, method, key and timestamp", async () => {
  const secret = "sk_fixture";
  const sk = createHmac("sha256", secret).update("memos-eo/blob/v1").digest();
  const nonce = "e".repeat(32);
  const now = Math.floor(Date.now() / 1000);
  const sign = (verb, ts) => createHmac("sha256", sk).update([verb, "example.test", key, ts, nonce].join("\n")).digest("hex");
  let stored;
  const run = (method, signed = method, ts = now, host = "example.test") => {
    const c = context(method, method === "PUT" ? bytes : undefined);
    c.request = new Request(`http://localhost:9000/objects/${key}`, c.request);
    c.request.headers.set("eo-pages-host", host);
    if (method === "PUT") Object.defineProperty(c.request, "body", {get: () => Buffer.from(bytes)});
    c.env = { MY_PG_SECRET_KEY: secret };
    c.request.headers.set("x-memos-nonce", nonce);
    c.request.headers.set("x-memos-time", String(ts));
    c.request.headers.set("x-memos-signature", sign(signed, ts));
    return handleIntegrated(c, () => ({ set: (_, b) => {stored=b;}, get: () => stored }));
  };
  assert.equal((await run("POST", "POST", now, "other.example.test")).status, 401);
  assert.equal(await (await run("POST", "POST", now, "EXAMPLE.TEST:443")).text(), sign("proof", now));
  assert.equal((await run("GET", "PUT")).status, 401);
  assert.equal((await run("GET", "GET", now - 120)).status, 401);
  assert.equal((await run("DELETE")).status, 405);
  assert.equal(await (await run("POST")).text(), sign("proof", now));
  assert.equal((await run("PUT")).status, 204);
  assert.deepEqual(new Uint8Array(await (await run("GET")).arrayBuffer()), bytes);
});

test("cloud entry fails closed before accessing Blob", async () => {
  const ctx = context("GET");
  ctx.request.headers.delete("Authorization");
  assert.equal((await onRequest(ctx)).status, 401);
  ctx.request.headers.set("Authorization", `Bearer ${token}x`);
  assert.equal((await onRequest(ctx)).status, 401);
  ctx.env = {};
  assert.equal((await onRequest(ctx)).status, 503);
  assert.equal((await onRequest(context("GET", undefined, key.toUpperCase()))).status, 400);
  assert.equal((await onRequest(context("POST"))).status, 405);
});

test("strong SDK operations preserve binary and empty objects", async () => {
  for (const data of [bytes, new Uint8Array()]) {
    const id = digest(data);
    const values = new Map();
    const calls = [];
    const run = (method, body) => handleObject(context(method, body, id), (options) => {
      calls.push(options);
      return {
        set(k, value, opts) {
          assert.equal(k, id);
          assert.ok(value instanceof ArrayBuffer);
          assert.equal(opts.cacheControl, "private, no-store");
          values.set(k, value);
        },
        get(k, opts) {
          assert.deepEqual(opts, { type: "arrayBuffer" });
          return values.get(k) ?? null;
        },
        delete: (k) => values.delete(k),
      };
    });
    assert.equal((await run("PUT", data)).status, 204);
    const result = await run("GET");
    assert.equal(result.status, 200);
    assert.equal(result.headers.get("cache-control"), "private, no-store");
    assert.equal(result.headers.get("content-type"), "application/octet-stream");
    assert.deepEqual(new Uint8Array(await result.arrayBuffer()), data);
    assert.equal((await run("DELETE")).status, 204);
    assert.equal((await run("GET")).status, 404);
    assert.deepEqual(calls, Array(4).fill({ name: "memos-attachments", consistency: "strong" }));
  }
});

test("invalid writes, damaged reads and SDK exceptions fail without data disclosure", async () => {
  let writes = 0;
  const store = () => ({ set: () => writes++, get: () => new ArrayBuffer(0) });
  const badType = context("PUT", bytes);
  badType.request.headers.delete("content-type");
  assert.equal((await handleObject(badType, store)).status, 415);
  assert.equal((await handleObject(context("PUT", new Uint8Array(1)), store)).status, 422);
  const tooLarge = context("PUT", new Uint8Array(6 * 1024 * 1024 + 1));
  tooLarge.request.headers.set("content-length", "1");
  assert.equal((await handleObject(tooLarge, store)).status, 413);
  assert.equal(writes, 0);
  assert.equal((await handleObject(context("GET"), store)).status, 502);
  const response = await handleObject(context("DELETE"), () => { throw new Error(token); });
  assert.equal(response.status, 502);
  assert.equal(await response.text(), "");
});
