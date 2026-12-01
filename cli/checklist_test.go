package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeChecklistServer answers /v1/events with a checklist job and records what /v1/checklist/file is sent.
type fakeChecklistServer struct {
	mu        sync.Mutex
	filed     []map[string]any
	suggested []map[string]any
	headers   []string
	job       *checklistJob
	pending   []checklistJob   // what /v1/checklist/jobs hands out
	names     []map[string]any // what /v1/sessions/name was told
}

func newFakeChecklistServer(t *testing.T) (*fakeChecklistServer, Config) {
	t.Helper()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	// Never the real Claude Code or Codex folders: sessions' logs and the default model are read from these.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	f := &fakeChecklistServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/events":
			f.headers = append(f.headers, r.Header.Get(checklistHeader)+"|"+r.Header.Get(checklistReviewHeader))
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "checklist": f.job})
		case "/v1/checklist/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobs": f.pending})
			f.pending = nil
		case "/v1/sessions/name":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.names = append(f.names, m)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/checklist/suggest":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.suggested = append(f.suggested, m)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/checklist/file":
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			f.filed = append(f.filed, m)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return f, Config{URL: srv.URL}
}

var testJob = checklistJob{Tool: "claude", SessionID: "s1", Project: "kita", Label: "Webhook for subscription updates",
	Items: []checklistItem{{ID: "11111111-1111-1111-1111-111111111111", Title: "Stripe checkout for team seats",
		Sessions: []string{"Stripe checkout for seats"}}}}

func noCodex(t *testing.T) {
	old := findCodex
	findCodex = func(string) string { return "" }
	t.Cleanup(func() { findCodex = old })
}

func TestChecklistAsksClaudeForANewItem(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	dir, argsFile := fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '{"is_error":false,"result":"","structured_output":{"item":"new","title":"  Subscription   webhooks. ","description":" Keeps the team seats\\nin step with Stripe. "}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")

	if len(f.filed) != 1 {
		t.Fatalf("one answer sent: %v", f.filed)
	}
	got := f.filed[0]
	if got["tool"] != "claude" || got["session_id"] != "s1" || got["title"] != "Subscription webhooks" || got["item_id"] != nil {
		t.Errorf("a new item under the tidied title: %v", got)
	}
	if got["description"] != "Keeps the team seats in step with Stripe." {
		t.Errorf("with the AI's description on one line: %q", got["description"])
	}
	args, _ := os.ReadFile(argsFile)
	for _, want := range []string{"-p\n", "--setting-sources\n\n", "--tools\n\n", "--no-session-persistence\n",
		"--json-schema\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("claude runs with %q (no settings, so no hooks; no tools; nothing saved): %s", want, args)
		}
	}
	if strings.Contains(string(args), "--model") || strings.Contains(string(args), "haiku") {
		t.Errorf("with no model set, Claude Code's own default is used: %s", args)
	}
	if !strings.Contains(string(args), "11111111-1111-1111-1111-111111111111") {
		t.Error("the schema offers the open item")
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if !strings.Contains(string(env), internalEnv+"=1") {
		t.Error("the run is marked as agentping's own, so hooks ignore it")
	}
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if !strings.Contains(string(stdin), "Webhook for subscription updates") || !strings.Contains(string(stdin), "Stripe checkout") {
		t.Errorf("the AI reads the session and the open items: %s", stdin)
	}
	if left, _ := os.ReadDir(checklistDir()); len(left) != 1 || left[0].Name() != "work" {
		t.Errorf("the job is gone once answered: %v", left)
	}
}

func TestChecklistJoinsAnOfferedItem(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakeClaude(t, `cat <<'EOF'
{"is_error":false,"result":"{\"item\":\"11111111-1111-1111-1111-111111111111\",\"title\":\"x\"}"}
EOF`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["item_id"] != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("joins the item the AI picked (from result when there's no structured output): %v", f.filed)
	}
	if _, sent := f.filed[0]["description"]; sent {
		t.Errorf("no description is sent when the AI gave none, so the item keeps its own: %v", f.filed[0])
	}
}

