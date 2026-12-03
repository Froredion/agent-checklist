package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// agentping doctor: checks everything an alert needs on this computer, one line each, and says what to run when
// something's off (docs/PLAN.md §3). Exits 1 if a check failed, so it works in scripts.
func doctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	test := fs.Bool("test", false, "also send a test alert")
	fs.Parse(args)

	failed := false
	ok := func(f string, a ...any) { fmt.Printf("✓ "+f+"\n", a...) }
	warn := func(f string, a ...any) { fmt.Printf("! "+f+"\n", a...) }
	bad := func(f string, a ...any) { failed = true; fmt.Printf("✗ "+f+"\n", a...) }

	exe, _ := os.Executable()
	ok("agentping %s at %s", version, exe)

	cfg := loadConfig()
	if version != "dev" {
		latest, err := latestVersion()
		switch {
		case err != nil:
			warn("Couldn't check for a new version: %v", err)
		case latest != version && !cfg.NoAutoUpdate && watcherVersion() != "":
			warn("Version %s is available and installs itself within a day, or run agentping update", latest)
		case latest != version:
			warn("Version %s is available: run agentping update", latest)
		case cfg.NoAutoUpdate:
			ok("Up to date; new versions don't install by themselves (agentping config set auto-update on)")
		default:
			ok("Up to date")
		}
	}
	token := loadToken(cfg)
	if token == "" {
		bad("Not signed in: run agentping login")
	} else {
		name := cfg.MachineName
		if name == "" {
			name = "this computer"
		}
		ok("Signed in as %q", name)
	}

	switch err := checkHealth(cfg); {
	case err != nil:
		bad("Can't reach %s: %v", cfg.URL, err)
	case token != "":
		// Resolving a session that doesn't exist changes nothing, and tells whether the server knows the token.
		st, err := post(cfg, token, "/v1/sessions/resolve", map[string]string{"tool": "cmd", "session_id": "agentping-doctor"}, nil)
		switch {
		case err != nil:
			bad("Can't reach %s: %v", cfg.URL, err)
		case st == 401:
			bad("The server doesn't know this computer's token (it was removed in the app?): run agentping login")
		case st >= 300:
			warn("The server answered %d checking the token", st)
		default:
			ok("Server %s knows this computer", cfg.URL)
		}
	default:
		ok("Server %s is up", cfg.URL)
	}

	switch s := claudeStatus(); s {
	case "hooks installed":
		if missing := missingHookExes(); len(missing) > 0 {
			bad("Claude Code hooks call %s, which isn't there any more: run agentping install", missing[0])
		} else {
			ok("Claude Code hooks installed (%s)", claudeSettingsPath())
		}
	default:
		bad("Claude Code: %s", s)
	}

	switch s := codexStatus(); s {
	case "notify and hooks installed":
		if p := missingNotifyExe(); p != "" {
			bad("Codex notify calls %s, which isn't there any more: run agentping install", p)
		} else {
			ok("Codex notify and hooks installed (%s); approve the hooks in Codex's /hooks if you haven't", codexConfigPath())
		}
	case "not installed":
		if _, err := os.Stat(filepath.Dir(codexConfigPath())); err == nil {
			warn("Codex: notify not set: run agentping install")
		} else {
			ok("Codex not found, skipped")
		}
	default:
		warn("Codex: %s", s)
	}

	for _, t := range otherToolSetups {
		switch s := t.status(); {
		case s == "not found":
			ok("%s not found, skipped", t.name)
		case s == "hooks installed" || s == "plugin installed":
			if p := otherToolMissingExe(t.name); p != "" {
				bad("%s's hooks call %s, which isn't there any more: run agentping install", t.name, p)
			} else if t.name == "Gemini CLI" {
				ok("Gemini CLI hooks installed (%s); Gemini runs them only in folders you've trusted", geminiSettingsPath())
			} else {
				ok("%s %s", t.name, s)
			}
		default:
			warn("%s: %s", t.name, s)
		}
	}

	running, service := watcherVersion(), watchServiceInstalled()
	switch {
	case running != "" && service:
		ok("agentping watch is running and starts at login")
	case running != "":
		warn("agentping watch is running but won't start at login: run agentping watch --install")
	case service:
		bad("agentping watch is set to start at login but isn't running: start it with agentping watch --detach, and see %s if it stops",
			filepath.Join(configDir(), "watch.log"))
	default:
		warn("agentping watch isn't running, so alerts a hook misses are lost: run agentping watch --install")
	}

	if adminTaskExists() {
		ok("agentping watch, and sessions the app starts here, run as administrator (agentping config set run-as-admin off)")
	}

	switch st := desktopStatus(); {
	case cfg.NoDesktopNotifications:
		ok("Alerts don't show on this computer (agentping config set desktop-notifications on)")
	case st == "authorized" || st == "provisional":
		ok("Alerts show on this computer too")
	case st == "denied":
		warn("Notifications from Agent Checklist are turned off in the system's settings, so alerts don't show here")
	default:
		warn("Alerts don't show on this computer yet: run agentping install")
	}

	if p := desktopAppPath(); p != "" {
		if desktopAppBehind(p) {
			warn("Desktop app: %s (it updates itself; agentping desktop-app install does it now)", desktopVersionSummary(p))
		} else {
			ok("Desktop app: %s", desktopVersionSummary(p))
		}
	}

	if n, oldest := spoolBacklog(); n > 0 {
		if time.Since(oldest) > 10*time.Minute {
			bad("%d alert(s) queued, the oldest from %s ago: run agentping flush, and check the server line above",
				n, time.Since(oldest).Round(time.Minute))
		} else {
			warn("%d alert(s) queued to send", n)
		}
	} else {
		ok("Nothing queued")
	}
	doctorChecklist(cfg, ok, warn)

	if *test && token != "" {
		if err := sendTestWith(cfg, token); err != nil {
			bad("Test alert: %v", err)
		}
	}
	if failed {
		return errors.New("some checks failed")
	}
	return nil
}

