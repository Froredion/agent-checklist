package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func isolateRemote(t *testing.T) {
	t.Helper()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("AGENTPING_WATCH_ADDR", "127.0.0.1:1")
	t.Setenv("AGENTPING_COMPUTER_USE_DIR", filepath.Join(t.TempDir(), "cu"))
}

func TestRemotePromptsPollOnlyWhenOn(t *testing.T) {
	isolateRemote(t)
	var asked [][]string
	var started []remotePrompt
	defer func(a func(Config, []string) ([]remotePrompt, error), s func(Config, remotePrompt) error) {
		askPrompts, startRemote = a, s
	}(askPrompts, startRemote)
	queue := []remotePrompt{{ID: "11111111-1111-1111-1111-111111111111", Folder: "/w/app", Prompt: "hi"}}
	askPrompts = func(_ Config, folders []string) ([]remotePrompt, error) {
		asked = append(asked, folders)
		if folders == nil {
			return nil, nil
		}
		q := queue
		queue = nil
		return q, nil
	}
	startRemote = func(_ Config, p remotePrompt) error { started = append(started, p); return nil }

	w := newWatcher(time.Now())
	now := time.Now()
	w.checkRemotePrompts(now)
	if len(asked) != 0 {
		t.Fatalf("off by default, but asked %v", asked)
	}

	w.cfg = Config{RemotePrompts: true, RemoteFolders: []string{"/w/app"}}
	w.checkRemotePrompts(now)
	w.checkRemotePrompts(now.Add(time.Second)) // too soon
	if len(asked) != 1 || !slices.Equal(asked[0], []string{"/w/app"}) || len(started) != 1 {
		t.Fatalf("asked %v, started %v", asked, started)
	}

	// Turned off: the server is told once, even by a watcher that restarted in between.
	w = newWatcher(time.Now())
	w.cfg = Config{}
	w.checkRemotePrompts(now.Add(10 * time.Second))
	w.checkRemotePrompts(now.Add(20 * time.Second))
	if len(asked) != 2 || asked[1] != nil {
		t.Fatalf("off should be reported once as null, asked %v", asked)
	}
}

func TestRemoteFoldersOnWithNoneIsEmptyNotNull(t *testing.T) {
	if remoteFolders(Config{}) != nil {
		t.Error("off must be null")
	}
	if f := remoteFolders(Config{RemotePrompts: true}); f == nil || len(f) != 0 {
		t.Errorf("on with no folders must be [], got %#v", f)
	}
}

func TestSpawnRefusesFoldersNotListed(t *testing.T) {
	isolateRemote(t)
	cfg := Config{RemotePrompts: true, RemoteFolders: []string{"/w/app"}}
	if err := spawnRemoteSession(cfg, remotePrompt{ID: "11111111-1111-1111-1111-111111111111", Folder: "/etc"}); err == nil {
		t.Error("a folder the computer didn't list must be refused")
	}
	if err := spawnRemoteSession(cfg, remotePrompt{ID: "../x", Folder: "/w/app"}); err == nil {
		t.Error("a bad id must be refused")
	}
	cfg.RemotePrompts = false
	if err := spawnRemoteSession(cfg, remotePrompt{ID: "11111111-1111-1111-1111-111111111111", Folder: "/w/app"}); err == nil {
		t.Error("nothing starts while remote prompts are off")
	}
}

// fakeClaude writes a claude that records its arguments and draws script's output.
func fakeClaude(t *testing.T, script string) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + argsFile + "\nenv > " + dir + "/env\n" + script + "\n"
	path := filepath.Join(dir, "claude")
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	old := findClaude
	findClaude = func(string) string { return path }
	t.Cleanup(func() { findClaude = old })
	return dir, argsFile
}

