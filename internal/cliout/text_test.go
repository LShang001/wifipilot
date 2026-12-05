package cliout

import (
	"bytes"
	"strings"
	"testing"
)

// stripANSI removes the escape sequences of a colored line.
func stripANSI(s string) string {
	var b strings.Builder
	escape := false
	for _, r := range s {
		switch {
		case escape:
			if r == 'm' {
				escape = false
			}
		case r == '\x1b':
			escape = true
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestRowsAlignsTheValueColumn(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, Palette{})

	txt.Rows("Status", []Row{
		{Glyph: GlyphOK, Label: "Current", Value: "Home"},
		{Label: "Signal", Value: "82%"},
	})

	want := "Status\n  \u2713 Current  Home\n    Signal   82%\n"
	if got := buf.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestRowsWithoutAGlyphKeepTheSameColumn(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, Palette{})

	txt.Rows("Status", []Row{
		{Glyph: GlyphOK, Label: "Current", Value: "Home"},
		{Label: "Signal", Value: "82%"},
	})

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3: %q", len(lines), buf.String())
	}
	if !strings.HasPrefix(lines[1], "  \u2713 ") || !strings.HasPrefix(lines[2], "    ") {
		t.Errorf("the glyph column is not stable: %q", buf.String())
	}
}

func TestRowsColorsTheGlyphAndTheValue(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, NewPalette(true))

	txt.Rows("Status", []Row{
		{Glyph: GlyphOK, Label: "Current", Value: "Home", Tone: ToneAccent},
	})

	got := buf.String()
	if !strings.Contains(got, "\x1b[") {
		t.Errorf("output = %q, want escape sequences", got)
	}
	if stripANSI(got) != "Status\n  \u2713 Current  Home\n" {
		t.Errorf("output = %q, want the plain text to be unchanged", stripANSI(got))
	}
}

func TestPlainPaletteEmitsNoEscapeSequence(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, Palette{})

	txt.Rows("Status", []Row{{Glyph: GlyphOK, Label: "Current", Value: "Home", Tone: ToneAccent}})
	txt.Table("Networks", []Column{{Title: "SSID"}}, [][]string{{"Home"}})
	txt.Note("a note")
	txt.Heading("Status")

	if strings.Contains(buf.String(), "\x1b") {
		t.Errorf("output = %q, want no escape sequence", buf.String())
	}
}

func TestTableAlignsTheColumns(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, Palette{})

	txt.Table("Networks",
		[]Column{{Title: "SSID"}, {Title: "SIGNAL", Right: true}, {Title: "BAND"}},
		[][]string{
			{"Home", "82%", "5 GHz"},
			{"CafeLong", "9%", "2.4 GHz"},
		})

	want := "Networks\n" +
		"  SSID      SIGNAL  BAND\n" +
		"  Home         82%  5 GHz\n" +
		"  CafeLong      9%  2.4 GHz\n"
	if got := buf.String(); got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
}

func TestTableMeasuresTheCellsWithoutTheEscapeSequences(t *testing.T) {
	cols := []Column{{Title: "SSID"}, {Title: "SIGNAL", Right: true}}
	plainRows := [][]string{{"Home", "82%"}}

	var plain, colored bytes.Buffer
	NewText(&plain, Palette{}).Table("Networks", cols, plainRows)
	pal := NewPalette(true)
	NewText(&colored, pal).Table("Networks", cols, [][]string{{pal.Accent("Home"), pal.Good("82%")}})

	if got := stripANSI(colored.String()); got != plain.String() {
		t.Errorf("colored output = %q, want %q", got, plain.String())
	}
}

func TestOutputHasNoTrailingWhitespace(t *testing.T) {
	var buf bytes.Buffer
	txt := NewText(&buf, Palette{})

	txt.Rows("Status", []Row{{Label: "Current", Value: "Home"}, {Label: "Signal", Value: ""}})
	txt.Table("Networks", []Column{{Title: "SSID"}}, [][]string{{"Home"}, {""}})

	for _, line := range strings.Split(buf.String(), "\n") {
		if line != strings.TrimRight(line, " \t") {
			t.Errorf("line %q has trailing whitespace", line)
		}
	}
}

func TestTextRendererIsSafeForNilWriters(t *testing.T) {
	txt := NewText(nil, Palette{})
	txt.Rows("Status", []Row{{Label: "Current", Value: "Home"}})
	txt.Table("Networks", []Column{{Title: "SSID"}}, [][]string{{"Home"}})
	txt.Note("a note")
	txt.Printf("%s", "x")
}
