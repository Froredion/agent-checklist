package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Remote prompts (docs/PLAN.md §3a): the app sends a prompt to this computer, and agentping watch starts a new Claude
// Code session with it, in a folder this computer allows. The session runs with Remote Control on, so it can be
// followed and answered from claude.ai or the Claude app, and its alerts come like any other session's.
//
// The Claude desktop app can't do this: its claude://code/new link only fills in the prompt (someone has to press Enter
// at the computer) and asks to allow the folder. So the session is the CLI's, run in a pseudo terminal nobody sees.
//
// Off by default: anyone who can sign in to the account could run prompts here. `agentping config set remote-prompts
// on` turns it on and installs the computer use MCP server for these sessions only (--mcp-config), never for the
// user's own sessions.

const (
	remotePoll       = 5 * time.Second
	remoteStartLimit = 90 * time.Second // a session with no Remote Control link by then didn't start
	remoteIdleLimit  = 12 * time.Hour   // a session nobody has typed into for this long is ended
	remoteSettle     = 2 * time.Second  // the screen this quiet means Claude Code is done starting up
	remoteMinStart   = 4 * time.Second  // and never sooner than this, for MCP servers to connect
)

type remoteState struct {
	polledAt time.Time
	on       bool // the server was told this computer takes prompts
}

type remotePrompt struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
	Prompt string `json:"prompt"`
}

// askPrompts reports the folders this computer allows (nil turns remote prompts off) and returns the prompts waiting.
// A variable so tests can answer for it.
var askPrompts = func(cfg Config, folders []string) ([]remotePrompt, error) {
	var out struct {
		Prompts []remotePrompt `json:"prompts"`
	}
	body := map[string]any{"folders": folders}
	if folders == nil {
		body["folders"] = nil
	}
	status, err := post(cfg, loadToken(cfg), "/v1/prompts/poll", body, &out)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("the server answered %d", status)
	}
	return out.Prompts, nil
}

// reportPrompt tells the server how starting a prompt went, for the app to show.
var reportPrompt = func(cfg Config, id, link, errText string) {
	body := map[string]string{"id": id}
	if link != "" {
		body["link"] = link
	}
	if errText != "" {
		body["error"] = errText
	}
	if status, err := post(cfg, loadToken(cfg), "/v1/prompts/report", body, nil); err != nil || status != 200 {
		remoteLog("report %s: %v (status %d)", id, err, status)
	}
}

// startRemote starts the session for a prompt. A variable so tests don't start Claude.
var startRemote = spawnRemoteSession

// remoteFolders is what the server is told: nil when remote prompts are off.
func remoteFolders(cfg Config) []string {
	if !cfg.RemotePrompts {
		return nil
	}
	if cfg.RemoteFolders == nil {
		return []string{}
	}
	return cfg.RemoteFolders
}

// promptsEvery is how often to ask for remote prompts: rarely while the server says when one is sent (live.go).
func (w *watcher) promptsEvery() time.Duration {
	if w.liveUp() {
		return livePromptsEvery
	}
	return remotePoll
}

// checkRemotePrompts polls for prompts while remote prompts are on, and tells the server once when they're turned off.
func (w *watcher) checkRemotePrompts(now time.Time) {
	marker := filepath.Join(remoteDir(), "on")
	if !w.cfg.RemotePrompts {
		// Told the server before, maybe by a watcher that has since restarted: tell it they're off now.
		if w.remote.on || fileExists(marker) {
			if now.Sub(w.remote.polledAt) < w.promptsEvery() {
				return
			}
			w.remote.polledAt = now
			if _, err := askPrompts(w.cfg, nil); err == nil {
				w.remote.on = false
				os.Remove(marker)
			}
		}
		return
	}
	if now.Sub(w.remote.polledAt) < w.promptsEvery() {
		return
	}
	w.remote.polledAt = now
	prompts, err := askPrompts(w.cfg, remoteFolders(w.cfg))
	if err != nil {
		return
	}
	if !w.remote.on {
		w.remote.on = true
		os.MkdirAll(remoteDir(), 0o700)
		os.WriteFile(marker, nil, 0o600)
	}
	for _, p := range prompts {
		if err := startRemote(w.cfg, p); err != nil {
			remoteLog("start %s: %v", p.ID, err)
			reportPrompt(w.cfg, p.ID, "", err.Error())
		}
	}
}