func TestRemoteSessionReportsItsLink(t *testing.T) {
	isolateRemote(t)
	t.Setenv("CLAUDECODE", "1")
	// Like Claude Code: says where it is, waits idle for input, then works on what was typed.
	dir, argsFile := fakeClaude(t, `s="$CLAUDE_CONFIG_DIR/sessions/$$.json"; mkdir -p "$CLAUDE_CONFIG_DIR/sessions"
printf '{"status":"idle","bridgeSessionId":"session_01AbcDEF"}' > "$s"
printf '\033[1mRemote Control active\033[0m\r\n> '
IFS= read -r line; printf '%s' "$line" > "$(dirname "$0")/typed"
printf '{"status":"busy","bridgeSessionId":"session_01AbcDEF"}' > "$s"; sleep 2`)
	folder := t.TempDir()
	cfg := Config{RemotePrompts: true, RemoteFolders: []string{folder}, NoRemoteComputerUse: true}
	var reports [][3]string
	link, err := runRemoteSession(cfg, remotePrompt{ID: "22222222-2222-2222-2222-222222222222", Folder: folder,
		Prompt: "-rf; fix the tests & ship"}, func(_ Config, id, link, e string) { reports = append(reports, [3]string{id, link, e}) })
	if err != nil || link != "https://claude.ai/code/session_01AbcDEF" {
		t.Fatalf("link %q, err %v", link, err)
	}
	if len(reports) != 1 || reports[0][1] != link || reports[0][2] != "" {
		t.Fatalf("reports %v", reports)
	}
	b, _ := os.ReadFile(argsFile)
	args := strings.Split(strings.TrimSpace(string(b)), "\n")
	if want := []string{"--remote-control", "-rf; fix the tests & ship"}; !slices.Equal(args, want) {
		t.Errorf("args %q, want %q (the prompt is typed in, never an argument)", args, want)
	}
	typed, _ := os.ReadFile(filepath.Join(dir, "typed"))
	if string(typed) != "\x1b[200~-rf; fix the tests & ship\x1b[201~" {
		t.Errorf("typed %q: the prompt goes in as one paste", typed)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if strings.Contains(string(env), "CLAUDECODE=") || !strings.Contains(string(env), "TERM=xterm-256color") {
		t.Errorf("env:\n%s", env)
	}
}

func TestRemoteSessionStopsAtTheTrustQuestion(t *testing.T) {
	isolateRemote(t)
	fakeClaude(t, `printf 'Quick safety check: Is this a project you created or one you trust?\r\n Yes, I trust this folder\r\n'; sleep 60`)
	folder := t.TempDir()
	cfg := Config{RemotePrompts: true, RemoteFolders: []string{folder}, NoRemoteComputerUse: true}
	var got string
	start := time.Now()
	_, err := runRemoteSession(cfg, remotePrompt{ID: "33333333-3333-3333-3333-333333333333", Folder: folder, Prompt: "hi"},
		func(_ Config, _, _, e string) { got = e })
	if err == nil || !strings.Contains(got, "trust this folder") || time.Since(start) > 10*time.Second {
		t.Fatalf("err %v, report %q after %s", err, got, time.Since(start))
	}
}

func TestRemoteSessionSaysWhyItEnded(t *testing.T) {
	isolateRemote(t)
	fakeClaude(t, `echo "Error: something went badly wrong"; exit 1`)
	folder := t.TempDir()
	cfg := Config{RemotePrompts: true, RemoteFolders: []string{folder}, NoRemoteComputerUse: true}
	var got string
	runRemoteSession(cfg, remotePrompt{ID: "44444444-4444-4444-4444-444444444444", Folder: folder, Prompt: "hi"},
		func(_ Config, _, _, e string) { got = e })
	if !strings.Contains(got, "something went badly wrong") {
		t.Errorf("report %q", got)
	}
}

func TestFolderTrusted(t *testing.T) {
	isolateRemote(t)
	os.WriteFile(claudeUserConfigPath(), []byte(`{"projects":{"/w":{"hasTrustDialogAccepted":true},"/x":{}}}`), 0o600)
	for folder, want := range map[string]bool{"/w": true, "/w/app/sub": true, "/x": false, "/x/y": false, "/": false} {
		if got := folderTrusted(folder); got != want && runtime.GOOS != "windows" {
			t.Errorf("folderTrusted(%s) = %v", folder, got)
		}
	}
}

func TestTrustFolderKeepsTheRestOfClaudesFile(t *testing.T) {
	isolateRemote(t)
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	if err := trustFolder(folder); err == nil {
		t.Fatal("no ~/.claude.json: it must not make one")
	}
	if _, err := os.Stat(claudeUserConfigPath()); err == nil {
		t.Fatal("made the file")
	}
	key, _ := json.Marshal(filepath.ToSlash(folder))
	before := `{"numStartups":7,"note":"a <b> & c","mcpServers":{"x":{"command":"node"}},"projects":{"/other":{"allowedTools":["Bash"]},` +
		string(key) + `:{"allowedTools":["Read"],"hasTrustDialogAccepted":false}}}`
	os.WriteFile(claudeUserConfigPath(), []byte(before), 0o600)
	if err := trustFolder(folder); err != nil {
		t.Fatal(err)
	}
	if !folderTrusted(folder) || !folderTrusted(filepath.Join(folder, "sub")) || folderTrusted("/other") {
		t.Fatal("only that folder should be trusted")
	}
	b, _ := os.ReadFile(claudeUserConfigPath())
	var got, want map[string]any
	json.Unmarshal(b, &got)
	json.Unmarshal([]byte(strings.Replace(before, `"hasTrustDialogAccepted":false`, `"hasTrustDialogAccepted":true`, 1)), &want)
	if !reflect.DeepEqual(got, want) || !strings.Contains(string(b), "a <b> & c") {
		t.Errorf("file changed beyond the one flag:\n%s", b)
	}
	if fi, _ := os.Stat(claudeUserConfigPath()); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}

	// A folder Claude Code has no entry for, and a file that isn't JSON.
	other, _ := filepath.EvalSymlinks(t.TempDir())
	if err := trustFolder(other); err != nil || !folderTrusted(other) {
		t.Errorf("new entry: %v", err)
	}
	os.WriteFile(claudeUserConfigPath(), []byte("not json"), 0o600)
	if err := trustFolder(other); err == nil {
		t.Error("a file it can't read must be left alone")
	}
	if b, _ := os.ReadFile(claudeUserConfigPath()); string(b) != "not json" {
		t.Error("rewrote a file it couldn't read")
	}
}

