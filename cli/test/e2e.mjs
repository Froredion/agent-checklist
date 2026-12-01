// End-to-end check of the agentping binary against `wrangler dev --local` and the local Supabase stack: login by
// device code, install into a throwaway Claude Code / Codex config, hook events, resolve, run, and the offline spool.
// Needs `npx supabase start` (see CLAUDE.md). Emails go to a local sink, the token to a file, never the keychain.
// Run from cli/: node test/e2e.mjs. Works on macOS, Linux and Windows (hooks run in Git Bash there, as Claude Code
// runs them).
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";

const WORKER_PORT = 8795;
const SINK_PORT = 8796;
const BASE = `http://127.0.0.1:${WORKER_PORT}`;
const cliDir = fileURLToPath(new URL("..", import.meta.url));
const root = fileURLToPath(new URL("../..", import.meta.url));
const win = process.platform === "win32";
// npx is a .cmd script on Windows, which only runs through a shell.
const npx = { file: win ? "npx.cmd" : "npx", shell: win };

const sb = Object.fromEntries(
  execFileSync(npx.file, ["supabase", "status", "-o", "env"], { cwd: process.env.SUPABASE_WORKDIR ?? root, shell: npx.shell })
    .toString().split(/\r?\n/).map((l) => l.match(/^([A-Z_]+)="?(.*?)"?$/)).filter(Boolean).map((m) => [m[1], m[2]]),
);
assert.ok(sb.API_URL && sb.SECRET_KEY, "local Supabase isn't running: npx supabase start");

const tmp = mkdtempSync(join(tmpdir(), "agentping-cli-e2e-"));
const bin = join(tmp, win ? "agentping.exe" : "agentping");
execFileSync("go", ["build", "-o", bin, "."], { cwd: cliDir, stdio: "inherit" });

const emails = [];
const sink = createServer((req, res) => {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    if (req.url === "/email") emails.push(JSON.parse(body));
    res.setHeader("content-type", "application/json");
    res.end(req.url === "/email" ? "ok" : JSON.stringify({ data: [] }));
  });
});
await new Promise((r) => sink.listen(SINK_PORT, "127.0.0.1", r));

const worker = spawn(npx.file, [
  "wrangler", "dev", "--local", "--port", String(WORKER_PORT), "--ip", "127.0.0.1", "--persist-to", join(tmp, "wrangler"),
  "--var", `SUPABASE_URL:${sb.API_URL}`, "--var", `SUPABASE_SECRET_KEY:${sb.SECRET_KEY}`,
  "--var", "UNSUBSCRIBE_SECRET:test-unsubscribe-secret",
  "--var", `EMAIL_SINK_URL:http://127.0.0.1:${SINK_PORT}/email`,
  "--var", `EXPO_PUSH_URL:http://127.0.0.1:${SINK_PORT}/push`,
], { cwd: join(root, "services/api"), stdio: ["ignore", "pipe", "pipe"], detached: !win, shell: npx.shell,
  windowsHide: true });
// Stops wrangler and the workerd it started: its process group on Unix, its process tree on Windows.
const stopWorker = () => {
  try {
    if (win) execFileSync("taskkill", ["/pid", String(worker.pid), "/T", "/F"], { stdio: "ignore" });
    else process.kill(-worker.pid);
  } catch {}
};
let log = "";
worker.stdout.on("data", (d) => (log += d));
worker.stderr.on("data", (d) => (log += d));

