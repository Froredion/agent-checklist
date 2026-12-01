package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Keeping the CLI current (docs/PLAN.md §5). `agentping watch` reads agent-ping.com/dl/SHA256SUMS once an hour (signed,
// manifest.go) and, when it describes a later release than this build, downloads the binary, checks it against the
// checksum and our code signature, runs it to see that it is the version promised, and renames it over the old one.
// `agentping update` does the same on request. An older release is ignored, however it came to be published.

const (
	updateEvery    = time.Hour
	updateTick     = 5 * time.Minute
	updateFirstMin = time.Minute
	updateFirstMax = 30 * time.Minute
	appleTeamID    = "K23SS8W4NZ"
	windowsSigner  = "Superbullet, LLC"
)

// A release version is a commit or a tag; anything else (such as an HTML error page) isn't one.
var releaseVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// skipSignatureCheck is set with -ldflags only by update_test.go, whose builds aren't signed. It's a build setting and
// not an environment variable so that nothing can turn the check off on a released binary.
var skipSignatureCheck = ""

func updateCommand(args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	check := fs.Bool("check", false, "only say whether a new version is available")
	refresh := fs.Bool("refresh-hooks", false, "add hooks this version has that the installed ones lack")
	fs.Parse(args)
	if *refresh {
		return refreshHooks()
	}
	if version == "dev" {
		return errors.New("this is a development build, so it doesn't update itself")
	}
	latest, err := latestVersion()
	if err != nil {
		return err
	}
	if latest == version {
		fmt.Printf("✓ agentping %s is the latest version\n", version)
		return nil
	}
	if *check {
		fmt.Printf("Version %s is available (this is %s): run agentping update\n", latest, version)
		return nil
	}
	fmt.Printf("Updating agentping %s to %s...\n", version, latest)
	exe, err := applyUpdate(latest)
	if err != nil {
		return err
	}
	runHookRefresh(exe)
	if err := restartWatcher(exe); err != nil {
		fmt.Println("! Restarting agentping watch:", err)
	}
	fmt.Printf("✓ Updated agentping to %s\n", latest)
	return nil
}

// latestVersion returns the version to be on: the published one if it's a later release, else this one.
func latestVersion() (string, error) {
	m, err := fetchManifest(downloadBase())
	if err != nil {
		return "", err
	}
	if !releaseVersion.MatchString(m.version) {
		return "", fmt.Errorf("%s/SHA256SUMS doesn't hold a version", downloadBase())
	}
	if m.version != version && m.serial <= currentSerial() {
		return version, nil
	}
	return m.version, nil
}

func releaseAsset() string {
	name := "agentping-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// applyUpdate puts the published binary in this one's place and returns its path. The old binary stays until the last
// step, so any failure leaves it working. It writes next to the binary, so a hook starting at that moment never finds half
// a file: the rename is atomic, except on Windows, where it's two renames (replaceExe) and a hook starting in those few
// milliseconds doesn't start at all.
func applyUpdate(latest string) (string, error) {
	exe, err := installedExe()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	removeOldCopies(exe)

	f, err := os.CreateTemp(filepath.Dir(exe), ".agentping-update-*"+filepath.Ext(exe))
	if err != nil {
		return "", fmt.Errorf("can't write next to %s: %w", exe, err)
	}
	tmp := f.Name()
	f.Close()
	defer os.Remove(tmp)

	if err := downloadChecked(downloadBase(), releaseAsset(), tmp); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	// Before running it: this is what decides whether the download is ours at all.
	if err := verifySignature(tmp); err != nil {
		return "", fmt.Errorf("not installing the download: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tmp, "version")
	detach(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("the new version doesn't run here: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != "agentping "+latest {
		return "", fmt.Errorf("the download says %q, but version %s was published; not installing", got, latest)
	}
	if err := replaceExe(tmp, exe); err != nil {
		return "", fmt.Errorf("can't replace %s: %w", exe, err)
	}
	return exe, nil
}

// verifySignature checks a downloaded program with the operating system's own code signing, on top of the signed
// SHA256SUMS (manifest.go), which is what covers Linux: its binaries aren't code signed.
func verifySignature(path string) error {
	if skipSignatureCheck != "" {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		req := fmt.Sprintf(`=anchor apple generic and certificate leaf[subject.OU] = "%s"`, appleTeamID)
		// --deep is for an app bundle: it checks the code inside in full. It changes nothing for a single binary.
		if out, err := exec.Command("codesign", "--verify", "--deep", "--strict", "-R", req, path).CombinedOutput(); err != nil {
			return fmt.Errorf("it isn't signed by us: %s", strings.TrimSpace(string(out)))
		}
	case "windows":
		// The script has to say yes. An exit code alone isn't enough: a PowerShell that didn't run the script would look
		// like a pass.
		script := `$s = Get-AuthenticodeSignature -LiteralPath $env:AGENTPING_PS_PATH; ` +
			`if ($s.Status -eq 'Valid' -and $s.SignerCertificate.Subject -match '(^|, )O="?` + windowsSigner + `"?(,|$)') { 'signed-by-us' }`
		out, err := powerShellAbout(path, script)
		if err != nil || out != "signed-by-us" {
			return errors.New("it isn't signed by " + windowsSigner)
		}
	}
	return nil
}

// powerShellAbout runs a Windows PowerShell script that reads $env:AGENTPING_PS_PATH and returns what it prints. Two
// things here were found on a real runner. detach() can't be used: without a console PowerShell exits at once with
// code 0 and runs nothing. And PSModulePath has to go: inherited from a PowerShell 7 terminal, it stops Windows
// PowerShell loading its own cmdlets.
func powerShellAbout(path, script string) (string, error) {
	cmd := exec.Command(windowsPowerShell(), "-NoProfile", "-NonInteractive", "-Command", script)
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); !strings.EqualFold(name, "PSModulePath") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "AGENTPING_PS_PATH="+path)
	hideConsole(cmd)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// replaceExe: Windows won't overwrite a running program but does let it be renamed, so the old one moves aside first
// and goes when nothing runs it any more (removeOldCopies).
func replaceExe(tmp, exe string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(tmp, exe)
	}
	old := fmt.Sprintf("%s.old-%d", exe, time.Now().UnixNano())
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Rename(old, exe)
		return err
	}
	os.Remove(old)
	return nil
}

// removeOldCopies clears what updates leave beside the binary: copies moved aside, and a download a stopped watcher didn't
// finish. Not Glob, since a [ in the folder's name would make a pattern of it.
func removeOldCopies(exe string) {
	dir, base := filepath.Split(exe)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base+".old-") || strings.HasPrefix(e.Name(), ".agentping-update-") {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// runHookRefresh runs the new binary, since it's the one that knows which hooks this version wants.
func runHookRefresh(exe string) {
	cmd := exec.Command(exe, "update", "--refresh-hooks")
	detach(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Printf("! Updating hooks: %v %s\n", err, strings.TrimSpace(string(out)))
	} else if s := strings.TrimSpace(string(out)); s != "" {
		fmt.Println(s)
	}
}

// refreshHooks adds hooks a release introduced, so a new alert type works without another `agentping install`. It only
// touches a tool that already has some of ours, and writes nothing when none are missing.
func refreshHooks() error {
	exe, err := installedExe()
	if err != nil {
		return err
	}
	if n, old := ourHooks(claudeSettingsPath()); n > 0 && !old && n < len(claudeHooks) {
		msg, err := installClaude(exe)
		if err != nil {
			return fmt.Errorf("Claude Code: %w", err)
		}
		fmt.Println(msg)
	}
	if strings.HasPrefix(codexStatus(), "notify installed, approval hooks missing") {
		msg, err := installCodex(exe)
		if err != nil {
			return fmt.Errorf("Codex: %w", err)
		}
		fmt.Println(msg)
	}
	// The other tools (agents.go): hooks a release added, or an opencode plugin from another version of this CLI.
	for _, t := range otherToolSetups {
		if st := t.status(); strings.HasSuffix(st, "; run agentping install") {
			msg, err := t.install(exe)
			if err != nil {
				return fmt.Errorf("%s: %w", t.name, err)
			}
			fmt.Println(msg)
		}
	}
	if os.Getenv("AGENTPING_HOME") == "" {
		refreshRunValue(exe)
	}
	return nil
}

// serviceRestartsWatcher: launchd and systemd bring the watcher back whenever it exits. Windows' Run key only starts
// it at sign-in, and a watcher started by hand has nothing behind it.
func serviceRestartsWatcher() bool {
	return runtime.GOOS != "windows" && os.Getenv("AGENTPING_HOME") == "" && watchServiceInstalled()
}

// restartWatcher moves a running watcher, from outside it, onto the binary at exe.
func restartWatcher(exe string) error {
	if serviceRestartsWatcher() {
		var cmd *exec.Cmd
		if runtime.GOOS == "darwin" {
			cmd = exec.Command("launchctl", "kickstart", "-k", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchdLabel))
		} else {
			cmd = exec.Command("systemctl", "--user", "restart", "agentping-watch.service")
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if !stopWatcher() {
		return nil
	}
	time.Sleep(300 * time.Millisecond)
	if adminTaskExists() && !processElevated() {
		return runAdminTask() // the task runs the installed binary, which is exe
	}
	return startWatcherFrom(exe)
}

// ---- in the watcher ----

type updateState struct {
	CheckedAt time.Time `json:"checked_at"`
}

func updateStatePath() string { return filepath.Join(configDir(), "update.json") }

func lastUpdateCheck() time.Time {
	var s updateState
	if b, err := os.ReadFile(updateStatePath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s.CheckedAt
}

func saveUpdateCheck(at time.Time) {
	b, _ := json.Marshal(updateState{CheckedAt: at})
	if os.MkdirAll(configDir(), 0o700) == nil {
		_ = writeFileAtomic(updateStatePath(), b, 0o600)
	}
}

// updateIntervals gives the wait before the first look, the wait between looks, and how long a check counts for. The
// first wait is random, so a release doesn't bring every computer to the site at once. AGENTPING_UPDATE_CHECK_S
// shortens all three, for tests.
func updateIntervals() (first, tick, every time.Duration) {
	if s, err := strconv.Atoi(os.Getenv("AGENTPING_UPDATE_CHECK_S")); err == nil && s > 0 {
		d := time.Duration(s) * time.Second
		return d, d, d
	}
	return updateFirstMin + time.Duration(rand.Int63n(int64(updateFirstMax))), updateTick, updateEvery
}

// autoUpdateLoop runs beside the watcher and sends the new binary's path on done once it's in place. The check time is
// saved only after the server answered, so a laptop that was offline tries again at the next tick, not an hour later.
func autoUpdateLoop(done chan<- string) {
	first, tick, every := updateIntervals()
	time.Sleep(first)
	for {
		if !loadConfig().NoAutoUpdate && time.Since(lastUpdateCheck()) >= every {
			if exe := autoUpdateOnce(); exe != "" {
				done <- exe
				return
			}
		}
		time.Sleep(tick)
	}
}

func autoUpdateOnce() string {
	latest, err := latestVersion()
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentping update:", err)
		return ""
	}
	saveUpdateCheck(time.Now())
	if latest == version {
		return ""
	}
	exe, err := applyUpdate(latest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentping update:", err)
		return ""
	}
	fmt.Printf("agentping update: %s installed (was %s)\n", latest, version)
	runHookRefresh(exe)
	return exe
}

// restartAfterUpdate ends this watcher so the new binary takes over.
func restartAfterUpdate(ln net.Listener, exe string) error {
	if serviceRestartsWatcher() {
		return nil
	}
	ln.Close()
	return startWatcherFrom(exe)
}
