// End-to-end check of the Phase 1 routes under `wrangler dev --local`, against the local Supabase stack.
// Needs `npx supabase start` (see CLAUDE.md). Emails go to a local sink instead of Cloudflare Email Service.
// Run: npm run test:phase1
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";

const WORKER_PORT = 8789;
const SINK_PORT = 8791;
const BASE = `http://127.0.0.1:${WORKER_PORT}`;
const RATE_LIMIT = 40;                           // alerts per machine per hour, instead of 120

// Local stack settings (these keys are the CLI's fixed local-development keys, not secrets).
const sb = Object.fromEntries(
  // SUPABASE_WORKDIR: a copy of supabase/ with other ports, when another project's local stack holds the usual ones.
  execFileSync("npx", ["supabase", "status", "-o", "env"],
    { cwd: process.env.SUPABASE_WORKDIR ?? new URL("../../..", import.meta.url).pathname })
    .toString().split("\n").map((l) => l.match(/^([A-Z_]+)="?(.*?)"?$/)).filter(Boolean).map((m) => [m[1], m[2]]),
);
assert.ok(sb.API_URL && sb.SECRET_KEY, "local Supabase isn't running: npx supabase start");

// One local server stands in for Cloudflare Email Service (/email), Expo Push (/push) and Stripe (/stripe).
const emails = [];
const pushes = [];
const deadTokens = new Set();
let failEmails = 0;                              // answer this many emails with a 500, as if Email Service were down
const stripeCalls = [];
let stripeSeats = 3;
const subscription = (orgId) => ({
  id: "sub_test", customer: "cus_test", status: "active", metadata: { org_id: orgId },
  items: { data: [{ id: "si_test", quantity: stripeSeats, current_period_end: Math.floor(Date.now() / 1000) + 30 * 86400,
                    price: { recurring: { interval: "month" } } }] },
});
let stripeOrg = "";
const sink = createServer((req, res) => {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    if (req.url.startsWith("/stripe/")) {
      const path = req.url.slice("/stripe".length);
      const params = Object.fromEntries(new URLSearchParams(body));
      stripeCalls.push({ method: req.method, path, params, auth: req.headers.authorization });
      res.setHeader("content-type", "application/json");
      if (path === "/v1/customers") return res.end(JSON.stringify({ id: "cus_test" }));
      if (path === "/v1/checkout/sessions") return res.end(JSON.stringify({ url: "https://checkout.stripe.test/c1" }));
      if (path === "/v1/billing_portal/sessions") return res.end(JSON.stringify({ url: "https://billing.stripe.test/p1" }));
      if (path === "/v1/subscriptions/sub_test") {
        if (req.method === "POST") stripeSeats = Number(params["items[0][quantity]"]);
        return res.end(JSON.stringify(subscription(stripeOrg)));
      }
      res.statusCode = 404;
      return res.end(JSON.stringify({ error: { message: "no such route" } }));
    }
    if (req.url === "/email" && failEmails > 0) { failEmails--; res.statusCode = 500; return res.end("down"); }
    if (req.url === "/email") { emails.push(JSON.parse(body)); return res.end("ok"); }
    const messages = JSON.parse(body);
    pushes.push(...messages);
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ data: messages.map((m) => deadTokens.has(m.to)
      ? { status: "error", details: { error: "DeviceNotRegistered" } } : { status: "ok", id: crypto.randomUUID() }) }));
  });
});
await new Promise((r) => sink.listen(SINK_PORT, "127.0.0.1", r));

const persist = mkdtempSync(join(tmpdir(), "pingback-phase1-"));
const worker = spawn("npx", [
  "wrangler", "dev", "--local", "--test-scheduled", "--port", String(WORKER_PORT), "--ip", "127.0.0.1", "--persist-to", persist,
  "--var", `SUPABASE_URL:${sb.API_URL}`, "--var", `SUPABASE_SECRET_KEY:${sb.SECRET_KEY}`,
  "--var", "UNSUBSCRIBE_SECRET:test-unsubscribe-secret",
  "--var", `EMAIL_SINK_URL:http://127.0.0.1:${SINK_PORT}/email`,
  "--var", `EXPO_PUSH_URL:http://127.0.0.1:${SINK_PORT}/push`,
  "--var", "RETRY_DELAY_S:1", "--var", `RATE_PER_MACHINE_H:${RATE_LIMIT}`,
  "--var", "STRIPE_SECRET_KEY:sk_test_phase1", "--var", "STRIPE_WEBHOOK_SECRET:whsec_phase1",
  "--var", "STRIPE_PRICE_MONTH:price_month", "--var", "STRIPE_PRICE_YEAR:price_year",
  "--var", `STRIPE_API_URL:http://127.0.0.1:${SINK_PORT}/stripe`,
], { stdio: ["ignore", "pipe", "pipe"], detached: true });
let log = "";
worker.stdout.on("data", (d) => (log += d));
worker.stderr.on("data", (d) => (log += d));

const call = (method, path, body, token, headers = {}) =>
  fetch(BASE + path, {
    method,
    // A CLI with live updates; older ones get nothing from the polling routes (test/live.mjs checks that).
    headers: { "content-type": "application/json", "x-agentping-live": "1", ...(token ? { authorization: `Bearer ${token}` } : {}), ...headers },
    body: body === undefined ? undefined : JSON.stringify(body),
  }).then(async (r) => ({ status: r.status, json: await r.json() }));

const auth = (path, body, key, jwt) =>
  fetch(sb.API_URL + path, {
    method: "POST",
    headers: { apikey: key, authorization: `Bearer ${jwt ?? key}`, "content-type": "application/json" },
    body: JSON.stringify(body),
  }).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));
// Accounts have no passwords (migration 20261120000000 refuses them), so a test user signs in the way people do: with
// an emailed code, which the admin API hands over instead of sending.
const signIn = async (address) => {
  const link = await auth("/auth/v1/admin/generate_link", { type: "magiclink", email: address }, sb.SERVICE_ROLE_KEY);
  assert.equal(link.status, 200, JSON.stringify(link.json));
  const session = await auth("/auth/v1/verify", { type: "magiclink", email: address, token: link.json.email_otp },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY);
  assert.equal(session.status, 200, JSON.stringify(session.json));
  return session;
};

const email = `e2e-${crypto.randomUUID().slice(0, 8)}@example.com`;
const invitee = `e2e-invitee-${crypto.randomUUID().slice(0, 8)}@example.com`;
let userId;
let inviteeId;
const orgIds = [];
const admin = (method, path, body) => fetch(`${sb.API_URL}/rest/v1/${path}`, {
  method, headers: { apikey: sb.SECRET_KEY, "content-type": "application/json", prefer: "return=representation" },
  body: body === undefined ? undefined : JSON.stringify(body),
}).then(async (r) => ({ status: r.status, json: await r.json().catch(() => null) }));

