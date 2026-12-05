//go:build windows

package cliout

import (
	"bytes"
	"os"
	"testing"
)

func TestIsTerminalOnAConsoleHandle(t *testing.T) {
	f, err := os.OpenFile("\\\\.\\CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("no console available: %v", err)
	}
	defer f.Close()

	if !isTerminal(f) {
		t.Error("the console handle was not detected as a terminal")
	}
}

func TestAutoColorIsEnabledOnAConsole(t *testing.T) {
	t.Setenv("NO_COLOR", "")

	f, err := os.OpenFile("\\\\.\\CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("no console available: %v", err)
	}
	defer f.Close()

	var errBuf bytes.Buffer
	w := New(f, &errBuf, Options{Format: FormatText, Color: ColorAuto})
	if !w.Palette().Enabled() {
		t.Error("the color was not enabled on a console")
	}
}

func TestIsTerminalOnAPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	if isTerminal(w) {
		t.Error("a pipe was detected as a terminal")
	}
}

func TestIsTerminalOnARegularFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "wifipilot-tty")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	defer f.Close()

	if isTerminal(f) {
		t.Error("a regular file was detected as a terminal")
	}
}
