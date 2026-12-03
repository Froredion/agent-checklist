package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

// install merges agentping's hooks into Claude Code and Codex, idempotently, backing up each file it changes
// (docs/PLAN.md §5). It replaces the Phase 0 bash hook's entries, so switching over is one command.
func install(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	noTest := fs.Bool("no-test", false, "don't send a test alert")
	noWatch := fs.Bool("no-watch", false, "don't start agentping watch")
	fs.Parse(args)

	cfg := loadConfig()
	token := loadToken(cfg)
	if token == "" {
		return errors.New("not signed in; run agentping login first")
	}
	exe, err := installedExe()
	if err != nil {
		return err
	}
	msg, err := installClaude(exe)
	if err != nil {
		return fmt.Errorf("Claude Code: %w", err)
	}
	fmt.Println(msg)
	msg, err = installCodex(exe)
	if err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	fmt.Println(msg)
	// The other tools: one that can't be set up doesn't stop the rest.
	for _, t := range otherToolSetups {
		if msg, err := t.install(exe); err != nil {
			fmt.Printf("! %s: %v\n", t.name, err)
		} else {
			fmt.Println(msg)
		}
	}
	if !*noWatch {
		// The backup for missed hooks; a failure here shouldn't undo the hooks.
		if msg, err := installWatchService(); err != nil {
			fmt.Println("! agentping watch:", err)
		} else {
			fmt.Println(msg)
		}
	}
	if !cfg.NoDesktopNotifications && os.Getenv("AGENTPING_HOME") == "" {
		// Alerts on this computer too; without them the phone still works.
		if msg, err := setupDesktop(); err != nil {
			fmt.Println("! Notifications on this computer:", err)
		} else {
			fmt.Println(msg)
		}
	}
	if *noTest {
		return nil
	}
	err = sendTestWith(cfg, token)
	// The install one-liner skips login when a token is saved, so a computer that was removed in the app and is being
	// added back would stop here with a dead token. Sign in again on the spot.
	if errors.Is(err, errTokenRefused) && isTerminal(os.Stdin) && os.Getenv("AGENTPING_TOKEN") == "" {
		fmt.Println("This computer isn't connected to Agent Checklist any more (it may have been removed). Signing in again.")
		if err := login(nil); err != nil {
			return err
		}
		cfg = loadConfig()
		return sendTestWith(cfg, loadToken(cfg))
	}
	return err
}

func uninstall() error {
	msg, err := uninstallClaude()
	if err != nil {
		return fmt.Errorf("Claude Code: %w", err)
	}
	fmt.Println(msg)
	msg, err = uninstallCodex()
	if err != nil {
		return fmt.Errorf("Codex: %w", err)
	}
	fmt.Println(msg)
	for _, t := range otherToolSetups {
		if msg, err := t.uninstall(); err != nil {
			fmt.Printf("! %s: %v\n", t.name, err)
		} else {
			fmt.Println(msg)
		}
	}
	if os.Getenv("AGENTPING_HOME") == "" {
		if msg, err := uninstallWatchService(); err == nil {
			fmt.Println(msg)
		}
		uninstallDesktop()
		if desktopAppPath() != "" {
			if msg, err := uninstallDesktopApp(); err != nil {
				fmt.Println("! Desktop app:", err)
			} else {
				fmt.Println(msg)
			}
		}
	}
	fmt.Printf("Not removed: agentping itself (%s), its settings (%s) and this computer's sign-in. "+
		"To remove those too: agentping logout, then delete them.\n", exeOrName(), configDir())
	return nil
}

func exeOrName() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "agentping"
}

// backupOnce keeps a file as it was before agentping first touched it. A later backup would only hold agentping's own
// hooks, and overwrite the one worth having.
func backupOnce(path string, data []byte) error {
	bak := path + ".agentping.bak"
	if _, err := os.Stat(bak); err == nil {
		return nil
	}
	return os.WriteFile(bak, data, 0o600)
}

// installedExe is the path hooks call. A `go run` binary is deleted when it exits, so refuse that.
func installedExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if strings.Contains(exe, "go-build") {
		return "", errors.New("run install from the built agentping binary, not go run")
	}
	return exe, nil
}

// ---- Claude Code: ~/.claude/settings.json ----

type hookSpec struct{ event, arg string }

