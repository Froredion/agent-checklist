// End-to-end check of agentping with the real Gemini CLI and opencode (docs/PLAN.md §5 "Other tools"), in a throwaway
// home: `agentping install` adds its hooks and plugin, real turns in each tool send alerts, an approval sends "needs you"
// and answering it clears that, and a checklist job is sorted by the tool's own AI in its headless mode, which itself
// alerts nothing. No Google or OpenAI account: a stand-in model server answers both tools (Gemini CLI through
// GOOGLE_GEMINI_BASE_URL, opencode through an OpenAI-compatible provider), and a stand-in Agent Checklist server records what
// arrives. Cursor's agent needs a signed-in Cursor and isn't covered.
//
// Run from cli/: node test/other-tools.mjs. It uses `gemini` and `opencode` from PATH (or GEMINI_BIN / OPENCODE_BIN), and
// installs them into the temporary folder with npm when they aren't there.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import assert from "node:assert/strict";

// Runs a program on a pseudo-terminal sized 120x40 for a while, pressing Enter once the screen shows --answer's text.
const PTYRUN = `import os, pty, sys, time, select, signal, fcntl, termios, struct
secs = float(sys.argv[1]); out = open(sys.argv[2], 'wb'); argv = sys.argv[3:]
answer = None
if argv[0] == '--answer':
    answer, argv = argv[1].encode(), argv[2:]
pid, fd = pty.fork()
if pid == 0:
    os.execvp(argv[0], argv)
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack('HHHH', 40, 120, 0, 0))
end, seen = time.time() + secs, b''
while time.time() < end:
    r, _, _ = select.select([fd], [], [], 0.5)
    if r:
        try:
            b = os.read(fd, 65536)
        except OSError:
            break
        out.write(b); out.flush(); seen = (seen + b)[-20000:]
        if answer and answer in seen:
            time.sleep(1); os.write(fd, b'\\r'); answer = None
os.kill(pid, signal.SIGKILL)
`;
const cliDir = fileURLToPath(new URL("..", import.meta.url));
const win = process.platform === "win32";
const tmp = mkdtempSync(join(tmpdir(), "agentping-other-tools-"));
const home = join(tmp, "home");
const project = join(tmp, "shop");
mkdirSync(project, { recursive: true });
const bin = join(tmp, "bin", win ? "agentping.exe" : "agentping");
execFileSync("go", ["build", "-o", bin, "."], { cwd: cliDir, stdio: "inherit" });

const which = (name) => {
  const r = spawnSync(win ? "where" : "which", [name], { encoding: "utf8" });
  return r.status === 0 ? r.stdout.split(/\r?\n/)[0].trim() : "";
};
let gemini = process.env.GEMINI_BIN || which("gemini");
let opencode = process.env.OPENCODE_BIN || which("opencode");
if (!gemini || !opencode) {
  const prefix = join(tmp, "npm");
  console.log("installing Gemini CLI and opencode with npm into", prefix);
  execFileSync(win ? "npm.cmd" : "npm", ["i", "--prefix", prefix, "@google/gemini-cli", "opencode-ai"],
    { stdio: "inherit", shell: win });
  gemini ||= join(prefix, "node_modules", ".bin", "gemini");
  opencode ||= join(prefix, "node_modules", ".bin", "opencode");
}
const version = (b) => execFileSync(b, ["--version"], { encoding: "utf8" }).trim();
console.log("Gemini CLI", version(gemini), "· opencode", version(opencode));

// ---- the stand-in model server ----

