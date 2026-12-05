// Color handling for the human readable output.
//
// The CLI writes machine readable JSON for agents and human readable text for
// people. Only the text output may carry ANSI attributes, and only when the
// user asked for it: the default is to colorize a real terminal and to stay
// plain everywhere else.

package cliout

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// ColorMode selects when ANSI color is emitted.
type ColorMode int

const (
	// ColorAuto emits color only when stdout is a real terminal and the
	// environment does not ask for plain output.
	ColorAuto ColorMode = iota
	// ColorAlways emits color wherever the output goes.
	ColorAlways
	// ColorNever never emits color.
	ColorNever
)

// ParseColor parses the value of the --color flag.
//
// An empty value means the default, auto. The comparison ignores case and
// surrounding spaces. An unknown value is an error: the caller turns it into
// a usage error.
func ParseColor(s string) (ColorMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return ColorAuto, nil
	case "always":
		return ColorAlways, nil
	case "never":
		return ColorNever, nil
	}
	return ColorAuto, fmt.Errorf("unknown --color %q: use auto, always or never", s)
}

// String returns the name of the mode.
func (m ColorMode) String() string {
	switch m {
	case ColorAlways:
		return "always"
	case ColorNever:
		return "never"
	default:
		return "auto"
	}
}

// SGR attributes of the palette.
const (
	sgrReset  = "\x1b[0m"
	sgrBold   = "\x1b[1m"
	sgrDim    = "\x1b[2m"
	sgrRed    = "\x1b[31m"
	sgrGreen  = "\x1b[32m"
	sgrYellow = "\x1b[33m"
	sgrAccent = "\x1b[1;36m"
)

// Palette is the small set of ANSI attributes used by the text output.
//
// The zero value is a palette that emits plain text, so a palette can never
// leak escape sequences into a file or into JSON.
type Palette struct {
	on bool
}

// NewPalette returns a palette that is either active or plain.
func NewPalette(on bool) Palette { return Palette{on: on} }

// Enabled reports whether the palette emits ANSI attributes.
func (p Palette) Enabled() bool { return p.on }

// wrap adds the attribute to s when the palette is active.
func (p Palette) wrap(attr, s string) string {
	if !p.on || s == "" {
		return s
	}
	return attr + s + sgrReset
}

// Heading styles a section heading.
func (p Palette) Heading(s string) string { return p.wrap(sgrBold, s) }

// Label styles a column heading or a secondary label.
func (p Palette) Label(s string) string { return p.wrap(sgrDim, s) }

// Muted styles a secondary value.
func (p Palette) Muted(s string) string { return p.wrap(sgrDim, s) }

// Accent styles the value that matters most.
func (p Palette) Accent(s string) string { return p.wrap(sgrAccent, s) }

// Good styles a healthy value.
func (p Palette) Good(s string) string { return p.wrap(sgrGreen, s) }

// Warn styles a degraded value.
func (p Palette) Warn(s string) string { return p.wrap(sgrYellow, s) }

// Bad styles a failed value.
func (p Palette) Bad(s string) string { return p.wrap(sgrRed, s) }

// resolveColor decides whether color is allowed for one invocation.
//
// Color is only ever used for the text format: JSON and JSONL stay byte for
// byte free of escape sequences. In auto mode the output must be a real
// terminal and the environment must not ask for plain output.
func resolveColor(mode ColorMode, format Format, stdout io.Writer) bool {
	if format != FormatText {
		return false
	}
	switch mode {
	case ColorAlways:
		return true
	case ColorNever:
		return false
	default:
		if os.Getenv("NO_COLOR") != "" {
			return false
		}
		return isTerminal(stdout)
	}
}