// Stop, PermissionRequest and Notification send alerts; UserPromptSubmit, PostToolUse and SessionEnd mean the user
// is back (§3). PermissionRequest covers approvals, questions and plans; Notification the other prompts.
var claudeHooks = []hookSpec{
	{"Stop", "finished"}, {"PermissionRequest", "needs_input"}, {"Notification", "needs_input"},
	{"UserPromptSubmit", "resolve"}, {"PostToolUse", "resolve"}, {"SessionEnd", "resolve"},
}

func claudeSettingsPath() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "settings.json")
}

// The CLI was called pingback until 2026-11-06; its hooks are still ours, so install replaces them.
// The program has to be what the command runs: `echo agentping hook claude finished >> notes.txt` is someone else's.
const pathToProgram = `(?:"[^"]*[\\/]|"|'(?:[^']|'\\''|'')*[\\/]|'|[^\s"'|;&<>]*[\\/])?`

var (
	ourClaudeCommand = regexp.MustCompile(`^\s*(?:&\s*)?` + pathToProgram + `(?:agentping|pingback)(?:\.exe)?["']?\s+hook\s+(?:claude|codex|gemini|opencode|cursor)\b`)
	ourBashHook      = regexp.MustCompile(`^\s*(?:(?:ba)?sh\s+)?` + pathToProgram + `pingback-notify(?:\.sh)?["']?(?:\s|$)`)
)

// isOurProgram says whether a notify's program is this CLI, under its old name or its new one, or the Phase 0 bash hook.
// The file's name decides, not a word somewhere in its path: GitHub\pingback\scripts\my-notify.exe is someone else's.
func isOurProgram(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	name := strings.ToLower(argv[0][strings.LastIndexAny(argv[0], `\/`)+1:])
	switch strings.TrimSuffix(name, ".exe") {
	case "agentping", "pingback", "pingback-notify", "pingback-notify.sh":
		return true
	}
	return false
}

// previousNotify finds what the Codex app's codex-computer-use keeps in --previous-notify: every time it starts, it wraps
// whatever notify it finds in itself, agentping included (found on a real PC).
func previousNotify(argv []string) (at int, prev []string) {
	for i, a := range argv {
		if a == "--previous-notify" && i+1 < len(argv) && json.Unmarshal([]byte(argv[i+1]), &prev) == nil {
			return i, prev
		}
	}
	return -1, nil
}

// isOurNotify says whether a Codex notify line runs this CLI, directly or wrapped by the Codex app's program.
func isOurNotify(line string) bool {
	argv, ok := parseNotify(line)
	if !ok {
		return false
	}
	_, prev := previousNotify(argv)
	return isOurProgram(argv) || isOurProgram(prev)
}

// isOurs matches this CLI's hook commands and the Phase 0 bash hook's.
func isOurs(command string) bool {
	return ourBashHook.MatchString(command) || ourClaudeCommand.MatchString(command)
}

type hookGroup struct {
	Hooks []struct {
		Command string `json:"command"`
	} `json:"hooks"`
}

func groupIsOurs(raw json.RawMessage) bool {
	var g hookGroup
	if json.Unmarshal(raw, &g) != nil {
		return false
	}
	for _, h := range g.Hooks {
		if isOurs(h.Command) {
			return true
		}
	}
	return false
}

func installClaude(exe string) (string, error) {
	path := claudeSettingsPath()
	err := addHooks(path, claudeHooks, exe, "claude")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Claude Code hooks added to %s (your file from before agentping: %s.agentping.bak)", path, path), nil
}

