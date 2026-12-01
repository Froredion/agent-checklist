//go:build !darwin

package main

import "errors"

func macAccess(bool) (string, error) { return "", errors.New("only on macOS") }
