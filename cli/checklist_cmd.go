package main

// agentping checklist list|add (docs/PLAN.md §3b): the checklist from the command line, for when the computer's AI
// didn't put a piece of work on it (the sort skipped the session or failed, or the session hasn't alerted yet). Made to
// be used by an AI session too, when the person asks it to "add this to the checklist": inside Claude Code or Codex it
// finds its own session and puts it on the item, so the session's alerts gather there. Nothing here checks items off;
// only the person does, in the app.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const checklistUsage = `agentping checklist: the Agent Checklist checklist of what your sessions are working on, one list per project.

Items are normally added by the AI on this computer when a session sends its first alert. Use this when that didn't
happen, or to add an item yourself. Only the person checks items off, in the Agent Checklist app; this command can't.

Usage:
  agentping checklist list [--all | --project NAME] [--json]
      Open items of this project (the current folder's name), or of every project with --all.
      Each line: the item's id, its title, tags and how many sessions are on it, then its description.

  agentping checklist add "TITLE" [--description "TEXT"] [--project NAME] [--move] [--no-session] [--json]
      Add an open item, and put the session you're running in on it (found by itself inside Claude Code or Codex,
      so the session's alerts show under the item). An open item of the project with the same title is reused, not
      duplicated.
      TITLE          what the work is, as a short task: "Add dark mode to settings", not "Session 4" (120 characters max)
      --description  one or two sentences on what the work is and what done looks like (300 characters max)
      --project      the project it belongs to; defaults to this folder's name, which is what alerts use. A session
                     already known to Agent Checklist always uses its own project.
      --move         the session is already on another item: move it here (from its latest alert on)
      --no-session   add the item only, without putting this session on it
      --session TOOL:ID  a session other than the one you're in (TOOL is claude or codex)

For an AI asked to add something to the checklist:
  1. Run "agentping checklist list" and look for an open item that already covers the work.
  2. If one does, and this session's work belongs there, run "agentping checklist add" with that item's exact title.
     Otherwise add a new item with a title and description of your own.
  3. If add says the session is on another item, rerun with --move only if this session has moved on to the new work.
  Don't add an item per question or tiny chore, and don't add several items for one piece of work.
`

func checklistCommand(args []string) error {
	help := len(args) == 0 || args[0] == "help"
	for _, a := range args {
		help = help || a == "-h" || a == "--help"
	}
	if help {
		fmt.Print(checklistUsage)
		return nil
	}
	switch args[0] {
	case "list", "ls":
		return checklistList(args[1:])
	case "add":
		return checklistAdd(args[1:])
	}
	return fmt.Errorf("unknown checklist command %q (list or add; agentping checklist --help)", args[0])
}

// checklistArgs reads flags anywhere among the arguments (Go's flag package stops at the first word, and a title comes
// first). valued lists the flags that take a value.
func checklistArgs(args []string, valued ...string) (flags map[string]string, words []string, err error) {
	flags = map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			words = append(words, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		takes := false
		for _, v := range valued {
			takes = takes || v == name
		}
		switch {
		case takes && !hasValue:
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = args[i]
		case !takes && hasValue:
			return nil, nil, fmt.Errorf("--%s takes no value", name)
		}
		flags[name] = value
	}
	return flags, words, nil
}

func checklistKnown(flags map[string]string, known ...string) error {
	for f := range flags {
		ok := false
		for _, k := range known {
			ok = ok || k == f
		}
		if !ok {
			return fmt.Errorf("unknown option --%s (agentping checklist --help)", f)
		}
	}
	return nil
}

// checklistProject is the project alerts from here are filed under: the folder Claude Code was started in, else this one.
func checklistProject() string {
	if tool, id, ok := currentSession(); ok && isOtherTool(tool) {
		if t, ok := readHookTurn(hookTurnPath(tool, id)); ok && t.Project != "" {
			return t.Project
		}
	}
	return projectName(os.Getenv("CLAUDE_PROJECT_DIR"))
}

// runningSessionHere is the tool's running session whose folder holds this one, the newest when there are several.
func runningSessionHere(tool string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	best, bestAt := "", int64(0)
	for _, t := range hookTurns(time.Now()) {
		if t.Tool != tool || t.Dir == "" || !within(cwd, t.Dir) {
			continue
		}
		if t.Started > bestAt {
			best, bestAt = t.Session, t.Started
		}
	}
	return best
}

// within says dir is root or a folder inside it, following links (macOS's /tmp is /private/tmp).
func within(dir, root string) bool {
	for _, p := range []*string{&dir, &root} {
		if r, err := filepath.EvalSymlinks(*p); err == nil {
			*p = r
		}
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// currentSession is the Claude Code, Codex, Gemini CLI or opencode session this command runs inside, from what they put in the environment
// of the commands they run. ok=false outside one.
func currentSession() (tool, id string, ok bool) {
	// Gemini CLI and opencode don't give their commands the session's id, only a sign that they ran them. Their hooks
	// recorded the running turn and its folder (agents.go); a command runs in that folder or below it, during the turn.
	// They come first: they may have been started from inside a Claude Code session, whose variables they pass on.
	for _, t := range []struct{ tool, env string }{{"gemini", "GEMINI_CLI"}, {"opencode", "OPENCODE"}} {
		if os.Getenv(t.env) != "1" {
			continue
		}
		if id := runningSessionHere(t.tool); id != "" {
			return t.tool, id, true
		}
	}
	if id := os.Getenv("CLAUDE_CODE_SESSION_ID"); id != "" {
		return "claude", id, true
	}
	if id := os.Getenv("CODEX_THREAD_ID"); id != "" {
		return "codex", id, true
	}
	return "", "", false
}

type listedItem struct {
	ID          string   `json:"id"`
	Project     string   `json:"project"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Note        string   `json:"note,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	LooksDone   bool     `json:"looks_done,omitempty"`
	Sessions    int      `json:"sessions"`
}

var checklistTagNames = map[string]string{"verify": "waiting to verify", "release": "needs a release",
	"waiting": "waiting on someone"}

func checklistClient() (Config, string, error) {
	cfg := loadConfig()
	token := loadToken(cfg)
	if token == "" {
		return cfg, "", errors.New("not signed in; run agentping login")
	}
	return cfg, token, nil
}

func checklistList(args []string) error {
	flags, words, err := checklistArgs(args, "project")
	if err == nil {
		err = checklistKnown(flags, "project", "all", "json")
	}
	if err == nil && len(words) > 0 {
		err = fmt.Errorf("unexpected %q (agentping checklist --help)", words[0])
	}
	if err != nil {
		return err
	}
	cfg, token, err := checklistClient()
	if err != nil {
		return err
	}
	_, all := flags["all"]
	project, named := flags["project"]
	body := map[string]any{}
	if !all {
		if !named {
			project = checklistProject()
		}
		body["project"] = project
	}
	var res struct {
		Items []listedItem `json:"items"`
		apiError
	}
	st, err := post(cfg, token, "/v1/checklist/items", body, &res)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", cfg.URL, err)
	}
	switch {
	case st == 401:
		return errTokenRefused
	case st == 404:
		return errors.New("the server doesn't have the checklist commands yet")
	case st >= 300:
		return fmt.Errorf("checklist refused (%d %s)", st, res.Error)
	}
	if _, j := flags["json"]; j {
		return printJSON(map[string]any{"items": res.Items})
	}
	if len(res.Items) == 0 {
		if all {
			fmt.Println("No open items on the checklist.")
		} else {
			fmt.Printf("No open items in project %q. (agentping checklist list --all shows every project.)\n", project)
		}
		return nil
	}
	last := "\x00"
	for _, it := range res.Items {
		if all && it.Project != last {
			if last != "\x00" {
				fmt.Println()
			}
			fmt.Printf("%s\n", cmp.Or(it.Project, "(no project)"))
			last = it.Project
		}
		var extra []string
		for _, t := range it.Tags {
			extra = append(extra, cmp.Or(checklistTagNames[t], t))
		}
		if it.LooksDone {
			extra = append(extra, "looks done")
		}
		extra = append(extra, plural(it.Sessions, "session"))
		fmt.Printf("  %s  %s  (%s)\n", it.ID, it.Title, strings.Join(extra, ", "))
		if it.Description != "" {
			fmt.Printf("      %s\n", it.Description)
		}
		if it.Note != "" {
			fmt.Printf("      Note: %s\n", strings.ReplaceAll(it.Note, "\n", " "))
		}
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

func checklistAdd(args []string) error {
	flags, words, err := checklistArgs(args, "description", "project", "session")
	if err == nil {
		err = checklistKnown(flags, "description", "project", "session", "move", "no-session", "json")
	}
	if err != nil {
		return err
	}
	title := strings.Join(strings.Fields(strings.Join(words, " ")), " ")
	if title == "" {
		return errors.New(`give the item's title: agentping checklist add "TITLE" [--description "TEXT"]`)
	}
	if len([]rune(title)) > 120 {
		return fmt.Errorf("the title is %d characters; keep it to 120 and put the rest in --description", len([]rune(title)))
	}
	if d := flags["description"]; len([]rune(d)) > 300 {
		return fmt.Errorf("the description is %d characters; keep it to 300", len([]rune(d)))
	}
	project, named := flags["project"]
	if !named {
		project = checklistProject()
	}
	body := map[string]any{"title": title, "project": project}
	if d := strings.TrimSpace(flags["description"]); d != "" {
		body["description"] = d
	}
	_, noSession := flags["no-session"]
	tool, session, inSession := currentSession()
	if s, ok := flags["session"]; ok {
		t, id, cut := strings.Cut(s, ":")
		if !cut || !knownTool(t) || id == "" {
			return errors.New("--session takes TOOL:ID, e.g. claude:0f6c…, where TOOL is claude, codex, gemini, opencode or cursor")
		}
		tool, session, inSession = t, id, true
	}
	if inSession && !noSession {
		body["tool"], body["session_id"] = tool, session
		if _, ok := flags["move"]; ok {
			body["move"] = true
		}
	}
	cfg, token, err := checklistClient()
	if err != nil {
		return err
	}
	var res struct {
		ItemID             string `json:"item_id"`
		Title              string `json:"title"`
		Project            string `json:"project"`
		Created            bool   `json:"created"`
		Session            string `json:"session"`
		SessionItemID      string `json:"session_item_id"`
		SessionItemTitle   string `json:"session_item_title"`
		SessionItemChecked bool   `json:"session_item_checked"`
		apiError
	}
	st, err := post(cfg, token, "/v1/checklist/add", body, &res)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", cfg.URL, err)
	}
	switch {
	case st == 401:
		return errTokenRefused
	case st == 404:
		return errors.New("the server doesn't have the checklist commands yet")
	case st == 429:
		return errors.New("too many items added in the last hour; nothing was added")
	case st >= 300:
		return fmt.Errorf("checklist refused (%d %s)", st, res.Error)
	}
	if _, j := flags["json"]; j {
		out := map[string]any{"item_id": res.ItemID, "title": res.Title, "project": res.Project, "created": res.Created}
		if res.Session != "" {
			out["session"] = res.Session
		}
		if res.SessionItemID != "" {
			out["session_item"] = map[string]any{"id": res.SessionItemID, "title": res.SessionItemTitle,
				"checked": res.SessionItemChecked}
		}
		return printJSON(out)
	}
	where := cmp.Or(res.Project, "(no project)")
	if res.Created {
		fmt.Printf("✓ Added %q to the checklist of %s (%s).\n", res.Title, where, res.ItemID)
	} else {
		fmt.Printf("✓ %q was already open on the checklist of %s (%s).\n", res.Title, where, res.ItemID)
	}
	switch res.Session {
	case "filed":
		fmt.Println("  This session is on it now; its alerts show under the item.")
	case "moved":
		fmt.Println("  This session moved to it from its other item; its alerts from now on show here.")
	case "already":
		fmt.Println("  This session was already on it.")
	case "elsewhere":
		state := "open"
		if res.SessionItemChecked {
			state = "checked off"
		}
		fmt.Printf("  This session stays on %q (%s, %s). If it has moved on to this work, run the same command with --move.\n",
			res.SessionItemTitle, res.SessionItemID, state)
	default:
		if !inSession && !noSession {
			fmt.Println("  Not run inside a Claude Code, Codex, Gemini CLI or opencode session, so no session was put on it.")
		}
	}
	return nil
}