func uninstallClaude() (string, error) {
	path := claudeSettingsPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "- Claude Code: no settings file, nothing to remove", nil
	}
	err := editHooks(path, nil, func(_ string, groups []json.RawMessage) []json.RawMessage {
		return withoutOurs(groups)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("✓ Claude Code hooks removed from %s", path), nil
}

// withoutOurs takes agentping's hooks out of each group. A group keeps anything else it holds, and goes only when ours was
// all it had.
func withoutOurs(groups []json.RawMessage) []json.RawMessage {
	out := groups[:0:0]
	for _, g := range groups {
		if !groupIsOurs(g) {
			out = append(out, g)
			continue
		}
		ms, err := parseObject(g)
		raw, ok := get(ms, "hooks")
		var hooks []json.RawMessage
		if err != nil || !ok || json.Unmarshal(raw, &hooks) != nil {
			continue
		}
		var kept []json.RawMessage
		for _, h := range hooks {
			var c struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(h, &c) != nil || !isOurs(c.Command) {
				kept = append(kept, h)
			}
		}
		if len(kept) > 0 {
			out = append(out, renderObject(set(ms, "hooks", marshal(kept)), ""))
		}
	}
	return out
}

// addHooks puts agentping's hooks for tool into a Claude Code settings.json or Codex hooks.json (same shape),
// replacing any it put there before.
func addHooks(path string, specs []hookSpec, exe, tool string) error {
	return editHooks(path, specs, func(event string, groups []json.RawMessage) []json.RawMessage {
		for _, h := range specs {
			if h.event == event {
				cmd := hookCommand(exe, tool, h.arg)
				ours := marshal(map[string]any{"hooks": []map[string]string{{"type": "command", "command": cmd}}})
				return append(withoutOurs(groups), ours)
			}
		}
		return groups
	})
}

// editHooks rewrites each hook event's list with fn, keeping every other setting and the file's key order.
// Events left empty are dropped. The events in add are created if missing.
func editHooks(path string, add []hookSpec, fn func(event string, groups []json.RawMessage) []json.RawMessage) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		data = []byte("{}")
	} else if err != nil {
		return err
	}
	settings, err := parseObject(data)
	if err != nil {
		return fmt.Errorf("%s isn't valid JSON: %w", path, err)
	}
	var hooks []member
	if raw, ok := get(settings, "hooks"); ok {
		if hooks, err = parseObject(raw); err != nil {
			return fmt.Errorf("%s: \"hooks\" isn't an object", path)
		}
	}
	for _, h := range add {
		if _, ok := get(hooks, h.event); !ok {
			hooks = append(hooks, member{h.event, json.RawMessage("[]")})
		}
	}
	kept := hooks[:0:0]
	for _, m := range hooks {
		var groups []json.RawMessage
		if json.Unmarshal(m.val, &groups) != nil {
			kept = append(kept, m) // not a list; leave whatever it is alone
			continue
		}
		groups = fn(m.key, groups)
		if len(groups) == 0 {
			continue
		}
		kept = append(kept, member{m.key, marshal(groups)})
	}
	settings = set(settings, "hooks", renderObject(kept, "  "))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		if err := backupOnce(path, data); err != nil {
			return err
		}
	}
	return writeFileAtomic(path, renderObject(settings, ""), 0o644)
}

// ourHooks counts agentping's hooks in a settings.json or hooks.json, and whether one is the Phase 0 bash hook.
func ourHooks(path string) (n int, old bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	settings, err := parseObject(data)
	raw, ok := get(settings, "hooks")
	if err != nil || !ok {
		return 0, false
	}
	hooks, _ := parseObject(raw)
	for _, m := range hooks {
		var groups []json.RawMessage
		json.Unmarshal(m.val, &groups)
		for _, g := range groups {
			if groupIsOurs(g) {
				n++
				old = old || bytes.Contains(g, []byte("pingback-notify"))
			}
		}
	}
	return n, old
}

func claudeStatus() string {
	n, old := ourHooks(claudeSettingsPath())
	switch {
	case n == 0:
		return "not installed (agentping install)"
	case old:
		return "the Phase 0 bash hook; run agentping install to switch"
	case n < len(claudeHooks):
		return fmt.Sprintf("%d of %d hooks; run agentping install", n, len(claudeHooks))
	default:
		return "hooks installed"
	}
}

// ---- Codex: ~/.codex/config.toml ----

func codexConfigPath() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return filepath.Join(d, "config.toml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex", "config.toml")
}

func codexHooksPath() string {
	return filepath.Join(filepath.Dir(codexConfigPath()), "hooks.json")
}

// Codex's notify only reports finished turns. Its hooks add approvals (PermissionRequest) and the user coming back.
var codexHooks = []hookSpec{
	{"PermissionRequest", "needs_input"}, {"UserPromptSubmit", "resolve"}, {"PostToolUse", "resolve"},
}

var notifyLine = regexp.MustCompile(`^\s*(notify|"notify"|'notify')\s*=`)

// validTOML checks a whole config.toml, so a file that's already broken is left alone and an edit can't break a good one:
// Codex refuses to start on a config it can't parse.
func validTOML(data []byte) error {
	// Codex's parser takes TOML 1.1 (a line break or a trailing comma in an inline table, \e, a time with no seconds). Found
	// against real Codex: on 1.0 this refused files Codex runs happily and said Codex wouldn't start.
	os.Setenv("BURNTSUSHI_TOML_110", "1")
	defer os.Unsetenv("BURNTSUSHI_TOML_110")
	var v map[string]any
	return toml.Unmarshal(trimBOM(data), &v)
}

