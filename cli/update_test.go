package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// These run real binaries against a local server, in throwaway homes and on their own watcher port, so they never
// reach agent-ping.com, the real config dirs or the watcher running on this computer.

var (
	buildOnce sync.Once
	buildDir  string
	buildErr  error
)

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// builtVersions builds the CLI once per test run: "old", "new" and "dev" skip the signature check, "strict" does not.
func builtVersions(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		// Not t.TempDir: the builds outlive this test, for the rest of the run. removeBuiltVersions clears them.
		buildDir, buildErr = os.MkdirTemp("", "agentping-update-test-")
		if buildErr != nil {
			return
		}
		key := "-X main.releasePublicKey=" + testPublicKey
		for name, flags := range map[string]string{
			"old":    "-X main.version=old -X main.releaseSerial=100 -X main.skipSignatureCheck=test " + key,
			"new":    "-X main.version=new -X main.releaseSerial=200 -X main.skipSignatureCheck=test " + key,
			"dev":    "-X main.skipSignatureCheck=test " + key,
			"strict": "-X main.version=old -X main.releaseSerial=100 " + key, // checks code signatures, as a release does
		} {
			out, err := exec.Command("go", "build", "-ldflags", flags,
				"-o", filepath.Join(buildDir, exeName(name)), ".").CombinedOutput()
			if err != nil {
				buildErr = fmt.Errorf("go build: %v\n%s", err, out)
				return
			}
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildDir
}

func removeBuiltVersions() {
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
}

// release is what agent-ping.com/dl/ serves.
type release struct {
	version string
	serial  int64 // default: 200, later than "old" and the same as "new"
	binary  []byte
	sums    string // default: the binary's real checksum
	sig     string // default: signed with the test key; "none" serves no signature
}

// The test release key. Builds and this test binary carry its public half instead of the real one.
var testPrivateKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
var testPublicKey = base64.StdEncoding.EncodeToString(testPrivateKey.Public().(ed25519.PublicKey))

func init() { releasePublicKey = testPublicKey }

func testSign(data string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(testPrivateKey, []byte(data)))
}

// manifestHandlers serves a signed SHA256SUMS holding these lines, and calls asked for each look at it.
func manifestHandlers(mux *http.ServeMux, version string, serial int64, lines string, asked func()) {
	data := fmt.Sprintf("%s# version %s\n# serial %d\n", lines, version, serial)
	mux.HandleFunc("/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		if asked != nil {
			asked()
		}
		fmt.Fprint(w, data)
	})
	mux.HandleFunc("/SHA256SUMS.sig", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, testSign(data)) })
}

