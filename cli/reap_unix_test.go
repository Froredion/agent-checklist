//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A child the watcher starts and doesn't wait for must not stay a zombie once it exits. Process.Release left every one
// behind until the watcher itself exited (152 in a couple of hours on a Mac).
func TestStartedChildrenAreReaped(t *testing.T) {
	for range 5 {
		startDetached(exec.Command("true"))
	}
	me := strconv.Itoa(os.Getpid())
	zombies := func() int {
		out, err := exec.Command("ps", "-A", "-o", "ppid=,stat=").Output()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, line := range strings.Split(string(out), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == me && strings.HasPrefix(f[1], "Z") {
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		n := zombies()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d children are zombies 5 s after they exited", n)
		}
	}
}
