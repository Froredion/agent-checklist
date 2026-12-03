package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeElsewhere answers for the server and records what would show on the screen.
type fakeElsewhere struct {
	asked   int
	cursor  string   // the cursor of the last question
	shown   []string // what the last question said is showing
	answer  elsewhereAnswer
	fail    bool
	showing map[string]desktopAlert
}

func newFakeElsewhere(t *testing.T) *fakeElsewhere {
	f := &fakeElsewhere{showing: map[string]desktopAlert{}}
	oldAsk, oldShow, oldRemove := askElsewhere, showElsewhere, removeElsewhere
	askElsewhere = func(_ Config, cursor string, shown []string) (elsewhereAnswer, bool) {
		f.asked++
		f.cursor, f.shown = cursor, shown
		return f.answer, !f.fail
	}
	showElsewhere = func(a desktopAlert) { f.showing[a.ID] = a }
	removeElsewhere = func(id string) { delete(f.showing, id) }
	t.Cleanup(func() { askElsewhere, showElsewhere, removeElsewhere = oldAsk, oldShow, oldRemove })
	return f
}

func TestElsewhereShowsAndRemoves(t *testing.T) {
	now := time.Now()
	w, out := testWatcher(t, now)
	f := newFakeElsewhere(t)

	f.answer = elsewhereAnswer{Cursor: "c1", PollS: 15}
	w.checkElsewhere(now)
	if f.asked != 1 || f.cursor != "" || len(f.showing) != 0 {
		t.Fatalf("the first question has no cursor and shows nothing: %+v", f)
	}

	took := 742
	f.answer = elsewhereAnswer{Cursor: "c2", PollS: 15, Alerts: []elsewhereAlert{
		{ID: "e1", Type: "finished", Tool: "claude", Machine: "mac-1", Project: "web", SessionLabel: "Fix login",
			SessionNote: "for launch", Summary: "All green", DurationS: &took, App: "iTerm",
			Link: "https://claude.ai/code/session_01abc"},
		{ID: "e2", Type: "needs_input", Tool: "codex", Machine: "PC", Link: "claude://code/continue?session=local_1"},
	}}
	now = now.Add(15 * time.Second)
	w.checkElsewhere(now)
	if f.cursor != "c1" {
		t.Fatalf("the cursor goes back as it came: %q", f.cursor)
	}
	a := f.showing[elsewhereID("e1")]
	if a.Title != "✅ mac-1 finished" || a.Subtitle != "web · Claude Code in iTerm" ||
		a.Body != "Fix login\n📝 for launch\nAll green\nTook 12m 22s" ||
		a.Link != "https://claude.ai/code/session_01abc" || a.Bundle != "" || a.Clicked != "" {
		t.Fatalf("e1: %+v", a)
	}
	b := f.showing[elsewhereID("e2")]
	if b.Title != "⏳ PC needs you" || b.Subtitle != "Codex" || b.Link != "" || b.Bundle != agentPingAppBundle {
		t.Fatalf("an app link points into the other computer, so a click opens Agent Checklist instead: %+v", b)
	}

	// The cursor overlaps: the same alert again doesn't show twice. One handled elsewhere goes.
	delete(f.showing, elsewhereID("e1")) // the user clicked it away
	f.answer = elsewhereAnswer{Cursor: "c3", PollS: 15, Alerts: f.answer.Alerts[:1], Gone: []string{"e2", "unknown"}}
	now = now.Add(15 * time.Second)
	w.checkElsewhere(now)
	slices.Sort(f.shown)
	if strings.Join(f.shown, ",") != "e1,e2" {
		t.Fatalf("it says what it shows: %v", f.shown)
	}
	if len(f.showing) != 0 {
		t.Fatalf("e1 isn't shown again and e2 is taken away: %+v", f.showing)
	}
	if st := loadElsewhere(); st.Cursor != "c3" || len(st.Shown) != 1 || st.Shown["e1"] == 0 {
		t.Fatalf("state: %+v", st)
	}
	if len(*out) != 0 {
		t.Fatalf("nothing is sent or resolved from here: %v", *out)
	}
}

