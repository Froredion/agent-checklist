package main

import (
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	const secret = "hunter2hunter2"
	for _, in := range []string{
		"Allow Bash: API_TOKEN=" + secret + " npm publish",
		`Allow Bash: export DB_PASSWORD="` + secret + `"`,
		"Allow Bash: curl -H 'Authorization: Bearer " + secret + "' https://x.dev",
		"Allow Bash: curl -u me:" + secret + " https://x.dev",
		"Allow Bash: psql postgres://me:" + secret + "@db.example.com/app",
		"Allow Bash: deploy --api-key " + secret,
		"Allow Bash: deploy --password=" + secret,
		"Allow Bash: mysql -p" + secret + " app",
		"my secret: " + secret,
	} {
		if got := redactSecrets(in); strings.Contains(got, secret) {
			t.Errorf("kept the secret: %q -> %q", in, got)
		}
	}
	for name, token := range map[string]string{
		"stripe":    "sk_live_" + "abcdefgh12345678",
		"github":    "ghp_" + "abcdefghijklmnop1234",
		"aws":       "AKIA" + "ABCDEFGHIJKLMNOP",
		"anthropic": "sk-ant-" + "abcdefghijklmnop1234",
		"supabase":  "sb_secret_" + "abcdefgh1234",
		"jwt":       "eyJhbGciOiJI" + ".eyJzdWIiOiIx" + ".abc123",
	} {
		if got := redactSecrets("echo " + token); strings.Contains(got, token) {
			t.Errorf("%s token kept: %q", name, got)
		}
	}
	// Ordinary commands stay readable: this text is what makes the alert useful.
	for _, in := range []string{
		"Allow Bash: npm test -- --grep 'token refresh'",
		"Allow Bash: git push origin main",
		"Allow Bash: rm -rf node_modules",
		"Allow Read: /src/auth/token.ts",
		"Which approach should we take?",
		"Fix the password reset page",
	} {
		if got := redactSecrets(in); got != in {
			t.Errorf("changed an ordinary line: %q -> %q", in, got)
		}
	}
}

func TestSanitizeEventWithDetailsOff(t *testing.T) {
	hide := Config{HideSessionLabel: true}
	ev := Event{Type: "needs_input", SessionLabel: "fix the login", Summary: "Allow Bash: rm -rf /tmp/x"}
	sanitizeEvent(hide, &ev)
	if ev.SessionLabel != "" || ev.Summary != "" {
		t.Errorf("details off still sends: %+v", ev)
	}
	failed := Event{Type: "failed", SessionLabel: "make deploy", Summary: "Exit code 2"}
	sanitizeEvent(hide, &failed)
	if failed.SessionLabel != "" || failed.Summary != "Exit code 2" {
		t.Errorf("a failed alert should keep only its exit code: %+v", failed)
	}
	on := Event{Type: "needs_input", Summary: "Allow Bash: TOKEN=abcdefgh make"}
	sanitizeEvent(Config{}, &on)
	if strings.Contains(on.Summary, "abcdefgh") {
		t.Errorf("redaction skipped: %+v", on)
	}
}

func TestConfirmPairingAnswers(t *testing.T) {
	// The server side is covered by test/e2e.mjs; this is that nothing but a clear yes counts.
	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, " y \n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		got := isYes(answer)
		if got != want {
			t.Errorf("%q: got %v", answer, got)
		}
	}
}
