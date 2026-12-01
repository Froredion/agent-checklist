package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMinDurationDefaults(t *testing.T) {
	for _, c := range []struct {
		name, file string
		want       int
	}{
		{"no config", "", 0},
		{"old saved default 30", `{"min_duration_s": 30}`, 0},
		{"old saved default 2", `{"min_duration_s": 2}`, 0},
		{"a value of its own", `{"min_duration_s": 10}`, 10},
		{"none saved", `{"url": "https://example.test"}`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("AGENTPING_HOME", t.TempDir())
			if c.file != "" {
				if err := os.MkdirAll(configDir(), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(configDir(), "config.json"), []byte(c.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := loadConfig().MinDurationS; got != c.want {
				t.Errorf("MinDurationS = %d, want %d", got, c.want)
			}
		})
	}
}
