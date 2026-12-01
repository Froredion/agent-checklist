package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Installer tests run against a throwaway config dir, never the real ~/.claude or ~/.codex.

const existingSettings = `{
  "model": "opus",
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "say done 2>&1"}]},
      {"hooks": [{"type": "command", "command": "\"/Users/me/.config/agentping/pingback-notify.sh\" claude finished"}]}
    ],
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "check.sh"}]}]
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}
`

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("settings aren't valid JSON: %v\n%s", err, b)
	}
	return m
}

func commands(settings map[string]any, event string) []string {
	var out []string
	groups, _ := settings["hooks"].(map[string]any)[event].([]any)
	for _, g := range groups {
		for _, h := range g.(map[string]any)["hooks"].([]any) {
			out = append(out, h.(map[string]any)["command"].(string))
		}
	}
	return out
}

func TestInstallClaude(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	os.WriteFile(path, []byte(existingSettings), 0o644)
	exe := "/usr/local/bin/agentping"

	for i := 0; i < 2; i++ { // twice: installing again changes nothing
		if _, err := installClaude(exe); err != nil {
			t.Fatal(err)
		}
	}
	s := readSettings(t, path)
	if got := commands(s, "Stop"); len(got) != 2 || got[0] != "say done 2>&1" ||
		got[1] != `"/usr/local/bin/agentping" hook claude finished` {
		t.Errorf("Stop: %q", got)
	}
	for _, h := range claudeHooks {
		if got := commands(s, h.event); !strings.HasSuffix(got[len(got)-1], "hook claude "+h.arg) {
			t.Errorf("%s: %q", h.event, got)
		}
	}
	if got := commands(s, "PreToolUse"); len(got) != 1 || s["model"] != "opus" || s["permissions"] == nil {
		t.Errorf("other settings changed: %v", s)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), `\u003e`) || strings.Index(string(raw), `"model"`) > strings.Index(string(raw), `"hooks"`) {
		t.Errorf("escaped or reordered:\n%s", raw)
	}
	if bak, _ := os.ReadFile(path + ".agentping.bak"); len(bak) == 0 {
		t.Error("no backup")
	}
	if claudeStatus() != "hooks installed" {
		t.Errorf("status: %s", claudeStatus())
	}

	if _, err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	s = readSettings(t, path)
	if got := commands(s, "Stop"); len(got) != 1 || got[0] != "say done 2>&1" {
		t.Errorf("after uninstall, Stop: %q", got)
	}
	if _, ok := s["hooks"].(map[string]any)["SessionEnd"]; ok {
		t.Error("empty SessionEnd left behind")
	}
}

func TestInstallClaudeNoSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "new"))
	if _, err := installClaude("/bin/agentping"); err != nil {
		t.Fatal(err)
	}
	s := readSettings(t, filepath.Join(dir, "new", "settings.json"))
	if len(commands(s, "Notification")) != 1 {
		t.Errorf("got %v", s)
	}
}

func TestInstallCodex(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "config.toml")
	os.WriteFile(path, []byte("notify = [\"/Users/me/.config/agentping/pingback-notify.sh\", \"codex\"]\nmodel = \"o4\"\n\n[tui]\nnotifications = true\n"), 0o644)

	for i := 0; i < 2; i++ {
		if _, err := installCodex(`C:\Program Files\agentping.exe`); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	want := "notify = [\"C:\\\\Program Files\\\\agentping.exe\", \"hook\", \"codex\"]\nmodel = \"o4\"\n\n[tui]\nnotifications = true\n"
	if string(b) != want {
		t.Errorf("got\n%s\nwant\n%s", b, want)
	}

	// Another program's notify is chained, not replaced, and comes back on uninstall. A notify inside a table is
	// something else and stays.
	other := "notify = ['/Apps/Other Notifier', \"turn-ended\"]\n\n[profiles.x]\nnotify = [\"keep\"]\n"
	os.WriteFile(path, []byte(other), 0o644)
	for i := 0; i < 2; i++ {
		if msg, _ := installCodex("/bin/agentping"); !strings.Contains(msg, "still runs Other Notifier") {
			t.Errorf("install %d: %s", i, msg)
		}
	}
	b, _ = os.ReadFile(path)
	want = "notify = [\"/bin/agentping\", \"hook\", \"codex\", \"--chain\", \"/Apps/Other Notifier\", \"turn-ended\"]\n\n[profiles.x]\nnotify = [\"keep\"]\n"
	if string(b) != want {
		t.Errorf("chained: got\n%s\nwant\n%s", b, want)
	}
	uninstallCodex()
	if b, _ := os.ReadFile(path); string(b) != "notify = [\"/Apps/Other Notifier\", \"turn-ended\"]\n\n[profiles.x]\nnotify = [\"keep\"]\n" {
		t.Errorf("after uninstall the other program isn't back: %q", b)
	}

	os.WriteFile(path, []byte("notify = [\n  \"multi\",\n]\n"), 0o644)
	if msg, _ := installCodex("/bin/agentping"); !strings.HasPrefix(msg, "!") {
		t.Errorf("a notify agentping can't read was changed: %s", msg)
	}

	os.WriteFile(path, []byte("notify = [\"/bin/agentping\", \"hook\", \"codex\"]\nmodel = \"o4\"\n"), 0o644)
	uninstallCodex()
	if b, _ := os.ReadFile(path); string(b) != "model = \"o4\"\n" {
		t.Errorf("after uninstall: %q", b)
	}
}

