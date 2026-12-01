package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestReviewMovedOnWithRealAI asks this computer's real Claude Code (or Codex) the review question about made-up
// sessions, sending nothing. Only by hand: AGENTPING_REAL_REVIEW=1 go test -run TestReviewMovedOnWithRealAI -v
func TestReviewMovedOnWithRealAI(t *testing.T) {
	if os.Getenv("AGENTPING_REAL_REVIEW") == "" {
		t.Skip("set AGENTPING_REAL_REVIEW=1")
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	item := checklistItem{ID: "11111111-1111-1111-1111-111111111111", Title: "Stripe checkout for team seats",
		Description: "Lets a team's buyer pay for seats with Stripe Checkout.", Sessions: []string{"Seat checkout"}}
	other := checklistItem{ID: "22222222-2222-2222-2222-222222222222", Title: "Dark mode for settings",
		Description: "A dark theme for the settings screen.", Sessions: []string{"Dark mode"}}
	cases := []struct{ name, conversation, want string }{
		{"moved on to new work", "Developer: add Stripe checkout for team seats\nAssistant: Done. Checkout creates a " +
			"session per seat count; I tested it end to end with Stripe's test cards and the webhook updates seats.\n" +
			"Developer: great, thanks. Now let's add CSV export of the alert history from the settings page\n" +
			"Assistant: Added an Export CSV button in Settings that downloads every alert with its time, computer and " +
			"summary. Tested with 500 alerts.", "new"},
		{"moved on to an open item", "Developer: add Stripe checkout for team seats\nAssistant: Done and tested.\n" +
			"Developer: now make the settings screen dark mode\nAssistant: The settings screen follows the system " +
			"theme now, with dark colors for every row.", other.ID},
		{"a follow-up of the same work", "Developer: add Stripe checkout for team seats\nAssistant: Done and tested.\n" +
			"Developer: the checkout button is misaligned on mobile, fix it\nAssistant: Fixed the button's margin; it " +
			"lines up on a 375px screen now.", "same"},
		{"a quick question after", "Developer: add Stripe checkout for team seats\nAssistant: Done and tested.\n" +
			"Developer: what's the command to see git log one line?\nAssistant: git log --oneline", "same"},
	}
	for _, c := range cases {
		job := checklistJob{Kind: "review", Item: &item, Items: []checklistItem{other}, Tool: "claude", Project: "kita",
			Label: "Seat checkout", Conversation: c.conversation}
		var r checklistReview
		_, info, ok := askAI("claude", aiPrompt{system: checklistReviewSystem, schema: checklistReviewSchema,
			input: checklistReviewInput(job)}, func(out string) bool { return parseJSONAnswer(out, &r) == nil })
		if !ok {
			t.Fatalf("%s: no answer: %v", c.name, info.Failures)
		}
		t.Logf("%s (%s %s, %ds): %+v", c.name, info.Tool, info.Model, info.Seconds, r)
		if r.Work != c.want {
			t.Errorf("%s: work %q, want %q", c.name, r.Work, c.want)
		}
	}
}

// TestTagsWithRealAI asks this computer's real Claude Code which tags apply to made-up sessions, sending nothing.
// Only by hand: AGENTPING_REAL_REVIEW=1 go test -run TestTagsWithRealAI -v
func TestTagsWithRealAI(t *testing.T) {
	if os.Getenv("AGENTPING_REAL_REVIEW") == "" {
		t.Skip("set AGENTPING_REAL_REVIEW=1")
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	item := checklistItem{ID: "11111111-1111-1111-1111-111111111111", Title: "Push notification sound",
		Description: "Phone alerts play our own sound.", Sessions: []string{"Notification sound"}}
	cases := []struct{ name, conversation, want string }{
		{"verify", "Developer: give the push notifications our own sound\nAssistant: Done: the app bundles " +
			"agentping.wav and the server sends it. The Simulator can't play push sounds, so please try it on your " +
			"iPhone and tell me if you hear it.", "[verify]"},
		{"release", "Developer: give the push notifications our own sound\nAssistant: Done and tested on the " +
			"Simulator build; the server change is committed. It reaches users with the next app release and Worker " +
			"deploy, which I haven't done.", "[release]"},
		{"waiting", "Developer: give the push notifications our own sound\nAssistant: Built, released and submitted " +
			"as build 11. It's now waiting for Apple's App Review.", "[waiting]"},
		{"nothing", "Developer: give the push notifications our own sound\nAssistant: I'm halfway: the sound file " +
			"is made, now wiring it into the app config.", "[]"},
	}
	for _, c := range cases {
		job := checklistJob{Kind: "review", Item: &item, Tool: "claude", Project: "app", Label: "Notification sound",
			Conversation: c.conversation}
		var r checklistReview
		_, info, ok := askAI("claude", aiPrompt{system: checklistReviewSystem, schema: checklistReviewSchema,
			input: checklistReviewInput(job)}, func(out string) bool { return parseJSONAnswer(out, &r) == nil })
		if !ok {
			t.Fatalf("%s: no answer: %v", c.name, info.Failures)
		}
		t.Logf("%s (%s %s, %ds): %+v", c.name, info.Tool, info.Model, info.Seconds, r)
		if got := fmt.Sprint(knownTags(r.Tags)); got != c.want {
			t.Errorf("%s: tags %s, want %s", c.name, got, c.want)
		}
	}
}

// TestReviewDescribesTheDecisionWithRealAI checks with the real Claude Code that once the developer answers the
// assistant's question and the work goes on, the review rewrites an item's "still to decide" description to the choice,
// and leaves a description alone when nothing was decided. Only by hand:
//
//	AGENTPING_REAL_REVIEW=1 go test -run TestReviewDescribesTheDecisionWithRealAI -v .
func TestReviewDescribesTheDecisionWithRealAI(t *testing.T) {
	if os.Getenv("AGENTPING_REAL_REVIEW") == "" {
		t.Skip("set AGENTPING_REAL_REVIEW=1")
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	open := checklistItem{ID: "11111111-1111-1111-1111-111111111111", Title: "Dark mode for settings",
		Description: "Adds a dark theme to the settings page. Still to decide: follow the system setting or a manual switch.",
		Sessions:    []string{"Dark mode"}}
	decided := "Developer: add dark mode to the settings page\nAssistant: (asking the person to decide) Follow the " +
		"system setting, or a manual switch? Options: System; Manual switch; Both.\nPerson: (answer) Your questions have " +
		"been answered: \"Follow the system setting, or a manual switch?\"=\"Manual switch\".\nAssistant: Adding a " +
		"Dark mode switch to Settings, saved per device. Halfway: the theme colors are in, now the switch."
	settled := checklistItem{ID: open.ID, Title: open.Title, Sessions: open.Sessions,
		Description: "Adds a dark theme to the settings page with a manual switch, saved per device."}
	cases := []struct {
		name    string
		item    checklistItem
		convo   string
		rewrite bool
	}{
		{"decided", open, decided, true},
		{"nothing new", settled, decided + "\nPerson: also make the switch bigger\nAssistant: Made it bigger.", false},
	}
	for _, c := range cases {
		job := checklistJob{Kind: "review", Item: &c.item, Tool: "claude", Project: "app", Label: "Dark mode",
			Conversation: c.convo}
		var r checklistReview
		_, info, ok := askAI("claude", aiPrompt{system: checklistReviewSystem, schema: checklistReviewSchema,
			input: checklistReviewInput(job)}, func(out string) bool { return parseJSONAnswer(out, &r) == nil })
		if !ok {
			t.Fatalf("%s: no answer: %v", c.name, info.Failures)
		}
		d := reviewDescription(job, r)
		t.Logf("%s (%s %s, %ds): work %q, description %q", c.name, info.Tool, info.Model, info.Seconds, r.Work, d)
		if c.rewrite && (d == "" || !strings.Contains(strings.ToLower(d), "manual") || strings.Contains(strings.ToLower(d), "to decide")) {
			t.Errorf("%s: want the description rewritten to the choice, got %q", c.name, d)
		}
		if !c.rewrite && d != "" {
			t.Errorf("%s: want the description left alone, got %q", c.name, d)
		}
	}
}
