//go:build !windows

package main

import "os"

func enableTerminalColors(*os.File) bool { return true }
