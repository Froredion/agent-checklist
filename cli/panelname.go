package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// A session id goes into the query as a literal, because the sqlite3 command takes no parameters on its command line.
var panelSessionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// panelSessionName is what CloudCLI (vm-workspace, the VM panel) calls a session: the name its user sees and can rename,
// kept in its own database rather than the session's log. "" when this computer has no such database, the session isn't
// in it, or the database can't be read, and then the alert keeps the name from the log.
//
// Through the sqlite3 command, which macOS and most Linux have, so that every install doesn't carry a database engine for
// the few computers running a panel. An alert must not wait long for a name, so a database that won't answer is skipped.
func panelSessionName(tool, sessionID string) string {
	if (tool != "claude" && tool != "codex") || !panelSessionID.MatchString(sessionID) {
		return ""
	}
	db := panelDB()
	if db == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// A session the panel started has an id of its own, and the tool's id (what alerts carry) in provider_session_id.
	query := "select custom_name from sessions where provider = '" + tool + "' and (provider_session_id = '" + sessionID +
		"' or session_id = '" + sessionID + "') and custom_name is not null order by updated_at desc limit 1"
	cmd := exec.CommandContext(ctx, "sqlite3", "-readonly", "-batch", db, query)
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	name := cleanLabel(string(out))
	// "Untitled Claude Session" and the like: the panel has no name for it yet.
	if strings.HasPrefix(name, "Untitled ") {
		return ""
	}
	return name
}

// panelDB is the panel's database on this computer, "" when there is none.
func panelDB() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	db := filepath.Join(home, ".cloudcli", "auth.db")
	if _, err := os.Stat(db); err != nil {
		return ""
	}
	return db
}

// panelChat is a session the panel started itself (a chat opened in the panel). The panel gives it the first four words
// of its first message as a name and, unlike a session it found on disk, keeps that name instead of following the
// tool's title, so a title written into Claude Code or Codex never reaches its sidebar. Its row is written directly.
type panelChat struct {
	RowID string // the panel's own session id
	Name  string // custom_name, "" when unset
}

// findPanelChat is the panel's row for a session it started, when there is one.
func findPanelChat(tool, sessionID string) (panelChat, bool) {
	if (tool != "claude" && tool != "codex") || !panelSessionID.MatchString(sessionID) {
		return panelChat{}, false
	}
	db := panelDB()
	if db == "" {
		return panelChat{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	query := "select session_id, coalesce(custom_name, '') as name from sessions where provider = '" + tool +
		"' and provider_session_id = '" + sessionID + "' and session_id <> provider_session_id order by updated_at desc limit 1"
	cmd := exec.CommandContext(ctx, "sqlite3", "-readonly", "-batch", "-json", db, query)
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return panelChat{}, false
	}
	var rows []map[string]string
	if json.Unmarshal(out, &rows) != nil || len(rows) == 0 {
		return panelChat{}, false
	}
	return panelChat{RowID: rows[0]["session_id"], Name: rows[0]["name"]}, true
}

// panelNameWords is how many words of the first message the panel takes for a chat's name.
const panelNameWords = 4

// panelNameIsAutomatic reports whether a panel chat's name is one the panel or agentping gave it, rather than one the
// person typed: unset, "Untitled …", the first words of one of the session's first prompts (the panel's message can be
// a prompt or two in when a command came first), or a name agentping wrote.
func panelNameIsAutomatic(tool, id, name string, r nameRecord) bool {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || strings.HasPrefix(name, "Untitled ") || (r.PanelWrote != "" && name == r.PanelWrote) || (r.Wrote != "" && name == r.Wrote) {
		return true
	}
	prompts := sessionPromptList(tool, id)
	for i, p := range prompts {
		if i == 3 {
			break
		}
		words := strings.Fields(p.Text)
		if len(words) > panelNameWords {
			words = words[:panelNameWords]
		}
		if strings.Join(words, " ") == name {
			return true
		}
	}
	return false
}

// sqlString quotes s as an SQL string literal.
func sqlString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// setPanelChatName renames a panel chat, only if its name is still the one read (so a rename the person makes at the
// same moment wins). The panel's sidebar shows it the next time it lists sessions.
func setPanelChatName(c panelChat, name string) error {
	db := panelDB()
	if db == "" {
		return fmt.Errorf("no panel database")
	}
	if !panelSessionID.MatchString(c.RowID) {
		return fmt.Errorf("odd panel session id")
	}
	was := "custom_name = " + sqlString(c.Name)
	if c.Name == "" {
		was = "(custom_name is null or custom_name = '')"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The panel holds the database open; wait for its lock rather than failing.
	query := "update sessions set custom_name = " + sqlString(name) + " where session_id = '" + c.RowID + "' and " + was +
		"; select changes();"
	cmd := exec.CommandContext(ctx, "sqlite3", "-batch", "-cmd", ".timeout 3000", db, query)
	hideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("sqlite3: %v: %s", err, truncate(strings.TrimSpace(string(out)), 200))
	}
	if strings.TrimSpace(string(out)) != "1" {
		return fmt.Errorf("the panel's name changed meanwhile")
	}
	return nil
}

// withPanelName names an alert after its session in the panel, so the two match.
func withPanelName(cfg Config, ev *Event) {
	if cfg.HideSessionLabel {
		return
	}
	if name := panelSessionName(ev.Tool, ev.SessionID); name != "" {
		ev.SessionLabel = name
	}
}
