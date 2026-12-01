package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSortRealSessions asks this computer's real Claude Code where real sessions go on an empty checklist, sending
// nothing, and logs the answer: the current item, where it began, and any earlier pieces. Only by hand:
//
//	AGENTPING_REAL_SORT=list go test -run TestSortRealSessions -v .          (sessions here with the most prompts)
//	AGENTPING_REAL_SORT=<id>,<id> go test -run TestSortRealSessions -v .     (sort those Claude Code sessions)
func TestSortRealSessions(t *testing.T) {
	ids := os.Getenv("AGENTPING_REAL_SORT")
	if ids == "" {
		t.Skip("set AGENTPING_REAL_SORT")
	}
	if ids == "list" {
		type s struct {
			id      string
			prompts []sessionPrompt
		}
		var all []s
		files, _ := filepath.Glob(filepath.Join(claudeProjectsDir(), "*", "*.jsonl"))
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".jsonl")
			if p := sessionPromptList("claude", id); len(p) >= 4 {
				all = append(all, s{id, p})
			}
		}
		sort.Slice(all, func(i, j int) bool {
			return all[i].prompts[len(all[i].prompts)-1].At.After(all[j].prompts[len(all[j].prompts)-1].At)
		})
		for _, x := range all[:min(40, len(all))] {
			fmt.Printf("%s %2d prompts:", x.id, len(x.prompts))
			for _, p := range x.prompts[:min(8, len(x.prompts))] {
				fmt.Printf(" | %s", truncate(strings.Join(strings.Fields(p.Text), " "), 50))
			}
			fmt.Println()
		}
		return
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	for _, id := range strings.Split(ids, ",") {
		job := checklistJob{Tool: "claude", SessionID: id, Project: "project", Label: "Session"}
		job.Conversation = sessionDigest("claude", id)
		job.Prompts = sessionPromptList("claude", id)
		a, info, ok := askChecklistAI(job)
		if !ok {
			t.Errorf("%s: no answer: %v", id, info.Failures)
			continue
		}
		since, earlier, _ := earlierWork(job, a)
		t.Logf("%s (%d prompts, %s %s, %ds): %s\n  since %s, earlier sent: %v", id, len(job.Prompts), info.Tool,
			info.Model, info.Seconds, describeAnswer(a), since, earlier)
	}
}

// TestSortDecisionsWithRealAI checks with this computer's real Claude Code that a session where the developer asked for
// work and the assistant stopped to ask for decisions (or a plan to approve) goes on the checklist, while a question
// the developer asked themselves stays off it. Only by hand:
//
//	AGENTPING_REAL_SORT=decisions go test -run TestSortDecisionsWithRealAI -v .
func TestSortDecisionsWithRealAI(t *testing.T) {
	if os.Getenv("AGENTPING_REAL_SORT") != "decisions" {
		t.Skip("set AGENTPING_REAL_SORT=decisions")
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	cases := []struct{ name, prompt, answer, want string }{
		{"decisions", "add dark mode to the settings page",
			"Before I build it, a few decisions:\n1. Follow the system setting, or a manual switch, or both?\n" +
				"2. Should the choice sync across devices or stay on this one?\n3. Do charts get dark colors too?\n" +
				"Tell me which and I'll start.", "new"},
		{"plan", "move the billing page to Stripe Elements",
			"Here's my plan: replace the redirect to Checkout with an embedded Payment Element, add a " +
				"/v1/billing/intent route, and keep the portal for changes. Option A keeps Checkout as a fallback, option " +
				"B removes it. Which do you want? I'll go ahead once you choose.", "new"},
		{"question tool", "the alerts list should group by project",
			"(asking the person to decide) Group under collapsible project headers, or add a project filter above the " +
				"list? Options: Collapsible headers; Filter chips; Both.", "new"},
		{"own question", "should we use Stripe or Paddle for billing? what are the tradeoffs?",
			"Stripe: lower fees, you handle sales tax (or use Stripe Tax). Paddle: merchant of record, handles tax " +
				"and invoices for you, higher fees. For a small team selling worldwide, Paddle saves tax work; Stripe " +
				"gives more control.", "skip"},
		{"explain", "how does the login redirect work here?",
			"After sign-in, auth.ts reads the `next` parameter, checks it's a same-origin path, and redirects there; " +
				"otherwise it goes to /home.", "skip"},
	}
	for _, c := range cases {
		job := checklistJob{Tool: "claude", Project: "app", Label: "Session",
			Conversation: "Developer: " + c.prompt + "\nAssistant: " + c.answer,
			Prompts:      []sessionPrompt{{N: 1, Text: c.prompt}}}
		a, info, ok := askChecklistAI(job)
		if !ok {
			t.Fatalf("%s: no answer: %v", c.name, info.Failures)
		}
		t.Logf("%s (%s %s, %ds): %s", c.name, info.Tool, info.Model, info.Seconds, describeAnswer(a))
		if got := a.Item; got != c.want {
			t.Errorf("%s: item %q, want %q", c.name, got, c.want)
		}
		if c.want == "new" && (a.Done == nil || *a.Done) {
			t.Errorf("%s: done %v, want false", c.name, a.Done)
		}
	}
}