func TestChecklistSendsNothingWithoutAnAnswer(t *testing.T) {
	for name, script := range map[string]string{
		"an item it wasn't offered": `printf '{"structured_output":{"item":"22222222-2222-2222-2222-222222222222","title":"x"}}'`,
		"an error":                  `printf '{"is_error":true,"result":"Not logged in"}'`,
		"a crash":                   `exit 3`,
	} {
		t.Run(name, func(t *testing.T) {
			f, cfg := newFakeChecklistServer(t)
			noCodex(t)
			fakeClaude(t, script)
			saveChecklistJob(&testJob)
			runChecklistJobs(cfg, "tok")
			if len(f.filed) != 1 || f.filed[0]["title"] != nil || f.filed[0]["item_id"] != nil {
				t.Fatalf("with no answer, only the failure is reported (no item, no title): %v", f.filed)
			}
			if sw, _ := f.filed[0]["sorted_with"].(map[string]any); sw["decision"] != "failed" || sw["error"] == "" {
				t.Errorf("with the reason: %v", f.filed[0])
			}
		})
	}
}

func TestChecklistWithNoAIHere(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	old := findClaude
	findClaude = func(string) string { return "" }
	t.Cleanup(func() { findClaude = old })
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["title"] != nil {
		t.Errorf("with no AI here, only the failure is reported: %v", f.filed)
	}
}

func TestChecklistSkipsWhatIsntWork(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakeClaude(t, `printf '{"structured_output":{"item":"skip","title":"","description":""}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["skip"] != true || f.filed[0]["title"] != nil || f.filed[0]["item_id"] != nil {
		t.Errorf("the AI's skip is sent as such, with no item or title: %v", f.filed)
	}
}

func TestChecklistUsesTheDefaultModel(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	_, argsFile := fakeClaude(t, `printf '{"structured_output":{"item":"skip","title":"","description":""}}'`)
	os.WriteFile(claudeSettingsPath(), []byte(`{"model": "opus"}`), 0o600)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	args, _ := os.ReadFile(argsFile)
	if len(f.filed) != 1 || !strings.HasPrefix(string(args), "--model\nopus\n") {
		t.Errorf("the model set in Claude Code's settings is used, though its settings aren't loaded: %s", args)
	}
	os.WriteFile(claudeSettingsPath(), []byte(`{"model": "--dangerously-skip-permissions"}`), 0o600)
	if m := claudeDefaultModel(); m != "" {
		t.Errorf("a setting that isn't a model name is ignored: %q", m)
	}
}

func TestChecklistReadsTheConversation(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	dir := filepath.Join(claudeProjectsDir(), "-Users-me-kita")
	os.MkdirAll(dir, 0o700)
	log := strings.Join([]string{
		`{"type":"user","message":{"role":"user","content":"Add a webhook that keeps seats in step with Stripe"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"I'll add /v1/stripe/webhook."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"SECRET TOOL OUTPUT"}]}}`,
		`{"type":"user","isMeta":true,"message":{"content":"<command-name>/clear</command-name>"}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent chatter"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Done: the key ` + fakeStripeKey + ` is set."}]}}`,
	}, "\n")
	os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(log), 0o600)
	stdinDir, _ := fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '{"structured_output":{"item":"new","title":"Stripe seat webhook","description":"Keeps seats in step."}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	stdin, _ := os.ReadFile(filepath.Join(stdinDir, "stdin"))
	in := string(stdin)
	for _, want := range []string{"Person: Add a webhook that keeps seats in step with Stripe", "Assistant: I'll add /v1/stripe/webhook."} {
		if !strings.Contains(in, want) {
			t.Errorf("the AI reads %q: %s", want, in)
		}
	}
	for _, not := range []string{"SECRET TOOL OUTPUT", "subagent chatter", "/clear", fakeStripeKey} {
		if strings.Contains(in, not) {
			t.Errorf("but not %q (tool output, subagents, commands, secrets): %s", not, in)
		}
	}
	if len(f.filed) != 1 || f.filed[0]["title"] != "Stripe seat webhook" {
		t.Errorf("and files it: %v", f.filed)
	}
}

func TestSessionDigestKeepsTheStartAndTheEnd(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dir := filepath.Join(claudeProjectsDir(), "p")
	os.MkdirAll(dir, 0o700)
	var lines []string
	lines = append(lines, `{"type":"user","message":{"content":"FIRST PROMPT"}}`)
	for i := 0; i < 200; i++ {
		lines = append(lines, `{"type":"assistant","message":{"content":[{"type":"text","text":"`+strings.Repeat("x", 300)+`"}]}}`)
	}
	lines = append(lines, `{"type":"user","message":{"content":"LAST PROMPT"}}`)
	os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")), 0o600)
	d := sessionDigest("claude", "s")
	if !strings.HasPrefix(d, "Person: FIRST PROMPT") || !strings.HasSuffix(d, "Person: LAST PROMPT") || len(d) > digestMax+100 {
		t.Errorf("the first prompt and the latest exchange, bounded (%d): %.80s … %.80s", len(d), d, d[max(0, len(d)-80):])
	}
	if sessionDigest("claude", "../p/s") != "" || sessionDigest("claude", "missing") != "" {
		t.Error("only a plain session id, and one with a log")
	}
}

func TestCodexSessionDigest(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := filepath.Join(codexSessionsDir(), "2026", "11", "23")
	os.MkdirAll(dir, 0o700)
	log := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"abc-123","cwd":"/x/kita"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"},{"type":"input_text","text":"Fix the flaky test"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Fixed the ordering."}]}}`,
	}, "\n")
	os.WriteFile(filepath.Join(dir, "rollout-2026-11-23T10-00-00-abc-123.jsonl"), []byte(log), 0o600)
	if d := sessionDigest("codex", "abc-123"); d != "Person: Fix the flaky test\n…\nAssistant: Fixed the ordering." {
		t.Errorf("a Codex rollout's conversation: %q", d)
	}
}