func TestElsewhereAsksAsOftenAsTold(t *testing.T) {
	now := time.Now()
	w, _ := testWatcher(t, now)
	f := newFakeElsewhere(t)
	f.answer = elsewhereAnswer{Cursor: "c1", PollS: 600}

	w.checkElsewhere(now)
	w.checkElsewhere(now.Add(time.Minute))
	if f.asked != 1 {
		t.Fatalf("an account with no other computer asks rarely: %d", f.asked)
	}
	w.checkElsewhere(now.Add(10 * time.Minute))
	if f.asked != 2 {
		t.Fatalf("again once the wait is over: %d", f.asked)
	}

	// A failed question keeps the cursor, so nothing sent meanwhile is missed.
	f.fail, f.answer = true, elsewhereAnswer{}
	w.checkElsewhere(now.Add(20 * time.Minute))
	if st := loadElsewhere(); st.Cursor != "c1" {
		t.Fatalf("cursor after a failure: %q", st.Cursor)
	}
}

func TestElsewhereSurvivesRestartAndTurnsOff(t *testing.T) {
	now := time.Now()
	w, _ := testWatcher(t, now)
	f := newFakeElsewhere(t)
	saveElsewhere(elsewhereState{Cursor: "c1", Shown: map[string]int64{
		"e1": now.Add(-time.Hour).Unix(), "old": now.Add(-8 * 24 * time.Hour).Unix()}})
	f.showing[elsewhereID("e1")], f.showing[elsewhereID("old")] = desktopAlert{}, desktopAlert{}

	f.answer = elsewhereAnswer{Cursor: "c2", PollS: 15}
	w.checkElsewhere(now)
	if f.cursor != "c1" || strings.Join(f.shown, ",") != "e1" {
		t.Fatalf("a new watcher carries on from the file, without what's too old to still be there: %q %v", f.cursor, f.shown)
	}
	if _, ok := f.showing[elsewhereID("old")]; ok {
		t.Fatal("a week-old notification goes")
	}

	w.forgetElsewhere()
	if len(f.showing) != 0 {
		t.Fatalf("turned off, what shows is taken away: %+v", f.showing)
	}
	if _, err := os.Stat(elsewherePath()); err == nil {
		t.Fatal("and turning it on again starts from then")
	}
	w.forgetElsewhere() // nothing to do, and nothing to trip over
}

// The real askElsewhere against what the Worker's /v1/alerts/elsewhere sends (services/api/test/phase1.mjs checks
// that end).
func TestAskElsewhereReadsTheReply(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	var path, auth, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		path, auth, body = r.URL.Path, r.Header.Get("Authorization"), string(b)
		w.Write([]byte(`{"cursor":"2026-11-21T10:00:00+00:00","poll_s":15,"gone":["g1"],"alerts":[{"id":"e1",
			"type":"finished","tool":"claude","machine":"mac-1","project":"web","session_label":null,"session_note":null,
			"summary":"Done","duration_s":61,"app":null,"link":null,"created_s":1795255200}]}`))
	}))
	defer srv.Close()

	got, ok := askElsewhere(Config{URL: srv.URL}, "c0", []string{"g1"})
	if !ok || got.Cursor != "2026-11-21T10:00:00+00:00" || got.PollS != 15 || len(got.Gone) != 1 || len(got.Alerts) != 1 ||
		got.Alerts[0].Machine != "mac-1" || got.Alerts[0].DurationS == nil || *got.Alerts[0].DurationS != 61 {
		t.Fatalf("reply: %v %+v", ok, got)
	}
	if want := `{"shown":["g1"],"since":"c0"}`; path != "/v1/alerts/elsewhere" || auth != "Bearer pb_m_test" || body != want {
		t.Fatalf("request: %s %s %s", path, auth, body)
	}
	if _, ok := askElsewhere(Config{URL: srv.URL + "/nowhere\x00"}, "", nil); ok {
		t.Fatal("a failed request isn't an answer")
	}
}
