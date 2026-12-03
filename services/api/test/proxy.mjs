// End-to-end check of the Supabase proxy (src/proxy.ts) under `wrangler dev --local`, against the local Supabase stack:
// the apps' sign-in and data requests work through it, nothing they couldn't do before is opened, and the limits hold.
// Run: npm run test:proxy
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import assert from "node:assert/strict";

const WORKER_PORT = 8795;
const BASE = `http://127.0.0.1:${WORKER_PORT}`;
const SB = `${BASE}/sb`;

const sb = Object.fromEntries(
  execFileSync("npx", ["supabase", "status", "-o", "env"],
    { cwd: process.env.SUPABASE_WORKDIR ?? new URL("../../..", import.meta.url).pathname })
    .toString().split("\n").map((l) => l.match(/^([A-Z_]+)="?(.*?)"?$/)).filter(Boolean).map((m) => [m[1], m[2]]),
);
assert.ok(sb.API_URL && sb.SECRET_KEY, "local Supabase isn't running: npx supabase start");
const publishable = sb.PUBLISHABLE_KEY ?? sb.ANON_KEY;
const mailpit = sb.INBUCKET_URL ?? sb.MAILPIT_URL ?? "http://127.0.0.1:54324";

const persist = mkdtempSync(join(tmpdir(), "pingback-proxy-"));
const worker = spawn("npx", [
  "wrangler", "dev", "--local", "--port", String(WORKER_PORT), "--ip", "127.0.0.1", "--persist-to", persist,
  "--var", `SUPABASE_URL:${sb.API_URL}`, "--var", `SUPABASE_SECRET_KEY:${sb.SECRET_KEY}`,
  "--var", `SUPABASE_APP_KEY:${publishable}`, "--var", "UNSUBSCRIBE_SECRET:x",
  "--var", "EXPO_PUSH_URL:http://127.0.0.1:9/push",
], { stdio: ["ignore", "pipe", "pipe"], detached: true });
let log = "";
worker.stdout.on("data", (d) => (log += d));
worker.stderr.on("data", (d) => (log += d));

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
/** A request through the proxy, as the app makes it. */
const via = (method, path, { body, token, headers = {} } = {}) => fetch(SB + path, {
  method,
  headers: { "content-type": "application/json", ...(token ? { authorization: `Bearer ${token}` } : {}), ...headers },
  body: body === undefined ? undefined : typeof body === "string" ? body : JSON.stringify(body),
}).then(async (r) => ({ status: r.status, headers: r.headers, json: await r.json().catch(() => null) }));
/** Straight to Supabase with the secret key, to set things up. */
const admin = (method, path, body) => fetch(`${sb.API_URL}${path}`, {
  method, headers: { apikey: sb.SECRET_KEY, authorization: `Bearer ${sb.SECRET_KEY}`, "content-type": "application/json",
    prefer: "return=representation" },
  body: body === undefined ? undefined : JSON.stringify(body),
}).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));

async function codeFor(email) {
  for (let i = 0; i < 40; i++) {
    const list = await fetch(`${mailpit}/api/v1/search?query=${encodeURIComponent(`to:${email}`)}`).then((r) => r.json());
    if (list.messages?.length) {
      const msg = await fetch(`${mailpit}/api/v1/message/${list.messages[0].ID}`).then((r) => r.json());
      const code = (msg.Text.match(/\b(\d{6,10})\b/) ?? [])[1];
      if (code) return code;
    }
    await sleep(250);
  }
  throw new Error("no sign-in code for " + email);
}