func TestEventsSayTheCLISorts(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	f.job = &testJob
	if err := enqueue("/v1/events", map[string]any{"tool": "claude", "type": "finished", "session_id": "s1"}); err != nil {
		t.Fatal(err)
	}
	if !sendAllSpooled(cfg, "tok") {
		t.Fatal("sent")
	}
	cfg.NoChecklistAI = true
	_, _ = post(cfg, "tok", "/v1/events", map[string]any{}, nil)
	if len(f.headers) != 2 || f.headers[0] != "local|done,move" || f.headers[1] != "|" {
		t.Errorf("the header is there unless checklist-ai is off: %q", f.headers)
	}
	jobs, _ := filepath.Glob(filepath.Join(checklistDir(), "*.json"))
	if len(jobs) != 1 {
		t.Fatalf("the reply's job is kept for after the flush: %v", jobs)
	}
	data, _ := os.ReadFile(jobs[0])
	var job checklistJob
	if json.Unmarshal(data, &job) != nil || job.SessionID != "s1" || len(job.Items) != 1 {
		t.Errorf("as it came: %s", data)
	}
}

func TestHookIgnoresAgentpingsOwnRun(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv(internalEnv, "1")
	// With a token, a hook would queue an event; under the marker it must not even look.
	if err := os.WriteFile(filepath.Join(configDir(), "token"), []byte("pb_m_x"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHook([]string{"claude", "Stop"})
	if spoolCount() != 0 {
		t.Error("nothing queued for agentping's own AI run")
	}
}

func TestChecklistSendsMerges(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	_, argsFile := fakeClaude(t, `cat <<'EOF'
{"structured_output":{"item":"new","title":"Webhooks","duplicates":[
 {"items":["11111111-1111-1111-1111-111111111111","33333333-3333-3333-3333-333333333333","99999999-9999-9999-9999-999999999999"],"title":"Stripe checkout and seats.","description":"Paying for seats."},
 {"items":["33333333-3333-3333-3333-333333333333","33333333-3333-3333-3333-333333333333"],"title":"one item twice"},
 {"items":["99999999-9999-9999-9999-999999999999","11111111-1111-1111-1111-111111111111"],"title":"not offered"}]}}
EOF`)
	job := testJob
	job.Items = append(slices.Clone(testJob.Items), checklistItem{ID: "33333333-3333-3333-3333-333333333333", Title: "Team seats"})
	saveChecklistJob(&job)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 {
		t.Fatalf("one answer: %v", f.filed)
	}
	merges, _ := f.filed[0]["merges"].([]any)
	if len(merges) != 1 {
		t.Fatalf("only groups of two or more offered items go: %v", f.filed[0])
	}
	m := merges[0].(map[string]any)
	if ids := m["ids"].([]any); len(ids) != 2 || m["title"] != "Stripe checkout and seats" || m["description"] != "Paying for seats." {
		t.Errorf("the offered ids, tidied title: %v", m)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), `"duplicates"`) {
		t.Error("with two open items, the schema asks for merges")
	}
}

func TestChecklistOffersDescriptionsAndAsksForOne(t *testing.T) {
	job := testJob
	job.Items = []checklistItem{{ID: testJob.Items[0].ID, Title: "Stripe checkout", Description: "Pay for seats.",
		Sessions: []string{"x"}}}
	if !strings.Contains(checklistInput(job), `"description":"Pay for seats."`) {
		t.Error("the AI reads each open item's description")
	}
	if strings.Contains(checklistInput(testJob), `"description"`) {
		t.Error("and none for an item without one")
	}
	var schema struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal([]byte(checklistSchema(testJob)), &schema)
	if !slices.Contains(schema.Required, "description") {
		t.Errorf("the answer must have a description: %v", schema.Required)
	}
	if got := tidyDescription(strings.Repeat("ab ", 200)); len([]rune(got)) != 300 {
		t.Errorf("cut to 300 characters: %d", len([]rune(got)))
	}
}

func TestChecklistAsksForMergesOnlyWithTwoItems(t *testing.T) {
	if strings.Contains(checklistSchema(testJob), `"duplicates"`) {
		t.Error("one open item has nothing to merge with")
	}
}

func TestChecklistLogsEachSort(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakeClaude(t, `printf '{"structured_output":{"item":"new","title":"Seat webhook","description":"Keeps seats in step."},"modelUsage":{"claude-opus-9":{}}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 {
		t.Fatalf("filed: %v", f.filed)
	}
	sw, _ := f.filed[0]["sorted_with"].(map[string]any)
	if sw["tool"] != "claude" || sw["model"] != "claude-opus-9" || sw["decision"] != "new" || sw["version"] == nil {
		t.Errorf("the server is told how it was sorted: %v", sw)
	}
	log, _ := os.ReadFile(filepath.Join(configDir(), "checklist.log"))
	for _, want := range []string{"claude/s1", `"Webhook for subscription updates"`, "via claude (claude-opus-9)", `new item "Seat webhook": Keeps seats in step.`} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the log says %q: %s", want, log)
		}
	}
}

func TestChecklistLogsWhyItFailed(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakeClaude(t, `printf '{"is_error":true,"result":"Invalid API key · Please run /login"}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["title"] != nil {
		t.Errorf("only the failure is sent: %v", f.filed)
	}
	log, _ := os.ReadFile(filepath.Join(configDir(), "checklist.log"))
	for _, want := range []string{"no answer: claude: error: Invalid API key", "codex: not installed"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the log says %q: %s", want, log)
		}
	}
	var warned []string
	doctorChecklist(cfg, func(string, ...any) {}, func(f string, a ...any) { warned = append(warned, fmt.Sprintf(f, a...)) })
	if len(warned) != 1 || !strings.Contains(warned[0], "latest sort failed") {
		t.Errorf("doctor points it out: %v", warned)
	}
}