func TestInstallCodexHooks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model = \"o4\"\n"), 0o644)
	hooks := filepath.Join(dir, "hooks.json")
	os.WriteFile(hooks, []byte(`{"hooks": {"PreToolUse": [{"matcher": "^Bash$", "hooks": [{"type": "command", "command": "policy.py"}]}]}}`), 0o644)

	for i := 0; i < 2; i++ {
		if msg, err := installCodex("/bin/agentping"); err != nil || !strings.Contains(msg, "/hooks") {
			t.Fatalf("install %d: %s %v", i, msg, err)
		}
	}
	s := readSettings(t, hooks)
	for _, h := range codexHooks {
		if got := commands(s, h.event); len(got) != 1 || got[0] != hookCommand("/bin/agentping", "codex", h.arg) {
			t.Errorf("%s: %q", h.event, got)
		}
	}
	if codexStatus() != "notify and hooks installed" {
		t.Errorf("status: %s", codexStatus())
	}

	uninstallCodex()
	s = readSettings(t, hooks)
	if got := commands(s, "PreToolUse"); len(got) != 1 || got[0] != "policy.py" || len(s["hooks"].(map[string]any)) != 1 {
		t.Errorf("after uninstall: %v", s)
	}
}

// Hooks from when the CLI was called pingback are ours: install replaces them instead of adding a second set.
func TestOldNameIsOurs(t *testing.T) {
	for _, c := range []string{`"/Users/me/.local/bin/pingback" hook claude finished`, `C:\x\pingback.exe hook codex resolve`,
		`"/Users/me/.local/bin/agentping" hook claude resolve`} {
		if !isOurs(c) {
			t.Errorf("not ours: %s", c)
		}
	}
	if isOurs(`/bin/other hook claude finished`) {
		t.Error("someone else's hook taken as ours")
	}
	if !isOurNotify(`notify = ["/bin/pingback", "hook", "codex"]`) {
		t.Error("old Codex notify not ours")
	}
}

