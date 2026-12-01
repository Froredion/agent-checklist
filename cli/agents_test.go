package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// spooledEvents is what hooks queued, in order: each item's path and body.
func spooledEvents(t *testing.T) []spooled {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	sort.Strings(files)
	var out []spooled
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var s spooled
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func spooledEvent(t *testing.T, s spooled) Event {
	t.Helper()
	var ev Event
	if err := json.Unmarshal(s.Body, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

// otherToolsHome gives every tool a throwaway home: agentping's config, Gemini CLI's, opencode's and Cursor's.
func otherToolsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("AGENTPING_HOME", filepath.Join(home, "agentping"))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GEMINI_CLI_HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return home
}

// A Gemini CLI session log as Gemini CLI 0.71.1 writes it, with its own context first, a rewound prompt and a patch.
const geminiLog = `{"sessionId":"1f52dce7-4218-4385-acec-f542a9106bad","projectHash":"801d","startTime":"2026-12-01T02:21:15.985Z","lastUpdated":"2026-12-01T02:21:15.985Z","kind":"main"}
{"id":"ctx","timestamp":"2026-12-01T02:21:15.985Z","type":"user","content":[{"text":"<session_context>\nThis is the Gemini CLI.\n</session_context>"}]}
{"$set":{"lastUpdated":"2026-12-01T02:21:15.985Z"}}
{"id":"u1","timestamp":"2026-12-01T02:21:35.283Z","type":"user","content":[{"text":"fix the login bug"}]}
{"id":"g1","timestamp":"2026-12-01T02:21:40.298Z","type":"gemini","content":"Fixed it in auth.go.","thoughts":[],"model":"gemini-3.1-pro-preview"}
{"id":"u2","timestamp":"2026-12-01T02:22:35.283Z","type":"user","content":[{"text":"a prompt the person rewound"}]}
{"$rewindTo":"u2"}
{"id":"u3","timestamp":"2026-12-01T02:23:35.283Z","type":"user","content":[{"text":"now add a test"}]}
{"id":"g3","timestamp":"2026-12-01T02:23:40.298Z","type":"gemini","content":"draft","model":"gemini-3.1-pro-preview"}
{"$patch":{"id":"g3","content":"Added auth_test.go."}}
`

func writeGeminiLog(t *testing.T, home string) string {
	t.Helper()
	path := filepath.Join(home, ".gemini", "tmp", "proj", "chats", "session-2026-12-01T02-21-1f52dce7.jsonl")
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(geminiLog), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGeminiLogMessages(t *testing.T) {
	home := otherToolsHome(t)
	path := writeGeminiLog(t, home)
	if got := geminiLogPath("1f52dce7-4218-4385-acec-f542a9106bad"); got != path {
		t.Fatalf("log path %q", got)
	}
	var said []string
	for _, m := range geminiLogMessages(path) {
		said = append(said, m.who+": "+m.text+" ["+m.turn+"]")
	}
	want := []string{"Person: fix the login bug [u1]", "Assistant: Fixed it in auth.go. []", "Person: now add a test [u3]",
		"Assistant: Added auth_test.go. []"}
	if !slices.Equal(said, want) {
		t.Fatalf("messages:\n%s", strings.Join(said, "\n"))
	}
	prompts := sessionPromptList("gemini", "1f52dce7-4218-4385-acec-f542a9106bad")
	if len(prompts) != 2 || prompts[1].N != 2 || prompts[1].Turn != "u3" || prompts[1].At.IsZero() {
		t.Fatalf("prompts %+v", prompts)
	}
	if d := sessionDigest("gemini", "1f52dce7-4218-4385-acec-f542a9106bad"); !strings.HasPrefix(d, "Person: fix the login bug") ||
		!strings.Contains(d, "Assistant: Added auth_test.go.") || strings.Contains(d, "rewound") {
		t.Fatalf("digest %q", d)
	}
	if n := sessionPrompts("gemini", "1f52dce7-4218-4385-acec-f542a9106bad"); n != 2 {
		t.Fatalf("prompt count %d", n)
	}
}

func TestGeminiHooks(t *testing.T) {
	home := otherToolsHome(t)
	path := writeGeminiLog(t, home)
	cfg := Config{}
	in := func(event string, extra string) []byte {
		return []byte(`{"session_id":"1f52dce7-4218-4385-acec-f542a9106bad","transcript_path":` + string(marshal(path)) +
			`,"cwd":"/work/shop","hook_event_name":"` + event + `"` + extra + `}`)
	}
	t0 := time.Now()
	geminiHook(cfg, "start", in("BeforeAgent", `,"prompt":"now add a test"`), t0)
	if r := hookTurns(t0); len(r) != 1 || r[0].Tool != "gemini" || r[0].Project != "shop" {
		t.Fatalf("running after BeforeAgent: %+v", r)
	}
	geminiHook(cfg, "needs_input", in("Notification", `,"notification_type":"ToolPermission","message":"Tool Shell requires execution","details":{"type":"exec","title":"Shell","command":"go test ./...","rootCommand":"go"}`), t0.Add(10*time.Second))
	if r := hookTurns(t0.Add(10 * time.Second)); len(r) != 0 {
		t.Fatalf("waiting on an approval counted as running: %+v", r)
	}
	geminiHook(cfg, "resolve", in("AfterTool", `,"tool_name":"run_shell_command"`), t0.Add(20*time.Second))
	if r := hookTurns(t0.Add(20 * time.Second)); len(r) != 1 {
		t.Fatalf("not running again after the approval: %+v", r)
	}
	geminiHook(cfg, "finished", in("AfterAgent", `,"prompt":"now add a test","prompt_response":"Added.","stop_hook_active":false`), t0.Add(90*time.Second))
	if r := hookTurns(t0.Add(90 * time.Second)); len(r) != 0 {
		t.Fatalf("still running after AfterAgent: %+v", r)
	}
	got := spooledEvents(t)
	if len(got) != 3 {
		t.Fatalf("queued %d, want needs_input, resolve, finished", len(got))
	}
	ask := spooledEvent(t, got[0])
	if ask.Tool != "gemini" || ask.Type != "needs_input" || ask.Summary != "Allow running: go test ./..." ||
		!strings.HasPrefix(ask.TurnID, "needs:u3:") || ask.Project != "shop" {
		t.Fatalf("needs_input %+v", ask)
	}
	if got[1].Path != "/v1/sessions/resolve" {
		t.Fatalf("the approval didn't resolve: %s", got[1].Path)
	}
	done := spooledEvent(t, got[2])
	if done.Type != "finished" || done.TurnID != "u3" || done.DurationS == nil || *done.DurationS != 90 ||
		done.SessionLabel != "fix the login bug" {
		t.Fatalf("finished %+v", done)
	}
	// The next prompt clears the alert; AfterTool without an alert out sends nothing.
	geminiHook(cfg, "start", in("BeforeAgent", ""), t0.Add(2*time.Minute))
	geminiHook(cfg, "resolve", in("AfterTool", ""), t0.Add(3*time.Minute))
	if got := spooledEvents(t); len(got) != 4 || got[3].Path != "/v1/sessions/resolve" {
		t.Fatalf("after the next prompt: %d queued", len(got))
	}
	// A stop hook that made Gemini go on doesn't alert; the final stop does.
	geminiHook(cfg, "finished", in("AfterAgent", `,"stop_hook_active":true`), t0.Add(4*time.Minute))
	if got := spooledEvents(t); len(got) != 4 {
		t.Fatal("alerted for a stop a hook overrode")
	}
}

// agentping's own questions to Gemini CLI run in its work folder, and their hooks must send nothing.
func TestGeminiHookIgnoresAgentpingsOwnRuns(t *testing.T) {
	otherToolsHome(t)
	in := `{"session_id":"x1234567-0000","cwd":` + string(marshal(checklistWorkDir())) + `,"hook_event_name":"AfterAgent"}`
	geminiHook(Config{}, "start", []byte(in), time.Now())
	geminiHook(Config{}, "finished", []byte(in), time.Now())
	if len(spooledEvents(t)) != 0 || len(hookTurns(time.Now())) != 0 {
		t.Fatal("agentping's own run was reported")
	}
}

func TestGeminiInstall(t *testing.T) {
	home := otherToolsHome(t)
	settings := filepath.Join(home, ".gemini", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	mine := `{"model":{"name":"gemini-3.1-pro-preview"},"hooks":{"AfterAgent":[{"matcher":"*","hooks":[{"type":"command","command":"say done"}]}]}}`
	os.WriteFile(settings, []byte(mine), 0o600)
	if s := geminiStatus(); s != "not installed (agentping install)" {
		t.Fatalf("status before: %q", s)
	}
	for range 2 { // twice: install replaces its own hooks
		if _, err := installGemini("/opt/agent ping/agentping"); err != nil {
			t.Fatal(err)
		}
	}
	if s := geminiStatus(); s != "hooks installed" {
		t.Fatalf("status after: %q", s)
	}
	b, _ := os.ReadFile(settings)
	var got struct {
		Model map[string]string `json:"model"`
		Hooks map[string][]struct {
			Hooks []struct{ Type, Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model["name"] != "gemini-3.1-pro-preview" || len(got.Hooks["AfterAgent"]) != 2 ||
		got.Hooks["AfterAgent"][0].Hooks[0].Command != "say done" {
		t.Fatalf("settings after install:\n%s", b)
	}
	if c := got.Hooks["AfterAgent"][1].Hooks[0]; c.Type != "command" ||
		(c.Command != `"/opt/agent ping/agentping" hook gemini finished` && !strings.HasPrefix(c.Command, "& ")) {
		t.Fatalf("our hook: %+v", c)
	}
	if _, err := uninstallGemini(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(settings)
	if strings.Contains(string(b), "agentping") || !strings.Contains(string(b), "say done") {
		t.Fatalf("after uninstall:\n%s", b)
	}
}

func TestOpencodePlugin(t *testing.T) {
	home := otherToolsHome(t)
	os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o700)
	if opencodeInstalled() && findOpencode(sessionPath()) == "" {
		t.Fatal("an empty config folder counted as opencode")
	}
	os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte(`{}`), 0o600)
	exe := `/opt/agent "ping"/agentping`
	if _, err := installOpencode(exe); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".config", "opencode", "plugins", "agentping.js")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `const AGENTPING = "/opt/agent \"ping\"/agentping";`) {
		t.Fatalf("plugin doesn't name the program:\n%s", b)
	}
	if opencodePluginExe() != exe {
		t.Fatalf("doctor reads %q", opencodePluginExe())
	}
	// It has to be a JavaScript module opencode can load.
	if node, err := exec.LookPath("node"); err == nil {
		mjs := filepath.Join(t.TempDir(), "agentping.mjs")
		os.WriteFile(mjs, b, 0o600)
		if out, err := exec.Command(node, "--check", mjs).CombinedOutput(); err != nil {
			t.Fatalf("not valid JavaScript: %v\n%s", err, out)
		}
	}
	if _, err := uninstallOpencode(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("uninstall left the plugin")
	}
	// A file of the same name that isn't ours stays.
	os.WriteFile(path, []byte("export const Mine = async () => ({})\n"), 0o600)
	if msg, _ := installOpencode(exe); !strings.Contains(msg, "someone else's") {
		t.Fatalf("install over someone else's file: %s", msg)
	}
	if msg, _ := uninstallOpencode(); !strings.Contains(msg, "wasn't there") {
		t.Fatalf("uninstall of someone else's file: %s", msg)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "Mine") {
		t.Fatal("someone else's plugin was changed")
	}
}

func TestOpencodeHooks(t *testing.T) {
	otherToolsHome(t)
	cfg := Config{}
	body := func(extra string) []byte {
		return []byte(`{"session_id":"ses_abc","directory":"/work/shop","title":"New session - 2026-12-01T02:27:29.601Z","turn":"msg_1"` + extra + `}`)
	}
	t0 := time.Now()
	opencodeHook(cfg, "start", body(""), t0)
	opencodeHook(cfg, "needs_input", body(`,"permission":"bash","patterns":["git push"],"ask_id":"per_1"`), t0.Add(time.Second))
	opencodeHook(cfg, "resolve", body(""), t0.Add(2*time.Second))
	opencodeHook(cfg, "finished", []byte(`{"session_id":"ses_abc","directory":"/work/shop","title":"Fix the login bug","turn":"msg_1"}`), t0.Add(45*time.Second))
	got := spooledEvents(t)
	if len(got) != 3 {
		t.Fatalf("queued %d", len(got))
	}
	ask := spooledEvent(t, got[0])
	if ask.Tool != "opencode" || ask.Summary != "Allow bash: git push" || ask.TurnID != "needs:msg_1:per_1" ||
		ask.SessionLabel != "" {
		t.Fatalf("needs_input %+v", ask)
	}
	done := spooledEvent(t, got[2])
	if done.Type != "finished" || done.TurnID != "msg_1" || *done.DurationS != 45 || done.SessionLabel != "Fix the login bug" ||
		done.Project != "shop" {
		t.Fatalf("finished %+v", done)
	}
	opencodeHook(cfg, "start", body(`,"turn":"msg_2"`), t0.Add(time.Minute))
	opencodeHook(cfg, "failed", body(`,"turn":"msg_2","error":"Rate limit reached"`), t0.Add(2*time.Minute))
	got = spooledEvents(t)
	if failed := spooledEvent(t, got[len(got)-1]); failed.Type != "failed" || failed.Summary != "Rate limit reached" ||
		failed.TurnID != "failed:msg_2" {
		t.Fatalf("failed %+v", failed)
	}
	if len(hookTurns(t0.Add(2*time.Minute))) != 0 {
		t.Fatal("still running")
	}
}

func TestCursorHooksFile(t *testing.T) {
	home := otherToolsHome(t)
	path := filepath.Join(home, ".cursor", "hooks.json")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"version": 1, "hooks": {"stop": [{"command": "./audit.sh"}], "afterFileEdit": [{"command": "fmt"}]}}`), 0o600)
	for range 2 {
		if _, err := installCursor("/usr/local/bin/agentping"); err != nil {
			t.Fatal(err)
		}
	}
	if s := cursorStatus(); s != "hooks installed" {
		t.Fatalf("status %q", s)
	}
	b, _ := os.ReadFile(path)
	var got struct {
		Version int                                   `json:"version"`
		Hooks   map[string][]struct{ Command string } `json:"hooks"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || len(got.Hooks["stop"]) != 2 || got.Hooks["stop"][0].Command != "./audit.sh" ||
		got.Hooks["stop"][1].Command != `"/usr/local/bin/agentping" hook cursor finished` || len(got.Hooks["afterFileEdit"]) != 1 ||
		len(got.Hooks["beforeSubmitPrompt"]) != 1 {
		t.Fatalf("hooks.json:\n%s", b)
	}
	if _, err := uninstallCursor(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if strings.Contains(string(b), "agentping") || !strings.Contains(string(b), "./audit.sh") || strings.Contains(string(b), "beforeSubmitPrompt") {
		t.Fatalf("after uninstall:\n%s", b)
	}
}

func TestCursorHooks(t *testing.T) {
	home := otherToolsHome(t)
	transcript := filepath.Join(home, ".cursor", "projects", "work-shop", "agent-transcripts", "c-1", "c-1.jsonl")
	os.MkdirAll(filepath.Dir(transcript), 0o700)
	os.WriteFile(transcript, []byte(`{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nfix the login bug\n</user_query>"}]}}
{"role":"assistant","message":{"content":[{"type":"text","text":"Fixed."},{"type":"tool_use","name":"Edit"}]}}
{"role":"user","message":{"content":[{"type":"text","text":"<system_notice>files changed</system_notice>"}]}}
`), 0o600)
	cfg := Config{}
	in := func(event, extra string) []byte {
		return []byte(`{"conversation_id":"c-1","generation_id":"g-1","hook_event_name":"` + event +
			`","workspace_roots":["/work/shop"],"cursor_version":"2026.11.22-abc","transcript_path":null` + extra + `}`)
	}
	t0 := time.Now()
	cursorHook(cfg, "start", in("beforeSubmitPrompt", `,"prompt":"fix the login bug"`), t0)
	if r := hookTurns(t0); len(r) != 1 || r[0].Project != "shop" {
		t.Fatalf("running %+v", r)
	}
	cursorHook(cfg, "finished", in("stop", `,"status":"completed","loop_count":0`), t0.Add(30*time.Second))
	got := spooledEvents(t)
	if len(got) != 1 {
		t.Fatalf("queued %d", len(got))
	}
	ev := spooledEvent(t, got[0])
	if ev.Tool != "cursor" || ev.Type != "finished" || ev.TurnID != "g-1" || *ev.DurationS != 30 ||
		ev.SessionLabel != "fix the login bug" {
		t.Fatalf("finished %+v", ev)
	}
	cursorHook(cfg, "finished", in("stop", `,"status":"aborted","loop_count":0`), t0.Add(time.Minute))
	cursorHook(cfg, "finished", in("stop", `,"status":"completed","loop_count":1`), t0.Add(time.Minute))
	if len(spooledEvents(t)) != 1 {
		t.Fatal("alerted for a stop the person made, or a hook's follow-up")
	}
	cursorHook(cfg, "start", in("beforeSubmitPrompt", ""), t0.Add(2*time.Minute)) // the person is back: resolves
	cursorHook(cfg, "finished", in("stop", `,"status":"error","loop_count":0`), t0.Add(3*time.Minute))
	got = spooledEvents(t)
	if len(got) != 3 || got[1].Path != "/v1/sessions/resolve" || spooledEvent(t, got[2]).Type != "failed" {
		t.Fatalf("after an error: %d queued", len(got))
	}
	msgs := cursorMessages("c-1")
	if len(msgs) != 2 || msgs[0].text != "fix the login bug" || msgs[1].text != "Fixed." {
		t.Fatalf("transcript %+v", msgs)
	}
}

// Cursor runs Claude Code's hooks too; the Claude Code hook leaves those calls to Cursor's own.
func TestClaudeHookLeavesCursorAlone(t *testing.T) {
	otherToolsHome(t)
	saveConfig(Config{URL: defaultURL})
	t.Setenv("AGENTPING_TOKEN", "tok")
	old := os.Stdin
	t.Cleanup(func() { os.Stdin = old })
	r, w, _ := os.Pipe()
	w.Write([]byte(`{"conversation_id":"c-1","session_id":"c-1","hook_event_name":"stop","cursor_version":"3.5.1","status":"completed"}`))
	w.Close()
	os.Stdin = r
	runHook([]string{"claude", "finished"})
	if n := len(spooledEvents(t)); n != 0 {
		t.Fatalf("Cursor's call to the Claude Code hook queued %d", n)
	}
}

func TestAIOrder(t *testing.T) {
	names := func(tool string) string {
		var n []string
		for _, a := range aiOrder(tool) {
			n = append(n, a.name)
		}
		return strings.Join(n, ",")
	}
	for tool, want := range map[string]string{
		"claude":   "claude,codex,gemini,opencode,cursor",
		"codex":    "codex,claude,gemini,opencode,cursor",
		"gemini":   "gemini,claude,codex,opencode,cursor",
		"cursor":   "cursor,claude,codex,gemini,opencode",
		"whatever": "claude,codex,gemini,opencode,cursor",
	} {
		if got := names(tool); got != want {
			t.Errorf("%s: %s", tool, got)
		}
	}
}

func TestHookTurnsRunningRules(t *testing.T) {
	otherToolsHome(t)
	now := time.Now()
	startHookTurn(hookTurn{Tool: "gemini", Session: "a"}, now.Add(-time.Minute))
	startHookTurn(hookTurn{Tool: "opencode", Session: "b"}, now.Add(-time.Hour)) // killed mid-turn: no end came
	os.Chtimes(hookTurnPath("opencode", "b"), now.Add(-time.Hour), now.Add(-time.Hour))
	startHookTurn(hookTurn{Tool: "cursor", Session: "c"}, now.Add(-2*time.Minute))
	startHookTurn(hookTurn{Tool: "cursor", Session: "c"}, now) // said again: keeps its start
	cur := withHookTurns([]runningSession{{Tool: "claude", Session: "z"}}, hookTurns(now))
	var got []string
	for _, r := range cur {
		got = append(got, r.Tool+":"+r.Session)
	}
	if strings.Join(got, " ") != "claude:z cursor:c gemini:a" {
		t.Fatalf("running %v", got)
	}
	if c := cur[1]; c.Since != time.UnixMilli(now.Add(-2*time.Minute).UnixMilli()).UTC().Format(time.RFC3339Nano) {
		t.Fatalf("a second start moved the turn's start: %s", c.Since)
	}
}

func TestCurrentSessionInsideGemini(t *testing.T) {
	home := otherToolsHome(t)
	project := filepath.Join(home, "shop")
	sub := filepath.Join(project, "api")
	os.MkdirAll(sub, 0o700)
	startHookTurn(hookTurn{Tool: "gemini", Session: "gem-1", Project: "shop", Dir: project}, time.Now())
	startHookTurn(hookTurn{Tool: "gemini", Session: "gem-2", Project: "else", Dir: filepath.Join(home, "else")}, time.Now())
	wd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(wd) })
	os.Chdir(sub)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "outer-claude") // Gemini CLI started from inside Claude Code
	t.Setenv("GEMINI_CLI", "1")
	t.Setenv("CODEX_THREAD_ID", "")
	tool, id, ok := currentSession()
	if !ok || tool != "gemini" || id != "gem-1" {
		t.Fatalf("got %s %s %v", tool, id, ok)
	}
	if p := checklistProject(); p != "shop" {
		t.Fatalf("project %q", p)
	}
	t.Setenv("GEMINI_CLI", "")
	if tool, id, _ := currentSession(); tool != "claude" || id != "outer-claude" {
		t.Fatalf("outside Gemini: %s %s", tool, id)
	}
}

func TestJSONObject(t *testing.T) {
	for in, want := range map[string]string{
		"```json\n{\"item\":\"new\"}\n```": `{"item":"new"}`,
		`Here it is: {"a":{"b":1}} done`:   `{"a":{"b":1}}`,
		"no json":                          "no json",
	} {
		if got := jsonObject(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
