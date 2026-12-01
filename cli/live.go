package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Live updates (docs/PLAN.md §8). The watcher keeps a WebSocket to the server, which says when something it shows
// changed: an alert from another computer, one archived on a phone, a remote prompt sent to this computer, sessions
// waiting to be sorted. It asks the server then instead of every few seconds, which was most of the database's load.
// While the socket is up the old polls still run, rarely, for anything a hint can't announce; when it's down they run as
// often as before. The socket carries hints only, never alerts.

// liveHeader marks requests from a CLI that has live updates.
const liveHeader = "X-Agentping-Live"

const (
	livePing        = 45 * time.Second // keeps the connection, and any NAT on the way, open; the server answers without waking
	liveFirstRetry  = 2 * time.Second
	liveMaxRetry    = 5 * time.Minute
	liveStableAfter = time.Minute      // a connection that lasted this long resets the backoff
	liveOldServer   = time.Hour        // a server from before live updates (404): try again much later
	liveRefused     = 10 * time.Minute // the token was refused: maybe signing in again, so not too long
	// With the socket up, how often the polls it replaces still run.
	liveElsewhereEvery = 10 * time.Minute
	liveClearedEvery   = 10 * time.Minute
	livePromptsEvery   = 2 * time.Minute
	liveJobsEvery      = 15 * time.Minute
)

type liveClient struct {
	connected atomic.Bool
	everUp    bool          // connected before: a new connection follows a gap
	changed   chan []string // what the server said changed; the watcher's loop reads it
	relay     chan []string // what this computer changed, for the user's apps
}

// startLive connects in the background and keeps connecting for as long as the watcher runs.
func startLive() *liveClient {
	l := &liveClient{changed: make(chan []string, 16), relay: make(chan []string, 4)}
	go l.run()
	return l
}

func (l *liveClient) run() {
	wait := liveFirstRetry
	for {
		cfg := loadConfig()
		token := loadToken(cfg)
		if token == "" {
			time.Sleep(30 * time.Second)
			continue
		}
		start := time.Now()
		status, err := l.session(cfg, token)
		l.connected.Store(false)
		switch {
		case status == http.StatusNotFound || status == http.StatusUpgradeRequired:
			time.Sleep(liveOldServer)
			continue
		case status == http.StatusUnauthorized:
			time.Sleep(liveRefused)
			continue
		}
		if time.Since(start) >= liveStableAfter {
			wait = liveFirstRetry
		}
		_ = err
		// Some jitter, so computers that lost the server together don't all come back in the same second.
		time.Sleep(wait + time.Duration(time.Now().UnixNano()%int64(wait/2+1)))
		wait = min(wait*2, liveMaxRetry)
	}
}

// liveURL is the socket's address on the configured server.
func liveURL(base string) string {
	base = strings.TrimRight(base, "/")
	switch {
	case strings.HasPrefix(base, "https://"):
		base = "wss://" + strings.TrimPrefix(base, "https://")
	case strings.HasPrefix(base, "http://"):
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return base + "/v1/live"
}

// session is one connection, until it drops. The status is the server's answer when it refused to connect.
func (l *liveClient) session(cfg Config, token string) (int, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialCtx, dialCancel := context.WithTimeout(ctx, 15*time.Second)
	conn, res, err := websocket.Dial(dialCtx, liveURL(cfg.URL), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}, "User-Agent": {"agentping/" + version}},
	})
	dialCancel()
	if err != nil {
		if res != nil {
			return res.StatusCode, err
		}
		return 0, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4096)
	l.connected.Store(true)
	// Whatever changed while there was no socket: ask about everything once. Not the first time: the watcher has just
	// started and asks about everything anyway.
	if l.everUp {
		l.tell([]string{"alerts", "prompts", "jobs"})
	}
	l.everUp = true

	errs := make(chan error, 1)
	go func() {
		ping := time.NewTicker(livePing)
		defer ping.Stop()
		for {
			var msg []byte
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				msg = []byte("ping")
			case what := <-l.relay:
				msg, _ = json.Marshal(map[string]any{"type": "changed", "what": what})
			}
			wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				errs <- err
				return
			}
		}
	}()
	go func() {
		for {
			// A ping a minute is answered, so three quiet minutes mean the connection is gone without anyone saying so.
			rctx, rcancel := context.WithTimeout(ctx, 3*livePing)
			_, data, err := conn.Read(rctx)
			rcancel()
			if err != nil {
				errs <- err
				return
			}
			var msg struct {
				Type string   `json:"type"`
				What []string `json:"what"`
			}
			if string(data) == "pong" || json.Unmarshal(data, &msg) != nil || msg.Type != "changed" {
				continue
			}
			l.tell(msg.What)
		}
	}()
	err = <-errs
	if errors.Is(err, context.Canceled) {
		return 0, nil
	}
	return 0, err
}

// tell hands what changed to the watcher's loop without ever waiting on it; a full queue already has it wake up.
func (l *liveClient) tell(what []string) {
	select {
	case l.changed <- what:
	default:
	}
}

// liveRelay tells the user's apps that this computer changed something only it knows about. Dropped when there's no
// socket: the apps see it at their next load.
func (w *watcher) liveRelay(what ...string) {
	if w.live == nil || !w.live.connected.Load() {
		return
	}
	select {
	case w.live.relay <- what:
	default:
	}
}

// liveUp says whether the socket is connected, so the polls it replaces can run rarely.
func (w *watcher) liveUp() bool { return w.live != nil && w.live.connected.Load() }

// liveChanged is the channel the watcher's loop waits on besides its timer; nil (never ready) without a live client.
func (w *watcher) liveChanged() <-chan []string {
	if w.live == nil {
		return nil
	}
	return w.live.changed
}

// applyLive makes the checks for what changed run now, by forgetting when they last ran.
func (w *watcher) applyLive(what []string) {
	if slices.Contains(what, "alerts") {
		w.elsewhereAt = time.Time{}
		w.clearedAt = time.Time{}
	}
	if slices.Contains(what, "prompts") {
		w.remote.polledAt = time.Time{}
	}
	if slices.Contains(what, "jobs") {
		w.checklistAt = time.Time{}
	}
}

// waitForWork sleeps until the next poll, or until the server says something changed. Hints that arrive together are
// taken together.
func (w *watcher) waitForWork(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case what := <-w.liveChanged():
		w.applyLive(what)
		for {
			select {
			case more := <-w.liveChanged():
				w.applyLive(more)
			default:
				return
			}
		}
	case <-t.C:
	}
}
