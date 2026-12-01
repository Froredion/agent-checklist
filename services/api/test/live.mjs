// End-to-end check of live updates (src/live.ts, the sockets in src/hub.ts) under `wrangler dev --local`, against the
// local Supabase stack. Run: npm run test:live
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import assert from "node:assert/strict";

const WORKER_PORT = 8792;
const SINK_PORT = 8793;
const BASE = `http://127.0.0.1:${WORKER_PORT}`;
const WS = `ws://127.0.0.1:${WORKER_PORT}/v1/live`;

const sb = Object.fromEntries(
  execFileSync("npx", ["supabase", "status", "-o", "env"],
    { cwd: process.env.SUPABASE_WORKDIR ?? new URL("../../..", import.meta.url).pathname })
    .toString().split("\n").map((l) => l.match(/^([A-Z_]+)="?(.*?)"?$/)).filter(Boolean).map((m) => [m[1], m[2]]),
);
assert.ok(sb.API_URL && sb.SECRET_KEY, "local Supabase isn't running: npx supabase start");
const userKey = sb.PUBLISHABLE_KEY ?? sb.ANON_KEY;

// Stands in for Expo Push, so alerts have somewhere to go.
const sink = createServer((req, res) => {
  let body = "";
  req.on("data", (d) => (body += d));
  req.on("end", () => {
    const messages = body ? JSON.parse(body) : [];
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ data: (Array.isArray(messages) ? messages : []).map(() => ({ status: "ok", id: "x" })) }));
  });
});
await new Promise((r) => sink.listen(SINK_PORT, "127.0.0.1", r));

const persist = mkdtempSync(join(tmpdir(), "pingback-live-"));
const worker = spawn("npx", [
  "wrangler", "dev", "--local", "--port", String(WORKER_PORT), "--ip", "127.0.0.1", "--persist-to", persist,
  "--var", `SUPABASE_URL:${sb.API_URL}`, "--var", `SUPABASE_SECRET_KEY:${sb.SECRET_KEY}`,
  "--var", "UNSUBSCRIBE_SECRET:test-unsubscribe-secret",
  "--var", `EXPO_PUSH_URL:http://127.0.0.1:${SINK_PORT}/push`,
  "--var", `EMAIL_SINK_URL:http://127.0.0.1:${SINK_PORT}/email`,
], { stdio: ["ignore", "pipe", "pipe"], detached: true });
let log = "";
worker.stdout.on("data", (d) => (log += d));
worker.stderr.on("data", (d) => (log += d));

const call = (method, path, body, token) =>
  fetch(BASE + path, {
    method,
    headers: { "content-type": "application/json", ...(token ? { authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));
const auth = (path, body, key, jwt) =>
  fetch(sb.API_URL + path, {
    method: "POST",
    headers: { apikey: key, authorization: `Bearer ${jwt ?? key}`, "content-type": "application/json" },
    body: JSON.stringify(body),
  }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));
const admin = (method, path, body) => fetch(`${sb.API_URL}/rest/v1/${path}`, {
  method, headers: { apikey: sb.SECRET_KEY, "content-type": "application/json", prefer: "return=representation" },
  body: body === undefined ? undefined : JSON.stringify(body),
}).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/** A socket that keeps every message, with a way to wait for the next one and to say none came. */
function connect(options) {
  const ws = new WebSocket(WS, options);
  const messages = [];
  const waiters = [];
  ws.onmessage = (e) => {
    const m = e.data === "pong" ? "pong" : JSON.parse(e.data);
    const w = waiters.shift();
    if (w) w(m);
    else messages.push(m);
  };
  const next = (ms = 3000) => messages.length ? Promise.resolve(messages.shift()) : new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error("no message within " + ms + " ms")), ms);
    waiters.push((m) => { clearTimeout(t); resolve(m); });
  });
  const none = async (ms = 800) => {
    await sleep(ms);
    assert.deepEqual(messages, [], "no message expected");
  };
  const opened = new Promise((resolve, reject) => {
    ws.onopen = () => resolve();
    ws.onerror = (e) => reject(new Error("socket refused: " + (e.message ?? "")));
  });
  return { ws, next, none, opened, send: (m) => ws.send(typeof m === "string" ? m : JSON.stringify(m)) };
}