// codexConfig sets up a throwaway CODEX_HOME holding config.toml.
func codexConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A BOM is what Set-Content -Encoding UTF8 writes on Windows PowerShell. Left in place behind our line, Codex won't start.
func TestCodexConfigWithBOM(t *testing.T) {
	path := codexConfig(t, "\xef\xbb\xbfmodel = \"o4\"\n")
	if _, err := installCodex("/bin/agentping"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if bytes.Contains(b, []byte("\xef\xbb\xbf")) || validTOML(b) != nil || !bytes.HasPrefix(b, []byte("notify = ")) {
		t.Fatalf("%q", b)
	}
}

// A `[` line inside a multi-line array above notify isn't a table, and a quoted key is still notify.
func TestCodexConfigOddTOML(t *testing.T) {
	for _, cfg := range []string{
		"args = [\n  [\"a\"],\n]\nnotify = [\"/other\"]\n[t]\nx = 1\n",
		"s = \"\"\"\n[not a table]\n\"\"\"\nnotify = [\"/other\"]\n",
		"\"notify\" = [\"/other\"]\n",
		"notify = [\"/other\"] # a comment\n",
	} {
		path := codexConfig(t, cfg)
		if _, err := installCodex("/bin/agentping"); err != nil {
			t.Fatalf("%q: %v", cfg, err)
		}
		b, _ := os.ReadFile(path)
		if err := validTOML(b); err != nil {
			t.Errorf("%q became invalid: %v\n%s", cfg, err, b)
		}
		if first := strings.SplitN(string(b), "\n", 2)[0]; first != `notify = ["/bin/agentping", "hook", "codex", "--chain", "/other"]` {
			t.Errorf("%q: first line %s", cfg, first)
		}
	}
}

func TestCorruptCodexConfigIsLeftAlone(t *testing.T) {
	const corrupt = "model = \n[[[\n"
	path := codexConfig(t, corrupt)
	msg, err := installCodex("/bin/agentping")
	if err != nil || !strings.HasPrefix(msg, "! ") {
		t.Fatalf("%q %v", msg, err)
	}
	if b, _ := os.ReadFile(path); string(b) != corrupt {
		t.Fatalf("changed to %q", b)
	}
}

// A bad hooks.json is noticed before config.toml changes, so Codex isn't left half installed.
func TestCorruptCodexHooksStopsBeforeEditing(t *testing.T) {
	path := codexConfig(t, "model = \"o4\"\n")
	os.WriteFile(filepath.Join(filepath.Dir(path), "hooks.json"), []byte("{oops"), 0o644)
	if _, err := installCodex("/bin/agentping"); err == nil {
		t.Fatal("accepted")
	}
	if b, _ := os.ReadFile(path); string(b) != "model = \"o4\"\n" {
		t.Fatalf("config.toml changed to %q", b)
	}
}

// A word in the path doesn't make a program ours: GitHub\pingback\scripts\... is a program people keep in this repo's name.
func TestNotifyInAFolderNamedLikeUsIsChained(t *testing.T) {
	const theirs = `notify = ["C:\\Users\\me\\GitHub\\pingback\\scripts\\my-notify.exe"]`
	path := codexConfig(t, theirs+"\n")
	if _, err := installCodex("/bin/agentping"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"--chain", "C:\\Users\\me\\GitHub\\pingback\\scripts\\my-notify.exe"`) {
		t.Fatalf("not chained: %s", b)
	}
	if _, err := uninstallCodex(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.TrimSpace(string(b)) != theirs {
		t.Fatalf("not restored: %s", b)
	}
}

// The Codex app's codex-computer-use wraps whatever notify it finds, every time it starts (found on a real PC).
func TestCodexAppWrappingOurNotify(t *testing.T) {
	const wrapped = `notify = ['C:\app\codex-computer-use.exe', "turn-ended", "--previous-notify", ` +
		`'["C:\\old\\agentping.exe","hook","codex","--chain","C:\\app\\codex-computer-use.exe","turn-ended"]']`
	path := codexConfig(t, "model = \"o4\"\n"+wrapped+"\n")
	if !isOurNotify(wrapped) {
		t.Fatal("wrapped notify not seen as ours")
	}
	if _, err := installCodexNotify(`C:\new\agentping.exe`); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	if !strings.HasPrefix(s, `notify = ["C:\\app\\codex-computer-use.exe", "turn-ended", "--previous-notify", `) ||
		!strings.Contains(s, `C:\\\\new\\\\agentping.exe`) || strings.Contains(s, `C:\\\\old`) || validTOML(b) != nil {
		t.Fatalf("install: %s", s)
	}
	if _, err := uninstallCodexNotify(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if want := `notify = ["C:\\app\\codex-computer-use.exe", "turn-ended"]` + "\nmodel = \"o4\"\n"; string(b) != want {
		t.Fatalf("uninstall left %q, want %q", b, want)
	}
}

func TestStrangerSharingOurHookGroupStays(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	os.WriteFile(path, []byte(`{"hooks":{"Stop":[{"matcher":"x","hooks":[{"type":"command","command":"their-lint.sh"},`+
		`{"type":"command","command":"\"/old/agentping\" hook claude finished"}]}]}}`), 0o644)
	if _, err := installClaude("/bin/agentping"); err != nil {
		t.Fatal(err)
	}
	got := commands(readSettings(t, path), "Stop")
	if len(got) != 2 || got[0] != "their-lint.sh" || got[1] != `"/bin/agentping" hook claude finished` {
		t.Fatalf("after install: %q", got)
	}
	if _, err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	if got := commands(readSettings(t, path), "Stop"); len(got) != 1 || got[0] != "their-lint.sh" {
		t.Fatalf("after uninstall: %q", got)
	}
}

// Claude Code runs hooks in bash (Git Bash on Windows), where $ and backticks expand inside double quotes and \\ collapses.
func TestQuoteArgSurvivesBash(t *testing.T) {
	for _, exe := range []string{`C:\Program Files (x86)\agentping.exe`, `C:\b\$fix\O'Brien\agentping.exe`, "C:\\b\\`x`\\agentping.exe",
		`\\server\share\agentping.exe`} {
		q := quoteArg(exe)
		if strings.ContainsAny(exe, "$`") || (strings.HasPrefix(exe, `\\`) && runtime.GOOS != "windows") {
			if q[0] != '\'' {
				t.Errorf("%s: %s isn't single quoted", exe, q)
			}
		}
		command := q + " hook claude finished"
		if !isOurs(command) {
			t.Errorf("%s not seen as ours", command)
		}
		want := exe
		if runtime.GOOS == "windows" && strings.HasPrefix(exe, `\\`) { // Git Bash collapses the \\, and takes forward slashes
			want = strings.ReplaceAll(exe, `\`, "/")
		}
		m := hookExe.FindStringSubmatch(command)
		if m == nil || unquoteArg(m[1]) != want {
			t.Errorf("doctor reads %q back from %s", m, command)
		}
	}
}

// Every form this CLI and the Phase 0 bash hook have written has to stay ours, or install adds a second set.
func TestEveryFormWeWroteIsOurs(t *testing.T) {
	for _, c := range []string{
		`"/Users/me/.local/bin/agentping" hook claude finished`,
		`/usr/local/bin/agentping hook claude finished`,
		`agentping hook claude resolve`,
		`"C:\Program Files (x86)\agentping.exe" hook claude finished`,
		`'C:\b\$fix\O'\''Brien\agentping.exe' hook claude finished`,
		`'//localhost/C$/x/agentping.exe' hook claude finished`,
		`& 'C:\b (x86)\O''Brien\agentping.exe' hook codex resolve`,
		`"/Users/me/.claude/pingback/pingback-notify.sh" claude finished`,
		`"C:/Users/me/.claude/pingback/pingback-notify.sh" claude resolve`,
		`bash /Users/me/.claude/pingback/pingback-notify.sh claude finished`,
	} {
		if !isOurs(c) {
			t.Errorf("not ours: %s", c)
		}
	}
}

func TestValidTOMLTakesWhatCodexTakes(t *testing.T) {
	for _, good := range []string{"a = { b = 1,\n  c = 2 }\n", "a = { b = 1, }\n", "a = \"\\e\"\n", "a = \"\\x41\"\n", "a = 07:32\n"} {
		if err := validTOML([]byte(good)); err != nil {
			t.Errorf("refused %q: %v", good, err)
		}
	}
	for _, bad := range []string{"a = [\n", "= 1\n", "[a\nb = 1\n"} {
		if validTOML([]byte(bad)) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, set := os.LookupEnv("BURNTSUSHI_TOML_110"); set {
		t.Error("left set for the programs this starts")
	}
}

func TestHookCommandsNamedLikeOursAreNotOurs(t *testing.T) {
	for _, c := range []string{`not-my-pingback hook claude x`, `my-tool --name=pingback hook codex`,
		`echo agentping hook claude finished is what I want >> notes.txt`, `grep pingback-notify /var/log/app.log`,
		`cat /x/pingback-notify.sh`, `echo /x/agentping hook claude finished`, `foo; agentping hook claude finished`} {
		if isOurs(c) {
			t.Errorf("taken as ours: %s", c)
		}
	}
}

func TestParseObjectStrictness(t *testing.T) {
	for _, bad := range []string{`{"a":1}}`, `{"a":1} oops`, `{"a":1}{"b":2}`} {
		if _, err := parseObject([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if ms, err := parseObject([]byte("\xef\xbb\xbf{\"a\":1}\n")); err != nil || len(ms) != 1 {
		t.Errorf("BOM: %v %v", ms, err)
	}
}
