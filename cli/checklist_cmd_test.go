package main

import (
	"reflect"
	"testing"
)

func TestChecklistArgs(t *testing.T) {
	flags, words, err := checklistArgs([]string{"Add", "dark mode", "--description", "So it's dark.", "--move",
		"--project=web", "--", "--not-a-flag"}, "description", "project", "session")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Add", "dark mode", "--not-a-flag"}; !reflect.DeepEqual(words, want) {
		t.Errorf("words = %q, want %q", words, want)
	}
	if want := map[string]string{"description": "So it's dark.", "move": "", "project": "web"}; !reflect.DeepEqual(flags, want) {
		t.Errorf("flags = %q, want %q", flags, want)
	}
	if _, _, err := checklistArgs([]string{"X", "--description"}, "description"); err == nil {
		t.Error("a flag without its value should fail")
	}
	if _, _, err := checklistArgs([]string{"--move=yes"}, "description"); err == nil {
		t.Error("a switch given a value should fail")
	}
	if err := checklistKnown(map[string]string{"desc": "x"}, "description"); err == nil {
		t.Error("an unknown option should fail")
	}
}

func TestCurrentSession(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", "")
	if _, _, ok := currentSession(); ok {
		t.Error("no session outside Claude Code and Codex")
	}
	t.Setenv("CODEX_THREAD_ID", "th-1")
	if tool, id, _ := currentSession(); tool != "codex" || id != "th-1" {
		t.Errorf("got %s %s, want codex th-1", tool, id)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "cl-1")
	if tool, id, _ := currentSession(); tool != "claude" || id != "cl-1" {
		t.Errorf("got %s %s, want claude cl-1", tool, id)
	}
}
