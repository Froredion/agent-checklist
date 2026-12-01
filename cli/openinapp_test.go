package main

import "testing"

func TestAppLink(t *testing.T) {
	cfg := Config{OpenInApp: map[string]string{
		"https://panel.example":      "vmpanel://",
		"https://panel.example/team": "teampanel://open/",
	}}
	for link, want := range map[string]string{
		"https://panel.example/m/vm-1/session/abc":   "vmpanel://m/vm-1/session/abc",
		"https://panel.example/m/vm-1/session/abc?x": "vmpanel://m/vm-1/session/abc?x",
		"https://panel.example":                      "https://panel.example", // nothing to hand the app
		"https://panel.example/team/m/1":             "teampanel://open/m/1",  // the longest address wins
		"https://panel.example/teams/m/1":            "vmpanel://teams/m/1",   // a longer first segment isn't /team
		"https://panel.example.evil.com/m/1":         "https://panel.example.evil.com/m/1",
		"https://panel.example:8443/m/1":             "https://panel.example:8443/m/1",
		"http://panel.example/m/1":                   "http://panel.example/m/1",
		"https://claude.ai/code/session_01abc":       "https://claude.ai/code/session_01abc",
		"claude://code/continue?session=local_1":     "claude://code/continue?session=local_1",
	} {
		if got := appLink(cfg, link); got != want {
			t.Errorf("appLink(%q) = %q, want %q", link, got, want)
		}
	}
	if got := appLink(Config{}, "https://panel.example/m/1"); got != "https://panel.example/m/1" {
		t.Errorf("with nothing set a link stays as it came: %q", got)
	}
}

func TestCheckOpenInApp(t *testing.T) {
	web, app, err := checkOpenInApp("https://panel.example/", "vmpanel://")
	if err != nil || web != "https://panel.example" || app != "vmpanel://" {
		t.Fatalf("got %q %q %v", web, app, err)
	}
	for _, bad := range [][2]string{
		{"panel.example", "vmpanel://"},
		{"vmpanel://x", "vmpanel://"},
		{"https://panel.example/?a=1", "vmpanel://"},
		{"https://user@panel.example", "vmpanel://"},
		{"https://panel.example", "https://elsewhere.example/"},
		{"https://panel.example", "javascript://"},
		{"https://panel.example", "file:///"},
		{"https://panel.example", "vmpanel://open"}, // would glue the path onto "open"
		{"https://panel.example", "VMPanel://"},
		{"https://panel.example", "vmpanel:"},
	} {
		if _, _, err := checkOpenInApp(bad[0], bad[1]); err == nil {
			t.Errorf("checkOpenInApp(%q, %q) should be refused", bad[0], bad[1])
		}
	}
}

func TestOpenInAppCommand(t *testing.T) {
	t.Setenv("AGENTPING_HOME", t.TempDir())
	if err := configCommand([]string{"set", "open-in-app", "https://panel.example/", "vmpanel://"}); err != nil {
		t.Fatal(err)
	}
	if got := loadConfig().OpenInApp["https://panel.example"]; got != "vmpanel://" {
		t.Fatalf("saved %q", got)
	}
	if err := configCommand([]string{"unset", "open-in-app", "https://other.example"}); err == nil {
		t.Fatal("unsetting an address that isn't set should say so")
	}
	if err := configCommand([]string{"unset", "open-in-app", "https://panel.example"}); err != nil {
		t.Fatal(err)
	}
	if len(loadConfig().OpenInApp) != 0 {
		t.Fatal("still set")
	}
}

// Another computer's alert opens in the app here; this computer's own does only when nothing else would come forward.
func TestElsewhereAlertOpensInTheApp(t *testing.T) {
	cfg := Config{OpenInApp: map[string]string{"https://panel.example": "vmpanel://"}}
	a := newElsewhereAlert(cfg, elsewhereAlert{ID: "e1", Type: "finished", Tool: "claude", Machine: "mac-1",
		Link: "https://panel.example/m/mac-1/session/abc"})
	if a.Link != "vmpanel://m/mac-1/session/abc" || a.Bundle != "" {
		t.Fatalf("link %q bundle %q", a.Link, a.Bundle)
	}
	b := newElsewhereAlert(cfg, elsewhereAlert{ID: "e2", Type: "finished", Tool: "claude", Machine: "mac-1",
		Link: "vmpanel://m/mac-1/session/abc"})
	if b.Link != "" || b.Bundle != agentPingAppBundle {
		t.Fatalf("an app link from another computer still isn't opened: %q %q", b.Link, b.Bundle)
	}
}
