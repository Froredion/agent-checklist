package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	startFlush = func() {}
	os.Setenv("AGENTPING_NO_KEYRING", "1")
	// Started by TestEnqueueOrderAcrossProcesses: be one hook process, queue one thing and leave.
	if n := os.Getenv("AGENTPING_TEST_ENQUEUE"); n != "" {
		spoolNow = frozenClock
		if err := enqueue("/v1/events", map[string]string{"n": n}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// Started by TestFlushAfterLockHolderIsKilled: take the lock and stay until killed.
	if os.Getenv("AGENTPING_TEST_HOLD_LOCK") != "" {
		if _, ok := lockSpool(); !ok {
			os.Exit(1)
		}
		fmt.Println("held")
		select {}
	}
	code := m.Run()
	removeBuiltVersions()
	os.Exit(code)
}

func frozenClock() time.Time { return time.Unix(1_800_000_000, 0) }

// sentOrder sets up an empty spool with a server that accepts everything, and returns a function that flushes and
// says what was sent, in order.
func sentOrder(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		got = append(got, string(b))
		w.WriteHeader(202)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	return func() []string {
		flush()
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func wantInOrder(t *testing.T, got []string, count int) {
	t.Helper()
	if len(got) != count {
		t.Fatalf("sent %d of %d: %q", len(got), count, got)
	}
	for i, body := range got {
		if want := fmt.Sprintf(`{"n":"%d"}`, i); body != want {
			t.Fatalf("position %d: sent %s, want %s; all: %q", i, body, want, got)
		}
	}
}

// With a tie the random part of the name decides, so 20 in a row only pass by luck once in 20! tries.
func TestEnqueueOrderWithCoarseClock(t *testing.T) {
	claimAll := func() {
		files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
		for _, f := range files {
			os.Rename(f, f+".sending")
		}
	}
	steppingBack := func() time.Time {
		return frozenClock().Add(-time.Duration(spoolCount()) * time.Second)
	}
	for _, c := range []struct {
		name   string
		clock  func() time.Time
		during func() // after each enqueue
	}{
		{name: "one tick", clock: frozenClock},
		{name: "clock set back", clock: steppingBack},
		{name: "earlier ones claimed by an older CLI", clock: frozenClock, during: claimAll},
	} {
		t.Run(c.name, func(t *testing.T) {
			flushAndGet := sentOrder(t)
			spoolNow = c.clock
			t.Cleanup(func() { spoolNow = time.Now })
			const count = 20
			for i := range count {
				if err := enqueue("/v1/events", map[string]string{"n": strconv.Itoa(i)}); err != nil {
					t.Fatal(err)
				}
				if c.during != nil {
					c.during()
				}
			}
			wantInOrder(t, flushAndGet(), count)
		})
	}
}

// Real hooks are separate processes, each stopping before the next starts, so they share nothing but the folder.
func TestEnqueueOrderAcrossProcesses(t *testing.T) {
	flushAndGet := sentOrder(t)
	const count = 8 // 1 in 8! to pass by luck
	for i := range count {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "AGENTPING_TEST_ENQUEUE="+strconv.Itoa(i))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("process %d: %v\n%s", i, err, out)
		}
	}
	wantInOrder(t, flushAndGet(), count)
}

func TestFlush(t *testing.T) {
	var mu sync.Mutex
	var got []string
	reply := 202
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer pb_m_test" {
			t.Errorf("auth header: %q", r.Header.Get("Authorization"))
		}
		got = append(got, r.URL.Path+" "+string(b))
		w.WriteHeader(reply)
	}))
	defer srv.Close()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")

	// Server down: both stay queued, and only the first is tried so order is kept.
	reply = 503
	enqueue("/v1/events", Event{Tool: "claude", Type: "finished", SessionID: "a"})
	enqueue("/v1/sessions/resolve", map[string]string{"tool": "claude", "session_id": "a"})
	flush()
	if spoolCount() != 2 || len(got) != 1 {
		t.Fatalf("after 503: %d queued, %d sent", spoolCount(), len(got))
	}

	reply = 202
	got = nil
	flush()
	if spoolCount() != 0 || len(got) != 2 || !strings.HasPrefix(got[0], "/v1/events ") ||
		!strings.Contains(got[0], `"session_id":"a"`) || !strings.HasPrefix(got[1], "/v1/sessions/resolve ") {
		t.Fatalf("after recovery: %d queued, sent %q", spoolCount(), got)
	}

	// Refused for good (bad request): dropped, not retried forever.
	reply = 400
	enqueue("/v1/events", Event{Tool: "claude", Type: "finished"})
	flush()
	if spoolCount() != 0 {
		t.Fatal("a 400 was kept")
	}
}