func serveRelease(t *testing.T, r release) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(r.binary)
	sums := r.sums
	if sums == "" {
		sums = hex.EncodeToString(sum[:]) + "  " + releaseAsset() + "\n"
	}
	serial := r.serial
	if serial == 0 {
		serial = 200
	}
	data := fmt.Sprintf("%s# version %s\n# serial %d\n", sums, r.version, serial)
	mux := http.NewServeMux()
	mux.HandleFunc("/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, data) })
	mux.HandleFunc("/SHA256SUMS.sig", func(w http.ResponseWriter, req *http.Request) {
		switch r.sig {
		case "":
			fmt.Fprintln(w, testSign(data))
		case "none":
			http.NotFound(w, req)
		default:
			fmt.Fprintln(w, r.sig)
		}
	})
	mux.HandleFunc("/"+releaseAsset(), func(w http.ResponseWriter, _ *http.Request) { w.Write(r.binary) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func readBinary(t *testing.T, version string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(builtVersions(t), exeName(version)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sandbox is an installed copy of the CLI at some version, with a home of its own.
type sandbox struct {
	t    *testing.T
	exe  string
	home string
	env  []string
	addr string
}

func newSandbox(t *testing.T, version, downloadURL string) *sandbox {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "bin", exeName("agentping"))
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, readBinary(t, version), 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return &sandbox{t: t, exe: exe, home: home, addr: addr, env: append(os.Environ(),
		"HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"AGENTPING_HOME="+filepath.Join(home, "agentping"), "AGENTPING_NO_KEYRING=1", "AGENTPING_NO_BROWSER=1",
		"AGENTPING_URL=http://127.0.0.1:9", "AGENTPING_DOWNLOAD_URL="+downloadURL, "AGENTPING_WATCH_ADDR="+addr,
		"CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"), "CODEX_HOME="+filepath.Join(home, ".codex"))}
}

func (s *sandbox) run(args ...string) (string, error) {
	cmd := exec.Command(s.exe, args...)
	cmd.Env = s.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s *sandbox) version() string {
	s.t.Helper()
	out, err := s.run("version")
	if err != nil {
		s.t.Fatalf("version: %v %s", err, out)
	}
	return strings.TrimSpace(out)
}

// noLeftovers checks a failed or finished update left nothing but the binary beside it.
func (s *sandbox) noLeftovers() {
	s.t.Helper()
	entries, err := os.ReadDir(filepath.Dir(s.exe))
	if err != nil {
		s.t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != filepath.Base(s.exe) {
			s.t.Errorf("left beside the binary: %s", e.Name())
		}
	}
}

func TestUpdateInstallsThePublishedVersion(t *testing.T) {
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")})
	s := newSandbox(t, "old", srv.URL)

	out, err := s.run("update", "--check")
	if err != nil || !strings.Contains(out, "Version new is available") {
		t.Fatalf("--check: %v %s", err, out)
	}
	if got := s.version(); got != "agentping old" {
		t.Fatalf("--check changed the binary: %s", got)
	}

	if out, err := s.run("update"); err != nil {
		t.Fatalf("update: %v %s", err, out)
	}
	if got := s.version(); got != "agentping new" {
		t.Fatalf("after update: %s", got)
	}
	if runtime.GOOS != "windows" {
		s.noLeftovers()
		if info, _ := os.Stat(s.exe); info.Mode().Perm()&0o100 == 0 {
			t.Errorf("not executable: %v", info.Mode())
		}
	}

	out, err = s.run("update")
	if err != nil || !strings.Contains(out, "is the latest version") {
		t.Fatalf("second update: %v %s", err, out)
	}
}

func TestUpdateKeepsTheOldBinaryWhenTheReleaseIsWrong(t *testing.T) {
	newBin := readBinary(t, "new")
	cases := []struct {
		name string
		rel  release
		want string
	}{
		{"checksum mismatch", release{version: "new", binary: newBin, sums: strings.Repeat("0", 64) + "  " + releaseAsset() + "\n"}, "checksum mismatch"},
		{"not in the list", release{version: "new", binary: newBin, sums: strings.Repeat("0", 64) + "  other\n"}, "isn't in SHA256SUMS"},
		{"another version than published", release{version: "newer", binary: newBin}, "not installing"},
		{"not a program", release{version: "new", binary: []byte("<html>not a program</html>")}, "doesn't run"},
		{"no version in the manifest", release{version: "<html>oops</html>", binary: newBin}, "doesn't hold a version"},
		{"no signature", release{version: "new", binary: newBin, sig: "none"}, "couldn't read"},
		{"a signature that doesn't match", release{version: "new", binary: newBin, sig: testSign("something else")}, "isn't signed with our key"},
		{"signed with another key", release{version: "new", binary: newBin,
			sig: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, ed25519.SignatureSize))}, "isn't signed with our key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t, "old", serveRelease(t, c.rel).URL)
			out, err := s.run("update")
			if err == nil || !strings.Contains(out, c.want) {
				t.Fatalf("want failure with %q, got %v: %s", c.want, err, out)
			}
			if got := s.version(); got != "agentping old" {
				t.Fatalf("old binary changed: %s", got)
			}
			s.noLeftovers()
		})
	}
}

