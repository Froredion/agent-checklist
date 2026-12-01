package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestLiveURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://pingback-api.example.dev":  "wss://pingback-api.example.dev/v1/live",
		"https://pingback-api.example.dev/": "wss://pingback-api.example.dev/v1/live",
		"http://127.0.0.1:8789":             "ws://127.0.0.1:8789/v1/live",
	} {
		if got := liveURL(in); got != want {
			t.Errorf("liveURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// A stand-in for the server's socket: checks the token, sends hints the test gives it, and hands back what the client
// sends.
type fakeLive struct {
	srv   *httptest.Server
	hints chan string
	got   chan string
	auth  chan string
}

func newFakeLive(t *testing.T, status int) *fakeLive {
	f := &fakeLive{hints: make(chan string, 4), got: make(chan string, 8), auth: make(chan string, 4)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.auth <- r.Header.Get("Authorization")
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		if r.URL.Path != "/v1/live" {
			w.WriteHeader(404)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		go func() {
			for {
				_, b, err := c.Read(ctx)
				if err != nil {
					return
				}
				f.got <- string(b)
			}
		}()
		c.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","id":"x"}`))
		for {
			select {
			case h := <-f.hints:
				if h == "CLOSE" {
					c.Close(websocket.StatusGoingAway, "bye")
					return
				}
				c.Write(ctx, websocket.MessageText, []byte(h))
			case <-ctx.Done():
				return
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestLiveSession(t *testing.T) {
	f := newFakeLive(t, 0)
	l := &liveClient{changed: make(chan []string, 16), relay: make(chan []string, 4)}
	done := make(chan struct{})
	go func() {
		l.session(Config{URL: f.srv.URL}, "pb_m_test")
		close(done)
	}()
	if a := <-f.auth; a != "Bearer pb_m_test" {
		t.Fatalf("authorization = %q", a)
	}
	next := func() []string {
		select {
		case w := <-l.changed:
			return w
		case <-time.After(3 * time.Second):
			t.Fatal("no hint")
			return nil
		}
	}
	for !l.connected.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case w := <-l.changed:
		t.Fatalf("the first connection asks about nothing (the watcher just started): %v", w)
	default:
	}
	f.hints <- `{"type":"changed","what":["prompts"]}`
	f.hints <- `pong`
	f.hints <- `not json`
	f.hints <- `{"type":"changed","what":["alerts"]}`
	if w := strings.Join(next(), ","); w != "prompts" {
		t.Fatalf("hint = %s", w)
	}
	if w := strings.Join(next(), ","); w != "alerts" {
		t.Fatalf("junk is skipped: %s", w)
	}

	w := &watcher{live: l}
	w.liveRelay("checklist")
	select {
	case m := <-f.got:
		if m != `{"type":"changed","what":["checklist"]}` {
			t.Fatalf("relayed %s", m)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relay never arrived")
	}

	f.hints <- "CLOSE"
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a dropped connection should end the session")
	}

	// Connected again after a gap: anything may have changed meanwhile, so everything is asked about once.
	go l.session(Config{URL: f.srv.URL}, "pb_m_test")
	<-f.auth
	if w := strings.Join(next(), ","); w != "alerts,prompts,jobs" {
		t.Fatalf("after a gap: %s", w)
	}
}

func TestLiveRefused(t *testing.T) {
	for _, status := range []int{401, 404} {
		f := newFakeLive(t, status)
		l := &liveClient{changed: make(chan []string, 16), relay: make(chan []string, 4)}
		got, err := l.session(Config{URL: f.srv.URL}, "pb_m_test")
		if err == nil || got != status {
			t.Errorf("status %d: got %d, %v", status, got, err)
		}
		if l.connected.Load() {
			t.Errorf("status %d: connected", status)
		}
	}
}

// With the socket up, the polls it replaces run rarely, and a hint makes the one it's about run at once.
func TestLiveSlowsPollsAndHintsWake(t *testing.T) {
	l := &liveClient{changed: make(chan []string, 16), relay: make(chan []string, 4)}
	w := &watcher{live: l}
	if w.promptsEvery() != remotePoll {
		t.Fatal("without the socket, prompts are polled as before")
	}
	l.connected.Store(true)
	if w.promptsEvery() != livePromptsEvery {
		t.Fatal("with it, rarely")
	}
	now := time.Now()
	w.elsewhereAt, w.clearedAt, w.remote.polledAt, w.checklistAt = now, now, now, now
	l.changed <- []string{"alerts"}
	l.changed <- []string{"jobs"}
	start := time.Now()
	w.waitForWork(time.Minute)
	if time.Since(start) > time.Second {
		t.Fatal("a hint should end the wait")
	}
	if !w.elsewhereAt.IsZero() || !w.clearedAt.IsZero() || !w.checklistAt.IsZero() {
		t.Fatal("alerts and jobs hints should make their checks due, both taken together")
	}
	if w.remote.polledAt.IsZero() {
		t.Fatal("prompts weren't hinted")
	}

	start = time.Now()
	w.waitForWork(100 * time.Millisecond)
	if time.Since(start) < 90*time.Millisecond {
		t.Fatal("with no hint, it waits the poll out")
	}
	(&watcher{}).waitForWork(10 * time.Millisecond) // no live client: just a sleep
}