// codexHooksOutdated: on Windows Codex runs hooks through PowerShell, where the quoted command agentping used to write is a
// parse error, so every prompt and tool call showed "Hook failed".
func codexHooksOutdated() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	data, err := os.ReadFile(codexHooksPath())
	return err == nil && outdatedCodexHook.Match(data)
}

var outdatedCodexHook = regexp.MustCompile(`"command"\s*:\s*"\\"[^\n]*(agentping|pingback)(\.exe)?\\"\s+hook\s+codex\b`)

// Codex allows one notify program, set by a top-level `notify`. agentping's goes first in the file so it stays above
// every [table]. When another program is already set, agentping chains it: `agentping hook codex --chain <program...>`
// runs that program with the same JSON, and uninstall puts it back.
func installCodex(exe string) (string, error) {
	path := codexConfigPath()
	_, lookErr := exec.LookPath("codex")
	if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) && lookErr != nil {
		return "- Codex not found, skipped", nil
	}
	// Before the first edit, so a bad hooks.json can't leave Codex half installed.
	if data, err := os.ReadFile(codexHooksPath()); err == nil {
		if _, err := parseObject(data); err != nil {
			return "", fmt.Errorf("%s isn't valid JSON: %w", codexHooksPath(), err)
		}
	}
	msg, err := installCodexNotify(exe)
	if err != nil {
		return "", err
	}
	if err := addHooks(codexHooksPath(), codexHooks, exe, "codex"); err != nil {
		return "", err
	}
	// Codex runs a new or changed hook only once the user has trusted it; agentping doesn't do that for them.
	return msg + fmt.Sprintf("\n✓ Codex hooks added to %s; open Codex and approve them in /hooks", codexHooksPath()), nil
}

func installCodexNotify(exe string) (string, error) {
	path := codexConfigPath()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := validTOML(data); err != nil {
		return fmt.Sprintf("! %s isn't valid TOML, so it's left as it is (Codex won't start until it's fixed): %v", path, err), nil
	}
	lines := splitLines(string(trimBOM(data)))
	var chain []string
	notify := ""
	for _, i := range topLevelNotify(lines) {
		argv, ok := parseNotify(lines[i])
		if !ok {
			return fmt.Sprintf("! %s has a notify setting agentping can't read; add agentping by hand: %s", path,
				codexNotify(exe, nil)), nil
		}
		if at, prev := previousNotify(argv); isOurProgram(prev) {
			// The Codex app's program wrapped ours, so that already runs both. Only the path may need updating.
			prev[0] = exe
			argv[at+1] = string(marshal(prev))
			notify = notifyFromArgv(argv)
		} else if isOurProgram(argv) {
			chain = chainedNotify(argv)
		} else {
			chain = argv
		}
	}
	if notify == "" {
		notify = codexNotify(exe, chain)
	}
	out := append([]string{notify}, withoutNotify(lines)...)
	if err := validTOML([]byte(strings.Join(out, "\n") + "\n")); err != nil {
		return fmt.Sprintf("! adding agentping to %s would break it (%v), so it's left as it is; add it by hand: %s", path, err,
			codexNotify(exe, chain)), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if data != nil {
		if err := backupOnce(path, data); err != nil {
			return "", err
		}
	}
	if err := writeFileAtomic(path, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	msg := fmt.Sprintf("✓ Codex notify set in %s (your file from before agentping: %s.agentping.bak)", path, path)
	if len(chain) > 0 {
		msg += fmt.Sprintf("; it still runs %s too", filepath.Base(chain[0]))
	}
	return msg, nil
}

func codexNotify(exe string, chain []string) string {
	argv := []string{exe, "hook", "codex"}
	if len(chain) > 0 {
		argv = append(append(argv, "--chain"), chain...)
	}
	return notifyFromArgv(argv)
}

func notifyFromArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = tomlString(a)
	}
	return "notify = [" + strings.Join(parts, ", ") + "]"
}

var tomlLiteral = regexp.MustCompile(`'([^']*)'`)

