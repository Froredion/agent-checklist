package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// The Agent Checklist desktop app (apps/desktop, docs/PLAN.md §4.4): the alert list in a window with a menu bar / tray
// count. Not to be confused with desktop.go, which shows each alert as a notification from the CLI itself.
//
// It's published next to the CLI at agent-ping.com/dl/ by cli/release.sh and installed from there, checked against
// the same SHA256SUMS and our signature: the checksum comes from the same host as the installer, and this runs what that
// host serves. Files a program writes aren't marked as from the internet the way a browser's are, so
// Gatekeeper and SmartScreen stay out of it.

const (
	desktopAppMacZip   = "agent-ping-desktop-macos.zip"
	desktopAppWinSetup = "agent-ping-desktop-windows-x64-setup.exe"
	desktopAppName     = "Agent Ping.app"
	desktopAppWinDir   = "Agent Ping" // NSIS per-user install: %LOCALAPPDATA%\Agent Ping
	desktopAppWinExe   = "agent-ping.exe"
)

func downloadBase() string {
	if b := os.Getenv("AGENTPING_DOWNLOAD_URL"); b != "" {
		return strings.TrimRight(b, "/")
	}
	return "https://agent-ping.com/dl"
}

func desktopAppCommand(args []string) error {
	sub := "install"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "install":
		open := !(len(args) > 1 && args[1] == "--no-open")
		msg, err := installDesktopApp(open)
		if err != nil {
			return err
		}
		fmt.Println(msg)
	case "uninstall":
		msg, err := uninstallDesktopApp()
		if err != nil {
			return err
		}
		fmt.Println(msg)
	case "status":
		if p := desktopAppPath(); p != "" {
			fmt.Println("installed:", p)
			fmt.Println("version:  ", desktopVersionSummary(p))
		} else {
			fmt.Println("not installed (agentping desktop-app install)")
			os.Exit(1)
		}
	default:
		return errors.New("usage: agentping desktop-app [install [--no-open] | uninstall | status]")
	}
	return nil
}

// desktopAppPath is where the app is installed, or "".
func desktopAppPath() string {
	for _, p := range desktopAppCandidates() {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func desktopAppCandidates() []string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		var paths []string
		// A test has a home of its own, but /Applications is the real one: it must not replace or remove the app there.
		if os.Getenv("AGENTPING_HOME") == "" {
			paths = append(paths, filepath.Join("/Applications", desktopAppName))
		}
		return append(paths, filepath.Join(home, "Applications", desktopAppName))
	case "windows":
		return []string{filepath.Join(os.Getenv("LOCALAPPDATA"), desktopAppWinDir, desktopAppWinExe)}
	}
	return nil
}

// latestDesktopVersion is the version in dl/latest.json, the file the app's own updater reads.
func latestDesktopVersion() (string, error) {
	url := downloadBase() + "/latest.json"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "agentping/"+version)
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("couldn't read %s (%s)", url, res.Status)
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&m); err != nil {
		return "", err
	}
	if !releaseVersion.MatchString(m.Version) {
		return "", fmt.Errorf("%s doesn't hold a version", url)
	}
	return m.Version, nil
}

// installedDesktopVersion reads the version of the app at path, or "" when it can't be read.
func installedDesktopVersion(path string) string {
	var out string
	var err error
	switch runtime.GOOS {
	case "darwin":
		var b []byte
		b, err = exec.Command("plutil", "-extract", "CFBundleShortVersionString", "raw",
			filepath.Join(path, "Contents", "Info.plist")).Output()
		out = strings.TrimSpace(string(b))
	case "windows":
		out, err = powerShellAbout(path, `(Get-Item -LiteralPath $env:AGENTPING_PS_PATH).VersionInfo.ProductVersion`)
	}
	if err != nil {
		return ""
	}
	return out
}

// desktopVersionSummary says "installed X, latest Y". A latest version that can't be looked up is left out: being
// offline, or a release from before latest.json, isn't worth a warning.
func desktopVersionSummary(path string) string {
	installed := installedDesktopVersion(path)
	if installed == "" {
		installed = "unknown"
	}
	summary := "installed " + installed
	if latest, err := latestDesktopVersion(); err == nil {
		summary += ", latest " + latest
	}
	return summary
}

// desktopAppBehind says whether a published version differs from the installed one, and is false when either is unknown.
func desktopAppBehind(path string) bool {
	installed := installedDesktopVersion(path)
	latest, err := latestDesktopVersion()
	return installed != "" && err == nil && installed != latest
}