// An old signed release served again, or one published by mistake, changes nothing.
func TestUpdateIgnoresAnOlderRelease(t *testing.T) {
	for name, serial := range map[string]int64{"older": 100, "same serial, other version": 200} {
		t.Run(name, func(t *testing.T) {
			srv := serveRelease(t, release{version: "old", serial: serial, binary: readBinary(t, "old")})
			s := newSandbox(t, "new", srv.URL)
			out, err := s.run("update")
			if err != nil || !strings.Contains(out, "is the latest version") {
				t.Fatalf("want no update, got %v: %s", err, out)
			}
			if got := s.version(); got != "agentping new" {
				t.Fatalf("downgraded to %s", got)
			}
		})
	}
}

func TestParseManifest(t *testing.T) {
	m := parseManifest([]byte("abc  agentping-linux-amd64\r\nDEF *other.zip\n# version 522f452\n# serial 123\n"))
	if m.version != "522f452" || m.serial != 123 || m.sums["agentping-linux-amd64"] != "abc" || m.sums["other.zip"] != "def" {
		t.Fatalf("%+v", m)
	}
	if _, ok := m.sums["#"]; ok || len(m.sums) != 2 {
		t.Fatalf("comment lines read as checksums: %+v", m.sums)
	}
}

func TestUpdateRefusesAnUnsignedDownload(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("Linux binaries aren't code signed")
	}
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")}) // right checksum, right version
	s := newSandbox(t, "strict", srv.URL)
	out, err := s.run("update")
	if err == nil || !strings.Contains(out, "not installing the download") {
		t.Fatalf("want refusal, got %v: %s", err, out)
	}
	if got := s.version(); got != "agentping old" {
		t.Fatalf("binary changed: %s", got)
	}
	s.noLeftovers()
}

// A real release binary must pass, or every update would be refused. Point this at one to check:
// AGENTPING_TEST_SIGNED_BINARY=~/.local/bin/agentping go test -run TestSignatureAcceptsARelease .
func TestSignatureAcceptsARelease(t *testing.T) {
	path := os.Getenv("AGENTPING_TEST_SIGNED_BINARY")
	if path == "" {
		t.Skip("AGENTPING_TEST_SIGNED_BINARY isn't set")
	}
	if err := verifySignature(path); err != nil {
		t.Fatal(err)
	}
}

// The check has to work from a PowerShell 7 terminal, which passes down a PSModulePath Windows PowerShell can't use.
func TestPowerShellHelperRunsScripts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	t.Setenv("PSModulePath", `C:\Program Files\PowerShell\7\Modules`)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := powerShellAbout(self, `(Get-AuthenticodeSignature -LiteralPath $env:AGENTPING_PS_PATH).Status`)
	if err != nil || out != "NotSigned" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestDevBuildsDoNotUpdate(t *testing.T) {
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")})
	s := newSandbox(t, "dev", srv.URL)
	out, err := s.run("update")
	if err == nil || !strings.Contains(out, "development build") {
		t.Fatalf("want refusal, got %v: %s", err, out)
	}
	if got := s.version(); got != "agentping dev" {
		t.Fatalf("dev binary changed: %s", got)
	}
}

// claudeHookEvents reads which events have a hook in the sandbox's Claude Code settings.
func claudeHookEvents(t *testing.T, s *sandbox) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	return settings.Hooks
}

func TestUpdateAddsHooksTheNewVersionWants(t *testing.T) {
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")})

	t.Run("adds a missing hook", func(t *testing.T) {
		s := newSandbox(t, "old", srv.URL)
		s.env = append(s.env, "AGENTPING_TOKEN=pb_m_test")
		if out, err := s.run("install", "--no-test", "--no-watch"); err != nil {
			t.Fatalf("install: %v %s", err, out)
		}
		path := filepath.Join(s.home, ".claude", "settings.json")
		data, _ := os.ReadFile(path)
		var settings map[string]map[string]json.RawMessage
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		delete(settings["hooks"], "SessionEnd") // what an older release wouldn't have had
		data, _ = json.Marshal(settings)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := s.run("update"); err != nil {
			t.Fatalf("update: %v %s", err, out)
		}
		if _, ok := claudeHookEvents(t, s)["SessionEnd"]; !ok {
			t.Error("the missing hook wasn't added")
		}
	})

	t.Run("leaves settings alone without our hooks", func(t *testing.T) {
		s := newSandbox(t, "old", srv.URL)
		path := filepath.Join(s.home, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		const mine = `{"theme":"dark"}`
		if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := s.run("update"); err != nil {
			t.Fatalf("update: %v %s", err, out)
		}
		if data, _ := os.ReadFile(path); string(data) != mine {
			t.Errorf("settings changed: %s", data)
		}
	})
}

// watcherAnswer asks the sandbox's watcher for its version line, or "" if none is listening.
func watcherAnswer(addr string) string {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return ""
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintln(c, "version")
	line, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line)
}