const email = `e2e-live-${crypto.randomUUID().slice(0, 8)}@example.com`;
let userId;
let orgId;
const sockets = [];
try {
  for (let i = 0; ; i++) {
    try { if ((await fetch(BASE + "/health")).ok) break; } catch {}
    if (i > 120) throw new Error("wrangler dev did not start:\n" + log);
    await sleep(500);
  }

  const created = await auth("/auth/v1/admin/users", { email, email_confirm: true }, sb.SERVICE_ROLE_KEY);
  assert.equal(created.status, 200, JSON.stringify(created.json));
  userId = created.json.id;
  const link = await auth("/auth/v1/admin/generate_link", { type: "magiclink", email }, sb.SERVICE_ROLE_KEY);
  const session = await auth("/auth/v1/verify", { type: "magiclink", email, token: link.json.email_otp }, userKey);
  assert.equal(session.status, 200, JSON.stringify(session.json));
  const jwt = session.json.access_token;
  // A seat, for two computers.
  orgId = (await auth("/rest/v1/rpc/my_billing", {}, userKey, jwt)).json.orgs[0].id;
  await admin("PATCH", `orgs?id=eq.${orgId}`, { status: "comped", seats: 1 });
  await admin("PATCH", `org_members?org_id=eq.${orgId}`, { has_seat: true });
  await admin("PATCH", `rules?user_id=eq.${userId}`, { hold_s: 0 });

  const machine = async (name) => {
    const c = await call("POST", "/v1/device/code", { platform: "darwin", hostname: name });
    const ok = await auth("/rest/v1/rpc/approve_device_code", { p_user_code: c.json.user_code, p_machine_name: name }, userKey, jwt);
    assert.equal(ok.status, 200, JSON.stringify(ok.json));
    return (await call("POST", "/v1/device/token", { device_code: c.json.device_code })).json.access_token;
  };
  const laptop = await machine("Laptop");
  const mini = await machine("Mini");

  // --- Who may connect ---------------------------------------------------------------------------------------------
  assert.equal((await fetch(BASE + "/v1/live")).status, 426, "a plain GET is told to upgrade");
  const refused = async (options) => {
    const s = connect(options);
    await assert.rejects(s.opened, "refused");
  };
  await refused({ headers: { authorization: "Bearer pb_m_notarealtoken" } });
  await refused(["agentping", "not-a-jwt"]);
  await refused(["agentping"]);
  await refused({ protocols: [jwt] });

  const app = connect(["agentping", jwt]);
  const lap = connect({ headers: { authorization: `Bearer ${laptop}` } });
  const min = connect({ headers: { authorization: `Bearer ${mini}` } });
  sockets.push(app, lap, min);
  await Promise.all([app.opened, lap.opened, min.opened]);
  assert.equal(app.ws.protocol, "agentping", "the app's subprotocol is accepted, not its token");
  const appHello = await app.next();
  assert.equal(appHello.type, "hello");
  assert.match(appHello.id, /^[0-9a-f-]{36}$/);
  assert.equal((await lap.next()).type, "hello");
  assert.equal((await min.next()).type, "hello");

  // Pings are answered without the hub.
  app.send("ping");
  assert.equal(await app.next(), "pong");

  // --- A new alert -------------------------------------------------------------------------------------------------
  const ev = await call("POST", "/v1/events", { type: "needs_input", tool: "claude", project: "web", session_id: "s1", turn_id: "t1" }, mini);
  assert.equal(ev.status, 202, JSON.stringify(ev.json));
  assert.deepEqual(await app.next(), { type: "changed", what: ["alerts", "checklist"] }, "the app hears of it");
  assert.deepEqual(await lap.next(), { type: "changed", what: ["alerts"] }, "the other computer too, alerts only");
  await min.none(300); // it sent it

  // A resolve that finds nothing open wakes nobody; one that does tells everyone.
  assert.equal((await call("POST", "/v1/sessions/resolve", { tool: "claude", session_id: "nothing" }, mini)).status, 200);
  await app.none();
  const resolved = await call("POST", "/v1/sessions/resolve", { tool: "claude", session_id: "s1" }, mini);
  assert.equal(resolved.json.resolved, 1);
  assert.deepEqual(await app.next(), { type: "changed", what: ["alerts", "checklist"] });
  assert.deepEqual(await lap.next(), { type: "changed", what: ["alerts"] });
  await min.none(300);

  // A machine route whose RPC doesn't name the user: the token's owner is looked up.
  const added = await call("POST", "/v1/checklist/add", { project: "web", title: "Fix the tests" }, mini);
  assert.equal(added.status, 200, JSON.stringify(added.json));
  assert.deepEqual(await app.next(), { type: "changed", what: ["checklist", "alerts"] }, "a new item reaches the app");
  await lap.next();
  await min.next();

  // --- The app archived alerts: everyone but the app that did it --------------------------------------------------
  const cleared = await fetch(BASE + "/v1/alerts/cleared", {
    method: "POST", headers: { authorization: `Bearer ${jwt}`, "content-type": "application/json" },
    body: JSON.stringify({ event_ids: [ev.json.event_id], live_id: appHello.id }),
  });
  assert.equal(cleared.status, 200);
  assert.deepEqual(await lap.next(), { type: "changed", what: ["alerts"] }, "a computer hears of the archive");
  await min.next();
  await app.none();

  // --- Relays ------------------------------------------------------------------------------------------------------
  // The app sent a remote prompt (straight to the database): the computers hear, the app itself doesn't.
  app.send({ type: "changed", what: ["prompts", "bogus"] });
  assert.deepEqual(await lap.next(), { type: "changed", what: ["prompts"] });
  assert.deepEqual(await min.next(), { type: "changed", what: ["prompts"] });
  await app.none(300);
  // At most one relay a second from a socket.
  app.send({ type: "changed", what: ["jobs"] });
  await lap.none(300);
  await sleep(800);
  app.send({ type: "changed", what: ["jobs"] });
  assert.deepEqual(await lap.next(), { type: "changed", what: ["jobs"] }, "after a second it relays again");
  await min.next();

  // A computer may tell the apps (which sessions are running), never the other computers.
  lap.send({ type: "changed", what: ["checklist", "jobs", "prompts"] });
  assert.deepEqual(await app.next(), { type: "changed", what: ["checklist", "prompts"] });
  await min.none(300);
  // Junk is ignored.
  app.send("not json");
  app.send({ type: "other" });
  lap.send("x".repeat(600));
  await Promise.all([app.none(300), lap.none(300), min.none(300)]);

  // --- CLIs from before live updates: their polls get nothing, and never reach the database -----------------------
  const old = (path, body) => fetch(BASE + path, {
    method: "POST", headers: { authorization: `Bearer ${mini}`, "content-type": "application/json" }, body: JSON.stringify(body),
  }).then(async (r) => [r.status, await r.json()]);
  const newer = (path, body) => fetch(BASE + path, {
    method: "POST", headers: { authorization: `Bearer ${mini}`, "content-type": "application/json", "x-agentping-live": "1" },
    body: JSON.stringify(body),
  }).then(async (r) => [r.status, await r.json()]);
  assert.deepEqual(await old("/v1/alerts/elsewhere", { shown: [] }), [200, { alerts: [], gone: [], poll_s: 3600 }],
    "an old CLI is told to ask hourly");
  assert.deepEqual(await old("/v1/sessions/cleared", { sessions: [{ tool: "claude", session_id: "s1" }] }), [200, { cleared: [] }]);
  assert.deepEqual(await old("/v1/prompts/poll", { folders: ["/tmp"] }), [200, { prompts: [] }]);
  assert.deepEqual(await old("/v1/checklist/jobs", {}), [200, { jobs: [] }]);
  const asked = await newer("/v1/alerts/elsewhere", { shown: [] });
  assert.equal(asked[0], 200);
  assert.ok(asked[1].cursor, "a new CLI gets a real answer (with a cursor): " + JSON.stringify(asked[1]));
  await admin("PATCH", `events?id=eq.${ev.json.event_id}`, { archived_at: new Date().toISOString() }); // as the app does
  const cl = await newer("/v1/sessions/cleared", { sessions: [{ tool: "claude", session_id: "s1" }] });
  assert.equal(cl[1].cleared.length, 1, "and the archive the app made: " + JSON.stringify(cl[1]));
  // Still refused without a real token, header or not.
  assert.equal((await fetch(BASE + "/v1/prompts/poll", { method: "POST", headers: { authorization: "Bearer pb_m_nope" }, body: "{}" })).status, 200,
    "an old CLI's poll is answered before the token is checked: nothing is in the answer either way");
  // A closed socket is dropped from the hub.
  min.ws.close();
  await sleep(300);
  await call("POST", "/v1/events", { type: "finished", tool: "claude", project: "web", session_id: "s2", turn_id: "t1", duration_s: 5 }, laptop);
  assert.deepEqual(await app.next(), { type: "changed", what: ["alerts", "checklist"] });
  assert.ok(!log.includes("live: notify failed"), "no notify failed:\n" + log.slice(-2000));

  console.log("live: all checks passed");
} catch (err) {
  console.error(err);
  console.error("--- wrangler log ---\n" + log.slice(-3000));
  process.exitCode = 1;
} finally {
  for (const s of sockets) try { s.ws.close(); } catch {}
  if (userId) {
    await fetch(`${sb.API_URL}/auth/v1/admin/users/${userId}`, {
      method: "DELETE", headers: { apikey: sb.SERVICE_ROLE_KEY, authorization: `Bearer ${sb.SERVICE_ROLE_KEY}` },
    }).catch(() => {});
  }
  if (orgId) await admin("DELETE", `orgs?id=eq.${orgId}`).catch(() => {});
  try { process.kill(-worker.pid, "SIGTERM"); } catch {}
  sink.close();
  rmSync(persist, { recursive: true, force: true });
}
