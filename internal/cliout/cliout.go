// Package cliout defines the output and exit-code contract of the wifipilot
// command line interface.
//
// Every command is meant to be callable by an automated agent: results are
// machine-readable, one record per line, and every failure carries a stable
// exit code and a stable error name.
//
// The package never touches the network, the registry, the filesystem or the
// clock. It only formats what the caller hands it.
package cliout

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// Format selects how results are written.
type Format int

const (
	// FormatText leaves human output to the caller; the Writer only reports
	// errors.
	FormatText Format = iota
	// FormatJSON writes one JSON envelope on stdout.
	FormatJSON
	// FormatJSONL writes one JSON object per line on stdout (streaming).
	FormatJSONL
)

// Stable exit codes. Never renumber these.
const (
	ExitOK          = 0  // success
	ExitError       = 1  // unexpected runtime failure
	ExitUsage       = 2  // bad flags or arguments
	ExitNotFound    = 3  // unknown network name, unknown config key
	ExitTimeout     = 4  // the operation did not finish in time
	ExitInvalid     = 5  // a value was rejected by validation
	ExitNoCandidate = 6  // nothing eligible to switch to
	ExitDegraded    = 20 // probe verdict: reachable but slow
	ExitUnhealthy   = 21 // probe verdict: no internet
)

// Options configures one command invocation.
type Options struct {
	Format  Format
	Fields  []string      // projection of the JSON payload; empty means everything
	Quiet   bool          // suppress non-essential human output
	Timeout time.Duration // 0 means no timeout
	Color   ColorMode     // when the text output may carry ANSI attributes
}

// Writer emits the result of one command and remembers its exit code.
//
// A Writer is safe for concurrent use: writes are serialized so that a
// streaming command can emit records from several goroutines.
type Writer struct {
	mu     sync.Mutex
	stdout io.Writer
	stderr io.Writer
	opts   Options
	pal    Palette
	exit   int
	failed bool
}

// New returns a Writer that writes results to stdout and failures to stderr.
// A nil writer is treated as io.Discard, so New never panics.
func New(stdout, stderr io.Writer, opts Options) *Writer {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	w := &Writer{stdout: stdout, stderr: stderr, opts: opts}
	w.pal = NewPalette(resolveColor(opts.Color, opts.Format, stdout))
	return w
}

// Palette returns the palette of this writer: it is active only when the
// text output may carry ANSI attributes.
func (w *Writer) Palette() Palette {
	if w == nil {
		return Palette{}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.pal
}

// Text returns a renderer for the human readable output, bound to the
// stdout of this writer and to its palette.
func (w *Writer) Text() *Text {
	if w == nil {
		return NewText(nil, Palette{})
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return NewText(w.stdout, w.pal)
}

// okEnvelope is the success envelope written in FormatJSON.
type okEnvelope struct {
	OK   bool `json:"ok"`
	Data any  `json:"data"`
}

// errEnvelope is the failure envelope written in FormatJSON and FormatJSONL.
type errEnvelope struct {
	OK    bool       `json:"ok"`
	Error errPayload `json:"error"`
}

// errPayload is the error object of the failure envelope.
type errPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Exit    int    `json:"exit"`
}

// Data reports a successful result.
//
// In FormatJSON it writes {"ok":true,"data":<payload>} followed by a newline.
// In FormatJSONL it writes <payload> as one line. In FormatText it writes
// nothing: the caller prints its own human text.
//
// When Options.Fields is set the payload is projected first; see Project.
func (w *Writer) Data(v any) error {
	if w == nil {
		return nil
	}
	payload, err := Project(v, w.opts.Fields)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	switch w.opts.Format {
	case FormatJSON:
		return w.encode(w.stdout, okEnvelope{OK: true, Data: payload})
	case FormatJSONL:
		return w.encode(w.stdout, payload)
	default:
		return nil
	}
}

// Event writes one streaming record.
//
// It is a no-op outside FormatJSONL, where it writes the record as one line.
// The record is written as given: use Project beforehand when a projection is
// wanted for events.
func (w *Writer) Event(v any) error {
	if w == nil {
		return nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.opts.Format != FormatJSONL {
		return nil
	}
	return w.encode(w.stdout, v)
}

// Fail reports a failure and records the exit code.
//
// In FormatJSON and FormatJSONL it writes
// {"ok":false,"error":{"code":"<name>","message":"<msg>","exit":<n>}} to
// stderr. In FormatText it writes "error: <msg>" to stderr.
//
// Fail is safe to call more than once: the first recorded exit code wins, and
// every call still writes its message. An empty errName falls back to the
// documented name of code (see NameForCode).
func (w *Writer) Fail(code int, errName, msg string) {
	if w == nil {
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.failed {
		w.failed = true
		w.exit = code
	}
	if errName == "" {
		errName = NameForCode(code)
	}

	switch w.opts.Format {
	case FormatJSON, FormatJSONL:
		_ = w.encode(w.stderr, errEnvelope{
			OK:    false,
			Error: errPayload{Code: errName, Message: msg, Exit: code},
		})
	default:
		fmt.Fprintf(w.stderr, "%s %s\n", w.pal.Bad("error:"), msg)
	}
}

// ExitCode returns the code to hand to os.Exit: the code passed to Fail, or
// ExitOK when nothing failed.
func (w *Writer) ExitCode() int {
	if w == nil {
		return ExitOK
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.exit
}

// Timeout returns the timeout the caller asked for. The Writer never enforces
// it; the caller applies it to the work it runs.
func (w *Writer) Timeout() time.Duration {
	if w == nil {
		return 0
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.opts.Timeout
}

// Format returns the output format of this writer.
func (w *Writer) Format() Format {
	if w == nil {
		return FormatText
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.opts.Format
}

// Fields returns a copy of the requested field projection.
func (w *Writer) Fields() []string {
	if w == nil {
		return nil
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.opts.Fields) == 0 {
		return nil
	}
	out := make([]string, len(w.opts.Fields))
	copy(out, w.opts.Fields)
	return out
}

// Quiet reports whether non-essential human output is suppressed.
func (w *Writer) Quiet() bool {
	if w == nil {
		return false
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.opts.Quiet
}

// encode writes one JSON record followed by a newline. HTML escaping is off so
// that URLs and SSIDs stay readable.
func (w *Writer) encode(dst io.Writer, v any) error {
	enc := json.NewEncoder(dst)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