func installDesktopApp(open bool) (string, error) {
	var name string
	switch runtime.GOOS {
	case "darwin":
		name = desktopAppMacZip
	case "windows":
		name = desktopAppWinSetup
	default:
		return "", errors.New("the desktop app is for macOS and Windows; on " + runtime.GOOS + " alerts show as notifications")
	}
	// An up-to-date app is left alone, unless it's a Mac's ~/Applications copy that can go to /Applications now.
	if p := desktopAppPath(); p != "" && (runtime.GOOS != "darwin" || filepath.Dir(p) == "/Applications" || macAppsDir() != "/Applications") {
		installed := installedDesktopVersion(p)
		if latest, err := latestDesktopVersion(); err == nil && latest == installed {
			if open {
				if runtime.GOOS == "darwin" {
					exec.Command("open", p).Run()
				} else {
					startDetached(exec.Command(p))
				}
			}
			return "✓ The desktop app is up to date (" + installed + ")", nil
		}
	}
	tmp, err := os.MkdirTemp("", "agentping-app-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, name)
	fmt.Println("Downloading the Agent Checklist desktop app...")
	if err := downloadChecked(downloadBase(), name, file); err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return installMacApp(file, tmp, open)
	}
	return installWindowsApp(file, open)
}

// downloadChecked fetches base/name into dst and checks it against the signed base/SHA256SUMS.
func downloadChecked(base, name, dst string) error {
	c := &http.Client{Timeout: 5 * time.Minute}
	get := func(url string, w io.Writer) error {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "agentping/"+version)
		res, err := c.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("couldn't download %s (%s)", url, res.Status)
		}
		_, err = io.Copy(w, res.Body)
		return err
	}
	manifest, err := fetchManifest(base)
	if err != nil {
		return err
	}
	want := manifest.sums[name]
	if want == "" {
		return fmt.Errorf("%s isn't in SHA256SUMS", name)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = get(base+"/"+name, io.MultiWriter(f, h))
	f.Close()
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(dst)
		return fmt.Errorf("checksum mismatch for %s (got %s, want %s); not installing", name, got, want)
	}
	return nil
}

// macAppsDir is /Applications when this user can write to it, else ~/Applications. A test (AGENTPING_HOME set) always
// gets its own home's, so it never touches the real /Applications.
func macAppsDir() string {
	home, _ := os.UserHomeDir()
	if os.Getenv("AGENTPING_HOME") == "" {
		if probe, err := os.MkdirTemp("/Applications", ".agentping-"); err == nil {
			os.Remove(probe)
			return "/Applications"
		}
	}
	return filepath.Join(home, "Applications")
}

// moveLaunchAgents points the app's Open at Login agent (a LaunchAgent holding the app's path) at where it moved.
func moveLaunchAgents(from, to string) {
	home, _ := os.UserHomeDir()
	plists, _ := filepath.Glob(filepath.Join(home, "Library", "LaunchAgents", "*.plist"))
	oldPath, newPath := from+"/Contents/MacOS/", to+"/Contents/MacOS/"
	for _, f := range plists {
		b, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(b), oldPath) {
			continue
		}
		os.WriteFile(f, []byte(strings.ReplaceAll(string(b), oldPath, newPath)), 0o644)
	}
}

// installMacApp unzips Agent Ping.app and puts it in /Applications (or ~/Applications if this user can't write there),
// replacing or moving an earlier copy.
func installMacApp(zipFile, tmp string, open bool) (string, error) {
	unpacked := filepath.Join(tmp, "unpacked")
	// ditto, not archive/zip: it keeps the bundle's symlinks and signature exactly as built.
	if out, err := exec.Command("ditto", "-x", "-k", zipFile, unpacked).CombinedOutput(); err != nil {
		return "", fmt.Errorf("couldn't unpack the app: %v %s", err, strings.TrimSpace(string(out)))
	}
	app := filepath.Join(unpacked, desktopAppName)
	if _, err := os.Stat(filepath.Join(app, "Contents", "Info.plist")); err != nil {
		return "", errors.New("the download has no " + desktopAppName)
	}
	if err := verifySignature(app); err != nil {
		return "", fmt.Errorf("not installing the app: %w", err)
	}
	// /Applications, where people look for apps, when this user may write there (any admin can); else ~/Applications.
	// An older install in ~/Applications moves over.
	existing := desktopAppPath()
	dst := filepath.Join(macAppsDir(), desktopAppName)
	if existing != "" && filepath.Dir(existing) == "/Applications" {
		dst = existing
	}
	// Quit a running copy, so it isn't replaced under itself; the new one starts below. Tests leave it running.
	if os.Getenv("AGENTPING_HOME") == "" {
		exec.Command("osascript", "-e", `quit app id "com.agentping.desktop"`).Run()
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	old := dst + ".old"
	os.RemoveAll(old)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			return "", fmt.Errorf("couldn't replace %s: %w", dst, err)
		}
	}
	if err := os.Rename(app, dst); err != nil {
		os.Rename(old, dst)
		return "", err
	}
	os.RemoveAll(old)
	if existing != "" && existing != dst {
		os.RemoveAll(existing)
		moveLaunchAgents(existing, dst)
	}
	// Nothing should carry it, but a quarantined unsigned app won't open at all.
	exec.Command("xattr", "-dr", "com.apple.quarantine", dst).Run()
	if open {
		exec.Command("open", dst).Run()
	}
	return "✓ Installed the desktop app to " + dst, nil
}