// While one flush is mid-send a second must not send what's behind it, and what was queued in the meantime must still
// go out, though the second flush has gone.
func TestFlushDoesNotOvertakeOneInFlight(t *testing.T) {
	var mu sync.Mutex
	var got []string
	arrived := make(chan struct{}, 10)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		arrived <- struct{}{}
		<-release
		w.WriteHeader(202)
	}))
	defer srv.Close()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")

	enqueue("/v1/events", map[string]string{"n": "0"})
	first := make(chan struct{})
	go func() { flush(); close(first) }()
	<-arrived

	enqueue("/v1/events", map[string]string{"n": "1"})
	flush() // returns at once: the first flush has the queue
	mu.Lock()
	if len(got) != 1 {
		t.Errorf("sent while the first was in flight: %q", got)
	}
	mu.Unlock()

	close(release)
	<-first
	if spoolCount() != 0 {
		t.Fatalf("%d left queued", spoolCount())
	}
	wantInOrder(t, got, 2)
}

// Every hook starts its own flush, so many run at once. Whatever the timing, one send at a time, in order, once each.
func TestManyFlushesSendOneAtATime(t *testing.T) {
	var mu sync.Mutex
	var got []string
	inFlight, most := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		inFlight++
		most = max(most, inFlight)
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.WriteHeader(202)
	}))
	defer srv.Close()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")

	const count = 30
	for i := range count {
		enqueue("/v1/events", map[string]string{"n": strconv.Itoa(i)})
	}
	var flushes sync.WaitGroup
	for range 16 {
		flushes.Go(flush)
	}
	flushes.Wait()
	if most != 1 {
		t.Errorf("%d sends at once", most)
	}
	if spoolCount() != 0 {
		t.Errorf("%d left queued", spoolCount())
	}
	wantInOrder(t, got, count)
}

// A file an older CLI left claimed goes first, not after the ones behind it.
func TestFlushSendsLeftoverClaimFirst(t *testing.T) {
	flushAndGet := sentOrder(t)
	enqueue("/v1/events", map[string]string{"n": "0"})
	enqueue("/v1/events", map[string]string{"n": "1"})
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	if err := os.Rename(files[0], files[0]+".sending"); err != nil {
		t.Fatal(err)
	}
	wantInOrder(t, flushAndGet(), 2)
	if spoolCount() != 0 {
		t.Fatalf("%d left queued", spoolCount())
	}
}

// A file flush can't deal with must end it, not keep it going round for good in the background.
func TestFlushStopsAtFileItCannotMove(t *testing.T) {
	flushAndGet := sentOrder(t)
	enqueue("/v1/events", map[string]string{"n": "0"})
	files, _ := filepath.Glob(filepath.Join(spoolDir(), "*.json"))
	// Renaming a leftover claim onto a folder fails on every platform.
	if err := os.Rename(files[0], files[0]+".sending"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(files[0], 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan []string, 1)
	go func() { done <- flushAndGet() }()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Fatalf("sent %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("flush is still going round")
	}
}

// A flush that dies holding the lock must not hold up the queue: the OS lets go of it.
func TestFlushAfterLockHolderIsKilled(t *testing.T) {
	flushAndGet := sentOrder(t)
	enqueue("/v1/events", map[string]string{"n": "0"})

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "AGENTPING_TEST_HOLD_LOCK=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if _, err := io.ReadFull(out, make([]byte, len("held"))); err != nil {
		t.Fatalf("the process didn't take the lock: %v", err)
	}
	if got := flushAndGet(); len(got) != 0 {
		t.Fatalf("sent while another held the lock: %q", got)
	}

	cmd.Process.Kill()
	cmd.Wait()
	// Windows lets go shortly after the process exits, not necessarily by the time Wait returns.
	for deadline := time.Now().Add(10 * time.Second); spoolCount() != 0 && time.Now().Before(deadline); {
		flushAndGet()
		time.Sleep(10 * time.Millisecond)
	}
	wantInOrder(t, flushAndGet(), 1)
}

