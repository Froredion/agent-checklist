package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDownloadChecked(t *testing.T) {
	body := "the app"
	sum := sha256.Sum256([]byte(body))
	sums := hex.EncodeToString(sum[:]) + "  app.zip\n" + strings.Repeat("0", 64) + "  bad.zip\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SHA256SUMS":
			w.Write([]byte(sums))
		case "/SHA256SUMS.sig":
			fmt.Fprintln(w, testSign(sums))
		case "/app.zip", "/bad.zip":
			w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()

	dst := filepath.Join(dir, "app.zip")
	if err := downloadChecked(srv.URL, "app.zip", dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != body {
		t.Fatalf("got %q", b)
	}

	bad := filepath.Join(dir, "bad.zip")
	if err := downloadChecked(srv.URL, "bad.zip", bad); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
	if _, err := os.Stat(bad); err == nil {
		t.Fatal("a file that failed its checksum was left behind")
	}

	if err := downloadChecked(srv.URL, "missing.zip", filepath.Join(dir, "m")); err == nil || !strings.Contains(err.Error(), "isn't in SHA256SUMS") {
		t.Fatalf("want not in SHA256SUMS, got %v", err)
	}
}

// The tests below use a home of their own, and a build that goes by it, so they're safe on a Mac with the real app on it.
// cli-macos.yml also runs test/macos-app-data.sh on a runner, where the real app and a real web view can run.

func macOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
}

func putFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// fakeMacLibrary fills a home's ~/Library with what the app keeps there and what's next to it but isn't the app's.
func fakeMacLibrary(t *testing.T, home string) (apps, others []string) {
	t.Helper()
	const id = "com.agentping.desktop"
	for _, p := range []string{
		"WebKit/" + id + "/WebsiteData/Default/aa/aa/LocalStorage/localstorage.sqlite3", // the sign-in
		"HTTPStorages/" + id + "/httpstorages.sqlite",
		"HTTPStorages/" + id + ".binarycookies",
		"Caches/" + id + "/WebKit/NetworkCache/entry",
		"Application Support/" + id + "/stay-hidden-after-update",
		"Preferences/" + id + ".plist",
		"Saved Application State/" + id + ".savedState/windows.plist",
		"LaunchAgents/Agent Ping.plist",
	} {
		apps = append(apps, filepath.Join(home, "Library", filepath.FromSlash(p)))
	}
	for _, p := range []string{
		"WebKit/com.other.app/localstorage.sqlite3",
		"Caches/" + id + ".other/entry",
		"Application Support/Agent Ping/Agent Ping.app/Contents/Info.plist", // the CLI's notifier, which it still uses
		"Preferences/com.agentping.notifier.plist",
		"LaunchAgents/" + launchdLabel + ".plist", // the watcher
	} {
		others = append(others, filepath.Join(home, "Library", filepath.FromSlash(p)))
	}
	for _, p := range append(append([]string{}, apps...), others...) {
		putFile(t, p, "x", 0o644)
	}
	return apps, others
}

func checkMacLibrary(t *testing.T, apps, others []string) {
	t.Helper()
	for _, p := range apps {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("left behind: %s", p)
		}
	}
	for _, p := range others {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("not the app's, but it's gone: %s", p)
		}
	}
}

// Only paths, so this one runs anywhere.
func TestRemoveMacAppData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	apps, others := fakeMacLibrary(t, home)
	if err := removeMacAppData(); err != nil {
		t.Fatal(err)
	}
	checkMacLibrary(t, apps, others)
	if err := removeMacAppData(); err != nil {
		t.Errorf("with nothing left to remove: %v", err)
	}
}