func TestWatcherSortsWaitingSessions(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	fakeClaude(t, `printf '{"structured_output":{"item":"new","title":"Seat webhook","description":"Keeps seats in step."}}'`)
	t.Setenv("AGENTPING_TOKEN", "tok")
	flushes := 0
	old := startFlush
	startFlush = func() { flushes++; runChecklistJobs(cfg, "tok") }
	t.Cleanup(func() { startFlush = old })
	f.pending = []checklistJob{testJob}

	w := newWatcher(time.Now())
	w.cfg = cfg
	now := time.Now()
	w.checkChecklistJobs(now)
	if flushes != 1 || len(f.filed) != 1 || f.filed[0]["title"] != "Seat webhook" {
		t.Fatalf("a waiting session is sorted without an alert: flushes=%d filed=%v", flushes, f.filed)
	}
	w.checkChecklistJobs(now.Add(time.Minute))
	if flushes != 1 {
		t.Error("the server isn't asked again within checklistJobsEvery")
	}
	w.checkChecklistJobs(now.Add(checklistJobsEvery))
	if flushes != 1 {
		t.Error("and with nothing waiting, no flush starts")
	}
}

func TestChecklistSortSaysWhetherTheItemLooksDone(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	_, argsFile := fakeClaude(t, `printf '{"structured_output":{"item":"11111111-1111-1111-1111-111111111111","title":"x","description":"","done":true,"done_reason":" Checkout works\\nand tests pass. "}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["done"] != true || f.filed[0]["done_reason"] != "Checkout works and tests pass." {
		t.Errorf("the sort carries the AI's done suggestion: %v", f.filed)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), `"done"`) {
		t.Errorf("the schema asks whether it looks done: %s", args)
	}

	f.filed = nil
	fakeClaude(t, `printf '{"structured_output":{"item":"skip","title":"","description":"","done":true,"done_reason":"x"}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || f.filed[0]["done"] != nil {
		t.Errorf("a skipped session suggests nothing: %v", f.filed)
	}
}