// allowedFolder says whether the app may start a session in folder: remote prompts are on and it's listed.
func allowedFolder(cfg Config, folder string) bool {
	return cfg.RemotePrompts && folder != "" && slices.Contains(cfg.RemoteFolders, folder)
}

func remoteDir() string { return filepath.Join(configDir(), "remote") }

// spawnRemoteSession hands the prompt to a detached `agentping remote-session`, which lives as long as the session, so
// the watcher restarting (an update) doesn't end it. The prompt goes in a 0600 file, not on a command line others can
// read.
func spawnRemoteSession(cfg Config, p remotePrompt) error {
	if !uuidPattern.MatchString(p.ID) {
		return errors.New("bad prompt id")
	}
	if !allowedFolder(cfg, p.Folder) {
		return fmt.Errorf("%s isn't one of this computer's folders for remote prompts", p.Folder)
	}
	if err := os.MkdirAll(remoteDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	file := filepath.Join(remoteDir(), p.ID+".json")
	if err := writeFileAtomic(file, b, 0o600); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "remote-session", p.ID)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		os.Remove(file)
		return err
	}
	go cmd.Wait()
	return nil
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// remoteSessionCommand is `agentping remote-session ID`, started by the watcher.
func remoteSessionCommand(args []string) error {
	if len(args) != 1 || !uuidPattern.MatchString(args[0]) {
		return errors.New("usage: agentping remote-session ID (agentping watch runs this)")
	}
	cfg := loadConfig()
	file := filepath.Join(remoteDir(), args[0]+".json")
	b, err := os.ReadFile(file)
	os.Remove(file)
	if err != nil {
		return err
	}
	var p remotePrompt
	if err := json.Unmarshal(b, &p); err != nil || p.ID != args[0] {
		return errors.New("bad prompt file")
	}
	if _, err := runRemoteSession(cfg, p, reportPrompt); err != nil {
		remoteLog("%s: %v", p.ID, err)
	}
	return nil
}

// A session that can't start says so on screen; these are the ones worth telling the app about.
var remoteBlockers = []struct {
	re  *regexp.Regexp
	msg string
}{
	{regexp.MustCompile(`(?i)trust\s*this\s*folder`), "Claude Code asks whether to trust this folder, and agentping couldn't answer for you. Open Claude Code there once on the computer and answer yes."},
	{regexp.MustCompile(`(?i)(please\s*run\s*/login|not\s*logged\s*in|sign\s*in\s*to\s*claude)`), "Claude Code isn't signed in on this computer."},
	{regexp.MustCompile(`(?i)remote\s*control\s*(is\s*)?(not\s*available|unavailable|disabled)`), "Remote Control isn't available for this Claude account."},
}

var remoteLinkInOutput = regexp.MustCompile(`https://claude\.ai/code/session_[A-Za-z0-9]+`)