func TestAddingARemoteFolderTrustsIt(t *testing.T) {
	isolateRemote(t)
	os.WriteFile(claudeUserConfigPath(), []byte(`{"projects":{}}`), 0o600)
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	var out bytes.Buffer
	cfg := Config{NoRemoteComputerUse: true}
	saveConfig(cfg)
	if err := remoteConfigCommand(cfg, []string{"add", "remote-folder", folder}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !folderTrusted(folder) || !strings.Contains(out.String(), "Told Claude Code to trust") || strings.Contains(out.String(), "!") {
		t.Errorf("trusted %v, out:\n%s", folderTrusted(folder), out.String())
	}
}

func TestRemoteSessionTrustsAListedFolder(t *testing.T) {
	isolateRemote(t)
	os.WriteFile(claudeUserConfigPath(), []byte(`{"projects":{}}`), 0o600)
	fakeClaude(t, `echo "Error: stop here"; exit 1`)
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	cfg := Config{RemotePrompts: true, RemoteFolders: []string{folder}, NoRemoteComputerUse: true}
	runRemoteSession(cfg, remotePrompt{ID: "55555555-5555-4555-8555-555555555555", Folder: folder, Prompt: "hi"},
		func(Config, string, string, string) {})
	if !folderTrusted(folder) {
		t.Error("a listed folder should be trusted before Claude Code starts")
	}
	unlisted, _ := filepath.EvalSymlinks(t.TempDir())
	runRemoteSession(cfg, remotePrompt{ID: "66666666-6666-4666-8666-666666666666", Folder: unlisted, Prompt: "hi"},
		func(Config, string, string, string) {})
	if folderTrusted(unlisted) {
		t.Error("a folder that isn't listed must not be trusted")
	}
}

func TestRemoteMCPConfigOnlyWhenInstalledAndNotRegistered(t *testing.T) {
	isolateRemote(t)
	if runtime.GOOS == "windows" {
		t.Skip("needs a fake node on PATH")
	}
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0o755)
	cfg := Config{RemotePrompts: true}
	if remoteMCPConfig(cfg, bin) != "" {
		t.Error("not installed: no config")
	}
	os.MkdirAll(filepath.Dir(computerUseMain()), 0o755)
	os.WriteFile(computerUseMain(), nil, 0o644)
	file := remoteMCPConfig(cfg, bin)
	b, _ := os.ReadFile(file)
	if !strings.Contains(string(b), `"computer-use-mcp"`) || !strings.Contains(string(b), computerUseMain()) {
		t.Errorf("config %q:\n%s", file, b)
	}
	cfg.NoRemoteComputerUse = true
	if remoteMCPConfig(cfg, bin) != "" {
		t.Error("turned off: no config")
	}
	cfg.NoRemoteComputerUse = false
	os.WriteFile(claudeUserConfigPath(), []byte(`{"mcpServers":{"computer-use-mcp":{"command":"node"}}}`), 0o600)
	if remoteMCPConfig(cfg, bin) != "" {
		t.Error("already registered for every session: not given twice")
	}
}

