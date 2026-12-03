package main

import (
	"strings"
	"testing"
)

// Only a signed-in computer gets the hint: one that isn't has its own sign-in to do first.
func TestStatusShowsHowToAddAComputerOnceSignedIn(t *testing.T) {
	const hint = "Add another computer"
	s := newSandbox(t, "old", "http://127.0.0.1:9")

	out, err := s.run("status")
	if err != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	if strings.Contains(out, hint) {
		t.Errorf("signed out: should not offer another computer: %s", out)
	}

	s.env = append(s.env, "AGENTPING_TOKEN=pb_m_test")
	out, err = s.run("status")
	if err != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	for _, want := range []string{hint, "curl -fsSL https://agent-checklist.com/install.sh | sh", "irm https://agent-checklist.com/install.ps1 | iex"} {
		if !strings.Contains(out, want) {
			t.Errorf("signed in: want %q: %s", want, out)
		}
	}
}
