//go:build windows

// Package autostart manages the per-user Run key entry that starts wifipilot
// with Windows. It never needs elevation and never touches HKLM.
package autostart

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

const (
	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1

	errorSuccess      = 0
	errorFileNotFound = 2

	runKey    = "Software\\Microsoft\\Windows\\CurrentVersion\\Run"
	valueName = "wifipilot"
)

func openRunKey(access uint32) (uintptr, error) {
	sub, err := syscall.UTF16PtrFromString(runKey)
	if err != nil {
		return 0, err
	}
	var h uintptr
	rc, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(sub)),
		0,
		uintptr(access),
		uintptr(unsafe.Pointer(&h)),
	)
	if rc != errorSuccess {
		return 0, fmt.Errorf("RegOpenKeyExW(%s) failed with %d", runKey, rc)
	}
	return h, nil
}

// Status reports whether the autostart entry exists and the command line it holds.
func Status() (enabled bool, command string, err error) {
	h, err := openRunKey(keyQueryValue)
	if err != nil {
		return false, "", err
	}
	defer procRegCloseKey.Call(h)

	name, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return false, "", err
	}
	buf := make([]uint16, 512)
	size := uint32(len(buf) * 2)
	var typ uint32
	rc, _, _ := procRegQueryValueExW.Call(
		h,
		uintptr(unsafe.Pointer(name)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if rc == errorFileNotFound {
		return false, "", nil
	}
	if rc != errorSuccess {
		return false, "", fmt.Errorf("RegQueryValueExW(%s) failed with %d", valueName, rc)
	}
	return true, syscall.UTF16ToString(buf), nil
}

// Enable writes the Run value so Windows starts exePath with args at logon.
func Enable(exePath string, args ...string) error {
	if exePath == "" {
		return fmt.Errorf("the executable path is empty")
	}
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteArg(exePath))
	for _, a := range args {
		parts = append(parts, quoteArg(a))
	}
	data, err := syscall.UTF16FromString(strings.Join(parts, " "))
	if err != nil {
		return err
	}

	h, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(h)

	name, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return err
	}
	rc, _, _ := procRegSetValueExW.Call(
		h,
		uintptr(unsafe.Pointer(name)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if rc != errorSuccess {
		return fmt.Errorf("RegSetValueExW(%s) failed with %d", valueName, rc)
	}
	return nil
}

// Disable removes the Run value. A missing value is not an error.
func Disable() error {
	h, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(h)

	name, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return err
	}
	rc, _, _ := procRegDeleteValueW.Call(h, uintptr(unsafe.Pointer(name)), 0)
	if rc == errorSuccess || rc == errorFileNotFound {
		return nil
	}
	return fmt.Errorf("RegDeleteValueW(%s) failed with %d", valueName, rc)
}

// quoteArg wraps one command line argument in quotes when it contains spaces,
// tabs or quotes, escaping the way CommandLineToArgvW parses them.
//
// 两条容易漏的规则：引号前面的反斜杠要成对加倍（`\` 本身不转义，`\"` 才是转义引号），
// 结尾的反斜杠也要加倍，否则收尾引号会被它转义掉、把路径后面的参数一起吞进去。
func quoteArg(s string) string {
	q := string(rune(34))  // double quote
	bs := string(rune(92)) // backslash
	if s == "" {
		return q + q
	}
	if !strings.ContainsAny(s, " \t"+q) && !strings.HasSuffix(s, bs) {
		return s
	}
	var b strings.Builder
	b.WriteString(q)
	slashes := 0
	for _, r := range s {
		switch r {
		case rune(92):
			slashes++
		case rune(34):
			b.WriteString(strings.Repeat(bs, slashes*2+1))
			b.WriteString(q)
			slashes = 0
		default:
			b.WriteString(strings.Repeat(bs, slashes))
			slashes = 0
			b.WriteRune(r)
		}
	}
	b.WriteString(strings.Repeat(bs, slashes*2))
	b.WriteString(q)
	return b.String()
}
