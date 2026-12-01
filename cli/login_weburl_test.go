package main

import "testing"

func TestWebURL(t *testing.T) {
	for _, ok := range []string{"https://agent-ping.com/activate?code=ABCD-2345", "http://127.0.0.1:8787/activate"} {
		if !webURL(ok) {
			t.Errorf("%q should open", ok)
		}
	}
	for _, bad := range []string{"file:///Applications/Calculator.app", "/usr/bin/true", "-a Calculator", "claude://x",
		"https://", "https://a.com/ b", "javascript:alert(1)", ""} {
		if webURL(bad) {
			t.Errorf("%q should not open", bad)
		}
	}
}
