// Rendering of the human readable output.
//
// The text output is meant to be read by a person at a glance and to be
// skimmable by an agent. Everything is laid out in aligned columns, every
// value carries its unit, and the one value that matters carries a glyph and
// the accent color. Nothing here writes to the JSON output.

package cliout

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

// Glyphs used by the text output.
const (
	GlyphOK      = "\u2713" // a healthy or successful value
	GlyphFail    = "\u2717" // a failed value
	GlyphPending = "\u2026" // a value that is not known yet
	GlyphArrow   = "\u2192" // the value that matters most
)

// Tone is the semantic color of a value.
type Tone int

const (
	// ToneNone keeps the value uncolored.
	ToneNone Tone = iota
	// ToneAccent marks the value that matters most.
	ToneAccent
	// ToneGood marks a healthy value.
	ToneGood
	// ToneWarn marks a degraded value.
	ToneWarn
	// ToneBad marks a failed value.
	ToneBad
	// ToneMuted marks a secondary value.
	ToneMuted
)

// Row is one aligned key/value line of a block.
type Row struct {
	Glyph string // optional status glyph in front of the label
	Label string
	Value string
	Tone  Tone // the semantic color of the value
}

// Column is one column of a table.
type Column struct {
	Title string
	// Right aligns the cell content to the right of the column.
	Right bool
}

// Text renders the human readable output.
//
// A Text is safe for concurrent use: writes are serialized so that a
// streaming command can print from several goroutines.
type Text struct {
	mu  sync.Mutex
	w   io.Writer
	pal Palette
}

// NewText returns a renderer that writes to w. A nil writer is treated as
// io.Discard, so NewText never panics.
func NewText(w io.Writer, pal Palette) *Text {
	if w == nil {
		w = io.Discard
	}
	return &Text{w: w, pal: pal}
}

// Palette returns the palette used by this renderer.
func (t *Text) Palette() Palette {
	if t == nil {
		return Palette{}
	}
	return t.pal
}

// Printf writes one formatted line.
func (t *Text) Printf(format string, args ...any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.w, format, args...)
}

// Heading writes a section heading.
func (t *Text) Heading(title string) {
	if t == nil || title == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintln(t.w, t.pal.Heading(title))
}

// Note writes a secondary line, such as a hint about the output.
func (t *Text) Note(msg string) {
	if t == nil || msg == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintln(t.w, "  "+t.pal.Muted(msg))
}

// Rows writes a block of aligned key/value rows under one heading.
//
// The label column is as wide as the longest label of the block, so the
// values line up. A row without a glyph leaves the glyph column empty
// instead of shifting the labels.
func (t *Text) Rows(title string, rows []Row) {
	if t == nil || len(rows) == 0 {
		return
	}
	width := 0
	for _, r := range rows {
		if n := visibleWidth(r.Label); n > width {
			width = n
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if title != "" {
		fmt.Fprintln(t.w, t.pal.Heading(title))
	}
	for _, r := range rows {
		glyph := " "
		if r.Glyph != "" {
			glyph = t.pal.Paint(r.Tone, r.Glyph)
		}
		line := "  " + glyph + " " + pad(r.Label, width, false) + "  " + t.pal.Paint(r.Tone, r.Value)
		fmt.Fprintln(t.w, strings.TrimRight(line, " "))
	}
}

// Table writes an aligned table under one heading.
//
// The cells may already carry ANSI attributes: their width is measured
// without them, so the columns stay aligned when the output is colored.
func (t *Text) Table(title string, cols []Column, rows [][]string) {
	if t == nil || len(cols) == 0 || len(rows) == 0 {
		return
	}
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = visibleWidth(c.Title)
	}
	for _, row := range rows {
		for i := range cols {
			if i < len(row) {
				if n := visibleWidth(row[i]); n > widths[i] {
					widths[i] = n
				}
			}
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if title != "" {
		fmt.Fprintln(t.w, t.pal.Heading(title))
	}
	fmt.Fprintln(t.w, strings.TrimRight(renderRow(cols, widths, headerCells(cols)), " "))
	for _, row := range rows {
		fmt.Fprintln(t.w, strings.TrimRight(renderRow(cols, widths, row), " "))
	}
}

// headerCells returns the header row of a table.
func headerCells(cols []Column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.Title
	}
	return out
}

// renderRow lays out one row of a table.
func renderRow(cols []Column, widths []int, cells []string) string {
	var b strings.Builder
	b.WriteString("  ")
	for i := range cols {
		cell := ""
		if i < len(cells) {
			cell = cells[i]
		}
		b.WriteString(pad(cell, widths[i], cols[i].Right))
		if i < len(cols)-1 {
			b.WriteString("  ")
		}
	}
	return b.String()
}

// pad extends s with spaces to the given visible width.
func pad(s string, width int, right bool) string {
	n := visibleWidth(s)
	if n >= width {
		return s
	}
	fill := strings.Repeat(" ", width-n)
	if right {
		return fill + s
	}
	return s + fill
}

// visibleWidth counts the printable characters of s, ignoring the ANSI
// escape sequences.
func visibleWidth(s string) int {
	n := 0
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
			n++
		}
	}
	return n
}

// Paint styles s with the tone. The plain palette returns s unchanged.
func (p Palette) Paint(tone Tone, s string) string {
	switch tone {
	case ToneAccent:
		return p.Accent(s)
	case ToneGood:
		return p.Good(s)
	case ToneWarn:
		return p.Warn(s)
	case ToneBad:
		return p.Bad(s)
	case ToneMuted:
		return p.Muted(s)
	default:
		return s
	}
}