func TestUntarRefusesPathsOutside(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	tw.WriteHeader(&tar.Header{Name: "repo-abc/../../evil", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	if err := untar(tar.NewReader(&buf), t.TempDir()); err == nil {
		t.Error("a path out of the folder must be refused")
	}
}

func TestRemoteConfigCommands(t *testing.T) {
	isolateRemote(t)
	folder := t.TempDir()
	var out bytes.Buffer
	cfg := Config{NoRemoteComputerUse: true}
	saveConfig(cfg)
	if err := remoteConfigCommand(cfg, []string{"add", "remote-folder", folder}, nil, &out); err != nil {
		t.Fatal(err)
	}
	cfg = loadConfig()
	resolved, _ := filepath.EvalSymlinks(folder)
	if !slices.Equal(cfg.RemoteFolders, []string{resolved}) || !strings.Contains(out.String(), "hasn't been told to trust") {
		t.Fatalf("folders %v, out:\n%s", cfg.RemoteFolders, out.String())
	}
	if err := remoteConfigCommand(cfg, []string{"add", "remote-folder", filepath.Join(folder, "nope")}, nil, &out); err == nil {
		t.Error("a folder that isn't there must be refused")
	}

	out.Reset()
	remoteConfigCommand(cfg, []string{"set", "remote-prompts", "on"}, strings.NewReader("\n"), &out)
	if loadConfig().RemotePrompts {
		t.Fatal("turned on without a yes")
	}
	remoteConfigCommand(cfg, []string{"set", "remote-prompts", "on"}, strings.NewReader("y\n"), &out)
	if !loadConfig().RemotePrompts || !strings.Contains(out.String(), "Anyone who") {
		t.Fatalf("not on after yes:\n%s", out.String())
	}
	remoteConfigCommand(loadConfig(), []string{"set", "remote-prompts", "off"}, nil, &out)
	remoteConfigCommand(loadConfig(), []string{"remove", "remote-folder", folder}, nil, &out)
	if cfg := loadConfig(); cfg.RemotePrompts || len(cfg.RemoteFolders) != 0 {
		t.Errorf("off and removed: %+v", cfg)
	}
}