const users = [];
try {
  for (let i = 0; ; i++) {
    try { if ((await fetch(BASE + "/health")).ok) break; } catch {}
    if (i > 120) throw new Error("wrangler dev did not start:\n" + log);
    await sleep(500);
  }

  // --- Sign in by emailed code, entirely through the proxy ----------------------------------------------------------
  const a = `proxy-a-${crypto.randomUUID().slice(0, 6)}@example.com`;
  const b = `proxy-b-${crypto.randomUUID().slice(0, 6)}@example.com`;
  const sent = await via("POST", "/auth/v1/otp", { body: { email: a, create_user: true }, headers: { apikey: "sb_publishable_whatever" } });
  assert.equal(sent.status, 200, "code sent: " + JSON.stringify(sent.json));
  const signedIn = await via("POST", "/auth/v1/verify", { body: { type: "email", email: a, token: await codeFor(a) } });
  assert.equal(signedIn.status, 200, "signed in: " + JSON.stringify(signedIn.json));
  const tokenA = signedIn.json.access_token;
  users.push(signedIn.json.user.id);
  const refreshed = await via("POST", "/auth/v1/token?grant_type=refresh_token", { body: { refresh_token: signedIn.json.refresh_token } });
  assert.equal(refreshed.status, 200, "refreshed: " + JSON.stringify(refreshed.json));
  assert.equal((await via("GET", "/auth/v1/user", { token: tokenA })).json.email, a);

  // A second account, made directly, with an alert of its own.
  const madeB = await admin("POST", "/auth/v1/admin/users", { email: b, email_confirm: true });
  users.push(madeB.json.id);
  for (const [user, hash] of [[signedIn.json.user.id, "\\xa1a1"], [madeB.json.id, "\\xb2b2"]]) {
    const m = await admin("POST", "/rest/v1/machines", { user_id: user, name: "Mac", platform: "darwin", token_hash: hash,
      token_prefix: "pb_m_" + hash.slice(2) });
    assert.equal(m.status, 201, JSON.stringify(m.json));
    const ev = await admin("POST", "/rest/v1/rpc/ingest_event", { p_token_hash: hash, p_tool: "claude", p_type: "needs_input",
      p_project: "web", p_session_id: "s-" + hash.slice(2), p_session_label: null, p_turn_id: "t1", p_duration_s: null });
    assert.equal(ev.json?.status, "accepted", JSON.stringify(ev.json));
  }

  // --- Data: the same as before, under RLS ---------------------------------------------------------------------------
  const mine = await via("GET", "/rest/v1/events?select=id,session_id", { token: tokenA, headers: { prefer: "count=exact", range: "0-0" } });
  assert.equal(mine.status, 200, JSON.stringify(mine.json));
  assert.deepEqual(mine.json.map((e) => e.session_id), ["s-a1a1"], "only A's own alert, not B's");
  assert.equal(mine.headers.get("content-range"), "0-0/1", "Range and Prefer go through, Content-Range comes back");
  const billing = await via("POST", "/rest/v1/rpc/my_billing", { token: tokenA, body: {} });
  assert.equal(billing.status, 200, "an RPC: " + JSON.stringify(billing.json));
  const anon = await via("GET", "/rest/v1/events?select=id");
  assert.ok(anon.status === 200 ? anon.json.length === 0 : [401, 403].includes(anon.status), "nobody signed in sees nothing");
  const forged = tokenA.slice(0, tokenA.lastIndexOf(".") + 1) + "AAAA" + tokenA.slice(tokenA.lastIndexOf(".") + 5);
  assert.notEqual((await via("GET", "/rest/v1/events?select=id", { token: forged })).status, 200, "a forged token is refused");
  const asB = await via("PATCH", `/rest/v1/events?session_id=eq.s-b2b2`, { token: tokenA, body: { archived_at: new Date().toISOString() },
    headers: { prefer: "return=representation" } });
  assert.deepEqual(asB.json, [], "A can't archive B's alert");

  // --- What stays closed ---------------------------------------------------------------------------------------------
  for (const [method, path] of [["GET", "/auth/v1/admin/users"], ["POST", "/auth/v1/admin/users"], ["POST", "/auth/v1/signup"],
      ["POST", "/auth/v1/token?grant_type=id_token"], ["PUT", "/auth/v1/user"], ["GET", "/storage/v1/bucket"],
      ["GET", "/rest/v1/../auth/v1/admin/users"], ["GET", "/functions/v1/x"], ["GET", "/auth/v1/settings"]]) {
    const r = await fetch(SB + path, { method, headers: { authorization: `Bearer ${tokenA}`, "content-type": "application/json" },
      body: method === "GET" ? undefined : "{}" });
    assert.equal(r.status, 404, `${method} ${path} is closed`);
  }
  assert.equal((await via("POST", "/rest/v1/rpc/my_billing", { token: tokenA, body: "x".repeat(70_000) })).status, 413, "64 KB at most");

  // --- CORS ------------------------------------------------------------------------------------------------------------
  const pre = await fetch(SB + "/rest/v1/events", { method: "OPTIONS", headers: { origin: "https://agent-ping.com",
    "access-control-request-method": "PATCH", "access-control-request-headers": "authorization, prefer, apikey" } });
  assert.equal(pre.status, 204);
  assert.equal(pre.headers.get("access-control-allow-origin"), "https://agent-ping.com");
  assert.match(pre.headers.get("access-control-allow-headers"), /prefer/);
  const moved = await fetch(SB + "/rest/v1/events", { method: "OPTIONS", headers: { origin: "https://agent-checklist.com" } });
  assert.equal(moved.headers.get("access-control-allow-origin"), "https://agent-checklist.com", "the new domain's pages too");
  const other = await fetch(SB + "/rest/v1/events", { method: "OPTIONS", headers: { origin: "https://evil.example" } });
  assert.equal(other.headers.get("access-control-allow-origin"), null, "other sites get no CORS");

  // --- Limits: 30 a minute from one address without a sign-in; a signed-in account has its own -----------------------
  const local = await fetch(`${sb.API_URL}/auth/v1/.well-known/jwks.json`).then((r) => r.json()).catch(() => ({}));
  const es256 = (local.keys ?? []).some((k) => k.alg === "ES256" || k.crv === "P-256");
  const burst = [];
  for (let i = 0; i < 40; i++) burst.push((await via("POST", "/rest/v1/rpc/checklist_tag_names", { body: {} })).status);
  assert.ok(burst.includes(429), "the address is limited: " + burst.join(","));
  const limited = burst.find((s) => s === 429);
  assert.equal(limited, 429);
  const afterwards = await via("GET", "/rest/v1/events?select=id", { token: tokenA });
  if (es256) assert.equal(afterwards.status, 200, "A, signed in, isn't held to the address's limit");
  else console.log("local Auth signs HS256: signed-in requests fall back to the address's limit (production signs ES256)");

  console.log("proxy: all checks passed");
} catch (err) {
  console.error(err);
  console.error("--- wrangler log ---\n" + log.slice(-3000));
  process.exitCode = 1;
} finally {
  for (const id of users) await admin("DELETE", `/auth/v1/admin/users/${id}`).catch(() => {});
  try { process.kill(-worker.pid, "SIGTERM"); } catch {}
  rmSync(persist, { recursive: true, force: true });
}