// runRemoteSession starts Claude Code for one prompt and stays until the session ends. It reports the session's Remote
// Control link once it has one, or why it couldn't start, through report.
func runRemoteSession(cfg Config, p remotePrompt, report func(cfg Config, id, link, errText string)) (string, error) {
	fail := func(msg string) (string, error) {
		report(cfg, p.ID, "", msg)
		return "", errors.New(msg)
	}
	if !allowedFolder(cfg, p.Folder) {
		return fail("Remote prompts are off on this computer, or that folder isn't allowed any more.")
	}
	if fi, err := os.Stat(p.Folder); err != nil || !fi.IsDir() {
		return fail("The folder " + p.Folder + " isn't there on this computer.")
	}
	path := sessionPath()
	claude := findClaude(path)
	if claude == "" {
		return fail("Claude Code isn't installed on this computer, or agentping can't find it.")
	}
	// A folder listed before agentping did this, or one Claude Code has forgotten. If it can't be done, the session
	// stops at the question and says so.
	if err := trustFolder(p.Folder); err != nil {
		remoteLog("%s: couldn't tell Claude Code to trust %s: %v", p.ID, p.Folder, err)
	}
	// The prompt is typed in once the session is up, not passed on the command line: given there, it goes to the model
	// before MCP servers have connected, so the first turn has no computer use. This also keeps it out of `ps`.
	args := []string{"--remote-control", remoteSessionName(p.Prompt)}
	if mcp := remoteMCPConfig(cfg, path); mcp != "" {
		args = append(args, "--mcp-config", mcp)
	}
	name, args := claudeCommand(claude, args, path)

	proc, err := startPTY(name, args, p.Folder, remoteEnv(path))
	if err != nil {
		return fail("Couldn't start Claude Code: " + err.Error())
	}
	defer proc.Close()
	remoteLog("%s: started pid %d in %s", p.ID, proc.Pid(), p.Folder)

	screen := &screenTail{}
	lastOutput := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := proc.Read(buf)
			if n > 0 {
				screen.write(buf[:n])
				select {
				case lastOutput <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	exited := make(chan struct{})
	go func() { proc.Wait(); close(exited) }()

	started := time.Now()
	link := ""
	var linkAt, typedAt time.Time
	presses := 0
	deadline := time.After(remoteStartLimit)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			return fail("Claude Code stopped before the session started: " + screen.lastLine())
		case <-deadline:
			proc.Kill()
			return fail("The session didn't start within 90 seconds: " + screen.lastLine())
		case <-tick.C:
		}
		text := screen.text()
		for _, b := range remoteBlockers {
			if b.re.MatchString(text) {
				proc.Kill()
				return fail(b.msg)
			}
		}
		st := claudeSessionByPid(proc.Pid())
		if link == "" {
			link = st.link
			if link == "" {
				link = remoteLinkInOutput.FindString(text)
			}
			if link != "" {
				linkAt = time.Now()
			}
		}
		if link == "" {
			continue
		}
		if !typedAt.IsZero() && (st.status == "busy" || st.status == "") {
			break // working on it (or this Claude Code doesn't say, and Enter was pressed)
		}
		// Ready: idle, and quiet for a moment, so MCP servers have had their chance to connect.
		ready := (st.status == "idle" || st.status == "" && time.Since(linkAt) > 10*time.Second) &&
			screen.quietFor() >= remoteSettle && time.Since(started) >= remoteMinStart
		switch {
		case typedAt.IsZero() && ready:
			proc.Write([]byte("\x1b[200~" + strings.ReplaceAll(p.Prompt, "\x1b", "") + "\x1b[201~"))
			time.Sleep(500 * time.Millisecond)
			proc.Write([]byte("\r"))
			typedAt, presses = time.Now(), 1
		case !typedAt.IsZero() && time.Since(typedAt) > time.Duration(presses)*8*time.Second:
			if presses == 3 {
				proc.Kill()
				return fail("Claude Code didn't take the prompt: " + screen.lastLine())
			}
			proc.Write([]byte("\r"))
			presses++
		}
	}
	report(cfg, p.ID, link, "")
	remoteLog("%s: running at %s", p.ID, link)

	// The session lives on until it ends (/exit from claude.ai ends it) or nobody has used it for remoteIdleLimit.
	idle := time.NewTimer(remoteIdleLimit)
	for {
		select {
		case <-exited:
			remoteLog("%s: ended", p.ID)
			return link, nil
		case <-lastOutput:
			idle.Reset(remoteIdleLimit)
		case <-idle.C:
			remoteLog("%s: idle for %s, ending it", p.ID, remoteIdleLimit)
			proc.Kill()
			<-exited
			return link, nil
		}
	}
}

// remoteSessionName names the session on claude.ai: the start of the prompt.
func remoteSessionName(prompt string) string {
	name := strings.Join(strings.Fields(prompt), " ")
	if r := []rune(name); len(r) > 50 {
		name = string(r[:49]) + "…"
	}
	if name == "" {
		name = "Agent Checklist"
	}
	return name
}

type claudeSessionState struct{ link, status string }

// claudeSessionByPid reads what Claude Code says about itself in sessions/<pid>.json: its Remote Control session and
// whether it's working ("busy") or waiting for input ("idle").
func claudeSessionByPid(pid int) claudeSessionState {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(claudeSettingsPath()), "sessions", fmt.Sprintf("%d.json", pid)))
	if err != nil {
		return claudeSessionState{}
	}
	var s struct {
		BridgeSessionID string `json:"bridgeSessionId"`
		Status          string `json:"status"`
	}
	if json.Unmarshal(b, &s) != nil {
		return claudeSessionState{}
	}
	st := claudeSessionState{status: s.Status}
	if m := remoteSessionID.FindStringSubmatch(s.BridgeSessionID); m != nil {
		st.link = "https://claude.ai/code/session_" + m[2]
	}
	return st
}

