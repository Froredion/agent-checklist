package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A long session that did separate pieces of work: the AI reads every prompt, whole, and its earlier pieces are sent
// with the times their first prompts were typed.
func TestChecklistFilesALongSessionsEarlierWork(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	dir := filepath.Join(claudeProjectsDir(), "-Users-me-kita")
	os.MkdirAll(dir, 0o700)
	long := "Fix the login redirect loop on Safari. " + strings.Repeat("Here is the log line. ", 200)
	log := strings.Join([]string{
		`{"type":"user","timestamp":"2026-11-24T10:00:00.000Z","message":{"content":"` + long + `"}}`,
		`{"type":"assistant","timestamp":"2026-11-24T10:05:00.000Z","message":{"content":[{"type":"text","text":"Fixed."}]}}`,
		`{"type":"user","timestamp":"2026-11-24T10:10:00.000Z","message":{"content":"it still loops on iOS"}}`,
		`{"type":"user","timestamp":"2026-11-24T11:00:00.000Z","message":{"content":"now add CSV export of alerts"}}`,
		`{"type":"user","timestamp":"2026-11-24T12:00:00.000Z","message":{"content":"next: dark mode for settings"}}`,
	}, "\n")
	os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(log), 0o600)
	stdinDir, _ := fakeClaude(t, `cat > "$(dirname "$0")/stdin"
printf '%s' '{"structured_output":{"item":"new","title":"Dark mode for settings","description":"A dark settings screen.",
"current_from_prompt":4,"earlier":[
 {"item":"new","title":"Safari login redirect loop","description":"Stops the loop.","first_prompt":1,"done":true,"done_reason":"Fixed on iOS too."},
 {"item":"11111111-1111-1111-1111-111111111111","title":"","description":"","first_prompt":3,"done":false,"done_reason":"x"},
 {"item":"new","title":"Out of order","description":"","first_prompt":2,"done":false,"done_reason":""},
 {"item":"new","title":"After the current work","description":"","first_prompt":4,"done":false,"done_reason":""}]}}'`)
	saveChecklistJob(&testJob)
	runChecklistJobs(cfg, "tok")

	stdin, _ := os.ReadFile(filepath.Join(stdinDir, "stdin"))
	if !strings.Contains(string(stdin), `"prompts":[{"n":1,"text":"Fix the login`) ||
		!strings.Contains(string(stdin), strings.Repeat("Here is the log line. ", 199)+"Here is the log line.") {
		t.Errorf("the AI reads every prompt, numbered and whole: %.400s", stdin)
	}
	if len(f.filed) != 1 {
		t.Fatalf("one answer sent: %v", f.filed)
	}
	got := f.filed[0]
	if got["title"] != "Dark mode for settings" || got["since"] != "2026-11-24T12:00:00Z" {
		t.Errorf("the current work, from its first prompt's time: %v", got)
	}
	earlier, _ := got["earlier"].([]any)
	if len(earlier) != 2 {
		t.Fatalf("two pieces line up (out of order and after the current work are left out): %v", got["earlier"])
	}
	first, second := earlier[0].(map[string]any), earlier[1].(map[string]any)
	if first["title"] != "Safari login redirect loop" || first["from"] != "2026-11-24T10:00:00Z" || first["done"] != true ||
		first["done_reason"] != "Fixed on iOS too." {
		t.Errorf("a new piece, done: %v", first)
	}
	if second["item_id"] != "11111111-1111-1111-1111-111111111111" || second["from"] != "2026-11-24T11:00:00Z" ||
		second["done"] != false || second["done_reason"] != nil {
		t.Errorf("an open item's piece, not done: %v", second)
	}
	// Which turns' alerts each piece keeps, named as the hook names them (the prompt's time), so alerts that reached the
	// server late still land on the right item.
	if fmt.Sprint(first["turns"]) != "[2026-11-24T10:00:00Z 2026-11-24T10:10:00Z]" ||
		fmt.Sprint(second["turns"]) != "[2026-11-24T11:00:00Z]" ||
		fmt.Sprint(got["current_turns"]) != "[2026-11-24T12:00:00Z]" {
		t.Errorf("turns per piece: %v / %v / current %v", first["turns"], second["turns"], got["current_turns"])
	}
}

func TestEarlierWorkNeedsALaterCurrentStart(t *testing.T) {
	job := testJob
	job.Prompts = []sessionPrompt{{N: 1}, {N: 2}}
	a := checklistAnswer{Item: "new", Title: "X", CurrentFrom: 1,
		Earlier: []checklistEarlier{{Item: "new", Title: "Y", FirstPrompt: 1}}}
	if since, e, _ := earlierWork(job, a); since != "" || e != nil {
		t.Errorf("current work from prompt 1 leaves nothing before it: %q %v", since, e)
	}
	a.CurrentFrom = 2
	if since, e, _ := earlierWork(job, a); since != "" || e != nil {
		t.Errorf("prompts without times send nothing: %q %v", since, e)
	}
	a.CurrentFrom, a.Item = 9, "skip"
	if _, e, _ := earlierWork(job, a); e != nil {
		t.Errorf("nor a prompt that isn't there, or a skip: %v", e)
	}
}

// Codex names a turn by the id in its log's task_started line, which comes just before the prompt.
func TestSessionPromptListNamesCodexTurns(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := filepath.Join(codexSessionsDir(), "2026", "11", "24")
	os.MkdirAll(dir, 0o700)
	log := strings.Join([]string{
		`{"timestamp":"2026-11-24T10:00:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-a"}}`,
		`{"timestamp":"2026-11-24T10:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"first ask"}]}}`,
		`{"timestamp":"2026-11-24T10:05:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-b"}}`,
		`{"timestamp":"2026-11-24T10:05:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"second ask"}]}}`,
	}, "\n")
	os.WriteFile(filepath.Join(dir, "rollout-2026-11-24T10-00-00-thread1.jsonl"), []byte(log), 0o600)
	got := sessionPromptList("codex", "thread1")
	if len(got) != 2 || got[0].Turn != "turn-a" || got[1].Turn != "turn-b" || got[1].Text != "second ask" {
		t.Errorf("each prompt with its turn: %+v", got)
	}
}
