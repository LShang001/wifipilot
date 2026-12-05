//go:build !windows

// Package autostart manages the per-user Run key entry that starts wifipilot
// with Windows.
package autostart

import "errors"

// Status is unsupported outside Windows.
func Status() (bool, string, error) {
	return false, "", errors.New("autostart is only available on Windows")
}

// Enable is unsupported outside Windows.
func Enable(string, ...string) error { return errors.New("autostart is only available on Windows") }

// Disable is unsupported outside Windows.
func Disable() error { return errors.New("autostart is only available on Windows") }