// What the checklist's AI answers: a sort and a name in one object, so it does for both questions.
const SORT_ANSWER = JSON.stringify({
  item: "new", title: "Say hello in the shop", description: "Greets the person.", session_name: "Hello from the shop",
  done: false, done_reason: "", tags: [], current_from_prompt: 1, earlier: [],
});
const isAgentpingQuestion = (body) => body.includes("current_from_prompt") || body.includes("session_name");
const modelRequests = [];
const model = createServer((req, res) => {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    modelRequests.push({ url: req.url, body });
    const ours = isAgentpingQuestion(body);
    if (req.url.startsWith("/v1beta/")) {
      // Gemini: the first turn of a prompt asking for RUNTOOL calls the shell tool; after its result, text.
      if (req.url.includes("countTokens")) return res.end(JSON.stringify({ totalTokens: 10 }));
      const req1 = JSON.parse(body || "{}");
      const contents = req1.contents ?? [];
      const last = contents[contents.length - 1];
      const answered = last?.parts?.some((p) => p.functionResponse);
      const wantsTool = !ours && JSON.stringify(last ?? {}).includes("RUNTOOL") && !answered;
      const parts = wantsTool
        ? [{ functionCall: { name: "run_shell_command", args: { command: "touch made-by-the-tool.txt", description: "Make a file" } } }]
        : [{ text: ours ? SORT_ANSWER : "Done: hello from the stand-in model." }];
      const chunk = { candidates: [{ content: { role: "model", parts }, finishReason: "STOP", index: 0 }],
        usageMetadata: { promptTokenCount: 10, candidatesTokenCount: 5, totalTokenCount: 15 }, modelVersion: "stand-in" };
      if (req.url.includes("alt=sse")) {
        res.writeHead(200, { "content-type": "text/event-stream" });
        return res.end("data: " + JSON.stringify(chunk) + "\r\n\r\n");
      }
      res.setHeader("content-type", "application/json");
      return res.end(JSON.stringify(chunk));
    }
    // OpenAI-compatible, for opencode: a prompt asking for RUNTOOL calls bash first.
    if (req.url.endsWith("/models")) return res.end(JSON.stringify({ data: [{ id: "stand-in" }] }));
    const r = JSON.parse(body || "{}");
    const msgs = r.messages ?? [];
    const last = msgs[msgs.length - 1];
    const isTitle = JSON.stringify(msgs[0] ?? {}).includes("title generator");
    const wantsTool = !ours && !isTitle && last?.role === "user" && JSON.stringify(last).includes("RUNTOOL");
    const id = "c" + Date.now();
    const chunk = (delta, finish) => "data: " + JSON.stringify({ id, object: "chat.completion.chunk", created: 1,
      model: "stand-in", choices: [{ index: 0, delta, finish_reason: finish }] }) + "\n\n";
    res.writeHead(200, { "content-type": "text/event-stream" });
    if (wantsTool) {
      res.write(chunk({ role: "assistant", tool_calls: [{ index: 0, id: "call_1", type: "function",
        function: { name: "bash", arguments: JSON.stringify({ command: "echo from-the-tool", description: "Say it" }) } }] }, null));
      res.write(chunk({}, "tool_calls"));
    } else {
      const text = ours ? SORT_ANSWER : isTitle ? "Hello in the shop" : "Done: hello from the stand-in model.";
      res.write(chunk({ role: "assistant", content: text }, null));
      res.write(chunk({}, "stop"));
    }
    res.end("data: [DONE]\n\n");
  });
});

// ---- the stand-in Agent Checklist server ----

const received = [];
const jobsGiven = new Set();
const api = createServer((req, res) => {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    let json = {};
    try { json = JSON.parse(body || "{}"); } catch {}
    received.push({ path: req.url, body: json, checklist: req.headers["x-agentping-checklist"] });
    res.setHeader("content-type", "application/json");
    // The first finished turn of each tool comes back with a job to sort, as the real server does for a new session.
    if (req.url === "/v1/events" && json.type === "finished" && req.headers["x-agentping-checklist"] === "local" &&
        !jobsGiven.has(json.tool)) {
      jobsGiven.add(json.tool);
      return res.end(JSON.stringify({ ok: true, checklist: { tool: json.tool, session_id: json.session_id,
        project: json.project, label: json.session_label ?? "", items: [] } }));
    }
    res.end(JSON.stringify({ ok: true }));
  });
});

const listen = (s) => new Promise((r) => s.listen(0, "127.0.0.1", () => r(s.address().port)));
const modelPort = await listen(model);
const apiPort = await listen(api);

// ---- the throwaway home ----

const agentpingHome = join(home, ".agentping-test");
mkdirSync(agentpingHome, { recursive: true });
writeFileSync(join(agentpingHome, "config.json"), JSON.stringify({ url: `http://127.0.0.1:${apiPort}` }));
mkdirSync(join(home, ".gemini"), { recursive: true });
writeFileSync(join(home, ".gemini", "settings.json"), JSON.stringify({
  security: { auth: { selectedType: "gemini-api-key" }, folderTrust: { enabled: false } },
}, null, 2));
mkdirSync(join(home, ".config", "opencode"), { recursive: true });
writeFileSync(join(home, ".config", "opencode", "opencode.json"), JSON.stringify({
  model: "standin/stand-in", small_model: "standin/stand-in", autoupdate: false, share: "disabled",
  permission: { bash: "ask" },
  provider: { standin: { npm: "@ai-sdk/openai-compatible", name: "Stand-in",
    options: { baseURL: `http://127.0.0.1:${modelPort}/v1`, apiKey: "x" }, models: { "stand-in": { name: "Stand-in" } } } },
}, null, 2));

