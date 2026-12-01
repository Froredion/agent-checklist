//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Text from the model reaches a chained notify as its argument. Through a .cmd, Go's quoting let cmd.exe run it.
func TestChainedBatchFileDoesNotRunThePayload(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	out := filepath.Join(dir, "out.txt")
	script := filepath.Join(dir, "notify me.cmd") // a space, which plain cmd.exe parsing also gets wrong
	os.WriteFile(script, []byte("@echo off\r\necho %1>\""+out+"\"\r\n"), 0o644)

	payload := `{"msg":"a & echo injected>INJECTED.txt & b %PATH%"}`
	runChained([]string{script}, payload)
	got := string(waitForFile(t, out))
	if _, err := os.Stat("INJECTED.txt"); err == nil {
		t.Fatal("the payload ran as a command")
	}
	if !strings.Contains(got, "& echo injected") || !strings.Contains(got, "%PATH%") {
		t.Fatalf("the program got %q", got)
	}
}

// PowerShell started the way a hook used to start this exits 0 having run nothing.
func TestChainedPowerShellScriptRuns(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out.txt")
	script := filepath.Join(dir, "ding.ps1")
	os.WriteFile(script, []byte("Set-Content -LiteralPath '"+out+"' $args[0]\r\n"), 0o644)
	runChained([]string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}, "payload-text")
	if got := string(waitForFile(t, out)); !strings.Contains(got, "payload-text") {
		t.Fatalf("got %q", got)
	}
}

func TestBatchFileGetsItsArgumentsExactly(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "my script.cmd")
	os.WriteFile(script, []byte("@echo off\r\necho [%1][%2][%3][%4]\r\n"), 0o644)
	args := []string{script, "two words", "100%", `C:\trailing\`, "plain"}
	cmd := exec.Command(args[0], args[1:]...)
	prepareBatch(cmd, args)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	got := strings.TrimSpace(string(b))
	if want := `["two words"]["100%"]["C:\trailing\\"][plain]`; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// A second install or an uninstall must not overwrite the backup of the user's own file.
func TestBackupKeepsTheOriginal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	const original = `{"model":"opus"}`
	os.WriteFile(path, []byte(original), 0o644)
	for i := 0; i < 2; i++ {
		if _, err := installClaude(`C:\x\agentping.exe`); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := uninstallClaude(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path + ".agentping.bak"); string(b) != original {
		t.Fatalf("backup holds %s", b)
	}
}

// The Run key must start the watcher with no window, through the same path whatever it holds.
func TestRunValueStartsWithNoWindow(t *testing.T) {
	v := windowsWatchCommand(`C:\a b\agentping.exe`)
	if !strings.Contains(v, `conhost.exe" --headless "C:\a b\agentping.exe" watch --detach`) {
		t.Fatalf("%s", v)
	}
	m := runValueExe.FindStringSubmatch(v)
	if m == nil || m[1] != `C:\a b\agentping.exe` {
		t.Fatalf("reads back %q", m)
	}
	// Installs from before this form must still read as naming the program.
	if m := runValueExe.FindStringSubmatch(`"C:\old\agentping.exe" watch --detach`); m == nil || m[1] != `C:\old\agentping.exe` {
		t.Fatalf("old form reads back %q", m)
	}
}

// The check that now also guards the desktop installer. This test binary isn't signed by us.
func TestUnsignedBinaryFailsTheSignatureCheck(t *testing.T) {
	if err := verifySignature(os.Args[0]); err == nil {
		t.Fatal("passed as signed by us")
	}
}

// What updates leave beside the binary goes, including in a folder whose name Glob would misread.
func TestRemoveOldCopies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Tools [1]")
	os.MkdirAll(dir, 0o755)
	exe := filepath.Join(dir, "agentping.exe")
	keep := []string{"agentping.exe", "other.exe"}
	for _, n := range append(keep, "agentping.exe.old-123", ".agentping-update-999.exe") {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
	}
	removeOldCopies(exe)
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, ",") != strings.Join(keep, ",") {
		t.Fatalf("left %v", left)
	}
}

// os.SameFile says a console and NUL are the same file, so the old check said a real console wasn't a terminal.
func TestIsTerminalSaysNoForNulAndPipes(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) {
		t.Error("NUL taken for a terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isTerminal(r) {
		t.Error("a pipe taken for a terminal")
	}
}

// Codex runs hooks through PowerShell on Windows, where a quoted path followed by arguments is a parse error.
func TestCodexHooksRunInPowerShell(t *testing.T) {
	exe := `C:\b (x86)\O'Brien\agentping.exe`
	cmd := hookCommand(exe, "codex", "resolve")
	if want := `& 'C:\b (x86)\O''Brien\agentping.exe' hook codex resolve`; cmd != want {
		t.Fatalf("got %s", cmd)
	}
	if !isOurs(cmd) {
		t.Fatal("not seen as ours")
	}
	ps := filepath.Join(systemDir(), "WindowsPowerShell", "v1.0", "powershell.exe")
	// Parses and runs. The exe isn't there, so it fails with "not recognized" and not with a parse error.
	out, _ := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", cmd).CombinedOutput()
	if strings.Contains(string(out), "ParserError") || strings.Contains(string(out), "Unexpected token") {
		t.Fatalf("PowerShell can't parse %s: %s", cmd, out)
	}
	// Claude Code's stays quoted for bash.
	if got := hookCommand(`C:\a b\agentping.exe`, "claude", "resolve"); got != `"C:\a b\agentping.exe" hook claude resolve` {
		t.Fatalf("claude: %s", got)
	}
}

// Hooks written the old way must count as needing an install, which an update's refresh then does.
func TestOutdatedCodexHooksAreNoticed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(codexNotify(`C:\x\agentping.exe`, nil)+"\n"), 0o644)
	var groups []string
	for _, h := range codexHooks {
		groups = append(groups, `"`+h.event+`":[{"hooks":[{"type":"command","command":"\"C:\\x\\agentping.exe\" hook codex `+h.arg+`"}]}]`)
	}
	os.WriteFile(filepath.Join(dir, "hooks.json"), []byte(`{"hooks":{`+strings.Join(groups, ",")+`}}`), 0o644)
	if s := codexStatus(); !strings.HasPrefix(s, "notify installed, approval hooks missing") {
		t.Fatalf("status %q", s)
	}
	if _, err := installCodex(`C:\x\agentping.exe`); err != nil {
		t.Fatal(err)
	}
	if s := codexStatus(); s != "notify and hooks installed" {
		t.Fatalf("after install: %q", s)
	}
}