// installWindowsApp runs the NSIS installer silently. It installs for this user only, so no admin prompt, and an
// update closes the running app first.
func installWindowsApp(setup string, open bool) (string, error) {
	if err := verifySignature(setup); err != nil {
		return "", fmt.Errorf("not running the installer: %w", err)
	}
	if out, err := exec.Command(setup, "/S").CombinedOutput(); err != nil {
		return "", fmt.Errorf("the installer failed: %v %s", err, strings.TrimSpace(string(out)))
	}
	exe := desktopAppPath()
	if exe == "" {
		return "", errors.New("the installer finished but Agent Ping isn't in " + desktopAppCandidates()[0])
	}
	if open {
		startDetached(exec.Command(exe))
	}
	return "✓ Installed the desktop app (Start menu: Agent Ping)", nil
}

// stopMacApp ends the copy at path, since one left running could write its sign-in back after removeMacAppData took it.
// A signal, not asking it to quit: what it would save is about to go anyway, an Apple event makes macOS ask whether this
// terminal may control Agent Ping, and going by path can't reach the real app from a test's throwaway home.
func stopMacApp(path string) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved // what Launch Services starts it from
	}
	pattern := regexp.QuoteMeta(path + "/Contents/MacOS/")
	exec.Command("pkill", "-f", pattern).Run()
	for i := 0; i < 50; i++ {
		if exec.Command("pgrep", "-f", pattern).Run() != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("Agent Ping is still running; quit it and try again")
}

// macAppData is what the app leaves in ~/Library when its bundle goes. Not the CLI's notifier, a separate app
// (com.agentping.notifier in Application Support/Agent Ping) that the CLI still uses.
func macAppData(home string) []string {
	const id = "com.agentping.desktop"
	lib := filepath.Join(home, "Library")
	return []string{
		filepath.Join(lib, "WebKit", id), // the web view's localStorage, which holds the sign-in
		filepath.Join(lib, "HTTPStorages", id),
		filepath.Join(lib, "HTTPStorages", id+".binarycookies"),
		filepath.Join(lib, "Caches", id),
		filepath.Join(lib, "Application Support", id),
		filepath.Join(lib, "Preferences", id+".plist"),
		filepath.Join(lib, "Saved Application State", id+".savedState"),
		filepath.Join(lib, "LaunchAgents", "Agent Ping.plist"), // Open at Login
	}
}

// removeMacAppData takes what macAppData lists: someone who removes an app expects to be signed out of it on this computer.
func removeMacAppData() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range macAppData(home) {
		errs = append(errs, os.RemoveAll(p))
	}
	return errors.Join(errs...)
}

func uninstallDesktopApp() (string, error) {
	p := desktopAppPath()
	if p == "" {
		return "The desktop app isn't installed", nil
	}
	switch runtime.GOOS {
	case "darwin":
		if err := stopMacApp(p); err != nil {
			return "", err
		}
		if err := os.RemoveAll(p); err != nil {
			return "", err
		}
		if err := removeMacAppData(); err != nil {
			return "", fmt.Errorf("removed the app, but its sign-in may still be on this computer: %w", err)
		}
	case "windows":
		un := filepath.Join(filepath.Dir(p), "uninstall.exe")
		if out, err := exec.Command(un, "/S").CombinedOutput(); err != nil {
			return "", fmt.Errorf("the uninstaller failed: %v %s", err, strings.TrimSpace(string(out)))
		}
		// The uninstaller hands over to a copy of itself and returns before the work is done.
		for i := 0; i < 150 && desktopAppPath() != ""; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if desktopAppPath() != "" {
			return "", errors.New("the uninstaller is still going; check again with agentping desktop-app status")
		}
		removeWindowsAppData()
	}
	return "✓ Removed the desktop app", nil
}

// removeWindowsAppData takes what the silent uninstaller leaves. Its data folder holds the app's sign-in, and someone who
// removes an app expects to be signed out of it on this computer.
func removeWindowsAppData() {
	data := filepath.Join(os.Getenv("LOCALAPPDATA"), "com.agentping.desktop")
	// The app's web view processes can take a moment to let go of their files.
	for i := 0; i < 50 && os.RemoveAll(data) != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	_ = exec.Command("reg", "delete", `HKCU\Software\agentping`, "/f").Run()
}
