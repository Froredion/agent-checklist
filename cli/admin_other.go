//go:build !windows

package main

import "errors"

// Run as administrator is for Windows (admin.go).
func adminTaskExists() bool           { return false }
func canElevate() bool                { return false }
func processElevated() bool           { return false }
func createAdminTask() error          { return errors.New("only on Windows") }
func deleteAdminTask() error          { return errors.New("only on Windows") }
func runAdminTask() error             { return errors.New("only on Windows") }
func adminTaskCommand([]string) error { return errors.New("only on Windows") }
