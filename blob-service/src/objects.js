import { createHash, createHmac, timingSafeEqual } from "node:crypto";

const limit = 6 * 1024 * 1024;
const cacheControl = "private, no-store";

function reply(status, body = null, extra = {}) {
  return new Response(body, {
    status,
    headers: {
      "Cache-Control": cacheControl,
      "X-Content-Type-Options": "nosniff",
      Vary: "Authorization",
      ...extra,
    },
  });
}

function sha256(bytes) {
  return createHash("sha256").update(bytes).digest();
}

async function readUpload(request) {
  if (Number(request.headers.get("content-length")) > limit) return null;
  // Makers overrides request.body with a parsed value, not a ReadableStream.
  const bytes = await request.arrayBuffer();
  return bytes.byteLength > limit ? null : bytes;
}

export async function handleObject({ request, env, params }, getStore) {
  const token = env?.MEMOS_BLOB_TOKEN;
  if (typeof token !== "string" || !/^[A-Za-z0-9_-]{32,128}$/.test(token)) return reply(503);
  const auth = request.headers.get("authorization") ?? "";
  if (!timingSafeEqual(sha256(auth), sha256(`Bearer ${token}`))) {
    return reply(401, null, { "WWW-Authenticate": "Bearer" });
  }

  return serveObject(request, params?.key, getStore);
}

// Integrated deployments authenticate a single verb, object, origin and expiry.
// Only the two server runtimes know the key; client cookies never authorize Blob.
export async function handleIntegrated({ request, env, params }, getStore) {
  const secret = env?.MY_PG_SECRET_KEY;
  if (!secret?.startsWith("sk_") || secret.length < 4) return reply(503);
  const key = params?.key;
  const nonce = request.headers.get("x-memos-nonce") ?? "";
  const timestamp = request.headers.get("x-memos-time") ?? "";
  const signature = request.headers.get("x-memos-signature") ?? "";
  if (!/^[a-f0-9]{64}$/.test(key) || !/^[a-f0-9]{32}$/.test(nonce) || !/^[a-f0-9]{64}$/.test(signature) ||
      !/^\d{10}$/.test(timestamp) || Math.abs(Date.now() / 1000 - Number(timestamp)) > 90) return reply(401);
  const host = (request.headers.get("eo-pages-host") || new URL(request.url).hostname).toLowerCase().replace(/:443$/, "");
  const signingKey = createHmac("sha256", secret).update("memos-eo/blob/v1").digest();
  const sign = verb => createHmac("sha256", signingKey).update([verb, host, key, timestamp, nonce].join("\n")).digest();
  if (!timingSafeEqual(sign(request.method), Buffer.from(signature, "hex"))) return reply(401);
  if (request.method === "POST") return reply(200, sign("proof").toString("hex"));
  if (!["GET", "PUT"].includes(request.method)) return reply(405);
  return serveObject(request, key, getStore);
}

async function serveObject(request, key, getStore) {
  if (typeof key !== "string" || !/^[0-9a-f]{64}$/.test(key)) return reply(400);
  if (!["GET", "PUT", "DELETE"].includes(request.method)) {
    return reply(405, null, { Allow: "GET, PUT, DELETE" });
  }

  try {
    const store = getStore({ name: "memos-attachments", consistency: "strong" });
    if (request.method === "DELETE") {
      await store.delete(key);
      return reply(204);
    }
    if (request.method === "PUT") {
      if (request.headers.get("content-type") !== "application/octet-stream") return reply(415);
      const data = await readUpload(request);
      if (data === null) return reply(413);
      if (sha256(new Uint8Array(data)).toString("hex") !== key) return reply(422);
      await store.set(key, data, { cacheControl });
      return reply(204);
    }
    const data = await store.get(key, { type: "arrayBuffer" });
    if (data === null) return reply(404);
    if (data.byteLength > limit || sha256(new Uint8Array(data)).toString("hex") !== key) return reply(502);
    return reply(200, data, {
      "Content-Type": "application/octet-stream",
      "Content-Disposition": "attachment",
    });
  } catch {
    // Never forward provider errors, which can contain signed URLs or credentials.
    return reply(502);
  }
}