func TestChecklistReviewSuggestsDone(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	dir, argsFile := fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '{"structured_output":{"done":true,"reason":"Seats sync with Stripe and the tests pass."}}'`)
	item := testJob.Items[0]
	review := checklistJob{Kind: "review", Item: &item, Tool: "claude", SessionID: "s1", Project: "kita",
		Label: "Webhook for subscription updates", Summary: "Done: webhook deployed"}
	saveChecklistJob(&review)
	saveChecklistJob(&testJob) // a sort for the same session doesn't overwrite the review
	if jobs, _ := filepath.Glob(filepath.Join(checklistDir(), "*.json")); len(jobs) != 2 {
		t.Fatalf("both jobs kept: %v", jobs)
	}
	_ = os.Remove(filepath.Join(checklistDir(), func() string {
		jobs, _ := filepath.Glob(filepath.Join(checklistDir(), "*.json"))
		for _, j := range jobs {
			if b, _ := os.ReadFile(j); !strings.Contains(string(b), `"review"`) {
				return filepath.Base(j)
			}
		}
		return ""
	}()))
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 0 {
		t.Errorf("a review files nothing: %v", f.filed)
	}
	if len(f.suggested) != 1 || f.suggested[0]["done"] != true || f.suggested[0]["session_id"] != "s1" ||
		f.suggested[0]["reason"] != "Seats sync with Stripe and the tests pass." {
		t.Errorf("the suggestion is sent: %v", f.suggested)
	}
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if !strings.Contains(string(stdin), "Stripe checkout for team seats") || !strings.Contains(string(stdin), "webhook deployed") {
		t.Errorf("the AI reads the item and the session: %s", stdin)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), "only the developer checks items off") || !strings.Contains(string(args), "--tools\n\n") {
		t.Errorf("asked with the review prompt, no tools: %s", args)
	}
	log, _ := os.ReadFile(filepath.Join(configDir(), "checklist.log"))
	if !strings.Contains(string(log), "looks done: Seats sync") {
		t.Errorf("logged: %s", log)
	}
}

func TestChecklistReviewNotDoneAndFailures(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	item := testJob.Items[0]
	review := checklistJob{Kind: "review", Item: &item, Tool: "claude", SessionID: "s1", Label: "x"}
	fakeClaude(t, `printf '{"structured_output":{"done":false,"reason":"Tests still fail."}}'`)
	saveChecklistJob(&review)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || f.suggested[0]["done"] != false || f.suggested[0]["reason"] != nil {
		t.Errorf("not done is sent, without a reason: %v", f.suggested)
	}
	f.suggested = nil
	fakeClaude(t, `printf '{"is_error":true,"result":"Invalid API key"}'`)
	saveChecklistJob(&review)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 0 {
		t.Errorf("no answer, nothing sent: %v", f.suggested)
	}
	unknown := checklistJob{Kind: "later", Tool: "claude", SessionID: "s2", Label: "x"}
	saveChecklistJob(&unknown)
	runChecklistJobs(cfg, "tok")
	if len(f.filed)+len(f.suggested) != 0 {
		t.Errorf("a kind this CLI doesn't know is left alone: %v %v", f.filed, f.suggested)
	}
}

func TestChecklistGivesTheAIThePersonsNote(t *testing.T) {
	item := checklistItem{ID: testJob.Items[0].ID, Title: "Stripe checkout", Note: "Test on Windows first.",
		Sessions: []string{"x"}}
	job := testJob
	job.Items = []checklistItem{item}
	if !strings.Contains(checklistInput(job), `"note":"Test on Windows first."`) {
		t.Error("a sort reads each open item's note")
	}
	if strings.Contains(checklistInput(testJob), `"note"`) {
		t.Error("and none for an item without one")
	}
	review := testJob
	review.Kind, review.Item = "review", &item
	if !strings.Contains(checklistReviewInput(review), `"note":"Test on Windows first."`) {
		t.Error("a review reads the item's note")
	}
	var got checklistJob
	_ = json.Unmarshal([]byte(`{"kind":"review","item":{"id":"i","title":"t","note":"n","sessions":[]}}`), &got)
	if got.Item == nil || got.Item.Note != "n" {
		t.Errorf("the job from the server carries it: %+v", got.Item)
	}
}

func TestChecklistReviewMovesOn(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	item := testJob.Items[0]
	other := checklistItem{ID: "22222222-2222-2222-2222-222222222222", Title: "Invoice emails", Sessions: []string{}}
	review := checklistJob{Kind: "review", Item: &item, Items: []checklistItem{other}, Tool: "claude", SessionID: "s1",
		Project: "kita", Label: "x"}
	run := func(answer string) map[string]any {
		t.Helper()
		f.suggested = nil
		fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '%s' '{"structured_output":`+answer+`}'`)
		saveChecklistJob(&review)
		runChecklistJobs(cfg, "tok")
		if len(f.suggested) != 1 {
			t.Fatalf("one answer sent for %s: %v", answer, f.suggested)
		}
		return f.suggested[0]
	}

	got := run(`{"work":"new","title":"  CSV export. ","description":"Exports alerts\nas CSV.","done":true,"reason":"Checkout works."}`)
	if mv, _ := got["move"].(map[string]any); mv["title"] != "CSV export" || mv["description"] != "Exports alerts as CSV." ||
		got["done"] != true || got["reason"] != "Checkout works." {
		t.Errorf("moved on to new work, and the item left looks done: %v", got)
	}
	if got := run(`{"work":"22222222-2222-2222-2222-222222222222","title":"","description":"","done":false,"reason":"x"}`); got["move"] == nil ||
		got["move"].(map[string]any)["item_id"] != other.ID {
		t.Errorf("moved on to another open item: %v", got)
	}
	for _, stays := range []string{
		`{"work":"same","title":"","description":"","done":false,"reason":"x"}`,
		`{"work":"33333333-3333-3333-3333-333333333333","title":"","description":"","done":false,"reason":"x"}`,
		`{"work":"new","title":"","description":"","done":false,"reason":"x"}`,
		`{"done":false,"reason":"an older answer without work"}`,
	} {
		if got := run(stays); got["move"] != nil {
			t.Errorf("stays on its item for %s: %v", stays, got)
		}
	}
	// A checked item: only whether the session moved on matters, never a done suggestion.
	checked := item
	checked.Checked = true
	review.Item = &checked
	if got := run(`{"work":"same","title":"","description":"","done":true,"reason":"Done."}`); got["done"] != false {
		t.Errorf("no done suggestion for a checked item: %v", got)
	}
	if !strings.Contains(checklistReviewInput(review), `"checked":true`) ||
		!strings.Contains(checklistReviewInput(review), `"other_open_items":[{"id":"22222222`) {
		t.Errorf("the AI reads that it's checked and the other open items: %s", checklistReviewInput(review))
	}
	log, _ := os.ReadFile(filepath.Join(configDir(), "checklist.log"))
	if !strings.Contains(string(log), `moved on to new work "CSV export"`) {
		t.Errorf("logged: %s", log)
	}
}