const env = {
  ...process.env,
  HOME: home, USERPROFILE: home, GEMINI_CLI_HOME: home,
  XDG_CONFIG_HOME: join(home, ".config"), XDG_DATA_HOME: join(home, ".local", "share"),
  XDG_STATE_HOME: join(home, ".local", "state"), XDG_CACHE_HOME: join(home, ".cache"),
  AGENTPING_HOME: agentpingHome, PINGBACK_HOME: agentpingHome, AGENTPING_TOKEN: "test-token", AGENTPING_NO_KEYRING: "1",
  PATH: [dirname(bin), dirname(gemini), dirname(opencode), process.env.PATH].join(delimiter),
  GEMINI_API_KEY: "stand-in", GOOGLE_GEMINI_BASE_URL: `http://127.0.0.1:${modelPort}`,
};
// Not the session this test may itself run inside.
for (const k of Object.keys(env)) if (/^(CLAUDE|CODEX|GEMINI_CLI$|OPENCODE)/.test(k)) delete env[k];

// Not spawnSync: the stand-in servers live in this process, and would stop answering while it waits.
const run = (file, args) => new Promise((resolve) => {
  // opencode takes its folder from PWD, as a shell would have set it.
  const child = spawn(file, args, { env: { ...env, PWD: project }, cwd: project, stdio: ["ignore", "pipe", "pipe"] });
  let stdout = "", stderr = "";
  child.stdout.on("data", (c) => (stdout += c));
  child.stderr.on("data", (c) => (stderr += c));
  const timer = setTimeout(() => child.kill("SIGKILL"), 180000);
  child.on("close", (status) => {
    clearTimeout(timer);
    resolve({ status, stdout, stderr });
  });
});
const until = async (what, ok, ms = 60000) => {
  for (const start = Date.now(); Date.now() - start < ms; await new Promise((r) => setTimeout(r, 250))) if (ok()) return;
  throw new Error(`timed out waiting for ${what}\nreceived: ${JSON.stringify(received, null, 1)}`);
};
const events = (tool, type) => received.filter((r) => r.path === "/v1/events" && r.body.tool === tool &&
  (!type || r.body.type === type));
let failed = false;
const check = async (name, fn) => {
  try {
    await fn();
    console.log("✓", name);
  } catch (e) {
    failed = true;
    console.log("✗", name, "\n", e.message);
  }
};