// parseNotify reads a one-line `notify = [...]` of TOML basic or literal strings.
func parseNotify(line string) ([]string, bool) {
	rhs := strings.TrimSpace(line[strings.Index(line, "=")+1:])
	if i := strings.LastIndex(rhs, "]"); i >= 0 && strings.HasPrefix(strings.TrimSpace(rhs[i+1:]), "#") {
		rhs = rhs[:i+1] // a comment after the list
	}
	var argv []string
	if json.Unmarshal([]byte(rhs), &argv) == nil {
		return argv, true
	}
	rhs = tomlLiteral.ReplaceAllStringFunc(rhs, func(m string) string { return string(marshal(m[1 : len(m)-1])) })
	return argv, json.Unmarshal([]byte(rhs), &argv) == nil
}

// chainedNotify is the program after --chain in agentping's own notify, or nil.
func chainedNotify(argv []string) []string {
	for i, a := range argv {
		if a == "--chain" {
			return argv[i+1:]
		}
	}
	return nil
}

func uninstallCodex() (string, error) {
	msg, err := uninstallCodexNotify()
	if err != nil {
		return "", err
	}
	if n, _ := ourHooks(codexHooksPath()); n > 0 {
		err := editHooks(codexHooksPath(), nil, func(_ string, groups []json.RawMessage) []json.RawMessage {
			return withoutOurs(groups)
		})
		if err != nil {
			return "", err
		}
		msg += fmt.Sprintf("\n✓ Codex hooks removed from %s", codexHooksPath())
	}
	return msg, nil
}

