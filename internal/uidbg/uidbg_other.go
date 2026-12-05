//go:build !windows

// Package uidbg exposes the running user interface to automation.
package uidbg

import "errors"

const (
	// CommandMessageName is the registered message a running tray listens for.
	CommandMessageName = "wifipilot.ui.command"

	// Commands carried in wParam of that message.
	CommandOpenSettings = 1
	CommandTick         = 2
	CommandQuit         = 3
)

// Rect is a window rectangle in screen pixels.
type Rect struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

// Window describes one top level window.
type Window struct {
	Hwnd    uintptr `json:"hwnd"`
	PID     uint32  `json:"pid"`
	Process string  `json:"process"`
	Title   string  `json:"title"`
	Class   string  `json:"class"`
	Visible bool    `json:"visible"`
	Rect    Rect    `json:"rect"`
}

// Control describes one child window.
type Control struct {
	ID      int    `json:"id"`
	Class   string `json:"class"`
	Text    string `json:"text"`
	Visible bool   `json:"visible"`
	Checked bool   `json:"checked"`
	Rect    Rect   `json:"rect"`
}

var errUnsupported = errors.New("the user interface is only available on Windows")

// Windows is unsupported outside Windows.
func Windows(string) ([]Window, error) { return nil, errUnsupported }

// FindWindow is unsupported outside Windows.
func FindWindow(string, string) (Window, bool) { return Window{}, false }

// Controls is unsupported outside Windows.
func Controls(uintptr) ([]Control, error) { return nil, errUnsupported }

// Broadcast is unsupported outside Windows.
func Broadcast(int) error { return errUnsupported }

// CaptureWindow is unsupported outside Windows.
func CaptureWindow(uintptr, string) (int, int, error) { return 0, 0, errUnsupported }

// CaptureScreen is unsupported outside Windows.
func CaptureScreen(string) (int, int, error) { return 0, 0, errUnsupported }