const home = join(tmp, "home");
const env = {
  ...process.env, HOME: home, AGENTPING_HOME: join(home, ".config/agentping"), AGENTPING_URL: BASE,
  AGENTPING_NO_KEYRING: "1", AGENTPING_NO_BROWSER: "1", CLAUDE_CONFIG_DIR: join(home, ".claude"),
  CODEX_HOME: join(home, ".codex"), TERM_PROGRAM: "iTerm.app", ITERM_SESSION_ID: "w0t1p0:ABC", __CFBundleIdentifier: "", CLAUDE_CODE_ENTRYPOINT: "",
  TMUX_PANE: "", KITTY_WINDOW_ID: "", WEZTERM_PANE: "",
  // Go reads the home directory from USERPROFILE on Windows, not HOME.
  ...(win && { USERPROFILE: home }),
};
delete env.AGENTPING_TOKEN;
// Async on purpose: a sync exec would block this process, and with it the email sink the Worker is waiting on.
const exec = (file, args, opts = {}) => new Promise((resolve, reject) => {
  const p = spawn(file, args, { env: { ...env, ...opts.env } });
  let out = "", err = "";
  p.stdout.on("data", (d) => (out += d));
  p.stderr.on("data", (d) => (err += d));
  p.on("error", reject);
  p.on("exit", (status) => status === 0 ? resolve(out)
    : reject(Object.assign(new Error(`${args.join(" ")} exited ${status}: ${err}`), { status })));
  p.stdin.end(opts.input ?? "");
});
const run = (args, opts) => exec(bin, args, opts);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (what, fn) => {
  for (let i = 0; i < 40; i++) { if (await fn()) return; await sleep(250); }
  throw new Error("timed out waiting for " + what + "\n" + log);
};
const rest = (path, init = {}) => fetch(`${sb.API_URL}/rest/v1${path}`, {
  ...init, headers: { apikey: sb.SECRET_KEY, "content-type": "application/json", ...init.headers },
}).then((r) => (r.status === 204 ? null : r.json()));
const auth = (path, body, key, jwt) => fetch(sb.API_URL + path, {
  method: "POST", headers: { apikey: key, authorization: `Bearer ${jwt ?? key}`, "content-type": "application/json" },
  body: JSON.stringify(body),
}).then((r) => r.json());

