//go:build !windows

// Package configui shows the native configuration window.
package configui

import "errors"

// WindowTitle is the title of the settings window.
const WindowTitle = "wifipilot 设置"

// Options wires the window to the running application.
type Options struct {
	ConfigPath   string
	Load         func() any
	Save         func(any) error
	Autostart    func() bool
	SetAutostart func(bool) error
	OpenFile     func()
}

// Show is unsupported outside Windows.
func Show(Options) error { return errors.New("the settings window is only available on Windows") }
