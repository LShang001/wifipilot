//go:build !windows

package tray

import "errors"

func newTray(Handler) (Tray, error) {
	return nil, errors.New("the tray icon is only available on Windows")
}

// IconPNG is unsupported outside Windows.
func IconPNG(string, int) ([]byte, error) {
	return nil, errors.New("the tray icon is only available on Windows")
}

func acquireInstance(string) (func(), bool, error) { return func() {}, false, nil }

// DPIAware is unsupported outside Windows.
func DPIAware() (bool, error) { return false, errors.New("the tray icon is only available on Windows") }