func uninstallCodexNotify() (string, error) {
	path := codexConfigPath()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "- Codex: no config, nothing to remove", nil
	} else if err != nil {
		return "", err
	}
	lines := splitLines(string(trimBOM(data)))
	var chain []string
	ours := false
	for _, i := range topLevelNotify(lines) {
		if isOurNotify(lines[i]) {
			ours = true
			if argv, ok := parseNotify(lines[i]); ok {
				at, prev := previousNotify(argv)
				if at < 0 {
					chain = chainedNotify(argv)
					continue
				}
				// Wrapped by the Codex app's program: keep it, and what agentping chained if that's something else.
				chain = append([]string{}, argv[:at]...)
				if c := chainedNotify(prev); len(c) > 0 && c[0] != argv[0] {
					chain = append(chain, "--previous-notify", string(marshal(c)))
				}
				chain = append(chain, argv[at+2:]...)
			}
		}
	}
	if !ours {
		return "- Codex: agentping wasn't set as notify", nil
	}
	msg := fmt.Sprintf("✓ Codex notify removed from %s", path)
	kept := withoutNotify(lines)
	if len(chain) > 0 {
		kept = append([]string{notifyFromArgv(chain)}, kept...)
		msg = fmt.Sprintf("✓ Codex notify in %s set back to %s", path, filepath.Base(chain[0]))
	}
	if err := writeFileAtomic(path, []byte(strings.Join(kept, "\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	return msg, nil
}

// withoutNotify drops every top-level notify line: Codex reads only one, and installCodex writes agentping's first.
func withoutNotify(lines []string) []string {
	drop := map[int]bool{}
	for _, i := range topLevelNotify(lines) {
		drop[i] = true
	}
	var out []string
	for i, l := range lines {
		if !drop[i] {
			out = append(out, l)
		}
	}
	return out
}

// topLevelNotify is where `notify =` lines are before the first [table]; one inside a table is something else. A line
// inside a multi-line array or string isn't a key or a table at all.
func topLevelNotify(lines []string) []int {
	var out []int
	depth, inString := 0, ""
	for i, l := range lines {
		if inString == "" && depth == 0 {
			if strings.HasPrefix(strings.TrimSpace(l), "[") {
				break
			}
			if notifyLine.MatchString(l) {
				out = append(out, i)
			}
		}
		depth, inString = scanTOMLLine(l, depth, inString)
	}
	return out
}

// scanTOMLLine tracks open arrays and multi-line strings across a line.
func scanTOMLLine(l string, depth int, inString string) (int, string) {
	for i := 0; i < len(l); i++ {
		rest := l[i:]
		switch {
		case inString != "":
			if inString == `"""` && l[i] == '\\' {
				i++
			} else if strings.HasPrefix(rest, inString) {
				i += len(inString) - 1
				inString = ""
			}
		case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, "'''"):
			inString = rest[:3]
			i += 2
		case l[i] == '"' || l[i] == '\'':
			// A one-line string.
			q := l[i]
			for i++; i < len(l) && l[i] != q; i++ {
				if q == '"' && l[i] == '\\' {
					i++
				}
			}
		case l[i] == '#':
			return depth, inString
		case l[i] == '[':
			depth++
		case l[i] == ']':
			depth--
		}
	}
	return depth, inString
}

func codexStatus() string {
	data, err := os.ReadFile(codexConfigPath())
	if err != nil {
		return "not installed"
	}
	lines := splitLines(string(trimBOM(data)))
	for _, i := range topLevelNotify(lines) {
		switch l := lines[i]; {
		case strings.Contains(l, "pingback-notify"):
			return "the Phase 0 bash hook; run agentping install to switch"
		case isOurNotify(l):
			if n, _ := ourHooks(codexHooksPath()); n < len(codexHooks) || codexHooksOutdated() {
				return "notify installed, approval hooks missing; run agentping install"
			}
			return "notify and hooks installed"
		default:
			return "another notify program is set; run agentping install to add agentping alongside it"
		}
	}
	return "not installed"
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// A JSON string is a valid TOML basic string.
func tomlString(s string) string {
	return string(marshal(s))
}

// marshal is json.Marshal without HTML escaping, so a user's `2>&1` stays readable in their settings.
func marshal(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// quoteArg quotes a path for the shell Claude Code runs hook commands in: bash, Git Bash on Windows. Double quotes read
// best, but bash still expands $ and backticks in them and collapses \\, and a backslash before them doesn't survive
// MSYS's parsing of bash's command line, so such a path goes in single quotes.
func quoteArg(s string) string {
	// Git Bash's start-up collapses a network path's \\ before bash sees the command, even in single quotes, and it takes
	// forward slashes (found on a real PC, where a real turn sent nothing).
	if runtime.GOOS == "windows" && strings.HasPrefix(s, `\\`) {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	if strings.ContainsAny(s, "$`") || strings.Contains(s, `\\`) {
		return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// unquoteArg undoes quoteArg, for doctor.
func unquoteArg(s string) string {
	if strings.HasPrefix(s, "'") {
		return strings.ReplaceAll(strings.Trim(s, "'"), `'\''`, "'")
	}
	return strings.ReplaceAll(strings.Trim(s, `"`), `\"`, `"`)
}

// otherToolSetups installs, removes and reports on the tools besides Claude Code and Codex (agents.go).
var otherToolSetups = []struct {
	name      string
	install   func(exe string) (string, error)
	uninstall func() (string, error)
	status    func() string
}{
	{"Gemini CLI", installGemini, uninstallGemini, geminiStatus},
	{"opencode", installOpencode, uninstallOpencode, opencodeStatus},
	{"Cursor", installCursor, uninstallCursor, cursorStatus},
}

// hookCommand is the command line for one hook. On Windows Codex runs hooks through PowerShell (found on a real PC), where
// a quoted path followed by arguments is a parse error, so it needs the call operator.
func hookCommand(exe, tool, arg string) string {
	// Gemini CLI runs them through PowerShell on Windows too (its getShellConfiguration).
	if (tool == "codex" || tool == "gemini") && runtime.GOOS == "windows" {
		return "& '" + strings.ReplaceAll(exe, "'", "''") + "' hook " + tool + " " + arg
	}
	return quoteArg(exe) + " hook " + tool + " " + arg
}

// ---- JSON objects that keep their key order ----

type member struct {
	key string
	val json.RawMessage
}

func parseObject(data []byte) ([]member, error) {
	dec := json.NewDecoder(bytes.NewReader(trimBOM(data)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("expected an object")
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out = append(out, member{t.(string), raw})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("there's more after the closing brace")
	}
	return out, nil
}

func get(ms []member, key string) (json.RawMessage, bool) {
	for _, m := range ms {
		if m.key == key {
			return m.val, true
		}
	}
	return nil, false
}

func set(ms []member, key string, val json.RawMessage) []member {
	for i := range ms {
		if ms[i].key == key {
			ms[i].val = val
			return ms
		}
	}
	return append(ms, member{key, val})
}

// renderObject writes the members two-space indented; prefix is the indent of the line the object starts on.
func renderObject(ms []member, prefix string) []byte {
	if len(ms) == 0 {
		return []byte("{}")
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, m := range ms {
		k := marshal(m.key)
		var v bytes.Buffer
		if json.Indent(&v, m.val, prefix+"  ", "  ") != nil {
			v.Write(m.val)
		}
		fmt.Fprintf(&b, "%s  %s: %s", prefix, k, v.Bytes())
		if i < len(ms)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString(prefix + "}")
	if prefix == "" {
		b.WriteByte('\n')
	}
	return b.Bytes()
}
