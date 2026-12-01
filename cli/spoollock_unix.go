//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func lockedByAnother(f *os.File) bool {
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}
