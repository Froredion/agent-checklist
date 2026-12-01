package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// macAccess asks the notifier, run as the watcher's child so its answer is agentping's (remote_access.go).
func macAccess(request bool) (string, error) {
	exe, err := ensureNotifier()
	if err != nil {
		return "", err
	}
	arg := "access"
	if request {
		arg = "request-access"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, arg).Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(out))
	if !json.Valid([]byte(line)) {
		return "", errors.New("the notifier answered " + line)
	}
	return line, nil
}
