package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A session where Claude Code asked the person to decide (AskUserQuestion) or to approve a plan (ExitPlanMode) shows
// that in what the checklist's AI reads, with the answers; without it the AI saw only the prompt and skipped the work.
func TestSessionDigestKeepsQuestionsAndPlans(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dir := filepath.Join(claudeProjectsDir(), "p")
	os.MkdirAll(dir, 0o700)
	lines := []string{
		`{"type":"user","message":{"content":"add dark mode to settings"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/x"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"FILE CONTENTS"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"q1","name":"AskUserQuestion","input":{"questions":[{"question":"Follow the system setting?","header":"Mode","multiSelect":false,"options":[{"label":"System","description":"d"},{"label":"Manual switch","description":"d"}]}]}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1","content":"Your questions have been answered: \"Follow the system setting?\"=\"Manual switch\". You can now continue."}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"p1","name":"ExitPlanMode","input":{"plan":"# Plan\nAdd a theme switch to Settings.","planFilePath":"/p.md"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"p1","content":"User has approved your plan. You can now start coding.\n## Approved Plan:\n# Plan"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Building it now."}]}}`,
	}
	os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")), 0o600)
	d := sessionDigest("claude", "s")
	for _, want := range []string{
		"Person: add dark mode to settings",
		"Assistant: (asking the person to decide) Follow the system setting? Options: System; Manual switch.",
		`Person: (answer) Your questions have been answered: "Follow the system setting?"="Manual switch".`,
		"Assistant: (plan, asking the person to approve it before starting) # Plan Add a theme switch to Settings.",
		"Person: (approved the plan)",
		"Assistant: Building it now.",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("digest has %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, "FILE CONTENTS") || strings.Contains(d, "Approved Plan") {
		t.Errorf("but no other tool output: %s", d)
	}
	if p := sessionPromptList("claude", "s"); len(p) != 1 || p[0].Text != "add dark mode to settings" {
		t.Errorf("answers aren't prompts: %+v", p)
	}
	if n := sessionPrompts("claude", "s"); n != 1 {
		t.Errorf("nor counted as prompts: %d", n)
	}
}

func TestChecklistReviewRewritesTheDescriptionOnceDecided(t *testing.T) {
	f, cfg := newFakeChecklistServer(t)
	noCodex(t)
	item := testJob.Items[0]
	review := checklistJob{Kind: "review", Item: &item, Tool: "claude", SessionID: "s1", Label: "x"}
	fakeClaude(t, `printf '{"structured_output":{"work":"same","title":"","description":"Team seats paid monthly only, through Stripe Checkout.","done":false,"reason":"Building it.","tags":[]}}'`)
	saveChecklistJob(&review)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || f.suggested[0]["description"] != "Team seats paid monthly only, through Stripe Checkout." {
		t.Errorf("the new description is sent: %v", f.suggested)
	}

	f.suggested = nil
	same := review
	sameItem := item
	sameItem.Description = "Team seats paid monthly only, through Stripe Checkout."
	same.Item = &sameItem
	saveChecklistJob(&same)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || f.suggested[0]["description"] != nil {
		t.Errorf("an unchanged description isn't sent: %v", f.suggested)
	}

	f.suggested = nil
	checked := review
	checkedItem := item
	checkedItem.Checked = true
	checked.Item = &checkedItem
	saveChecklistJob(&checked)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || f.suggested[0]["description"] != nil {
		t.Errorf("nor one for a checked item: %v", f.suggested)
	}

	f.suggested = nil
	fakeClaude(t, `printf '{"structured_output":{"work":"new","title":"CSV export","description":"Exports alerts as CSV.","done":true,"reason":"Seats work.","tags":[]}}'`)
	saveChecklistJob(&review)
	runChecklistJobs(cfg, "tok")
	if len(f.suggested) != 1 || f.suggested[0]["description"] != nil || f.suggested[0]["move"] == nil {
		t.Errorf("a move's description is the new item's, not this one's: %v", f.suggested)
	}
}