// With AGENTPING_HOME set a test's HOME is its own, but /Applications is the real one.
func TestDesktopTestsCantReachApplications(t *testing.T) {
	macOnly(t)
	inApplications := func() bool {
		for _, p := range desktopAppCandidates() {
			if strings.HasPrefix(p, "/Applications/") {
				return true
			}
		}
		return false
	}
	t.Setenv("AGENTPING_HOME", t.TempDir())
	if inApplications() {
		t.Error("a test would find the real app")
	}
	t.Setenv("AGENTPING_HOME", "")
	if !inApplications() {
		t.Error("someone with the app in /Applications wouldn't find it")
	}
}

// fakeMacBundle makes an app bundle around a real program, so signing it means what it does for the real one.
func fakeMacBundle(t *testing.T) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), desktopAppName)
	putFile(t, filepath.Join(app, "Contents", "Info.plist"), `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>`+
		`<key>CFBundleIdentifier</key><string>com.agentping.desktop</string>`+
		`<key>CFBundleExecutable</key><string>agent-ping</string>`+
		`<key>CFBundlePackageType</key><string>APPL</string>`+
		`<key>CFBundleShortVersionString</key><string>9.9.9</string></dict></plist>`, 0o644)
	putFile(t, filepath.Join(app, "Contents", "MacOS", "agent-ping"), string(readBinary(t, "old")), 0o755)
	return app
}

// zipMacBundle zips a bundle as release.sh does.
func zipMacBundle(t *testing.T, app string) []byte {
	t.Helper()
	zip := filepath.Join(t.TempDir(), desktopAppMacZip)
	if out, err := exec.Command("ditto", "-c", "-k", "--keepParent", app, zip).CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v %s", err, out)
	}
	b, err := os.ReadFile(zip)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// serveDesktopZip is agent-ping.com/dl/ with this zip as the app, its real checksum and a signed list, so only the code