func checkHealth(cfg Config) error {
	res, err := client.Get(cfg.URL + "/health")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("health check answered %d", res.StatusCode)
	}
	return nil
}

var hookExe = regexp.MustCompile(`^(?:&\s*)?("(?:[^"\\]|\\.)*"|'(?:[^']|'\\'')*')\s+hook\s+(?:claude|gemini|cursor)\b`)

// missingNotifyExe is the agentping that Codex's notify calls, if it doesn't exist any more.
func missingNotifyExe() string {
	data, err := os.ReadFile(codexConfigPath())
	if err != nil {
		return ""
	}
	lines := splitLines(string(trimBOM(data)))
	for _, i := range topLevelNotify(lines) {
		if argv, ok := parseNotify(lines[i]); ok && isOurNotify(lines[i]) {
			if _, prev := previousNotify(argv); isOurProgram(prev) {
				argv = prev
			}
			if _, err := os.Stat(argv[0]); err != nil {
				return argv[0]
			}
		}
	}
	return ""
}

// missingHookExes lists the programs agentping's Claude Code hooks call that don't exist, such as a binary that was
// moved or a `go build` output that was deleted.
func missingHookExes() []string { return missingHookExesIn(claudeSettingsPath()) }

// otherToolMissingExe is the program another tool's hooks call when it isn't there any more, else "".
func otherToolMissingExe(name string) string {
	var missing []string
	switch name {
	case "Gemini CLI":
		missing = missingHookExesIn(geminiSettingsPath())
	case "Cursor":
		_ = readCursorHooks(cursorHooksPath(), func(_ string, hooks []json.RawMessage) {
			for _, h := range hooks {
				var c struct {
					Command string `json:"command"`
				}
				json.Unmarshal(h, &c)
				if m := hookExe.FindStringSubmatch(c.Command); m != nil && isOurs(c.Command) {
					if _, err := os.Stat(unquoteArg(m[1])); err != nil {
						missing = append(missing, unquoteArg(m[1]))
					}
				}
			}
		})
	case "opencode":
		if p := opencodePluginExe(); p != "" {
			if _, err := os.Stat(p); err != nil {
				missing = append(missing, p)
			}
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return missing[0]
}

func missingHookExesIn(settingsPath string) []string {
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return nil
	}
	var settings struct {
		Hooks map[string][]hookGroup `json:"hooks"`
	}
	if json.Unmarshal(data, &settings) != nil {
		return nil
	}
	seen := map[string]bool{}
	var missing []string
	for _, groups := range settings.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				m := hookExe.FindStringSubmatch(h.Command)
				if m == nil || seen[m[1]] {
					continue
				}
				seen[m[1]] = true
				path := unquoteArg(m[1])
				if _, err := os.Stat(path); err != nil {
					missing = append(missing, path)
				}
			}
		}
	}
	return missing
}

// spoolBacklog counts the queued alerts and when the oldest was queued.
func spoolBacklog() (int, time.Time) {
	entries, _ := os.ReadDir(spoolDir())
	n, oldest := 0, time.Time{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") && !strings.HasSuffix(e.Name(), ".sending") {
			continue
		}
		n++
		if info, err := e.Info(); err == nil && (oldest.IsZero() || info.ModTime().Before(oldest)) {
			oldest = info.ModTime()
		}
	}
	return n, oldest
}