func TestChecklistSendsTags(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	_, argsFile := fakeClaude(t, `printf '{"structured_output":{"item":"11111111-1111-1111-1111-111111111111","title":"x","description":"","done":false,"done_reason":"","tags":["release"," Verify ","urgent","release"]}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if len(f.filed) != 1 || fmt.Sprint(f.filed[0]["tags"]) != "[release verify]" {
		t.Errorf("the sort sends the known tags, once each: %v", f.filed)
	}
	args, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(args), `"tags"`) || !strings.Contains(string(args), `"verify": it's built`) {
		t.Errorf("the schema and prompt ask for tags: %s", args)
	}

	// An answer with no tags sends an empty list, so the AI's earlier tags come off; one without the field, nothing.
	f.filed = nil
	fakeClaude(t, `printf '{"structured_output":{"item":"11111111-1111-1111-1111-111111111111","title":"x","description":"","tags":[]}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if tags, ok := f.filed[0]["tags"].([]any); !ok || len(tags) != 0 {
		t.Errorf("no tags is an empty list: %v", f.filed)
	}
	f.filed = nil
	fakeClaude(t, `printf '{"structured_output":{"item":"skip","title":"","description":"","tags":["verify"]}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")
	if _, ok := f.filed[0]["tags"]; ok {
		t.Errorf("a skipped session tags nothing: %v", f.filed)
	}

	// The review sends them too.
	fakeClaude(t, `printf '{"structured_output":{"work":"same","done":true,"reason":"Works.","tags":["verify"]}}'`)
	item := testJob.Items[0]
	saveChecklistJob(&checklistJob{Kind: "review", Item: &item, Tool: "claude", SessionID: "s1", Project: "kita"})
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || fmt.Sprint(f.suggested[0]["tags"]) != "[verify]" {
		t.Errorf("the review sends tags: %v", f.suggested)
	}
}

// fakeStripeKey is split so secret scanners (GitHub push protection) don't take it for a real key.
var fakeStripeKey = "sk_" + "live_abcdefghijklmnopqrstuvwx"