// signature is left to refuse it. There's no latest.json, so nothing counts as up to date.
func serveDesktopZip(t *testing.T, zip []byte) string {
	t.Helper()
	sum := sha256.Sum256(zip)
	mux := http.NewServeMux()
	manifestHandlers(mux, "new", 200, fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), desktopAppMacZip), nil)
	mux.HandleFunc("/"+desktopAppMacZip, func(w http.ResponseWriter, _ *http.Request) { w.Write(zip) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func installedMacApp(s *sandbox) string {
	return filepath.Join(s.home, "Applications", desktopAppName)
}

func wantRefused(t *testing.T, s *sandbox) {
	t.Helper()
	out, err := s.run("desktop-app", "install", "--no-open")
	if err == nil || !strings.Contains(out, "not installing the app") {
		t.Fatalf("want refusal, got %v: %s", err, out)
	}
}

func TestDesktopInstallRefusesAppNotSignedByUs(t *testing.T) {
	macOnly(t)
	app := fakeMacBundle(t)
	unsigned := zipMacBundle(t, app)
	if out, err := exec.Command("codesign", "--force", "--deep", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v %s", err, out)
	}
	// A signature that checks out and just isn't ours: what a compromised site can make without our certificate.
	if out, err := exec.Command("codesign", "--verify", "--deep", "--strict", app).CombinedOutput(); err != nil {
		t.Fatalf("the ad hoc signature should be valid: %v %s", err, out)
	}
	adHoc := zipMacBundle(t, app)

	for name, zip := range map[string][]byte{"unsigned": unsigned, "signed by someone else": adHoc} {
		t.Run(name, func(t *testing.T) {
			url := serveDesktopZip(t, zip)

			s := newSandbox(t, "strict", url)
			wantRefused(t, s)
			if _, err := os.Stat(installedMacApp(s)); err == nil {
				t.Error("installed it anyway")
			}

			s = newSandbox(t, "strict", url)
			fakeDesktopApp(t, s, "0.1.0")
			wantRefused(t, s)
			if out, err := s.run("desktop-app", "status"); err != nil || !strings.Contains(out, "installed 0.1.0") {
				t.Errorf("the installed app changed: %v %s", err, out)
			}

			// The same download through a build without the check: only the signature was wrong with it.
			s = newSandbox(t, "old", url)
			if out, err := s.run("desktop-app", "install", "--no-open"); err != nil {
				t.Errorf("without the check: %v %s", err, out)
			}
			if _, err := os.Stat(installedMacApp(s)); err != nil {
				t.Errorf("without the check: %v", err)
			}
		})
	}
}

// The published app must pass, or nobody could install it, and changing it must break that. Point this at a download:
// AGENTPING_TEST_SIGNED_APP=agent-ping-desktop-macos.zip go test -run TestDesktopInstallAcceptsARelease .
func TestDesktopInstallAcceptsARelease(t *testing.T) {
	path := os.Getenv("AGENTPING_TEST_SIGNED_APP")
	if path == "" {
		t.Skip("AGENTPING_TEST_SIGNED_APP isn't set")
	}
	macOnly(t)
	zip, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	s := newSandbox(t, "strict", serveDesktopZip(t, zip))
	out, err := s.run("desktop-app", "install", "--no-open")
	if err != nil || !strings.Contains(out, "✓ Installed the desktop app to") {
		t.Fatalf("the release was refused: %v %s", err, out)
	}
	installed := installedMacApp(s)
	if _, err := os.Stat(filepath.Join(installed, "Contents", "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if out, err := s.run("desktop-app", "uninstall"); err != nil {
		t.Fatalf("uninstall: %v %s", err, out)
	}
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Errorf("still there after uninstalling: %v", err)
	}

	// One changed file in it, and it isn't ours any more.
	unpacked := t.TempDir()
	if out, err := exec.Command("ditto", "-x", "-k", path, unpacked).CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v %s", err, out)
	}
	app := filepath.Join(unpacked, desktopAppName)
	var resource string
	filepath.WalkDir(filepath.Join(app, "Contents", "Resources"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && resource == "" {
			resource = p
		}
		return nil
	})
	if resource == "" {
		t.Fatal("no file in the app's Resources to change")
	}
	f, err := os.OpenFile(resource, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("x")
	f.Close()
	s = newSandbox(t, "strict", serveDesktopZip(t, zipMacBundle(t, app)))
	wantRefused(t, s)
	if _, err := os.Stat(installedMacApp(s)); err == nil {
		t.Error("installed a changed release")
	}
}

func TestDesktopUninstallOnMacLeavesNoData(t *testing.T) {
	macOnly(t)
	s := newSandbox(t, "old", "http://127.0.0.1:9")
	fakeDesktopApp(t, s, "0.1.0")
	apps, others := fakeMacLibrary(t, s.home)

	// A running copy, whose web view writes its data until it's stopped. This goes by the real path, as the app starts:
	// a test's temp folder is under a symlink on macOS.
	home, err := filepath.EvalSymlinks(s.home)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(home, "Applications", desktopAppName, "Contents", "MacOS", "agent-ping")
	data := filepath.Join(home, "Library", "WebKit", "com.agentping.desktop", "WebsiteData")
	putFile(t, exe, "#!/bin/sh\nwhile :; do mkdir -p \"$1\" && : >\"$1/localstorage.sqlite3\"; sleep 0.05; done\n", 0o755)
	running := exec.Command(exe, data)
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		running.Wait()
		close(stopped)
	}()
	t.Cleanup(func() { running.Process.Kill() })

	out, err := s.run("desktop-app", "uninstall")
	if err != nil || !strings.Contains(out, "✓ Removed the desktop app") {
		t.Fatalf("got %v: %s", err, out)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the running copy wasn't stopped")
	}
	time.Sleep(300 * time.Millisecond) // a copy still running would have written again by now
	if _, err := os.Stat(installedMacApp(s)); !os.IsNotExist(err) {
		t.Errorf("the app is still there: %v", err)
	}
	checkMacLibrary(t, apps, others)
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Errorf("the running copy wrote its data back: %v", err)
	}
}