let orgId;
const email = `cli-e2e-${crypto.randomUUID().slice(0, 8)}@example.com`;
let userId;
try {
  for (let i = 0; ; i++) {
    try { if ((await fetch(BASE + "/health")).ok) break; } catch {}
    if (i > 120) throw new Error("wrangler dev did not start:\n" + log);
    await sleep(500);
  }
  const user = await auth("/auth/v1/admin/users", { email, email_confirm: true },
    sb.SERVICE_ROLE_KEY);
  userId = user.id;
  await rest(`/rules?user_id=eq.${userId}`, { method: "PATCH", body: JSON.stringify({ hold_s: 0 }) });
  // Accounts have no passwords (migration 20261120000000), so sign in with the emailed code the admin API hands over.
  const otp = (await auth("/auth/v1/admin/generate_link", { type: "magiclink", email }, sb.SERVICE_ROLE_KEY)).email_otp;
  const jwt = (await auth("/auth/v1/verify", { type: "magiclink", email, token: otp },
    sb.PUBLISHABLE_KEY ?? sb.ANON_KEY)).access_token;
  assert.ok(jwt, "the test user signed in");
  // Email alerts start off and need a seat (a comped one stands in for paying); this test checks the alert by email.
  orgId = (await rest(`/org_members?user_id=eq.${userId}&select=org_id`))[0].org_id;
  await rest(`/orgs?id=eq.${orgId}`, { method: "PATCH", body: JSON.stringify({ status: "comped", seats: 1 }) });
  await rest(`/org_members?org_id=eq.${orgId}`, { method: "PATCH", body: JSON.stringify({ has_seat: true }) });
  await auth("/rest/v1/rpc/set_email_alerts", { p_on: true }, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, jwt);

  // --- login: read the code the CLI prints, approve it as the user, wait for the CLI to finish ---------------
  const login = async (name) => {
    const p = spawn(bin, ["login", "--name", name], { env });
    let out = "";
    p.stdout.on("data", (d) => (out += d));
    p.stderr.on("data", (d) => (out += d));
    await until("the login code", () => /[A-Z2-9]{4}-[A-Z2-9]{4}/.test(out));
    const userCode = out.match(/[A-Z2-9]{4}-[A-Z2-9]{4}/)[0];
    await auth("/rest/v1/rpc/approve_device_code", { p_user_code: userCode, p_machine_name: name },
      sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, jwt);
    const code = await new Promise((r) => p.on("exit", r));
    assert.equal(code, 0, out);
    assert.match(out, new RegExp(`Connected as "${name}"`));
    return JSON.parse(readFileSync(join(env.AGENTPING_HOME, "config.json"), "utf8"));
  };
  const firstLogin = await login("CLI Test Old Name");
  const cfg = await login("CLI Test Mac");
  assert.equal(cfg.machine_id, firstLogin.machine_id, "signing in again from this computer reuses its machine");
  assert.equal((await rest(`/machines?user_id=eq.${userId}&select=id`)).length, 1);
  assert.match(readFileSync(join(env.AGENTPING_HOME, "token"), "utf8"), /^pb_m_/);
  console.log("✓ login, and again from the same computer");

  // --- login --pair: a code from the app connects with nothing to approve; a spent one falls back to approving ---
  const { code: pairCode } = await auth("/rest/v1/rpc/get_pairing_code", {}, sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, jwt);
  assert.match(pairCode ?? "", /^[A-Z2-9]{4}-[A-Z2-9]{4}$/);
  // Answering no (or nothing) stops there, and the code stays good.
  const pairing = (answer) => new Promise((resolve) => {
    const p = spawn(bin, ["login", "--pair", pairCode], { env });
    let out = "";
    p.stdout.on("data", (d) => (out += d));
    p.stderr.on("data", (d) => (out += d));
    p.stdin.end(answer);
    p.on("exit", (code) => resolve({ code, out }));
  });
  const before = readFileSync(join(env.AGENTPING_HOME, "token"), "utf8");
  for (const answer of ["n\n", ""]) {
    const { code, out } = await pairing(answer);
    assert.notEqual(code, 0, out);
    assert.match(out, /Is this your account\?/, out);
    assert.match(out, /not connected/, out);
  }
  assert.equal(readFileSync(join(env.AGENTPING_HOME, "token"), "utf8"), before, "saying no keeps the old sign-in");
  const { code: pairExit, out: pairedOut } = await pairing("y\n");
  assert.equal(pairExit, 0, pairedOut);
  assert.match(pairedOut, /Connected as ".*" to the account /, pairedOut);
  assert.doesNotMatch(pairedOut, /Waiting for you to approve/, pairedOut);
  assert.equal(JSON.parse(readFileSync(join(env.AGENTPING_HOME, "config.json"), "utf8")).machine_id, cfg.machine_id,
    "pairing from a computer already connected reuses its machine");
  {
    const p = spawn(bin, ["login", "--pair", pairCode], { env });
    let out = "";
    p.stdout.on("data", (d) => (out += d));
    p.stderr.on("data", (d) => (out += d));
    await until("the fallback code", () => /needs approving instead[\s\S]*[A-Z2-9]{4}-[A-Z2-9]{4}/.test(out));
    const userCode = out.split("instead")[1].match(/[A-Z2-9]{4}-[A-Z2-9]{4}/)[0];
    await auth("/rest/v1/rpc/approve_device_code", { p_user_code: userCode, p_machine_name: "CLI Test Mac" },
      sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, jwt);
    assert.equal(await new Promise((r) => p.on("exit", r)), 0, out);
  }
  console.log("✓ login --pair, and a spent link falling back to approval");

  // --- install into the throwaway configs, then the test alert ----------------------------------------------
  mkdirSync(env.CODEX_HOME, { recursive: true });
  let out = await run(["install"]);
  assert.match(out, /Claude Code hooks added/);
  assert.match(out, /Codex notify set/);
  assert.match(out, /Test alert sent/);
  await until("the test email", () => emails.length === 1);
  assert.match(emails[0].subject, /finished · CLI Test Mac/);
  const settings = JSON.parse(readFileSync(join(env.CLAUDE_CONFIG_DIR, "settings.json"), "utf8"));
  const hookCmd = (event) => settings.hooks[event][0].hooks[0].command;
  assert.equal(hookCmd("Stop"), `"${bin}" hook claude finished`);
  assert.match(await run(["status"]), /Claude:\s+hooks installed[\s\S]*Codex:\s+notify and hooks installed/);
  console.log("✓ install + test alert");

  // --- a Claude Code turn that ran 2 minutes: the Stop hook, run the way Claude Code runs it ----------------
  const transcript = join(tmp, "session.jsonl");
  const started = new Date(Date.now() - 120_000).toISOString();
  writeFileSync(transcript, JSON.stringify({ type: "user", message: { content: "Fix the login redirect loop" },
    timestamp: started }) + "\n" + JSON.stringify({ type: "ai-title", aiTitle: "Login redirect fix" }) + "\n");
  const hookInput = JSON.stringify({ session_id: "sess-e2e-1", transcript_path: transcript, cwd: "/work/webapp" });
  // Claude Code runs hook commands in Git Bash on Windows (bin\bash.exe in git's install), sh elsewhere.
  const gitBash = () => {
    if (process.env.CLAUDE_CODE_GIT_BASH_PATH) return process.env.CLAUDE_CODE_GIT_BASH_PATH;
    // git.exe is in cmd\ or mingw64\bin\ depending on PATH; bin\bash.exe is up from either.
    for (let d = dirname(execFileSync("where", ["git"]).toString().split(/\r?\n/)[0]); d !== dirname(d); d = dirname(d)) {
      if (existsSync(join(d, "bin", "bash.exe"))) return join(d, "bin", "bash.exe");
    }
    throw new Error("Git Bash not found; set CLAUDE_CODE_GIT_BASH_PATH");
  };
  const sh = win ? gitBash() : "/bin/sh";
  const shell = (cmd, input) => exec(sh, ["-c", cmd], { input });
  await shell(hookCmd("Stop"), hookInput);
  await until("the finished email", () => emails.length === 2);
  const [row] = await rest(`/events?user_id=eq.${userId}&session_id=eq.sess-e2e-1&select=*`);
  assert.equal(row.type, "finished");
  assert.equal(row.session_label, "Login redirect fix");
  assert.equal(row.project, "webapp");
  assert.equal(row.app, "iTerm");
  assert.equal(row.tab, "window 1, tab 2");
  assert.ok(row.duration_s >= 119 && row.duration_s < 140, `duration ${row.duration_s}`);
  assert.ok(existsSync(join(env.AGENTPING_HOME, "pending", "sess-e2e-1")), "marker written");
  console.log("✓ Claude Code Stop hook");

  // --- the alert also shows on the desktop: CI on Linux runs dunst and logs the session bus's Notify calls here ---
  if (process.env.AGENTPING_E2E_NOTIFY_LOG) {
    const notified = () => existsSync(process.env.AGENTPING_E2E_NOTIFY_LOG)
      ? readFileSync(process.env.AGENTPING_E2E_NOTIFY_LOG, "utf8") : "";
    await until("the desktop notification", () => notified().includes("webapp finished"));
    assert.match(notified(), /Claude Code in iTerm \(window 1, tab 2\)/);
    console.log("✓ desktop notification (notify-send)");
  }

  // --- the user's next prompt resolves it ----------------------------------------------------------------------
  await shell(hookCmd("UserPromptSubmit"), hookInput);
  await until("resolved_at", async () =>
    (await rest(`/events?id=eq.${row.id}&select=resolved_at`))[0].resolved_at !== null);
  assert.ok(!existsSync(join(env.AGENTPING_HOME, "pending", "sess-e2e-1")), "marker removed");
  console.log("✓ resolve on the next prompt");

  // --- a turn that ends at once still alerts; so does needs_input --------------------------------------------------
  writeFileSync(transcript, JSON.stringify({ type: "user", message: { content: "hi" },
    timestamp: new Date().toISOString() }) + "\n");
  await shell(hookCmd("Stop"), JSON.stringify({ session_id: "sess-e2e-2", transcript_path: transcript, cwd: "/w/x" }));
  await until("the short turn's email", () => emails.length === 3);
  assert.match(emails[2].subject, /finished/);
  assert.equal((await rest(`/events?user_id=eq.${userId}&session_id=eq.sess-e2e-2&select=id`)).length, 1);
  await shell(hookCmd("Notification"), JSON.stringify({ session_id: "sess-e2e-3", cwd: "/w/x",
    message: "Claude needs your permission to use Bash" }));
  await until("the needs_input email", () => emails.length === 4);
  assert.match(emails[3].subject, /needs you/);
  console.log("✓ short turn sent, needs_input sent");

  // --- Codex notify -----------------------------------------------------------------------------------------------
  const toml = readFileSync(join(env.CODEX_HOME, "config.toml"), "utf8");
  assert.equal(toml.split("\n")[0], `notify = [${JSON.stringify(bin)}, "hook", "codex"]`);
  await run(["hook", "codex", JSON.stringify({ type: "agent-turn-complete", "thread-id": "codex-1", "turn-id": "1",
    cwd: "/w/api", "input-messages": ["add a health route"] })]);
  await until("the Codex email", () => emails.length === 5);
  console.log("✓ Codex notify");

  // --- agentping run -----------------------------------------------------------------------------------------------
  const exit3 = win ? ["cmd", "/c", "exit 3"] : ["sh", "-c", "exit 3"];
  const exit0 = win ? ["cmd", "/c", "exit 0"] : ["sh", "-c", "exit 0"];
  await assert.rejects(run(["run", "--", ...exit3]), (e) => e.status === 3);
  await until("the failed email", () => emails.length === 6);
  assert.match(emails[5].subject, /failed/);
  console.log("✓ run");

  // --- where alerts open, in order: passed by what started the session, Remote Control, this tool, the computer --
  const nextEmail = async (what, send) => {
    const n = emails.length;
    await send();
    await until(what, () => emails.length > n);
    return emails.at(-1).html;
  };
  const stopHook = (sessionId, turn, extra = {}) => run(["hook", "claude", "finished"], { env: extra,
    input: JSON.stringify({ session_id: sessionId, turn_id: turn, cwd: "/w/link", hook_event_name: "Stop",
      stop_hook_active: false }) });
  const notify = (thread, turn, extra = {}) => run(["hook", "codex", JSON.stringify({ type: "agent-turn-complete",
    "thread-id": thread, "turn-id": turn, cwd: "/w/link", "input-messages": ["link test"] })], { env: extra });
  const noSession = { CLAUDE_CODE_BRIDGE_SESSION_ID: "", CLAUDE_CODE_REMOTE_SESSION_ID: "", AGENTPING_SESSION_LINK: "" };

  await run(["config", "set", "session-link", "https://all.example/{tool}/{session_id}"]);
  await run(["config", "set", "session-link", "--tool", "codex", "https://codex.example/{session_id}"]);
  await assert.rejects(run(["config", "set", "session-link", "--tool", "aider", "https://x.example/"]));
  assert.match(String(await run(["config"])), /session-link --tool codex +https:\/\/codex\.example/);

  assert.match(await nextEmail("the computer's link", () => run(["hook", "claude", "needs_input"], { env: noSession,
    input: JSON.stringify({ session_id: "link-1", cwd: "/w/link", message: "computer template" }) })),
    /href="https:\/\/all\.example\/claude\/link-1"/);
  assert.match(await nextEmail("Codex's own link", () => notify("link-2", "t1", noSession)),
    /href="https:\/\/codex\.example\/link-2"/);
  assert.match(await nextEmail("the Remote Control link", () => run(["hook", "claude", "needs_input"], {
    env: { ...noSession, CLAUDE_CODE_BRIDGE_SESSION_ID: "session_01RcLink" },
    input: JSON.stringify({ session_id: "link-3", cwd: "/w/link", message: "on Remote Control" }) })),
    /href="https:\/\/claude\.ai\/code\/session_01RcLink"/);
  // The desktop app's switch sets no variable: the id is only in Claude Code's session file.
  mkdirSync(join(home, ".claude/sessions"), { recursive: true });
  writeFileSync(join(home, ".claude/sessions/4242.json"), JSON.stringify({ sessionId: "link-3b", updatedAt: 1,
    entrypoint: "claude-desktop", hostSessionId: "local_0000", bridgeSessionId: "session_01FromFile" }));
  assert.match(await nextEmail("the desktop app's Remote Control link", () => run(["hook", "claude", "needs_input"], {
    env: noSession,
    input: JSON.stringify({ session_id: "link-3b", cwd: "/w/link", message: "switched on in the app" }) })),
    /href="https:\/\/claude\.ai\/code\/session_01FromFile"/);
  rmSync(join(home, ".claude/sessions/4242.json"));
  assert.match(await nextEmail("the passed link", () => run(["hook", "claude", "needs_input"], {
    env: { ...noSession, CLAUDE_CODE_BRIDGE_SESSION_ID: "session_01RcLink",
      AGENTPING_SESSION_LINK: "https://mine.example/{session_id}" },
    input: JSON.stringify({ session_id: "link-4", cwd: "/w/link", message: "passed its own" }) })),
    /href="https:\/\/mine\.example\/link-4"/);
  assert.match(await nextEmail("run --link", () => assert.rejects(run(["run", "--link", "https://fixed.example/box",
    "--", ...exit3], { env: noSession }), (e) => e.status === 3)), /href="https:\/\/fixed\.example\/box"/);
  await assert.rejects(run(["run", "--link", "javascript://x", "--", ...exit0]), (e) => e.status === 2);

  await run(["config", "set", "session-link", "https://fixed.example/all"]);
  await run(["config", "unset", "session-link", "--tool", "codex"]);
  assert.match(await nextEmail("the fixed link", () => notify("link-5", "t1", noSession)),
    /href="https:\/\/fixed\.example\/all"/);
  await run(["config", "unset", "session-link"]);
  console.log("✓ session links");

  // --- offline: queued on disk, sent by the next flush ---------------------------------------------------------
  const spooledFrom = emails.length;
  await run(["hook", "claude", "needs_input"], { env: { AGENTPING_URL: "http://127.0.0.1:9" },
    input: JSON.stringify({ session_id: "sess-e2e-4", cwd: "/w/y", message: "offline" }) });
  await until("the spool to settle", () => readdirSync(join(env.AGENTPING_HOME, "spool"))
    .filter((f) => f.endsWith(".json")).length === 1);
  await run(["flush"]);
  await until("the spooled email", () => emails.length === spooledFrom + 1);
  assert.equal(readdirSync(join(env.AGENTPING_HOME, "spool")).length, 0);
  console.log("✓ offline spool");

  // --- many hooks at once: on Windows a rename isn't an exclusive claim, and overlapping flushes lost alerts for good ---
  const burst = 30;
  await Promise.all(Array.from({ length: burst }, (_, i) => run(["hook", "claude", "needs_input"],
    { input: JSON.stringify({ session_id: `sess-burst-${i}`, cwd: "/w/burst", message: "burst" }) })));
  const burstRows = async () => rest(`/events?user_id=eq.${userId}&session_id=like.sess-burst-*&select=session_id`);
  for (let i = 0; (await burstRows()).length < burst && i < 120; i++) await sleep(500);
  assert.equal(new Set((await burstRows()).map((r) => r.session_id)).size, burst, "every alert arrives");
  await until("the spool to drain", () => readdirSync(join(env.AGENTPING_HOME, "spool")).length === 0);
  console.log("✓ 30 hooks at once");

  // --- another computer's alert shows on this one, through agentping watch, and goes when it's handled there -------
  // Only where notifications can be watched (CI on Linux): elsewhere they would land on the screen of whoever runs this.
  if (process.env.AGENTPING_E2E_NOTIFY_LOG) {
    const notified = () => readFileSync(process.env.AGENTPING_E2E_NOTIFY_LOG, "utf8");
    const call = (path, body, token) => fetch(BASE + path, { method: "POST",
      headers: { "content-type": "application/json", ...(token && { authorization: `Bearer ${token}` }) },
      body: JSON.stringify(body) }).then((r) => r.json());
    const other = await call("/v1/device/code", { platform: "linux", hostname: "other", machine_key: "e2e-other-computer" });
    await auth("/rest/v1/rpc/approve_device_code", { p_user_code: other.user_code, p_machine_name: "Other box" },
      sb.PUBLISHABLE_KEY ?? sb.ANON_KEY, jwt);
    const otherToken = "pb_m_" + "o".repeat(43);
    await call("/v1/device/token", { device_code: other.device_code, token: otherToken });

    const watchEnv = { ...env, AGENTPING_WATCH_ADDR: "127.0.0.1:47698" };
    const watcher = spawn(bin, ["watch"], { env: watchEnv, stdio: "ignore" });
    try {
      const state = () => {
        try { return JSON.parse(readFileSync(join(env.AGENTPING_HOME, "elsewhere.json"), "utf8")); } catch { return {}; }
      };
      const within = async (what, s, fn) => {
        for (let i = 0; i < s * 4; i++) { if (await fn()) return; await sleep(250); }
        throw new Error("timed out waiting for " + what + "\n" + log);
      };
      await within("the watcher's first question", 20, () => Boolean(state().cursor));
      const far = await call("/v1/events", { tool: "codex", type: "needs_input", project: "farapp",
        session_id: "sess-far", turn_id: "f1", summary: "Approve the deploy?" }, otherToken);
      assert.ok(far.event_id, JSON.stringify(far));
      await within("the other computer's alert to show here", 40, () => notified().includes("Other box needs you"));
      assert.match(notified(), /farapp · Codex/);
      assert.deepEqual(Object.keys(state().shown ?? {}), [far.event_id]);
      await call("/v1/sessions/resolve", { tool: "codex", session_id: "sess-far" }, otherToken);
      await within("it to go once handled there", 40, () => Object.keys(state().shown ?? {}).length === 0);
    } finally {
      await exec(bin, ["watch", "--stop"], { env: watchEnv }).catch(() => {});
      watcher.kill();
    }
    console.log("✓ another computer's alert shows here and goes when handled");
  }

  // --- uninstall and logout -----------------------------------------------------------------------------------
  await run(["uninstall"]);
  const after = JSON.parse(readFileSync(join(env.CLAUDE_CONFIG_DIR, "settings.json"), "utf8"));
  assert.deepEqual(after.hooks ?? {}, {});
  await run(["logout"]);
  assert.match(await run(["status"]), /not signed in/);
  console.log("✓ uninstall + logout");

  console.log("cli e2e: all checks passed");
} catch (err) {
  console.error(log.split("\n").slice(-40).join("\n"));
  throw err;
} finally {
  if (userId) {
    await fetch(`${sb.API_URL}/auth/v1/admin/users/${userId}`, {
      method: "DELETE", headers: { apikey: sb.SERVICE_ROLE_KEY, authorization: `Bearer ${sb.SERVICE_ROLE_KEY}` },
    });
  }
  if (orgId) await rest(`/orgs?id=eq.${orgId}`, { method: "DELETE" });
  stopWorker();
  sink.close();
  // Windows won't delete files a killed workerd hasn't let go of yet; keep trying for a while.
  for (let i = 0; ; i++) {
    try { rmSync(tmp, { recursive: true, force: true }); break; } catch (e) { if (i === 40) throw e; }
    await sleep(250);
  }
}