// remoteEnv is this process's environment for the session, without what marks it as running inside another Claude
// session (which turns off transcript saving), with the PATH a login shell has, and with a terminal type.
func remoteEnv(path string) []string {
	drop := []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SSE_PORT",
		"CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_BRIDGE_SESSION_ID", sessionLinkEnv, "PATH", "TERM"}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(drop, func(d string) bool { return strings.EqualFold(d, k) }) {
			env = append(env, kv)
		}
	}
	env = append(env, "PATH="+path)
	if runtime.GOOS != "windows" {
		env = append(env, "TERM=xterm-256color")
	}
	return env
}

var loginPathOnce = sync.OnceValue(func() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
		if runtime.GOOS == "linux" {
			shell = "/bin/bash"
		}
	}
	cmd := exec.Command(shell, "-l", "-c", `printf %s "$PATH"`)
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Start() != nil {
		return ""
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		return ""
	}
	return strings.TrimSpace(out.String())
})

// sessionPath is the PATH sessions get: a login shell's (agentping watch runs from launchd or systemd with a bare one),
// this process's, and the folders Claude Code and Node usually install to.
func sessionPath() string {
	home, _ := os.UserHomeDir()
	sep := string(os.PathListSeparator)
	parts := strings.Split(loginPathOnce(), sep)
	parts = append(parts, strings.Split(os.Getenv("PATH"), sep)...)
	if runtime.GOOS == "windows" {
		parts = append(parts, filepath.Join(home, ".local", "bin"), filepath.Join(os.Getenv("APPDATA"), "npm"),
			filepath.Join(os.Getenv("ProgramFiles"), "nodejs"))
	} else {
		parts = append(parts, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".claude", "local"),
			"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	}
	var out []string
	for _, p := range parts {
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

// lookPathIn is exec.LookPath against a PATH other than this process's.
func lookPathIn(name, path string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{".exe", ".cmd"}
	}
	for _, dir := range filepath.SplitList(path) {
		for _, ext := range exts {
			p := filepath.Join(dir, name+ext)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return p
			}
		}
	}
	return ""
}

// findClaude is a variable so tests can give a fake claude.
var findClaude = func(path string) string { return lookPathIn("claude", path) }

// claudeCommand is what to run for claude with args. Windows can't start npm's claude.cmd without cmd.exe, whose
// quoting would let a prompt run commands, so that one runs its cli.js with Node instead.
func claudeCommand(claude string, args []string, path string) (string, []string) {
	if !strings.EqualFold(filepath.Ext(claude), ".cmd") {
		return claude, args
	}
	cli := filepath.Join(filepath.Dir(claude), "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	node := lookPathIn("node", path)
	if _, err := os.Stat(cli); err != nil || node == "" {
		return claude, args // fails to start, and says so
	}
	return node, append([]string{cli}, args...)
}

// screenTail keeps the end of what the session drew, without terminal escapes, to look for its link or a blocker.
type screenTail struct {
	mu      sync.Mutex
	buf     []byte
	written time.Time
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][A-Za-z0-9]|\x1b[=>78]`)

func (s *screenTail) write(b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, b...)
	s.written = time.Now()
	if len(s.buf) > 64*1024 {
		s.buf = s.buf[len(s.buf)-32*1024:]
	}
}

// quietFor is how long since anything was drawn.
func (s *screenTail) quietFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.written.IsZero() {
		return 0
	}
	return time.Since(s.written)
}

func (s *screenTail) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ansiEscape.ReplaceAllString(string(s.buf), " ")
}

// lastLine is the last thing on screen worth showing, for an error.
func (s *screenTail) lastLine() string {
	lines := strings.FieldsFunc(s.text(), func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.Join(strings.Fields(lines[i]), " ")
		if len([]rune(l)) >= 8 && strings.ContainsFunc(l, func(r rune) bool { return r >= 'A' && r <= 'z' }) {
			if r := []rune(l); len(r) > 200 {
				l = string(r[:200])
			}
			return l
		}
	}
	return "(nothing on screen)"
}

func remoteLog(format string, args ...any) {
	f, err := os.OpenFile(filepath.Join(configDir(), "remote.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

// ptyProcess is a program running in a pseudo terminal (pty_unix.go, pty_windows.go).
type ptyProcess interface {
	io.Reader
	io.Writer
	Pid() int
	Wait() error
	Kill() error
	Close() error
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