func startSandboxWatcher(t *testing.T, s *sandbox) {
	t.Helper()
	cmd := exec.Command(s.exe, "watch")
	cmd.Env = append(s.env, "AGENTPING_UPDATE_CHECK_S=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { s.run("watch", "--stop") })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWatcherUpdatesItselfAndRestarts(t *testing.T) {
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")})
	s := newSandbox(t, "old", srv.URL)
	startSandboxWatcher(t, s)
	waitFor(t, "the watcher to come back as the new version", func() bool {
		return watcherAnswer(s.addr) == "agentping watch new"
	})
	if got := s.version(); got != "agentping new" {
		t.Fatalf("binary after auto-update: %s", got)
	}
}

func TestWatcherHoldsOffWhenAutoUpdateIsOff(t *testing.T) {
	var asked sync.Once
	askedCh := make(chan struct{})
	mux := http.NewServeMux()
	manifestHandlers(mux, "new", 200, "", func() { asked.Do(func() { close(askedCh) }) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s := newSandbox(t, "old", srv.URL)
	if out, err := s.run("config", "set", "auto-update", "off"); err != nil {
		t.Fatalf("config: %v %s", err, out)
	}
	startSandboxWatcher(t, s)
	waitFor(t, "the watcher to start", func() bool { return watcherAnswer(s.addr) == "agentping watch old" })
	select {
	case <-askedCh:
		t.Fatal("the watcher asked for a new version with auto-update off")
	case <-time.After(3 * time.Second):
	}
}

func TestAnsweredCheckCountsForADay(t *testing.T) {
	var mu sync.Mutex
	asks := 0
	mux := http.NewServeMux()
	manifestHandlers(mux, "old", 100, "", func() {
		mu.Lock()
		asks++
		mu.Unlock()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_DOWNLOAD_URL", srv.URL)
	saved := version
	version = "old"
	defer func() { version = saved }()

	if exe := autoUpdateOnce(); exe != "" {
		t.Fatalf("same version installed something: %s", exe)
	}
	if time.Since(lastUpdateCheck()) > time.Minute {
		t.Fatalf("check time not saved: %v", lastUpdateCheck())
	}
	if _, _, every := updateIntervals(); time.Since(lastUpdateCheck()) >= every {
		t.Fatal("a fresh check should count for the whole interval")
	}
	mu.Lock()
	defer mu.Unlock()
	if asks != 1 {
		t.Fatalf("asked %d times", asks)
	}
}

func TestOfflineCheckDoesNotCount(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	t.Setenv("AGENTPING_HOME", t.TempDir())
	t.Setenv("AGENTPING_DOWNLOAD_URL", url)
	if exe := autoUpdateOnce(); exe != "" {
		t.Fatalf("installed something offline: %s", exe)
	}
	if !lastUpdateCheck().IsZero() {
		t.Fatal("an offline attempt shouldn't delay the next one by a day")
	}
}

func TestReleaseVersionPattern(t *testing.T) {
	for _, v := range []string{"2944345", "v1.2.3", "1.0.0-rc1"} {
		if !releaseVersion.MatchString(v) {
			t.Errorf("%q should be a version", v)
		}
	}
	for _, v := range []string{"", "<html>", "a b", "../x", strings.Repeat("a", 65)} {
		if releaseVersion.MatchString(v) {
			t.Errorf("%q shouldn't be a version", v)
		}
	}
}

func TestDoctorSaysWhenBehind(t *testing.T) {
	srv := serveRelease(t, release{version: "new", binary: readBinary(t, "new")})
	out, _ := newSandbox(t, "old", srv.URL).run("doctor") // exits 1: nothing is set up in the sandbox
	if !strings.Contains(out, "Version new is available: run agentping update") {
		t.Errorf("doctor when behind: %s", out)
	}
	srv = serveRelease(t, release{version: "old", binary: readBinary(t, "old")})
	out, _ = newSandbox(t, "old", srv.URL).run("doctor")
	if !strings.Contains(out, "✓ Up to date") {
		t.Errorf("doctor when current: %s", out)
	}
}

// fakeDesktopApp puts an app of some version in the sandbox's ~/Applications. macOS only: on Windows the version comes
// from the exe's resources, which a test can't fake.
func fakeDesktopApp(t *testing.T, s *sandbox, version string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("needs a macOS app bundle")
	}
	contents := filepath.Join(s.home, "Applications", desktopAppName, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
		`<key>CFBundleShortVersionString</key><string>` + version + `</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
}

// serveLatestJSON answers latest.json with version, or 404 when it's empty, and reports whether the app was downloaded.
func serveLatestJSON(t *testing.T, version string) (url string, downloaded func() bool) {
	t.Helper()
	var mu sync.Mutex
	got := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/latest.json" && version != "":
			fmt.Fprintf(w, `{"version":%q,"platforms":{}}`, version)
		case r.URL.Path == "/SHA256SUMS" || r.URL.Path == "/SHA256SUMS.sig":
			mu.Lock()
			got = true
			mu.Unlock()
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func TestDesktopVersionReporting(t *testing.T) {
	cases := []struct {
		name, latest, want string
		behind             bool
	}{
		{"behind", "0.2.0", "installed 0.1.0, latest 0.2.0", true},
		{"current", "0.1.0", "installed 0.1.0, latest 0.1.0", false},
		{"no latest.json yet", "", "installed 0.1.0", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			url, _ := serveLatestJSON(t, c.latest)
			s := newSandbox(t, "old", url)
			fakeDesktopApp(t, s, "0.1.0")

			out, err := s.run("desktop-app", "status")
			if err != nil || !strings.HasSuffix(strings.TrimSpace(out), c.want) {
				t.Errorf("desktop-app status: want %q, got %v: %s", c.want, err, out)
			}
			if out, _ := s.run("status"); !strings.Contains(out, c.want+"\n") {
				t.Errorf("status: want %q: %s", c.want, out)
			}
			out, _ = s.run("doctor")
			if !strings.Contains(out, "Desktop app: "+c.want) {
				t.Errorf("doctor: want %q: %s", c.want, out)
			}
			if warned := strings.Contains(out, "! Desktop app"); warned != c.behind {
				t.Errorf("doctor warned=%v, want %v: %s", warned, c.behind, out)
			}
		})
	}
}

func TestDesktopInstallSkipsWhenUpToDate(t *testing.T) {
	t.Run("up to date", func(t *testing.T) {
		url, downloaded := serveLatestJSON(t, "0.1.0")
		s := newSandbox(t, "old", url)
		fakeDesktopApp(t, s, "0.1.0")
		out, err := s.run("desktop-app", "install", "--no-open")
		if err != nil || !strings.Contains(out, "up to date (0.1.0)") {
			t.Fatalf("got %v: %s", err, out)
		}
		if downloaded() {
			t.Error("downloaded an app it already has")
		}
	})
	for name, latest := range map[string]string{"behind": "0.2.0", "no latest.json yet": ""} {
		t.Run(name, func(t *testing.T) {
			url, downloaded := serveLatestJSON(t, latest)
			s := newSandbox(t, "old", url)
			fakeDesktopApp(t, s, "0.1.0")
			if _, err := s.run("desktop-app", "install", "--no-open"); err == nil {
				t.Fatal("the test server has no app, so this should have failed downloading")
			}
			if !downloaded() {
				t.Error("should have tried to download")
			}
		})
	}
}