try {
  for (let i = 0; ; i++) {
    try { if ((await fetch(BASE + "/health")).ok) break; } catch {}
    if (i > 120) throw new Error("wrangler dev did not start:\n" + log);
    await new Promise((r) => setTimeout(r, 500));
  }

  // --- The Phase 0 spike is gone: no shared token sends alerts or lists phones ---------------------------------
  assert.equal((await call("POST", "/v1/events", { type: "done", machine: "m" }, "test-token")).status, 401, "old spike token → 401");
  assert.equal((await call("POST", "/v1/events", { type: "done", machine: "m" })).status, 401, "no token → 401");
  assert.equal((await call("GET", "/v1/receivers", undefined, "test-token")).status, 404, "receivers list is gone");
  assert.equal((await call("POST", "/v1/receivers", { expo_push_token: "ExponentPushToken[x]" }, "test-token")).status, 404);

  // --- Device-code login -------------------------------------------------------------------------------------
  assert.equal((await call("POST", "/v1/device/code", { platform: "plan9" })).status, 400, "unknown platform → 400");
  const code = await call("POST", "/v1/device/code", { platform: "darwin", hostname: "Test-Mac" });
  assert.equal(code.status, 200);
  assert.match(code.json.user_code, /^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$/);
  assert.equal(code.json.verification_uri_complete, `https://agent-ping.com/activate?code=${code.json.user_code}`);

  const pending = await call("POST", "/v1/device/token", { device_code: code.json.device_code });
  assert.deepEqual([pending.status, pending.json.error], [400, "authorization_pending"]);

  // A user signs up and approves the code in the browser.
  const created = await auth("/auth/v1/admin/users", { email, email_confirm: true },
    sb.SERVICE_ROLE_KEY);
  assert.equal(created.status, 200, JSON.stringify(created.json));
  userId = created.json.id;
  // Send at once for the checks below; the hold has its own section.
  const setHold = (seconds) => fetch(`${sb.API_URL}/rest/v1/rules?user_id=eq.${userId}`, {
    method: "PATCH", headers: { apikey: sb.SECRET_KEY, "content-type": "application/json" },
    body: JSON.stringify({ hold_s: seconds }),
  });
  assert.equal((await setHold(0)).status, 204);
  const session = await signIn(email);
  const me = () => auth("/rest/v1/rpc/my_billing", {}, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  const personal = (await me()).json.orgs[0].id;
  orgIds.push(personal);
  // Most checks below are of a paying user's alerts (email needs a seat); the free alerts have their own section.
  // A comped seat stands in for a paid one.
  const setSeat = async (on) => {
    await admin("PATCH", `orgs?id=eq.${personal}`, { status: on ? "comped" : null, seats: on ? 1 : 0 });
    if (on) await admin("PATCH", `org_members?org_id=eq.${personal}`, { has_seat: true });
  };
  await setSeat(true);
  assert.equal((await me()).json.has_seat, true, "comped seat");
  // Before approving, the page asks who is behind the code; the name is the cleaned one, never a sentence.
  const userKey0 = sb.PUBLISHABLE_KEY ?? sb.ANON_KEY;
  const asking = await auth("/rest/v1/rpc/device_code_info", { p_user_code: code.json.user_code }, userKey0,
    session.json.access_token);
  assert.deepEqual([asking.status, asking.json.hostname, asking.json.platform], [200, "Test-Mac", "darwin"],
    JSON.stringify(asking.json));
  // A wrong code is the same 400 and message as ever (clients match on it), and it is counted.
  const wrong = await auth("/rest/v1/rpc/approve_device_code", { p_user_code: "ZZZZ-9999", p_machine_name: null },
    userKey0, session.json.access_token);
  assert.deepEqual([wrong.status, wrong.json.message], [400, "invalid_or_expired_code"], JSON.stringify(wrong.json));
  const counted = await admin("GET", `approval_failures?select=user_id&user_id=eq.${userId}`);
  assert.equal(counted.json.length, 1, "the wrong code was counted even though the call failed");

  const approved = await auth("/rest/v1/rpc/approve_device_code",
    { p_user_code: code.json.user_code.toLowerCase(), p_machine_name: "Test Mac" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  assert.equal(approved.status, 200, JSON.stringify(approved.json));

  const issued = await call("POST", "/v1/device/token", { device_code: code.json.device_code });
  assert.equal(issued.status, 200);
  assert.match(issued.json.access_token, /^pb_m_[0-9A-Za-z]{40,}$/);
  assert.equal(issued.json.machine_name, "Test Mac");
  const token = issued.json.access_token;

  const again = await call("POST", "/v1/device/token", { device_code: code.json.device_code });
  assert.equal(again.json.error, "expired_token", "a device code gives out one token");

  // The CLI's own token and machine key: a repeated poll gets the same machine, and signing in again from the same
  // computer reuses its machine instead of adding one.
  const signInFrom = async (machineKey, name, clientToken) => {
    const c = await call("POST", "/v1/device/code", { platform: "darwin", hostname: "Key-Mac", machine_key: machineKey });
    await auth("/rest/v1/rpc/approve_device_code", { p_user_code: c.json.user_code, p_machine_name: name },
      sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
    return call("POST", "/v1/device/token", { device_code: c.json.device_code, token: clientToken });
  };
  const keyed = "test-machine-key-0001";
  const tokenA = "pb_m_" + "a".repeat(43);
  const first = await signInFrom(keyed, "Key Mac", tokenA);
  assert.deepEqual([first.status, first.json.access_token], [200, tokenA], "the CLI's own token is used");
  const tokenB = "pb_m_" + "b".repeat(43);
  const second = await signInFrom(keyed, "Key Mac again", tokenB);
  assert.equal(second.json.machine_id, first.json.machine_id, "same computer, same machine");
  assert.equal(second.json.machine_name, "Key Mac again");
  assert.equal((await call("POST", "/v1/events", { type: "finished", turn_id: "k1" }, tokenA)).status, 401,
    "the replaced token stops working");
  const c3 = await call("POST", "/v1/device/code", { platform: "darwin", hostname: "Key-Mac", machine_key: keyed });
  await auth("/rest/v1/rpc/approve_device_code", { p_user_code: c3.json.user_code, p_machine_name: "Key Mac" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  const tokenC = "pb_m_" + "c".repeat(43);
  await call("POST", "/v1/device/token", { device_code: c3.json.device_code, token: tokenC }); // reply "lost"
  const retried = await call("POST", "/v1/device/token", { device_code: c3.json.device_code, token: tokenC });
  assert.deepEqual([retried.status, retried.json.access_token], [200, tokenC], "a lost reply can be polled again");
  const stolen = await call("POST", "/v1/device/token", { device_code: c3.json.device_code, token: tokenA });
  assert.equal(stolen.json.error, "expired_token", "a different token can't claim a used code");

  // --- Events with a machine token ------------------------------------------------------------------------------
  assert.equal((await call("POST", "/v1/events", { type: "finished" }, "pb_m_notarealtoken")).status, 401);
  assert.equal((await call("POST", "/v1/events", { type: "done" }, token)).status, 400, "bad type → 400");

  // Email alerts start off; the app's Settings turns them on.
  const off = await call("POST", "/v1/events", { tool: "claude", type: "finished", session_id: "off-1", turn_id: "o1" },
    token);
  assert.deepEqual([off.status, off.json.emailed, emails.length], [202, 0, 0], JSON.stringify(off.json));
  const on = await auth("/rest/v1/rpc/set_email_alerts", { p_on: true }, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY,
    session.json.access_token);
  assert.equal(on.status, 200, JSON.stringify(on.json));

  const event = { tool: "claude", type: "finished", project: "web", duration_s: 742, session_id: "8f2c-41",
                  session_label: "Fix the login redirect loop", turn_id: "t1", app: "iTerm", tab: "window 1, tab 2" };
  const sent = await call("POST", "/v1/events", event, token);
  assert.deepEqual([sent.status, sent.json.emailed], [202, 1], JSON.stringify(sent.json));
  assert.equal(emails.length, 1);
  const mail = emails[0];
  assert.equal(mail.to, email, "goes to the verified sign-in email");
  assert.equal(mail.subject, "✅ Fix the login redirect loop finished · Test Mac",
    "session name in the subject; machine name comes from the server, not the body");
  assert.match(mail.text, /Session: #8f2c\nProject: web\nMachine: Test Mac\nApp: Claude Code in iTerm \(window 1, tab 2\)\nTook: 12m 22s/);
  assert.match(mail.html, /Fix the login redirect loop/);
  assert.equal(mail.headers["List-Unsubscribe-Post"], "List-Unsubscribe=One-Click");

  assert.equal((await call("POST", "/v1/events", event, token)).json.deduped, true, "same turn is sent once");
  const instant = await call("POST", "/v1/events",
    { ...event, session_id: "short-1", turn_id: "t2", duration_s: 0 }, token);
  assert.deepEqual([instant.json.emailed, emails.length], [1, 2], "a turn of any length alerts by default");
  await admin("PATCH", `rules?user_id=eq.${userId}`, { min_duration_s: 10 });
  const short = await call("POST", "/v1/events", { ...event, session_id: "short-2", turn_id: "t3", duration_s: 3 }, token);
  await admin("PATCH", `rules?user_id=eq.${userId}`, { min_duration_s: 0 });
  assert.equal(short.json.filtered, true, "a minimum someone set is still honored");
  assert.equal(emails.length, 2);
  assert.equal(short.json.finished_off, false, "the CLI hears that finished alerts are on");

  // --- The checklist (docs/PLAN.md §3b) ---------------------------------------------------------------------------
  // Only the AI puts work on the list: the events above came as from an older CLI, which can't sort, so nothing was filed.
  const userKey = sb.PUBLISHABLE_KEY ?? sb.ANON_KEY;
  const checklist = async () => (await auth("/rest/v1/rpc/my_checklist", {}, userKey, session.json.access_token)).json;
  await new Promise((r) => setTimeout(r, 1000));
  let list = await checklist();
  assert.deepEqual(list, [], "an older CLI's sessions get no item: " + JSON.stringify(list));

  // A CLI that sorts on its computer gets the job in the reply and sends its AI's answer back.
  const local = { "x-agentping-checklist": "local" };
  const fileAs = (body, t = token) => call("POST", "/v1/checklist/file", body, t);
  const loop = await call("POST", "/v1/events", { ...event, session_id: "cl-0", turn_id: "c1",
    session_label: "Fix the login redirect loop" }, token, local);
  assert.deepEqual([loop.json.checklist?.session_id, loop.json.checklist?.items], ["cl-0", []], JSON.stringify(loop.json));
  await fileAs({ tool: "claude", session_id: "cl-0", title: "Fix the login redirect loop",
    sorted_with: { tool: "claude", model: "claude-opus-9", read: 15000, seconds: 4, version: "abc123", decision: "new",
                   evil: "<script>", conversation: "secret" } });
  list = await checklist();
  assert.deepEqual(list[0].sessions[0].sorted_with, { tool: "claude", model: "claude-opus-9", read: 15000, seconds: 4,
    version: "abc123", decision: "new" }, "how it was sorted is kept, known fields only");
  assert.deepEqual([list[0].project, list[0].title, list[0].sessions.length], ["web", "Fix the login redirect loop", 1]);
  assert.equal(list[0].sessions[0].machine, "Test Mac");

  // A session the AI says isn't a piece of work stays off the list.
  const question = await call("POST", "/v1/events", { ...event, session_id: "cl-q", turn_id: "c1",
    session_label: "How do I rebase?" }, token, local);
  assert.ok(question.json.checklist, "a new session is asked about");
  const skipped = await fileAs({ tool: "claude", session_id: "cl-q", skip: true });
  assert.deepEqual([skipped.status, skipped.json.skipped], [200, true], JSON.stringify(skipped.json));
  const failedAI = await call("POST", "/v1/events", { ...event, session_id: "cl-f", turn_id: "c1",
    session_label: "Something" }, token, local);
  assert.ok(failedAI.json.checklist);
  assert.equal((await fileAs({ tool: "claude", session_id: "cl-f" })).json.skipped, true,
    "an answer with no item and no title (an older CLI whose AI failed) files nothing");
  assert.equal((await checklist()).length, 1, "neither made an item");
  const questionAgain = await call("POST", "/v1/events", { ...event, session_id: "cl-q", turn_id: "c2",
    session_label: "How do I rebase?" }, token, local);
  // A question often turns into work, so a skipped session is asked about again on its next alert (20261124100000).
  assert.equal(questionAgain.json.checklist?.session_id, "cl-q", "a skipped session is asked about again at once");
  await fileAs({ tool: "claude", session_id: "cl-q", skip: true });

  const safari = await call("POST", "/v1/events", { ...event, session_id: "cl-1", turn_id: "c1",
    session_label: "Login redirect on Safari" }, token, local);
  assert.deepEqual([safari.json.checklist?.session_id, safari.json.checklist?.label, safari.json.checklist?.project],
    ["cl-1", "Login redirect on Safari", "web"], JSON.stringify(safari.json));
  assert.deepEqual(safari.json.checklist.items.map((i) => i.title), ["Fix the login redirect loop"], "offered the open item");
  assert.deepEqual(safari.json.checklist.items[0].sessions, ["Fix the login redirect loop"]);
  assert.equal((await fileAs({ tool: "claude", session_id: "cl-1", item_id: list[0].id }, "pb_m_notarealtoken")).status, 401);
  assert.equal((await fileAs({ tool: "claude", session_id: "nope", title: "x" })).status, 404, "an unclaimed session");
  const joined = await fileAs({ tool: "claude", session_id: "cl-1", item_id: list[0].id, title: "ignored" });
  assert.deepEqual([joined.status, joined.json.item_id], [200, list[0].id], "joins the item the AI picked");
  const clAgain = await call("POST", "/v1/events", { ...event, session_id: "cl-1", turn_id: "c2",
    session_label: "Login redirect on Safari" }, token, local);
  assert.equal(clAgain.json.checklist, undefined, "a filed session isn't asked about again");
  const dark = await call("POST", "/v1/events", { ...event, session_id: "cl-2", turn_id: "c1",
    session_label: "Add dark mode" }, token, local);
  assert.ok(dark.json.checklist, "a new session is");
  await fileAs({ tool: "claude", session_id: "cl-2", title: "Dark mode for settings",
    description: "A dark theme\nfor the settings screen." });
  list = await checklist();
  assert.deepEqual(list.map((i) => [i.title, i.sessions.length]),
    [["Fix the login redirect loop", 2], ["Dark mode for settings", 1]], "a new item under the AI's title");
  assert.deepEqual(list.map((i) => i.description), [null, "A dark theme for the settings screen."],
    "with the AI's description, tidied");

  // With its answer, the AI may say open items are the same work: they become the oldest one.
  const theme = await call("POST", "/v1/events", { ...event, session_id: "cl-3", turn_id: "c1",
    session_label: "Dark theme colors" }, token, local);
  assert.equal(theme.json.checklist.items.length, 2, "both open items are offered");
  assert.equal(theme.json.checklist.items[1].description, "A dark theme for the settings screen.",
    "with their descriptions");
  await fileAs({ tool: "claude", session_id: "cl-3", title: "Dark theme colors" });
  list = await checklist();
  const itemIds = Object.fromEntries(list.map((i) => [i.title, i.id]));
  const mergedReply = await fileAs({ tool: "claude", session_id: "cl-3", title: "x",
    merges: [{ ids: [itemIds["Dark theme colors"], itemIds["Dark mode for settings"], "junk"], title: "Dark mode",
               description: "A dark theme for the whole app." }, { ids: ["x"] }] });
  assert.deepEqual([mergedReply.status, mergedReply.json.merged], [200, 1], JSON.stringify(mergedReply.json));
  list = await checklist();
  assert.deepEqual(list.map((i) => [i.title, i.sessions.length]),
    [["Fix the login redirect loop", 2], ["Dark mode", 2]], "merged into the older item, under the AI's title");
  assert.equal(list[1].description, "A dark theme for the whole app.", "and its description");

  // The AI may suggest an item looks done, never check it: with a sort's answer, or on review after a later turn.
  const doneReply = await fileAs({ tool: "claude", session_id: "cl-1", item_id: list[0].id, done: true,
    done_reason: "Redirect fixed and tested." });
  assert.equal(doneReply.json.suggested, true, JSON.stringify(doneReply.json));
  list = await checklist();
  assert.deepEqual([list[0].done_reason, !!list[0].done_suggested_at, list[0].checked_at],
    ["Redirect fixed and tested.", true, null], "a suggestion, not a check");
  const reviewing = { ...local, "x-agentping-checklist-review": "done" };
  const review = await call("POST", "/v1/events", { ...event, session_id: "cl-1", turn_id: "c7",
    session_label: "Login redirect on Safari" }, token, reviewing);
  assert.deepEqual([review.json.checklist?.kind, review.json.checklist?.item?.id, review.json.checklist?.session_id],
    ["review", list[0].id, "cl-1"], "a later turn gets a review job: " + JSON.stringify(review.json));
  assert.equal((await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1", done: false }, token))
    .json.ok, true);
  assert.equal((await checklist())[0].done_suggested_at, null, "not done clears it");
  // Kept on the item, a review may rewrite its description once a choice it left open is made.
  assert.equal((await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1", done: false,
    description: "Fixes the Safari redirect loop by keeping the session cookie." }, token)).json.ok, true);
  assert.equal((await checklist())[0].description, "Fixes the Safari redirect loop by keeping the session cookie.",
    "the review's description replaces the item's");
  assert.equal((await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1" }, token)).status, 400);
  assert.equal((await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1", done: true },
    "pb_m_notarealtoken")).status, 401);

  // A CLI that can tell a session moved on to other work gets the project's other open items with its review, and
  // its answer moves the session to a new item from the reviewed turn on. The item left keeps the earlier alerts.
  const moving = { ...local, "x-agentping-checklist-review": "done,move" };
  await admin("PATCH", `checklist_sessions?user_id=eq.${userId}`, { reviewed_at: null });
  const moveReview = await call("POST", "/v1/events", { ...event, session_id: "cl-1", turn_id: "c8",
    session_label: "Login redirect on Safari" }, token, moving);
  assert.deepEqual([moveReview.json.checklist?.kind, moveReview.json.checklist?.items?.map((i) => i.title)],
    ["review", ["Dark mode"]], "a review job with the other open items: " + JSON.stringify(moveReview.json));
  const movedReply = await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1", done: true,
    reason: "Redirect fixed.", move: { title: "Password reset emails", description: "Sends reset links." } }, token);
  assert.equal(movedReply.json.moved, true, JSON.stringify(movedReply.json));
  list = await checklist();
  assert.deepEqual(list.map((i) => [i.title, i.sessions.length]),
    [["Fix the login redirect loop", 2], ["Dark mode", 2], ["Password reset emails", 1]],
    "the session moved on to a new item, and is still listed under the one it left");
  assert.equal(list[0].done_reason, "Redirect fixed.", "the done judgment is about the item it left");
  assert.ok(list[0].sessions.some((s) => s.moved_at), "as moved on");
  assert.equal(list[2].alerts, 1, "the new item has the reviewed turn's alert");
  await admin("PATCH", `checklist_sessions?user_id=eq.${userId}`, { reviewed_at: null });
  assert.equal((await call("POST", "/v1/checklist/suggest", { tool: "claude", session_id: "cl-1", done: false,
    move: { item_id: list[2].id } }, token)).json.moved, false, "moving to the item it's on does nothing");

  // The person renames an item; the AI's merges keep that title.
  const itemRenamed = await auth("/rest/v1/rpc/rename_checklist_item", { p_item_id: list[2].id, p_title: "Reset emails" },
    userKey, session.json.access_token);
  assert.deepEqual([itemRenamed.status, itemRenamed.json], [200, "Reset emails"], "the person renames an item");
  assert.equal((await checklist())[2].renamed, true);

  assert.equal((await call("POST", "/v1/items/check", { id: list[0].id }, token)).status, 404, "a computer can't check items");
  const check = await auth("/rest/v1/rpc/set_checklist_item_checked", { p_item_id: list[0].id, p_checked: true }, userKey,
    session.json.access_token);
  assert.deepEqual([check.status, check.json], [200, true], "the person checks it off");
  assert.ok((await checklist()).find((i) => i.id === list[0].id).checked_at);
  await auth("/rest/v1/rpc/set_checklist_item_checked", { p_item_id: list[0].id, p_checked: false }, userKey,
    session.json.access_token);

  // Starting over: the person clears the whole checklist; a session that alerts again is filed afresh.
  const clearedList = await auth("/rest/v1/rpc/clear_my_checklist", {}, userKey, session.json.access_token);
  assert.deepEqual([clearedList.status, clearedList.json], [200, 3], "the person clears the checklist");
  assert.deepEqual(await checklist(), [], "nothing is left");
  const refiled = await call("POST", "/v1/events", { ...event, session_id: "cl-2", turn_id: "c9",
    session_label: "Add dark mode" }, token, local);
  assert.equal(refiled.json.checklist?.session_id, "cl-2", "a cleared session is sorted again on its next alert");
  assert.deepEqual(refiled.json.checklist.items, [], "with nothing left to join");
  // The other cleared sessions wait for their computer's watcher, which asks for them without an alert.
  const waiting = await call("POST", "/v1/checklist/jobs", {}, token);
  const waitingIds = waiting.json.jobs.map((j) => j.session_id);
  assert.ok(waitingIds.includes("cl-0") && !waitingIds.includes("cl-2"), JSON.stringify(waiting.json));
  assert.equal(waiting.json.jobs.find((j) => j.session_id === "cl-0").label, "Fix the login redirect loop");
  assert.deepEqual((await call("POST", "/v1/checklist/jobs", {}, token)).json.jobs.map((j) => j.session_id)
    .filter((id) => waitingIds.includes(id)), [], "claimed, so not handed out twice");
  assert.equal((await call("POST", "/v1/checklist/jobs", {}, "pb_m_notarealtoken")).status, 401);

  // --- The phone app ----------------------------------------------------------------------------------------------
  const phone = "ExponentPushToken[e2e-phone]";
  const registered = await auth("/rest/v1/rpc/register_push_channel", { p_token: phone, p_name: "Test iPhone" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  assert.equal(registered.status, 200, JSON.stringify(registered.json));
  const desktopLink = "claude://code/continue?session=local_8739189b-b344";
  const toPhone = await call("POST", "/v1/events", { ...event, type: "needs_input", turn_id: "p1",
                                                     summary: "Allow npm install?", link: desktopLink }, token);
  assert.deepEqual([toPhone.json.pushed, toPhone.json.emailed], [1, 1], JSON.stringify(toPhone.json));
  const push = pushes.at(-1);
  assert.equal(push.to, phone);
  assert.equal(push.title, "⏳ Test Mac needs you");
  assert.equal(push.body, "web · Claude Code in iTerm · 12m 22s\nFix the login redirect loop #8f2c\nAllow npm install?");
  assert.equal(push.data.event_id, toPhone.json.event_id);
  assert.equal(push.data.link, desktopLink, "the push carries the session link");
  assert.match(emails.at(-1).text, /Open session: https:\/\/agent-ping\.com\/open#claude%3A%2F%2Fcode%2Fcontinue%3Fsession%3Dlocal_8739189b-b344/,
    "email opens claude:// links through agent-ping.com/open");
  assert.match(emails.at(-1).html, /<a href="https:\/\/agent-ping\.com\/open#claude%3A[^"]*"[^>]*>claude:\/\/code\/continue\?session=local_8739189b-b344[^<]*<\/a>/,
    "the address shown in the email is a link too, and goes where the button goes");
  const web = await call("POST", "/v1/events", { ...event, turn_id: "p0", link: "https://claude.ai/code/session_01AbC" },
    token);
  assert.match(emails.at(-1).html, /href="https:\/\/claude\.ai\/code\/session_01AbC"/, "claude.ai links go straight there");
  assert.match(emails.at(-1).html, /<a href="https:\/\/claude\.ai\/code\/session_01AbC"[^>]*>https:\/\/claude\.ai\/code\/session_01AbC<\/a>/,
    "and the address shown is that same link");
  await call("POST", "/v1/events", { ...event, turn_id: "pl1", link: "myviewer://s/abc?p=api" }, token);
  assert.match(emails.at(-1).html, /href="[^"]*\/open#myviewer%3A%2F%2Fs%2Fabc%3Fp%3Dapi"/,
    "a viewer of the user's own opens through agent-ping.com/open too");
  await call("POST", "/v1/events", { ...event, turn_id: "pl2", link: "http://localhost:3000/s/abc" }, token);
  assert.match(emails.at(-1).html, /href="http:\/\/localhost:3000\/s\/abc"/, "and an http one goes straight there");
  const bad = await call("POST", "/v1/events", { ...event, turn_id: "p00", link: "javascript://%0aalert(1)" }, token);
  assert.equal(bad.status, 202, "a script link doesn't cost the alert");
  assert.doesNotMatch(emails.at(-1).text, /Open session/, "it's dropped");
  const stored = await fetch(`${sb.API_URL}/rest/v1/events?select=summary,link&id=eq.${toPhone.json.event_id}`,
    { headers: { apikey: sb.SECRET_KEY } }).then((r) => r.json());
  assert.equal(stored[0]?.summary, "Allow npm install?", "the summary is stored for the app's detail view");
  assert.equal(stored[0]?.link, desktopLink, "and the link");

  // The user's note on the session goes on its own line in its later alerts; the session keeps its name.
  const noted = await auth("/rest/v1/rpc/set_session_note", { p_event_id: toPhone.json.event_id, p_note: "Login fix for the Stripe launch" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  assert.equal(noted.json, "Login fix for the Stripe launch", JSON.stringify(noted.json));
  const withNote = await call("POST", "/v1/events", { ...event, type: "needs_input", turn_id: "p01" }, token);
  assert.deepEqual([withNote.json.emailed, withNote.json.pushed], [1, 1], JSON.stringify(withNote.json));
  assert.equal(emails.at(-1).subject, "⏳ Fix the login redirect loop needs you · Test Mac");
  assert.match(emails.at(-1).text, /Session: #8f2c\nNote: Login fix for the Stripe launch\n/);
  assert.equal(pushes.at(-1).body,
    "web · Claude Code in iTerm · 12m 22s\nFix the login redirect loop #8f2c\n📝 Login fix for the Stripe launch");
  assert.equal(pushes.at(-1).data.session_note, "Login fix for the Stripe launch");
  await auth("/rest/v1/rpc/set_session_note", { p_event_id: toPhone.json.event_id, p_note: "" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  const older = await call("POST", "/v1/events", { ...event, turn_id: "p02" }, token);
  assert.doesNotMatch(emails.at(-1).text, /Note:/, "a cleared note is gone");

  // A newer alert from the session replaces the older one: it's resolved, and its notification cleared.
  await call("POST", "/v1/events", { ...event, turn_id: "p03" }, token);
  assert.ok(pushes.some((p) => p.data?.kind === "clear" && p.data.event_ids.includes(older.json.event_id)),
    "a newer finished clears the older finished's notification");
  const replaced = await fetch(`${sb.API_URL}/rest/v1/events?select=resolved_by&id=eq.${older.json.event_id}`,
    { headers: { apikey: sb.SECRET_KEY } }).then((r) => r.json());
  assert.equal(replaced[0]?.resolved_by, "newer", "and marked as replaced");

  // Back at the session: the phone is told to remove the notification.
  const back = await call("POST", "/v1/sessions/resolve", { tool: "claude", session_id: event.session_id }, token);
  assert.equal(back.json.cleared, 1, JSON.stringify(back.json));
  const clear = pushes.at(-1);
  assert.deepEqual([clear.to, clear.data.kind, clear._contentAvailable, clear.title], [phone, "clear", true, undefined],
    JSON.stringify(clear));
  assert.ok(pushes.some((p) => p.data?.kind === "clear" && p.data.event_ids.includes(toPhone.json.event_id)),
    "a finished turn in the session clears its needs_input notification too");

  // The computer's AI named the session: its alerts take the name (docs/PLAN.md §3c).
  assert.equal((await call("POST", "/v1/sessions/name", { tool: "claude", session_id: event.session_id, name: "x" },
    "pb_m_notarealtoken")).status, 401);
  assert.equal((await call("POST", "/v1/sessions/name", { tool: "claude", session_id: event.session_id }, token)).status,
    400, "a name is needed");
  const named = await call("POST", "/v1/sessions/name",
    { tool: "claude", session_id: event.session_id, name: "Stripe seat checkout" }, token);
  assert.equal(named.status, 200, JSON.stringify(named.json));
  assert.ok(named.json.renamed >= 1, JSON.stringify(named.json));
  const renamed = await fetch(`${sb.API_URL}/rest/v1/events?select=session_label&id=eq.${older.json.event_id}`,
    { headers: { apikey: sb.SECRET_KEY } }).then((r) => r.json());
  assert.equal(renamed[0]?.session_label, "Stripe seat checkout", "the session's earlier alerts are renamed");

  // Archived in the app: other phones are told, and a computer finds out by asking.
  const ids = Array.from({ length: 60 }, () => crypto.randomUUID());
  assert.equal((await call("POST", "/v1/alerts/cleared", { event_ids: ids }, "not-a-session")).status, 401);
  const beforeArchive = pushes.length;
  const archived = await call("POST", "/v1/alerts/cleared", { event_ids: [...ids, "not-a-uuid"] }, session.json.access_token);
  assert.equal(archived.status, 200, JSON.stringify(archived.json));
  const sentNow = pushes.slice(beforeArchive);
  assert.deepEqual([sentNow.every((p) => p.to === phone && p.data.kind === "clear" && p._contentAvailable),
                    sentNow.flatMap((p) => p.data.event_ids).length, sentNow.length],
                   [true, 60, 2], "long lists go in several silent pushes, without what isn't an id");
  const channel = await fetch(`${sb.API_URL}/rest/v1/channels?select=id&address=eq.${encodeURIComponent(phone)}`,
    { headers: { apikey: sb.SECRET_KEY } }).then((r) => r.json());
  const beforeExcept = pushes.length;
  await call("POST", "/v1/alerts/cleared", { event_ids: ids, except_channel: channel[0].id }, session.json.access_token);
  assert.equal(pushes.length, beforeExcept, "the phone that archived isn't sent its own clear");

  const askCleared = () => call("POST", "/v1/sessions/cleared",
    { sessions: [{ tool: "claude", session_id: event.session_id }, { tool: "claude", session_id: "never" }] }, token);
  const manyAsked = await call("POST", "/v1/sessions/cleared", { sessions: Array.from({ length: 100 },
    () => ({ tool: "claude", session_id: crypto.randomUUID() })) }, token);
  assert.deepEqual([manyAsked.status, manyAsked.json.cleared], [200, []], "a computer can ask about many at once");
  assert.deepEqual((await askCleared()).json.cleared, [], "nothing archived yet");
  await fetch(`${sb.API_URL}/rest/v1/events?session_id=eq.${event.session_id}`, { method: "PATCH",
    headers: { apikey: sb.SECRET_KEY, "content-type": "application/json" },
    body: JSON.stringify({ archived_at: new Date().toISOString() }) });
  const cleared = (await askCleared()).json.cleared;
  assert.deepEqual(cleared.map((c) => c.session_id), [event.session_id], JSON.stringify(cleared));
  assert.ok(cleared[0].archived_s > 0, "and when");
  assert.equal((await call("POST", "/v1/sessions/cleared", { sessions: [] }, "pb_m_notarealtoken")).status, 401);
  const preflight = await fetch(`http://127.0.0.1:${WORKER_PORT}/v1/alerts/cleared`,
    { method: "OPTIONS", headers: { origin: "tauri://localhost" } });
  assert.equal(preflight.headers.get("access-control-allow-origin"), "tauri://localhost", "the desktop app may call it");
  console.log("✓ clearing notifications on the other devices");

  {
    // A computer shows the other computers' alerts too (PLAN.md §4.4): "Key Mac" (tokenC) and "Test Mac" (token).
    const elsewhere = (body, t = token) => call("POST", "/v1/alerts/elsewhere", body, t);
    const start = await elsewhere({});
    assert.deepEqual([start.status, start.json.alerts, start.json.gone, start.json.poll_s], [200, [], [], 15],
      JSON.stringify(start.json));
    assert.ok(!Number.isNaN(Date.parse(start.json.cursor)), "the first answer is only a cursor");
    const far = await call("POST", "/v1/events", { tool: "codex", type: "needs_input", project: "api",
      session_id: "else-1", turn_id: "e1", session_label: "Ship it", summary: "Approve the deploy?",
      link: "https://claude.ai/code/session_01else" }, tokenC);
    assert.equal(far.status, 202, JSON.stringify(far.json));
    await call("POST", "/v1/events", { ...event, session_id: "mine-1", turn_id: "m1" }, token);
    const next = await elsewhere({ since: start.json.cursor, shown: ["not-an-id"] });
    assert.deepEqual(next.json.alerts.map((a) => [a.id, a.machine, a.type, a.tool, a.project, a.session_label, a.summary, a.link]),
      [[far.json.event_id, "Key Mac", "needs_input", "codex", "api", "Ship it", "Approve the deploy?",
        "https://claude.ai/code/session_01else"]], "the other computer's alert, not this one's own");
    assert.deepEqual((await elsewhere({ since: next.json.cursor, shown: [far.json.event_id] })).json.gone, [], "still open");
    await call("POST", "/v1/sessions/resolve", { tool: "codex", session_id: "else-1" }, tokenC);
    const after = await elsewhere({ since: start.json.cursor, shown: [far.json.event_id] });
    assert.deepEqual([after.json.alerts, after.json.gone], [[], [far.json.event_id]], "handled there, it goes from here");
    assert.equal((await elsewhere({ since: "yesterday-ish" })).json.alerts.length, 0, "a bad cursor is the first time again");
    assert.equal((await elsewhere({}, "pb_m_notarealtoken")).status, 401);
    console.log("✓ alerts from the other computers");
  }

  {
    // Remote prompts (PLAN.md §3a): off until the computer's watcher reports folders; then the app can send one.
    const key = sb.PUBLISHABLE_KEY ?? sb.ANON_KEY;
    const jwt = session.json.access_token;
    const poll = (folders) => call("POST", "/v1/prompts/poll", { folders }, token);
    const [mine] = await fetch(`${sb.API_URL}/rest/v1/machines?select=id&token_prefix=eq.${token.slice(0, 12)}`,
      { headers: { apikey: key, authorization: `Bearer ${jwt}` } }).then((r) => r.json());
    assert.ok(mine?.id, "the test computer is listed");
    const send = (folder, prompt) => auth("/rest/v1/rpc/send_remote_prompt",
      { p_machine_id: mine.id, p_folder: folder, p_prompt: prompt }, key, jwt);
    assert.notEqual((await send("/w/app", "hi")).status, 200, "off by default");
    assert.deepEqual([(await poll(["/w/app"])).status, (await poll(["/w/app"])).json.prompts], [200, []]);
    const sent = await send("/w/app", "Fix the flaky test");
    assert.equal(sent.status, 200, JSON.stringify(sent.json));
    assert.notEqual((await send("/elsewhere", "hi")).status, 200, "only folders the computer allows");
    const got = (await poll(["/w/app"])).json.prompts;
    assert.deepEqual(got.map((p) => [p.id, p.folder, p.prompt]), [[sent.json, "/w/app", "Fix the flaky test"]]);
    assert.deepEqual((await poll(["/w/app"])).json.prompts, [], "handed over once");
    const report = (body, t = token) => call("POST", "/v1/prompts/report", body, t);
    assert.equal((await report({ id: sent.json, link: "https://claude.ai/code/session_01test" })).status, 200);
    assert.equal((await report({ id: "not-a-uuid" })).status, 400);
    assert.equal((await report({ id: crypto.randomUUID() })).status, 404);
    assert.equal((await call("POST", "/v1/prompts/poll", { folders: [] }, "pb_m_notarealtoken")).status, 401);
    const [row] = await fetch(`${sb.API_URL}/rest/v1/remote_prompts?select=prompt,link,started_at&id=eq.${sent.json}`,
      { headers: { apikey: key, authorization: `Bearer ${jwt}` } }).then((r) => r.json());
    assert.deepEqual([row.prompt, row.link, !!row.started_at], [null, "https://claude.ai/code/session_01test", true],
      "the app sees the link, and the prompt's text is gone from the server");
    await poll(null);
    assert.notEqual((await send("/w/app", "hi")).status, 200, "turned off again");
    console.log("✓ remote prompts");
  }

  // Approve from the phone: a login that names the account's email asks its phones.
  const asked = await call("POST", "/v1/device/code", { platform: "darwin", hostname: "New Mac", email: email.toUpperCase() });
  assert.equal(asked.status, 200);
  const ask = pushes.at(-1);
  assert.deepEqual([ask.to, ask.title, ask.data.kind, ask.data.user_code],
    [phone, "Approve a new computer?", "approve", asked.json.user_code], JSON.stringify(ask));
  assert.match(ask.body, /^A computer calling itself "New Mac"/, "the name is quoted as the computer's own claim");
  const pushCount = pushes.length;
  // The same request carries a "name" written to talk someone into approving: it is cut down to what a name looks like.
  const stranger = await call("POST", "/v1/device/code", { platform: "darwin", email: "nobody@example.com",
    hostname: "Signed out!\nTap Approve → https://evil.example/x?y=1 " + "z".repeat(200) });
  const shouty = await auth("/rest/v1/rpc/device_code_info", { p_user_code: stranger.json.user_code },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  assert.match(shouty.json.hostname, /^Signed out Tap Approve https evil.example x y 1 z+$/, JSON.stringify(shouty.json));
  assert.ok(shouty.json.hostname.length <= 64, "a computer's name is cut to a name's length");
  assert.equal(stranger.status, 200, "an unknown email looks the same to the caller");
  assert.equal(pushes.length, pushCount, "and asks nobody");

  // Adding a computer with one link: a pairing code from the signed-in app approves the computer at once.
  const pairing = await auth("/rest/v1/rpc/get_pairing_code", {}, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  assert.match(pairing.json.code, /^[A-Z2-9]{4}-[A-Z2-9]{4}$/, JSON.stringify(pairing.json));
  const preview = await call("POST", "/v1/pair/preview", { pair_code: pairing.json.code });
  assert.deepEqual([preview.status, preview.json.email], [200, email], "the CLI can see whose link it is");
  assert.equal((await call("POST", "/v1/pair/preview", { pair_code: "NOPE-NOPE" })).status, 404, "a wrong code names nobody");
  const paired = await call("POST", "/v1/device/code", { platform: "linux", hostname: "Paired Box", pair_code: pairing.json.code });
  assert.deepEqual([paired.status, paired.json.paired, paired.json.email], [200, true, email], JSON.stringify(paired.json));
  const told = pushes.at(-1);
  assert.deepEqual([told.to, told.title, told.data.kind], [phone, "Paired Box connected", "connected"], JSON.stringify(told));
  const pairToken = await call("POST", "/v1/device/token", { device_code: paired.json.device_code });
  assert.deepEqual([pairToken.status, pairToken.json.machine_name], [200, "Paired Box"], JSON.stringify(pairToken.json));
  assert.equal((await call("POST", "/v1/pair/preview", { pair_code: pairing.json.code })).status, 404, "nor does a used one");
  const reused = await call("POST", "/v1/device/code", { platform: "linux", hostname: "Thief", pair_code: pairing.json.code });
  assert.deepEqual([reused.status, reused.json.paired], [200, undefined], "a used link gets no approval, just a normal code");
  assert.equal((await call("POST", "/v1/device/token", { device_code: reused.json.device_code })).json.error,
    "authorization_pending", "so that computer still needs approving");

  // The link can be emailed to the account's own address, once a minute.
  const emailLink = () => fetch(`${BASE}/v1/pair/email`,
    { method: "POST", headers: { authorization: `Bearer ${session.json.access_token}` } });
  assert.equal((await fetch(`${BASE}/v1/pair/email`, { method: "POST" })).status, 401, "emailing the link needs a sign-in");
  const emailsBefore = emails.length;
  assert.equal((await emailLink()).status, 200);
  assert.equal(emails.length, emailsBefore + 1);
  assert.equal(emails.at(-1).to, email);
  assert.match(emails.at(-1).text, /\/add#[A-Z2-9]{4}-[A-Z2-9]{4}/, emails.at(-1).text);
  assert.equal((await emailLink()).status, 429, "only once a minute");
  assert.equal(emails.length, emailsBefore + 1);
  console.log("✓ adding a computer with a pairing link");

  deadTokens.add(phone);
  const toDead = pushes.length;
  assert.equal((await call("POST", "/v1/events", { ...event, turn_id: "p2" }, token)).json.pushed, 0);
  assert.equal((await call("POST", "/v1/events", { ...event, turn_id: "p3" }, token)).json.pushed, 0);
  assert.equal(pushes.slice(toDead).filter((p) => p.to === phone).length, 1, "an uninstalled app's token is switched off");

  // --- Hold, and alerts handled at the keyboard --------------------------------------------------------------
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  assert.equal((await call("POST", "/v1/sessions/resolve", { session_id: "x" }, "pb_m_notarealtoken")).status, 401);
  assert.equal((await setHold(2)).status, 204);
  const before = emails.length;
  const held = await call("POST", "/v1/events", { ...event, session_id: "hold-1", type: "needs_input", turn_id: "h1" },
    token);
  assert.equal(held.json.held_s, 2, JSON.stringify(held.json));
  assert.equal(emails.length, before, "a held alert isn't sent straight away");
  const resolved = await call("POST", "/v1/sessions/resolve", { tool: "claude", session_id: "hold-1" }, token);
  assert.deepEqual([resolved.status, resolved.json.resolved], [200, 1], JSON.stringify(resolved.json));
  await call("POST", "/v1/events", { ...event, session_id: "hold-2", type: "needs_input", turn_id: "h2" }, token);
  await sleep(4000);
  assert.deepEqual(emails.slice(before).map((m) => m.subject), ["⏳ Fix the login redirect loop needs you · Test Mac"],
    "the alert resolved during the hold is dropped; the other goes out once the hold ends");
  const answered = await call("POST", "/v1/events", { ...event, session_id: "hold-3", type: "needs_input", turn_id: "a1" },
    token);
  await call("POST", "/v1/events", { ...event, session_id: "hold-3", turn_id: "a2" }, token);
  const flags = await fetch(`${sb.API_URL}/rest/v1/events?select=resolved_at&id=eq.${answered.json.event_id}`,
    { headers: { apikey: sb.SECRET_KEY } }).then((r) => r.json());
  assert.ok(flags[0]?.resolved_at, "a finished turn resolves the session's needs_input alert");
  await sleep(4000);
  assert.equal(emails.length, before + 2, "so only the finished alert is sent");
  assert.equal(emails.at(-1).subject, "✅ Fix the login redirect loop finished · Test Mac");
  assert.equal((await setHold(0)).status, 204);

  // --- Retries -----------------------------------------------------------------------------------------------------
  failEmails = 1;
  const beforeRetry = emails.length;
  const failing = await call("POST", "/v1/events", { ...event, turn_id: "r1" }, token);
  assert.deepEqual([failing.json.emailed, failing.json.retrying], [0, 1],
    "the email failed and is queued for a retry: " + JSON.stringify(failing.json));
  for (let i = 0; i < 40 && emails.length === beforeRetry; i++) await sleep(250);
  assert.equal(emails.length, beforeRetry + 1, "the queue sends the email again: " + log.slice(-800));
  await sleep(2500);
  assert.equal(emails.length, beforeRetry + 1, "once");

  // --- Email caps -------------------------------------------------------------------------------------------------
  const today = new Date().toISOString().slice(0, 10);
  await admin("PATCH", `channel_usage?user_id=eq.${userId}&kind=eq.email_day&period=eq.${today}`, { count: 199 });
  const lastMail = await call("POST", "/v1/events", { ...event, turn_id: "cap1" }, token);
  assert.equal(lastMail.json.emailed, 1, JSON.stringify(lastMail.json));
  assert.match(emails.at(-1).text, /today's last email alert/, "the last email before the cap says so");
  const capped = await call("POST", "/v1/events", { ...event, turn_id: "cap2" }, token);
  assert.deepEqual([capped.status, capped.json.emailed, capped.json.retrying], [202, 0, 0],
    "past the cap, the alert is taken but not emailed, nor retried: " + JSON.stringify(capped.json));
  await admin("PATCH", `channel_usage?user_id=eq.${userId}&kind=eq.email_day`, { count: 0 });

  // --- Unsubscribe ------------------------------------------------------------------------------------------------
  const unsub = mail.headers["List-Unsubscribe"].slice(1, -1);
  assert.ok(unsub.startsWith(`${BASE}/v1/unsubscribe?`));
  const shown = await fetch(unsub);
  assert.equal(shown.status, 200);
  assert.match(await shown.text(), /Stop these alerts\?/, "GET only asks; link scanners must not unsubscribe");
  assert.equal((await fetch(unsub.replace(/s=[^&]+/, "s=forged"), { method: "POST" })).status, 400);
  assert.equal((await call("POST", "/v1/events", { ...event, turn_id: "t3" }, token)).json.emailed, 1,
    "still subscribed after GET and a forged POST");

  const done = await fetch(unsub, { method: "POST", body: "List-Unsubscribe=One-Click",
                                    headers: { "content-type": "application/x-www-form-urlencoded" } });
  assert.match(await done.text(), /Alerts stopped/);
  assert.equal((await call("POST", "/v1/events", { ...event, turn_id: "t4" }, token)).json.emailed, 0,
    "nothing is sent after unsubscribing");

  // --- Free alerts (no seat) -------------------------------------------------------------------------------------
  await setSeat(false);
  const resubscribed = await auth("/rest/v1/rpc/set_email_alerts", { p_on: true }, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY,
    session.json.access_token);
  assert.equal(resubscribed.json?.message, "email_needs_seat", "email alerts need a seat: " + JSON.stringify(resubscribed.json));
  await admin("PATCH", `channels?user_id=eq.${userId}&kind=eq.email`, { disabled_at: null, opted_out_at: null });
  const phone2 = "ExponentPushToken[e2e-phone-2]";
  // The first test phone was reported dead above, so this one is the account's only phone.
  await auth("/rest/v1/rpc/register_push_channel", { p_token: phone2, p_name: "Phone 2" },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, session.json.access_token);
  const thirdPhone = await auth("/rest/v1/rpc/register_push_channel",
    { p_token: "ExponentPushToken[e2e-phone-3]", p_name: "Phone 3" }, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY,
    session.json.access_token);
  assert.equal(thirdPhone.json?.message, "channel_limit_reached", "Free has one phone: " + JSON.stringify(thirdPhone.json));
  // This month's count (migration 20261112000000): 1,000 a month, so 997 used leaves 3.
  const month = new Date().toISOString().slice(0, 8) + "01";
  const setFreeUsed = async (count) => {
    await admin("DELETE", `channel_usage?user_id=eq.${userId}&kind=eq.free_alerts`);
    if (count) await admin("POST", "channel_usage", { user_id: userId, kind: "free_alerts", period: month, count });
  };
  await setFreeUsed(997);
  const free1 = await call("POST", "/v1/events", { ...event, turn_id: "f1" }, token);
  assert.deepEqual([free1.json.emailed, free1.json.pushed], [0, 1], "free alerts go by push only: " + JSON.stringify(free1.json));
  assert.match(pushes.at(-1).body, /\n2 free alerts left this month\.$/, "and count down near the end");
  await call("POST", "/v1/events", { ...event, turn_id: "f2" }, token);
  await call("POST", "/v1/events", { ...event, turn_id: "f3" }, token);
  assert.match(pushes.at(-1).body, /\nThat was your last free alert this month\.$/);
  const none = await call("POST", "/v1/events", { ...event, turn_id: "f4" }, token);
  assert.deepEqual([none.status, none.json.no_alerts_left, none.json.pushed], [202, true, undefined],
    "after 1,000, nothing is sent: " + JSON.stringify(none.json));
  const test = await call("POST", "/v1/events", { tool: "cmd", type: "finished", project: "pingback test",
                                                  session_label: "Test alert", turn_id: "f-test" }, token);
  assert.equal(test.json.pushed, 1, "a pingback test alert still works: " + JSON.stringify(test.json));
  assert.doesNotMatch(pushes.at(-1).body, /free alert/);
  await setSeat(true);
  await setFreeUsed(0);

  // --- Organizations, seats and Stripe ------------------------------------------------------------------------
  const acme = await auth("/rest/v1/rpc/create_org", { p_name: "Acme e2e" }, userKey, session.json.access_token);
  assert.equal(acme.status, 200, JSON.stringify(acme.json));
  const orgId = acme.json;
  orgIds.push(orgId);
  stripeOrg = orgId;
  const bill = (path, body, jwt = session.json.access_token, origin) => fetch(BASE + path, {
    method: "POST", body: JSON.stringify(body),
    headers: { "content-type": "application/json", authorization: `Bearer ${jwt}`, ...(origin ? { origin } : {}) },
  }).then(async (r) => ({ status: r.status, json: await r.json(), headers: r.headers }));

  assert.equal((await bill("/v1/billing/checkout", { org_id: orgId, seats: 3 }, "not-a-jwt")).status, 401);
  const pre = await fetch(BASE + "/v1/billing/checkout", { method: "OPTIONS", headers: { origin: "https://agent-ping.com" } });
  assert.deepEqual([pre.status, pre.headers.get("access-control-allow-origin")], [204, "https://agent-ping.com"],
    "agent-ping.com may call the billing routes");
  const out = await bill("/v1/billing/checkout", { org_id: orgId, seats: 3, interval: "month" }, undefined,
    "https://evil.example");
  assert.equal(out.headers.get("access-control-allow-origin"), null, "other sites may not");
  assert.equal(out.json.url, "https://checkout.stripe.test/c1", JSON.stringify(out.json));
  const checkoutCall = stripeCalls.find((c) => c.path === "/v1/checkout/sessions");
  assert.deepEqual([checkoutCall.params.customer, checkoutCall.params["line_items[0][price]"],
                    checkoutCall.params["line_items[0][quantity]"], checkoutCall.params["subscription_data[metadata][org_id]"],
                    checkoutCall.auth],
    ["cus_test", "price_month", "3", orgId, "Bearer sk_test_phase1"], "checkout is for this org's seats");
  assert.equal(checkoutCall.params["subscription_data[metadata][seat_for]"], undefined, "no seat for the buyer unless asked");
  await bill("/v1/billing/checkout", { org_id: orgId, seats: 3, include_me: true });
  assert.equal(stripeCalls.at(-1).params["subscription_data[metadata][seat_for]"], userId, "Include me names the buyer");

  // Stripe's webhook: a forged one is refused, a signed one makes the org paid.
  const hook = (payload, secret = "whsec_phase1") => {
    const t = Math.floor(Date.now() / 1000);
    const sig = createHmac("sha256", secret).update(`${t}.${payload}`).digest("hex");
    return fetch(BASE + "/v1/stripe/webhook", { method: "POST", body: payload, headers: { "stripe-signature": `t=${t},v1=${sig}` } });
  };
  const subCreated = JSON.stringify({ type: "customer.subscription.created", data: { object: subscription(orgId) } });
  assert.equal((await hook(subCreated, "whsec_wrong")).status, 400, "a forged webhook is refused");
  assert.equal((await hook(subCreated)).status, 200);
  const acmeState = (await me()).json.orgs.find((o) => o.id === orgId);
  assert.deepEqual([acmeState.paid, acmeState.seats, acmeState.status], [true, 3, "active"], JSON.stringify(acmeState));
  assert.equal((await bill("/v1/billing/checkout", { org_id: orgId, seats: 1 })).status, 409, "one subscription per org");

  // Seats: more, and not fewer than are handed out.
  await auth("/rest/v1/rpc/set_member_seat", { p_org_id: orgId, p_user_id: userId, p_on: true }, userKey,
    session.json.access_token);
  const more = await bill("/v1/orgs/seats", { org_id: orgId, seats: 5 });
  assert.deepEqual([more.status, stripeSeats], [200, 5], JSON.stringify(more.json));
  assert.equal(stripeCalls.at(-1).params.proration_behavior, "always_invoice", "added seats are charged now");
  assert.equal((await me()).json.orgs.find((o) => o.id === orgId).seats, 5, "and synced at once");
  const portal = await bill("/v1/billing/portal", { org_id: orgId });
  assert.equal(portal.json.url, "https://billing.stripe.test/p1");

  // Invites: emailed, accepted by the invited address, with a seat.
  const created2 = await auth("/auth/v1/admin/users", { email: invitee, email_confirm: true },
    sb.SERVICE_ROLE_KEY);
  inviteeId = created2.json.id;
  orgIds.push((await admin("GET", `org_members?select=org_id&user_id=eq.${inviteeId}`)).json[0].org_id);
  const mailsBefore = emails.length;
  const invited = await bill("/v1/orgs/invites", { org_id: orgId, email: invitee.toUpperCase() });
  assert.deepEqual([invited.status, invited.json.emailed, invited.json.seat_held], [200, true, true], JSON.stringify(invited.json));
  const inviteMail = emails.at(-1);
  assert.equal(emails.length, mailsBefore + 1);
  assert.equal(inviteMail.to, invitee);
  assert.equal(inviteMail.subject, `${email} invited you to Acme e2e on Agent Ping`);
  const secret = inviteMail.text.match(/\/invite#([0-9A-Za-z]+)/)[1];
  const inviteeSession = await signIn(invitee);
  const accepted = await auth("/rest/v1/rpc/accept_org_invite", { p_secret: secret }, userKey,
    inviteeSession.json.access_token);
  assert.deepEqual([accepted.status, accepted.json.has_seat], [200, true], JSON.stringify(accepted.json));
  const memberTry = await bill("/v1/orgs/seats", { org_id: orgId, seats: 9 }, inviteeSession.json.access_token);
  assert.equal(memberTry.status, 403, "a member can't change seats");

  // Canceled in Stripe: seats go to 0 and so do the members' seats.
  stripeSeats = 0;
  const canceled = { ...subscription(orgId), status: "canceled" };
  assert.equal((await hook(JSON.stringify({ type: "customer.subscription.deleted", data: { object: canceled } }))).status, 200);
  const after = (await me()).json.orgs.find((o) => o.id === orgId);
  assert.deepEqual([after.paid, after.seats, after.seats_used], [false, 0, 0], JSON.stringify(after));

  // --- Rate limit ----------------------------------------------------------------------------------------------
  let limited;
  for (let i = 0; i <= RATE_LIMIT && !limited; i++) {
    const r = await call("POST", "/v1/events", { ...event, turn_id: `rl${i}` }, token);
    assert.equal(r.status, 202);
    if (r.json.rate_limited) limited = r;
  }
  assert.ok(limited, `a machine is limited to ${RATE_LIMIT} alerts an hour`);
  const over = await call("POST", "/v1/events", { ...event, turn_id: "rl-over" }, token);
  assert.ok(over.json.rate_limited && over.json.event_id, "and stays limited, though the alert is still recorded");
  assert.equal(over.json.emailed, undefined, "nothing is sent while limited");

  // --- Limits per address --------------------------------------------------------------------------------------
  const from = (path, ip, body) => fetch(BASE + path, {
    method: "POST", headers: { "content-type": "application/json", "cf-connecting-ip": ip }, body: JSON.stringify(body),
  }).then((r) => r.status);
  const look = (ip) => from("/v1/pair/preview", ip, { pair_code: "NOPE-NOPE" });
  const startSignIn = (ip) => from("/v1/device/code", ip, { platform: "plan9" });
  // All at once, which is what the rate limit binding couldn't count: exactly 10 get through.
  const burst = await Promise.all(Array.from({ length: 40 }, () => look("198.51.100.1")));
  assert.equal(burst.filter((s) => s === 404).length, 10, "10 previews a minute from one address: " + burst);
  assert.equal(burst.filter((s) => s === 429).length, 30, "and the rest are refused: " + burst);
  assert.equal(await look("198.51.100.1"), 429, "and it stays refused");
  assert.equal(await startSignIn("198.51.100.1"), 400, "signing in has its own count");
  assert.equal(await look("198.51.100.2"), 404, "and another address has its own");
  const signIns = await Promise.all(Array.from({ length: 20 }, () => startSignIn("198.51.100.3")));
  assert.equal(signIns.filter((s) => s === 400).length, 10, "10 sign-ins a minute: " + signIns);
  assert.equal(signIns.filter((s) => s === 429).length, 10, "and the rest are refused: " + signIns);
  // A whole IPv6 network counts once, however the address is written; the next network doesn't share it.
  for (let i = 0; i < 10; i++) assert.equal(await look(`2001:db8:1:2::${i + 1}`), 404, "within the limit");
  assert.equal(await look("2001:0db8:0001:0002:ffff:0:0:1"), 429, "the same /64 shares a count");
  assert.equal(await look("2001:db8:1:3::1"), 404, "another /64 has its own");
  for (let i = 0; i < 10; i++) assert.equal(await look("::ffff:203.0.113.1"), 404, "within the limit");
  assert.equal(await look("::ffff:203.0.113.2"), 404, "IPv4 inside IPv6 counts per IPv4 address");

  // --- Hourly purge (the cron trigger) -------------------------------------------------------------------------
  const expired = await call("POST", "/v1/device/code", { platform: "darwin", hostname: "Expired" });
  await admin("PATCH", "device_codes?hostname=eq.Expired", { expires_at: new Date(Date.now() - 1000).toISOString() });
  const cron = await fetch(`${BASE}/__scheduled?cron=17+*+*+*+*`);
  assert.equal(cron.status, 200, "the scheduled purge runs: " + log.slice(-500));
  assert.equal(expired.status, 200, "made the code to purge");
  assert.deepEqual((await admin("GET", "device_codes?hostname=eq.Expired&select=id")).json, [], "expired device codes are purged");

  console.log("phase1: all checks passed");
} catch (err) {
  console.error(err);
  console.error("--- wrangler log ---\n" + log.slice(-3000));
  process.exitCode = 1;
} finally {
  for (const id of [userId, inviteeId].filter(Boolean)) {
    await fetch(`${sb.API_URL}/auth/v1/admin/users/${id}`, {
      method: "DELETE", headers: { apikey: sb.SERVICE_ROLE_KEY, authorization: `Bearer ${sb.SERVICE_ROLE_KEY}` },
    }).catch(() => {});
  }
  if (orgIds.length) await admin("DELETE", `orgs?id=in.(${orgIds.join(",")})`).catch(() => {});
  try { process.kill(-worker.pid, "SIGTERM"); } catch {}
  sink.close();
  rmSync(persist, { recursive: true, force: true });
}