// spoolServer counts what reaches a stand-in server, with a throwaway config folder.
func spoolServer(t *testing.T) *[]string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.URL.Path)
		w.WriteHeader(202)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	return &got
}

// A file that can't be read isn't a file that was sent.
func TestUnreadableSpoolFileIsNotDone(t *testing.T) {
	spoolServer(t)
	if sendSpooled(loadConfig(), "pb_m_test", t.TempDir()) { // reading a folder fails, and not with "doesn't exist"
		t.Fatal("counted as done")
	}
	if !sendSpooled(loadConfig(), "pb_m_test", filepath.Join(t.TempDir(), "gone.json")) {
		t.Fatal("a file that's gone should count as done")
	}
}

func TestAlertStillGoesWhenConfigFolderCantBeWritten(t *testing.T) {
	got := spoolServer(t)
	blocker := filepath.Join(t.TempDir(), "a-file")
	os.WriteFile(blocker, nil, 0o600)
	t.Setenv("AGENTPING_HOME", filepath.Join(blocker, "agentping"))
	queueAndFlush("/v1/events", Event{Tool: "claude", Type: "finished", SessionID: "a"})
	if len(*got) != 1 {
		t.Fatalf("sent %v", *got)
	}
}

func TestConfigWithBOM(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	os.WriteFile(filepath.Join(configDir(), "config.json"), []byte("\xef\xbb\xbf{\"machine_name\":\"PC\"}"), 0o600)
	if loadConfig().MachineName != "PC" {
		t.Fatal("settings dropped")
	}
}

// What can't go through the spool still leaves the computer cleaned like what can.
func TestDirectSendRemovesSecrets(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(202)
	}))
	defer srv.Close()
	blocker := filepath.Join(t.TempDir(), "a-file")
	os.WriteFile(blocker, nil, 0o600)
	t.Setenv("AGENTPING_HOME", filepath.Join(blocker, "agentping"))
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	const secret = "sk-abcdefghijklmnopqrstuvwxyz"
	queueAndFlush("/v1/events", Event{Tool: "claude", Type: "finished", SessionID: "a", SessionLabel: "deploy " + secret})
	if body == "" {
		t.Fatal("nothing sent")
	}
	if strings.Contains(body, secret) {
		t.Fatalf("sent %s", body)
	}
}
func TestMigrateConfigDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	t.Setenv("AGENTPING_HOME", "")
	old := filepath.Join(filepath.Dir(configDir()), "pingback")
	os.MkdirAll(old, 0o700)
	os.WriteFile(filepath.Join(old, "config.json"), []byte(`{"machine_name":"Old Mac"}`), 0o600)
	migrateConfigDir()
	if loadConfig().MachineName != "Old Mac" {
		t.Fatal("config not carried over from the pingback folder")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old folder still there")
	}
}

func TestFlushLearnsFinishedOff(t *testing.T) {
	body := `{"ok":true,"finished_off":true}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(202)
		io.WriteString(w, body)
	}))
	defer srv.Close()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_URL", srv.URL)
	t.Setenv("AGENTPING_TOKEN", "pb_m_test")
	session := &Event{Tool: "claude", Type: "finished"}

	send := func() {
		enqueue("/v1/events", *session)
		flush()
	}
	send()
	if !skipFinished(session) {
		t.Fatal("the reply said they're off")
	}
	// An older server doesn't say, and a reply that isn't JSON says nothing: keep what we knew, and it's still sent.
	for _, body = range []string{`{"ok":true}`, `<html>not json</html>`} {
		send()
		if !skipFinished(session) || spoolCount() != 0 {
			t.Fatalf("after %s: off=%v queued=%d", body, skipFinished(session), spoolCount())
		}
	}
	body = `{"ok":true,"finished_off":false}`
	send()
	if skipFinished(session) {
		t.Fatal("the reply said they're on")
	}
}