try {
  await check("agentping install sets up Gemini CLI and opencode", async () => {
    const r = await run(bin, ["install", "--no-test", "--no-watch"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    assert.match(r.stdout, /Gemini CLI hooks added/);
    assert.match(r.stdout, /opencode plugin written/);
    const st = (await run(bin, ["status"])).stdout;
    assert.match(st, /Gemini:\s+hooks installed/);
    assert.match(st, /opencode:\s+plugin installed/);
  });

  await check("a Gemini CLI turn sends finished, then its sort runs on Gemini CLI", async () => {
    const r = await run(gemini, ["-p", "say hello to the shop"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    await until("Gemini CLI's finished alert", () => events("gemini", "finished").length === 1);
    const ev = events("gemini", "finished")[0].body;
    assert.equal(ev.project, "shop");
    assert.ok(ev.turn_id && ev.session_id, JSON.stringify(ev));
    assert.equal(typeof ev.duration_s, "number");
    await until("the sort's answer", () => received.some((x) => x.path === "/v1/checklist/file" && x.body.tool === "gemini"));
    const filed = received.find((x) => x.path === "/v1/checklist/file" && x.body.tool === "gemini").body;
    assert.equal(filed.title, "Say hello in the shop", JSON.stringify(filed));
    assert.equal(filed.sorted_with?.tool, "gemini", JSON.stringify(filed.sorted_with));
    // The question to Gemini CLI alerted nothing and left no session behind in the person's list.
    assert.equal(events("gemini").length, 1, "agentping's own Gemini run alerted");
    const work = join(home, ".gemini", "tmp");
    const leftovers = readdirSync(work, { recursive: true }).filter((f) => String(f).endsWith(".jsonl"));
    assert.equal(leftovers.length, 1, "sessions left: " + leftovers.join(", "));
  });

  await check("Gemini CLI asking to run a command sends needs you, and allowing it clears that", async () => {
    // Interactive, so it asks instead of refusing: on a pseudo-terminal (Python's pty), pressing Enter on "Allow once".
    if (win) return console.log("  (skipped on Windows: no pty)");
    const ptyrun = join(tmp, "ptyrun.py");
    writeFileSync(ptyrun, PTYRUN);
    const child = spawn("python3", [ptyrun, "120", join(tmp, "screen.txt"), "--answer", "Allow once", gemini, "-i",
      "RUNTOOL please"], { env: { ...env, PWD: project }, cwd: project, stdio: "ignore" });
    try {
      await until("Gemini CLI's needs you", () => events("gemini", "needs_input").length === 1, 90000);
      const ask = events("gemini", "needs_input")[0].body;
      assert.equal(ask.summary, "Allow running: touch made-by-the-tool.txt", JSON.stringify(ask));
      await until("the resolve once it's allowed", () => received.some((x) => x.path === "/v1/sessions/resolve" &&
        x.body.tool === "gemini" && x.body.session_id === ask.session_id));
      await until("the turn's finished", () => events("gemini", "finished").some((x) => x.body.session_id === ask.session_id));
      assert.ok(existsSync(join(project, "made-by-the-tool.txt")), "the command didn't run");
    } finally {
      child.kill("SIGKILL");
    }
  });

  await check("an opencode turn sends finished, then its sort runs on opencode", async () => {
    const before = received.length;
    const r = await run(opencode, ["run", "say hello to the shop"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    await until("opencode's finished alert", () => events("opencode", "finished").length === 1);
    const ev = events("opencode", "finished")[0].body;
    assert.equal(ev.project, "shop");
    assert.match(ev.session_id, /^ses_/);
    assert.match(ev.turn_id, /^msg_/);
    await until("the sort's answer", () => received.some((x) => x.path === "/v1/checklist/file" && x.body.tool === "opencode"));
    const filed = received.find((x) => x.path === "/v1/checklist/file" && x.body.tool === "opencode").body;
    assert.equal(filed.title, "Say hello in the shop", JSON.stringify(filed));
    assert.equal(filed.sorted_with?.tool, "opencode", JSON.stringify(filed.sorted_with));
    // The sort read the conversation through opencode export.
    const asked = modelRequests.filter((m) => isAgentpingQuestion(m.body) && m.url.includes("chat/completions"));
    assert.ok(asked.some((m) => m.body.includes("say hello to the shop")), "the sort didn't see the conversation");
    assert.equal(events("opencode").length, 1, "agentping's own opencode run alerted");
    assert.ok(received.length > before);
  });

  await check("opencode asking permission sends needs you, and the next prompt clears it", async () => {
    // opencode run turns down every permission it's asked by itself, without the "replied" event a person's answer in
    // the TUI gives; the person's next prompt in the session is the other way they come back.
    let r = await run(opencode, ["run", "RUNTOOL please"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    await until("opencode's needs you", () => events("opencode", "needs_input").length === 1);
    const ev = events("opencode", "needs_input")[0].body;
    assert.equal(ev.summary, "Allow bash: echo from-the-tool", JSON.stringify(ev));
    r = await run(opencode, ["run", "--session", ev.session_id, "thanks"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    await until("the resolve", () => received.some((x) => x.path === "/v1/sessions/resolve" && x.body.tool === "opencode" &&
      x.body.session_id === ev.session_id));
  });

  await check("agentping uninstall removes the hooks and the plugin", async () => {
    const r = await run(bin, ["uninstall"]);
    assert.equal(r.status, 0, r.stdout + r.stderr);
    assert.ok(!readFileSync(join(home, ".gemini", "settings.json"), "utf8").includes("agentping"));
    assert.ok(!existsSync(join(home, ".config", "opencode", "plugins", "agentping.js")));
  });
} finally {
  model.close();
  api.close();
  if (!failed) rmSync(tmp, { recursive: true, force: true });
  else console.log("kept", tmp);
}
process.exit(failed ? 1 : 0);
