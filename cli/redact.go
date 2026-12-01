package main

import "regexp"

// What leaves the computer in an alert is a session's title or first prompt, and what it's waiting on: often a command,
// and commands hold secrets. These go before anything is queued (docs/PLAN.md §3). It's a safety net for the usual
// shapes, not a promise; `agentping config set alert-details off` sends none of this text.
const redacted = "[redacted]"

var secretPatterns = []struct {
	re   *regexp.Regexp
	with string
}{
	// Well-known token shapes, wherever they are.
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), redacted},
	{regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|\bwhsec_[A-Za-z0-9]{8,}`), redacted},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), redacted},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}|\bgithub_pat_[A-Za-z0-9_]{16,}|\bglpat-[A-Za-z0-9_-]{16,}`), redacted},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), redacted},
	{regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{30,}`), redacted},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{8,}`), redacted},
	{regexp.MustCompile(`\bsb_secret_[A-Za-z0-9_-]{8,}|\bsbp_[A-Za-z0-9]{16,}|\bpb_m_[A-Za-z0-9]{16,}`), redacted},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`), redacted},
	// Passwords in addresses: postgres://user:pw@host
	{regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]*:)[^/\s@]+@`), "${1}" + redacted + "@"},
	// Authorization: Bearer x, and curl -u user:pw
	{regexp.MustCompile(`(?i)(\b(?:bearer|basic|token)\s+)[A-Za-z0-9._~+/=-]{8,}`), "${1}" + redacted},
	{regexp.MustCompile(`((?:^|\s)(?:-u|--user)[ =]['"]?[^\s:'"]+:)[^\s'"]+`), "${1}" + redacted},
	// NAME=value, name: value, --name value, for names that say what they hold.
	{regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:secret|passw(?:or)?d|passphrase|token|api[_-]?key|apikey|private[_-]?key|credential|auth[_-]?key|access[_-]?key)[A-Za-z0-9_.-]*['"]?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s'"]+)`), "${1}" + redacted},
	{regexp.MustCompile(`(?i)(--?[A-Za-z0-9-]*(?:secret|passw(?:or)?d|passphrase|token|api-?key|private-?key|credential)[A-Za-z0-9-]*\s+)("[^"]*"|'[^']*'|[^\s'"-][^\s'"]*)`), "${1}" + redacted},
	{regexp.MustCompile(`((?:^|\s)-p)[^\s'"]{3,}`), "${1}" + redacted}, // mysql -psecret
}

func redactSecrets(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	return s
}

// sanitizeEvent is the last step before an alert is queued. With details off, a needs_input alert says only that the
// session needs you, and a failed one keeps its exit code, which holds nothing of the user's.
func sanitizeEvent(cfg Config, ev *Event) {
	if cfg.HideSessionLabel {
		ev.SessionLabel = ""
		if ev.Type != "failed" {
			ev.Summary = ""
		}
		return
	}
	ev.SessionLabel = redactSecrets(ev.SessionLabel)
	ev.Summary = redactSecrets(ev.Summary)
}
