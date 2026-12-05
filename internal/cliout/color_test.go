package cliout

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestParseColor(t *testing.T) {
	cases := []struct {
		in      string
		want    ColorMode
		wantErr bool
	}{
		{"auto", ColorAuto, false},
		{"", ColorAuto, false},
		{"AUTO", ColorAuto, false},
		{" always ", ColorAlways, false},
		{"Never", ColorNever, false},
		{"never", ColorNever, false},
		{"bogus", ColorAuto, true},
		{"true", ColorAuto, true},
	}

	for _, tc := range cases {
		got, err := ParseColor(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseColor(%q) = %v, want an error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseColor(%q): %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseColor(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestColorModeString(t *testing.T) {
	cases := map[ColorMode]string{
		ColorAuto:   "auto",
		ColorAlways: "always",
		ColorNever:  "never",
	}
	for mode, want := range cases {
		if got := mode.String(); got != want {
			t.Errorf("ColorMode(%d).String() = %q, want %q", mode, got, want)
		}
	}
}

func TestResolveColorKeepsJSONPlain(t *testing.T) {
	for _, format := range []Format{FormatJSON, FormatJSONL} {
		if resolveColor(ColorAlways, format, newBuffer()) {
			t.Errorf("format %d: color enabled, want disabled", format)
		}
	}
}

func TestResolveColorModes(t *testing.T) {
	cases := []struct {
		name string
		mode ColorMode
		want bool
	}{
		{"always", ColorAlways, true},
		{"never", ColorNever, false},
		{"auto without a terminal", ColorAuto, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveColor(tc.mode, FormatText, newBuffer()); got != tc.want {
				t.Errorf("resolveColor(%v) = %v, want %v", tc.mode, got, tc.want)
			}
		})
	}
}

func TestResolveColorHonorsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if resolveColor(ColorAuto, FormatText, newBuffer()) {
		t.Error("NO_COLOR did not disable the color")
	}
	if !resolveColor(ColorAlways, FormatText, newBuffer()) {
		t.Error("--color always was overridden by NO_COLOR")
	}
}

func TestResolveColorWithoutNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	if os.Getenv("NO_COLOR") != "" {
		t.Skip("NO_COLOR cannot be cleared")
	}
	if !resolveColor(ColorAlways, FormatText, newBuffer()) {
		t.Error("color was disabled")
	}
}

func TestWriterPaletteIsPlainForJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatJSON, Color: ColorAlways})

	if w.Palette().Enabled() {
		t.Error("the JSON writer has an active palette")
	}
	if err := w.Data(map[string]any{"ssid": "Home"}); err != nil {
		t.Fatalf("Data: %v", err)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("stdout = %q, want no escape sequence", out.String())
	}
}

func TestWriterPaletteFollowsTheColorMode(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatText, Color: ColorAlways})
	if !w.Palette().Enabled() {
		t.Error("the palette is not active")
	}

	w = New(&out, &errBuf, Options{Format: FormatText, Color: ColorNever})
	if w.Palette().Enabled() {
		t.Error("the palette is active")
	}
}

func TestFailTextStaysPlainWithoutColor(t *testing.T) {
	var out, errBuf bytes.Buffer
	w := New(&out, &errBuf, Options{Format: FormatText, Color: ColorNever})

	w.Fail(ExitInvalid, "invalid", "bad value")

	want := "error: bad value\n"
	if got := errBuf.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}
