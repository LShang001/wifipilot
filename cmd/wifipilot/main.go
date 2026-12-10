package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"wifipilot/internal/app"
	"wifipilot/internal/autostart"
	"wifipilot/internal/cliout"
	"wifipilot/internal/config"
	"wifipilot/internal/configui"
	"wifipilot/internal/mcp"
	"wifipilot/internal/netif"
	"wifipilot/internal/policy"
	"wifipilot/internal/tray"
	"wifipilot/internal/uidbg"
	"wifipilot/internal/wifi"
)

// version 由构建时注入：go build -ldflags "-X main.version=0.3.0"。
// 未注入时为 dev，Release 工作流用 tag 填充。
var version = "dev"

var errTimeout = errors.New("the command did not finish within --timeout")

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return cliout.ExitUsage
	}
	if len(args) == 1 {
		switch args[0] {
		case "version", "--version", "-v":
			fmt.Println(version)
			return cliout.ExitOK
		case "help", "--help", "-h":
			usage(os.Stdout)
			return cliout.ExitOK
		}
	}
	cmd, rest, ok := splitGlobals(args)
	if !ok {
		usage(os.Stderr)
		return cliout.ExitUsage
	}
	switch cmd {
	case "scan":
		return cmdScan(rest)
	case "status":
		return cmdStatus(rest)
	case "probe":
		return cmdProbe(rest)
	case "rank":
		return cmdRank(rest)
	case "once":
		return cmdOnce(rest)
	case "switch":
		return cmdSwitch(rest)
	case "run":
		return cmdRun(rest)
	case "tray":
		return cmdTray(rest)
	case "watch":
		return cmdWatch(rest)
	case "history":
		return cmdHistory(rest)
	case "autostart":
		return cmdAutostart(rest)
	case "config":
		return cmdConfig(rest)
	case "ui":
		return cmdUI(rest)
	case "capabilities":
		return cmdCapabilities(rest)
	case "mcp":
		return cmdMCP(rest)
	case "version", "--version", "-v":
		fmt.Println(version)
		return cliout.ExitOK
	case "help", "--help", "-h":
		usage(os.Stdout)
		return cliout.ExitOK
	default:
		w := globalsWriter(rest)
		if w.Format() == cliout.FormatText {
			usage(os.Stderr)
		}
		w.Fail(cliout.ExitUsage, "", fmt.Sprintf("unknown command %q", cmd))
		return w.ExitCode()
	}
}

// globalsWriter builds a writer from the global flags found in args, so
// that an error raised before a command's own flag set exists still
// honours --json, --format and --quiet.
func globalsWriter(args []string) *cliout.Writer {
	var c common
	fs := flag.NewFlagSet("wifipilot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	c.register(fs)
	_ = fs.Parse(args)
	return c.writer()
}

// globalFlagTakesValue reports whether a global flag needs the next argument.
func globalFlagTakesValue(name string) bool {
	switch name {
	case "config", "log", "format", "color", "fields", "timeout":
		return true
	}
	return false
}

// splitGlobals moves the global flags that appear before the command name to
// the front of the rest, so that "wifipilot --json status" and
// "wifipilot status --json" behave the same. ok is false when no command is
// left after the flags.
func splitGlobals(args []string) (cmd string, rest []string, ok bool) {
	var globals []string
	i := 0
	for i < len(args) {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			break
		}
		name := strings.TrimLeft(a, "-")
		globals = append(globals, a)
		i++
		if !strings.Contains(name, "=") && globalFlagTakesValue(name) && i < len(args) {
			globals = append(globals, args[i])
			i++
		}
	}
	if i >= len(args) {
		return "", globals, false
	}
	return args[i], append(globals, args[i+1:]...), true
}

func usage(w io.Writer) {
	fmt.Fprint(w, "wifipilot - switch Wi-Fi when the internet dies\n\n"+
		"Usage:\n  wifipilot <command> [flags]\n\n"+
		"Read only commands:\n"+
		"  scan          list nearby and saved networks\n"+
		"  status        current connection, one probe, adapter state\n"+
		"  probe         run the connectivity probes once\n"+
		"  rank          how candidates would be ranked right now\n"+
		"  capabilities  machine readable description of this CLI\n"+
		"  history       recent policy events from the local log\n"+
		"  config        init | show | validate | list | get | set\n"+
		"  autostart     status | enable | disable the logon entry\n"+
		"  ui            windows | controls | screenshot | open | icon\n"+
		"  mcp           serve the Model Context Protocol on stdio\n\n"+
		"Commands that can change the network:\n"+
		"  once          evaluate the policy once (dry run unless --apply)\n"+
		"  switch        connect to a saved network by name\n"+
		"  run           keep evaluating the policy (the daemon)\n"+
		"  tray          daemon with tray icon, notifications and settings\n"+
		"  watch         stream policy events, bounded by --duration\n\n"+
		"Global flags:\n"+
		"  --config PATH     configuration file (default %AppData%\\wifipilot\\config.json)\n"+
		"  --log PATH        log file (default from the configuration)\n"+
		"  --format FMT      text, json or jsonl (default text)\n"+
		"  --json            shorthand for --format json\n"+
		"  --color MODE      colorize the text output: auto, always or never\n"+
		"                    (default auto; plain output when piped)\n"+
		"  --fields a,b      keep only these JSON fields; current.ssid reaches\n"+
		"                    into a nested object\n"+
		"  --quiet           suppress non-essential output\n"+
		"  --timeout DUR     abort the command after this duration\n\n"+
		"Exit codes: 0 ok, 1 error, 2 usage, 3 not found, 4 timeout,\n"+
		"5 invalid value, 6 no candidate, 20 degraded, 21 unhealthy.\n")
}

type common struct {
	cfgPath  string
	logPath  string
	format   string
	fields   string
	color    string
	quiet    bool
	jsonFlag bool
	timeout  time.Duration
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.cfgPath, "config", "", "configuration file")
	fs.StringVar(&c.logPath, "log", "", "log file")
	fs.StringVar(&c.format, "format", "text", "output format: text, json or jsonl")
	fs.BoolVar(&c.jsonFlag, "json", false, "shorthand for --format json")
	fs.StringVar(&c.color, "color", "auto", "colorize the text output: auto, always or never")
	fs.StringVar(&c.fields, "fields", "", "comma separated JSON fields to keep")
	fs.BoolVar(&c.quiet, "quiet", false, "suppress non-essential output")
	fs.DurationVar(&c.timeout, "timeout", 0, "abort the command after this duration")
}

func (c *common) writer() *cliout.Writer {
	format := cliout.FormatText
	switch strings.ToLower(strings.TrimSpace(c.format)) {
	case "json":
		format = cliout.FormatJSON
	case "jsonl":
		format = cliout.FormatJSONL
	}
	if c.jsonFlag {
		format = cliout.FormatJSON
	}
	color, err := cliout.ParseColor(c.color)
	if err != nil {
		color = cliout.ColorNever
	}
	return cliout.New(os.Stdout, os.Stderr, cliout.Options{
		Format:  format,
		Fields:  cliout.ParseFields(c.fields),
		Quiet:   c.quiet,
		Timeout: c.timeout,
		Color:   color,
	})
}

func (c *common) checkFormat() error {
	switch strings.ToLower(strings.TrimSpace(c.format)) {
	case "", "text", "json", "jsonl":
		return nil
	}
	return fmt.Errorf("unknown --format %q: use text, json or jsonl", c.format)
}

// checkColor rejects an unknown --color value. The value is validated after
// the flags are parsed, so a bad value is a usage error.
func (c *common) checkColor() error {
	if _, err := cliout.ParseColor(c.color); err != nil {
		return err
	}
	return nil
}

func (c *common) configPath() string {
	if c.cfgPath != "" {
		return c.cfgPath
	}
	return config.DefaultPath()
}

func (c *common) load() (config.File, error) {
	cfg, warn := config.LoadOrRecover(c.cfgPath)
	if warn != "" {
		// 配置坏了不阻塞所有命令：用默认值继续，把告警写到 stderr。
		fmt.Fprintln(os.Stderr, "wifipilot:", warn)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("configuration is not usable: %w", err)
	}
	return cfg, nil
}

func (c *common) newApp(cfg config.File, console io.Writer) (*app.App, error) {
	logPath := c.logPath
	if logPath == "" {
		logPath = cfg.LogPath
	}
	if logPath == "" {
		logPath = config.DefaultLogPath()
		// Older versions wrote the log next to the configuration in the
		// roaming directory; move that history to the new local logs
		// directory once, so the file does not stay behind.
		if moved, err := config.MigrateLegacyLog(logPath); err != nil {
			fmt.Fprintln(os.Stderr, "wifipilot: could not move the previous log file:", err)
		} else if moved {
			fmt.Fprintln(os.Stderr, "wifipilot: moved the previous log to", logPath)
		}
	}
	return app.New(cfg, logPath, console)
}

// fail reports an error through the writer and returns the process exit code.
func fail(w *cliout.Writer, code int, err error) int {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}
	w.Fail(code, "", msg)
	return w.ExitCode()
}

// parse runs the flag set and returns a writer, or an exit code when the flags
// themselves are wrong.
func parse(fs *flag.FlagSet, c *common, args []string) (*cliout.Writer, int) {
	if err := fs.Parse(args); err != nil {
		return nil, fail(c.writer(), cliout.ExitUsage, err)
	}
	w := c.writer()
	if err := c.checkFormat(); err != nil {
		return nil, fail(w, cliout.ExitUsage, err)
	}
	if err := c.checkColor(); err != nil {
		return nil, fail(w, cliout.ExitUsage, err)
	}
	return w, cliout.ExitOK
}

// withTimeout runs fn, aborting the wait after the writer's timeout. The work
// itself keeps running in the background; the process exits right after.
func withTimeout(w *cliout.Writer, fn func() error) error {
	d := w.Timeout()
	if d <= 0 {
		return fn()
	}
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		return errTimeout
	}
}

func codeFor(w *cliout.Writer, err error) int {
	if errors.Is(err, errTimeout) {
		return fail(w, cliout.ExitTimeout, err)
	}
	return fail(w, cliout.ExitError, err)
}

func networksPayload(nets []policy.Network) []map[string]any {
	out := make([]map[string]any, 0, len(nets))
	for _, n := range nets {
		out = append(out, map[string]any{
			"ssid":      n.SSID,
			"signal":    n.Signal,
			"band":      n.Band.String(),
			"saved":     n.Saved,
			"connected": n.Connected,
			"hotspot":   n.Hotspot,
			"metered":   n.Metered,
		})
	}
	return out
}

func candidatesPayload(cands []policy.Scored) []map[string]any {
	out := make([]map[string]any, 0, len(cands))
	for _, c := range cands {
		out = append(out, map[string]any{
			"ssid":     c.SSID,
			"score":    c.Score,
			"eligible": c.Eligible,
			"why":      c.Why,
			"parts":    c.Parts,
		})
	}
	return out
}

func samplePayload(s policy.Sample) map[string]any {
	return map[string]any{
		"health":     s.Health.String(),
		"latency_ms": s.Latency.Milliseconds(),
		"reasons":    s.Reasons,
	}
}

func cmdScan(args []string) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	var st policy.State
	if err := withTimeout(w, func() error {
		var err error
		st, err = a.Read()
		return err
	}); err != nil {
		return codeFor(w, err)
	}

	payload := map[string]any{
		"visible":  st.Visible,
		"current":  st.Current,
		"networks": networksPayload(st.Networks),
	}
	if w.Format() == cliout.FormatText {
		txt := w.Text()
		pal := txt.Palette()
		cols := []cliout.Column{
			{Title: "SSID"},
			{Title: "SIGNAL", Right: true},
			{Title: "BAND"},
			{Title: "FLAGS"},
		}
		rows := make([][]string, 0, len(st.Networks))
		for _, n := range st.Networks {
			name := n.SSID
			if n.Connected {
				name = pal.Accent(n.SSID)
			}
			rows = append(rows, []string{name, fmt.Sprintf("%d%%", n.Signal), bandText(n.Band), networkFlags(n)})
		}
		txt.Table("Networks", cols, rows)
		if len(st.Networks) == 0 {
			txt.Note("no networks found")
		}
		if !st.Visible && !w.Quiet() {
			txt.Note("note: nearby networks are not listable (location service off); showing saved profiles only")
		}
	}
	if err := w.Data(payload); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func cmdStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	var (
		adapters []wifi.AdapterInfo
		cur      wifi.Connection
		radio    bool
		sample   policy.Sample
		aerr     error
		cerr     error
		rerr     error
	)
	if err := withTimeout(w, func() error {
		adapters, aerr = a.API.Adapters()
		cur, cerr = a.API.Current()
		radio, rerr = a.API.RadioOn()
		sample = a.Prober.Probe()
		return nil
	}); err != nil {
		return codeFor(w, err)
	}

	payload := map[string]any{
		"adapters": adapters,
		"current": map[string]any{
			"connected":    cur.Connected,
			"ssid":         cur.SSID,
			"signal":       cur.Signal,
			"rx_rate_kbps": cur.RxRateKbps,
			"tx_rate_kbps": cur.TxRateKbps,
			"profile":      cur.Profile,
		},
		"radio_on":  radio,
		"sample":    samplePayload(sample),
		"tunnel_up": netif.AnyTunnelUp(),
		"source_ip": a.SourceIP(),
		"errors": map[string]string{
			"adapters": errString(aerr),
			"current":  errString(cerr),
			"radio":    errString(rerr),
		},
	}
	if w.Format() == cliout.FormatText {
		txt := w.Text()
		rows := []cliout.Row{}
		switch {
		case cerr != nil:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphFail, Label: "Current", Value: "unavailable", Tone: cliout.ToneBad})
		case cur.Connected:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphOK, Label: "Current", Value: cur.SSID, Tone: cliout.ToneAccent})
			rows = append(rows, cliout.Row{Label: "Signal", Value: fmt.Sprintf("%d%%", cur.Signal)})
			rows = append(rows, cliout.Row{Label: "Link rate", Value: fmt.Sprintf("rx %s · tx %s", mbpsText(cur.RxRateKbps), mbpsText(cur.TxRateKbps))})
			if cur.Profile != "" {
				rows = append(rows, cliout.Row{Label: "Profile", Value: cur.Profile})
			}
		default:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphFail, Label: "Current", Value: "not connected", Tone: cliout.ToneBad})
		}
		switch {
		case rerr != nil:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphPending, Label: "Radio", Value: "unknown", Tone: cliout.ToneMuted})
		case radio:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphOK, Label: "Radio", Value: "on", Tone: cliout.ToneGood})
		default:
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphFail, Label: "Radio", Value: "off", Tone: cliout.ToneBad})
		}
		rows = append(rows, sampleRows("Health", sample)...)
		source := a.SourceIP()
		if source == "" {
			source = "-"
		}
		rows = append(rows, cliout.Row{Label: "Source IP", Value: source})
		if netif.AnyTunnelUp() {
			rows = append(rows, cliout.Row{Glyph: cliout.GlyphOK, Label: "Tunnel", Value: "up", Tone: cliout.ToneGood})
		} else {
			rows = append(rows, cliout.Row{Label: "Tunnel", Value: "down", Tone: cliout.ToneMuted})
		}
		txt.Rows("Status", rows)

		if len(adapters) > 0 {
			arows := []cliout.Row{}
			for _, ad := range adapters {
				arows = append(arows, cliout.Row{Label: "Adapter", Value: ad.Description})
				arows = append(arows, cliout.Row{Label: "GUID", Value: ad.GUID})
			}
			txt.Rows("Adapters", arows)
		}
		if cerr != nil {
			txt.Note("current connection: " + cerr.Error())
		}
		if rerr != nil {
			txt.Note("radio: " + rerr.Error())
		}
	}
	if err := w.Data(payload); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func cmdProbe(args []string) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	var s policy.Sample
	if err := withTimeout(w, func() error {
		s = a.Prober.Probe()
		return nil
	}); err != nil {
		return codeFor(w, err)
	}

	if w.Format() == cliout.FormatText {
		txt := w.Text()
		txt.Rows("Probe", sampleRows("Health", s))
	}
	if err := w.Data(samplePayload(s)); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	switch s.Health {
	case policy.Healthy:
		return w.ExitCode()
	case policy.Degraded:
		w.Fail(cliout.ExitDegraded, "", "the connection is reachable but slow")
	case policy.Failed:
		w.Fail(cliout.ExitUnhealthy, "", "the connection has no internet")
	default:
		w.Fail(cliout.ExitError, "", "the probe could not produce a verdict")
	}
	return w.ExitCode()
}

func cmdRank(args []string) int {
	fs := flag.NewFlagSet("rank", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	var cands []policy.Scored
	if err := withTimeout(w, func() error {
		st, err := a.Read()
		if err != nil {
			return err
		}
		cands = a.Ctl.Rank(st, time.Now())
		return nil
	}); err != nil {
		return codeFor(w, err)
	}

	if w.Format() == cliout.FormatText {
		txt := w.Text()
		candidateTable(txt, cands, chosenCandidate(cands))
	}
	if err := w.Data(candidatesPayload(cands)); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

// ---------------------------------------------------------- text helpers ---

// bandText renders a Wi-Fi band with a space before the unit.
func bandText(b policy.Band) string {
	return strings.Replace(b.String(), "GHz", " GHz", 1)
}

// mbpsText renders a link rate in Mbps.
func mbpsText(kbps uint32) string {
	return fmt.Sprintf("%d Mbps", kbps/1000)
}

// reasonsText renders the reasons of one sample.
func reasonsText(reasons []policy.Reason) string {
	parts := make([]string, 0, len(reasons))
	for _, r := range reasons {
		parts = append(parts, string(r))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// healthRow renders the verdict of one sample.
func healthRow(label string, health policy.Health) cliout.Row {
	row := cliout.Row{Label: label, Value: health.String()}
	switch health {
	case policy.Healthy:
		row.Glyph, row.Tone = cliout.GlyphOK, cliout.ToneGood
	case policy.Degraded:
		row.Glyph, row.Tone = cliout.GlyphPending, cliout.ToneWarn
	case policy.Failed:
		row.Glyph, row.Tone = cliout.GlyphFail, cliout.ToneBad
	default:
		row.Glyph, row.Tone = cliout.GlyphPending, cliout.ToneMuted
	}
	return row
}

// sampleRows renders the verdict, the latency and the reasons of one sample.
func sampleRows(label string, s policy.Sample) []cliout.Row {
	rows := []cliout.Row{healthRow(label, s.Health)}
	if s.Health != policy.Unknown {
		rows = append(rows, cliout.Row{Label: "Latency", Value: fmt.Sprintf("%d ms", s.Latency.Milliseconds())})
	}
	if len(s.Reasons) > 0 {
		rows = append(rows, cliout.Row{Label: "Reasons", Value: reasonsText(s.Reasons)})
	}
	return rows
}

// networkFlags renders the flags of one network.
func networkFlags(n policy.Network) string {
	flags := []string{}
	if n.Connected {
		flags = append(flags, "connected")
	}
	if n.Saved {
		flags = append(flags, "saved")
	}
	if n.Hotspot {
		flags = append(flags, "hotspot")
	}
	if n.Metered {
		flags = append(flags, "metered")
	}
	if len(flags) == 0 {
		return "-"
	}
	return strings.Join(flags, ", ")
}

// chosenCandidate returns the SSID of the first eligible candidate, which is
// the network the policy would pick.
func chosenCandidate(cands []policy.Scored) string {
	for _, s := range cands {
		if s.Eligible {
			return s.SSID
		}
	}
	return ""
}

// candidateTable renders the candidates as an aligned table. The highlighted
// SSID, when there is one, is marked with an arrow.
func candidateTable(txt *cliout.Text, cands []policy.Scored, highlight string) {
	if len(cands) == 0 {
		txt.Note("no candidates")
		return
	}
	pal := txt.Palette()
	cols := []cliout.Column{
		{Title: "SSID"},
		{Title: "SCORE", Right: true},
		{Title: "ELIGIBLE"},
		{Title: "WHY"},
	}
	rows := make([][]string, 0, len(cands))
	for _, s := range cands {
		name := s.SSID
		if highlight != "" && strings.EqualFold(highlight, s.SSID) {
			name = pal.Accent(cliout.GlyphArrow + " " + s.SSID)
		}
		eligible, tone := "no", cliout.ToneMuted
		if s.Eligible {
			eligible, tone = "yes", cliout.ToneGood
		}
		rows = append(rows, []string{name, fmt.Sprintf("%.1f", s.Score), pal.Paint(tone, eligible), s.Why})
	}
	txt.Table("Candidates", cols, rows)
}

func cmdOnce(args []string) int {
	fs := flag.NewFlagSet("once", flag.ContinueOnError)
	var c common
	c.register(fs)
	apply := fs.Bool("apply", false, "actually switch (default is a dry run)")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, os.Stdout)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	var d policy.Decision
	if err := withTimeout(w, func() error {
		d = a.Ctl.Tick(!*apply)
		return nil
	}); err != nil {
		return codeFor(w, err)
	}

	payload := map[string]any{
		"action":     d.Action.String(),
		"target":     d.Target,
		"trigger":    string(d.Trigger),
		"reason":     d.Reason,
		"dry_run":    !*apply,
		"sample":     samplePayload(d.Sample),
		"candidates": candidatesPayload(d.Candidates),
	}
	if w.Format() == cliout.FormatText {
		txt := w.Text()
		rows := []cliout.Row{}
		action := cliout.Row{Label: "Action", Value: d.Action.String()}
		switch d.Action {
		case policy.ActionSwitch, policy.ActionFailback:
			action.Glyph, action.Tone = cliout.GlyphArrow, cliout.ToneAccent
		case policy.ActionRadioOn:
			action.Glyph, action.Tone = cliout.GlyphOK, cliout.ToneGood
		case policy.ActionSuspend:
			action.Glyph, action.Tone = cliout.GlyphPending, cliout.ToneWarn
		default:
			action.Glyph, action.Tone = cliout.GlyphOK, cliout.ToneGood
		}
		rows = append(rows, action)
		if d.Target != "" {
			rows = append(rows, cliout.Row{Label: "Target", Value: d.Target, Tone: cliout.ToneAccent})
		}
		if d.Trigger != policy.TriggerNone {
			rows = append(rows, cliout.Row{Label: "Trigger", Value: string(d.Trigger)})
		}
		if *apply {
			rows = append(rows, cliout.Row{Label: "Mode", Value: "apply"})
		} else {
			rows = append(rows, cliout.Row{Label: "Mode", Value: "dry run"})
		}
		if d.Reason != "" {
			rows = append(rows, cliout.Row{Label: "Reason", Value: d.Reason})
		}
		if d.Sample.Health != policy.Unknown {
			rows = append(rows, sampleRows("Health", d.Sample)...)
		}
		txt.Rows("Decision", rows)
		candidateTable(txt, d.Candidates, d.Target)
	}
	if err := w.Data(payload); err != nil {
		return fail(w, cliout.ExitError, err)
	}

	eligible := 0
	for _, s := range d.Candidates {
		if s.Eligible {
			eligible++
		}
	}
	if d.Trigger != policy.TriggerNone && d.Action == policy.ActionNone && eligible == 0 {
		w.Fail(cliout.ExitNoCandidate, "", "a switch was triggered but no candidate is eligible")
	}
	return w.ExitCode()
}

func cmdSwitch(args []string) int {
	fs := flag.NewFlagSet("switch", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	if fs.NArg() != 1 {
		return fail(w, cliout.ExitUsage, errors.New("switch needs exactly one network name"))
	}
	ssid := fs.Arg(0)
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	profiles, err := a.API.Profiles()
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	known := false
	for _, p := range profiles {
		if strings.EqualFold(p, ssid) {
			known = true
			break
		}
	}
	if !known {
		return fail(w, cliout.ExitNotFound, fmt.Errorf("no saved profile named %q", ssid))
	}

	wait := 30 * time.Second
	if w.Timeout() > 0 && w.Timeout() < wait {
		wait = w.Timeout()
	}
	var cur wifi.Connection
	connected := false
	if err := withTimeout(w, func() error {
		if err := a.API.Connect(ssid); err != nil {
			return err
		}
		deadline := time.Now().Add(wait)
		for time.Now().Before(deadline) {
			time.Sleep(time.Second)
			c, err := a.API.Current()
			if err != nil {
				continue
			}
			if c.Connected && strings.EqualFold(c.SSID, ssid) {
				cur, connected = c, true
				return nil
			}
		}
		return errTimeout
	}); err != nil {
		if errors.Is(err, errTimeout) {
			return fail(w, cliout.ExitTimeout, fmt.Errorf("did not associate with %s within %s", ssid, wait))
		}
		return fail(w, cliout.ExitError, err)
	}

	payload := map[string]any{
		"ssid":      cur.SSID,
		"connected": connected,
		"signal":    cur.Signal,
	}
	if w.Format() == cliout.FormatText {
		txt := w.Text()
		txt.Rows("Switch", []cliout.Row{
			{Glyph: cliout.GlyphOK, Label: "Associated", Value: cur.SSID, Tone: cliout.ToneAccent},
			{Label: "Signal", Value: fmt.Sprintf("%d%%", cur.Signal)},
		})
	}
	if err := w.Data(payload); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var c common
	c.register(fs)
	dryRun := fs.Bool("dry-run", false, "never switch; only report decisions")
	withTray := fs.Bool("tray", false, "show a tray icon and desktop notifications")
	openSettings := fs.Bool("open-settings", false, "open the settings window at startup")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	return runDaemon(c, w, cfg, *dryRun, *withTray, *openSettings)
}

func cmdTray(args []string) int {
	// A tray session started by the logon entry would otherwise show a black
	// console window at every sign-in, because the shell does not hide it.
	hideConsole()
	fs := flag.NewFlagSet("tray", flag.ContinueOnError)
	var c common
	c.register(fs)
	dryRun := fs.Bool("dry-run", false, "never switch; only report decisions")
	openSettings := fs.Bool("open-settings", false, "open the settings window at startup")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	return runDaemon(c, w, cfg, *dryRun, true, *openSettings)
}

func cmdWatch(args []string) int {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	var c common
	c.register(fs)
	interval := fs.Duration("interval", 0, "evaluation interval (default from the configuration)")
	duration := fs.Duration("duration", 60*time.Second, "stop after this duration; 0 runs until interrupted")
	maxEvents := fs.Int("max-events", 0, "stop after this many events; 0 means no limit")
	withTicks := fs.Bool("ticks", false, "also emit one record per evaluation")
	dryRun := fs.Bool("dry-run", true, "never switch; only report decisions")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	a, err := c.newApp(cfg, nil)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	events := 0
	stop := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(stop) }) }

	a.OnEvent(func(e policy.Event) {
		events++
		rec := map[string]any{
			"type":    "event",
			"time":    e.Time.Format(time.RFC3339Nano),
			"kind":    e.Kind,
			"ssid":    e.SSID,
			"target":  e.Target,
			"health":  e.Health.String(),
			"trigger": string(e.Trigger),
			"message": e.Message,
		}
		emit(w, rec)
		if *maxEvents > 0 && events >= *maxEvents {
			finish()
		}
	})

	if *interval <= 0 {
		*interval = cfg.Policy().CheckInterval
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	deadline := time.Time{}
	if *duration > 0 {
		deadline = time.Now().Add(*duration)
	}

	tick := func() {
		d := a.Ctl.Tick(*dryRun)
		if *withTicks {
			emit(w, map[string]any{
				"type":    "tick",
				"time":    time.Now().Format(time.RFC3339Nano),
				"action":  d.Action.String(),
				"target":  d.Target,
				"trigger": string(d.Trigger),
				"reason":  d.Reason,
				"health":  d.Sample.Health.String(),
			})
		}
	}
	tick()

	timer := time.NewTimer(*interval)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return w.ExitCode()
		case <-sig:
			return w.ExitCode()
		case <-timer.C:
			if !deadline.IsZero() && time.Now().After(deadline) {
				return w.ExitCode()
			}
			tick()
			timer.Reset(*interval)
		}
	}
}

// emit writes one streaming record in whatever format the caller asked for.
func emit(w *cliout.Writer, rec map[string]any) {
	switch w.Format() {
	case cliout.FormatText:
		// 文本模式给人看：事件打「时间 类型 内容」，tick 打「时间 决策 原因」。
		// 之前的实现固定读 kind/message，tick 记录没有这两个键，会打出 %!s(<nil>)。
		switch rec["type"] {
		case "tick":
			fmt.Printf("%s tick %s %s\n", textField(rec["time"]), textField(rec["action"]), textField(rec["reason"]))
		default:
			fmt.Printf("%s %s %s\n", textField(rec["time"]), textField(rec["kind"]), textField(rec["message"]))
		}
	case cliout.FormatJSON:
		_ = w.Data(rec)
	default:
		_ = w.Event(rec)
	}
}

// textField 把记录里的字段转成可打印文本，缺字段时给 "-" 而不是 nil。
func textField(v any) string {
	if v == nil {
		return "-"
	}
	s := fmt.Sprint(v)
	if s == "" {
		return "-"
	}
	return s
}

func cmdAutostart(args []string) int {
	fs := flag.NewFlagSet("autostart", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	if fs.NArg() != 1 {
		return fail(w, cliout.ExitUsage, errors.New("autostart needs one of: status, enable, disable"))
	}
	switch fs.Arg(0) {
	case "status":
		on, command, err := autostart.Status()
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if w.Format() == cliout.FormatText {
			txt := w.Text()
			if on {
				txt.Rows("Autostart", []cliout.Row{
					{Glyph: cliout.GlyphOK, Label: "Status", Value: "enabled", Tone: cliout.ToneGood},
					{Label: "Command", Value: command},
				})
			} else {
				txt.Rows("Autostart", []cliout.Row{
					{Glyph: cliout.GlyphPending, Label: "Status", Value: "disabled", Tone: cliout.ToneMuted},
				})
			}
		}
		if err := w.Data(map[string]any{"enabled": on, "command": command}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()
	case "enable":
		exe, err := os.Executable()
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if err := autostart.Enable(exe, "tray"); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if w.Format() == cliout.FormatText {
			fmt.Printf("enabled: %s tray\n", exe)
		}
		if err := w.Data(map[string]any{"enabled": true, "command": exe + " tray"}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()
	case "disable":
		if err := autostart.Disable(); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if w.Format() == cliout.FormatText {
			fmt.Println("disabled")
		}
		if err := w.Data(map[string]any{"enabled": false, "command": ""}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()
	default:
		return fail(w, cliout.ExitUsage, fmt.Errorf("unknown autostart subcommand %q", fs.Arg(0)))
	}
}

// notification is one desktop message derived from a policy event.
type notification struct {
	title string
	body  string
	level tray.Level
}

// notifyFor maps a policy event to a desktop notification. Events that repeat
// every tick are deliberately not notified.
func notifyFor(e policy.Event) (notification, bool) {
	switch e.Kind {
	case "switch":
		return notification{"正在切换 WiFi", e.SSID + " → " + e.Target, tray.LevelWarning}, true
	case "verified":
		return notification{"已切换并联网", e.Target + " 验证通过", tray.LevelInfo}, true
	case "verify":
		return notification{"切换验证失败", e.Message, tray.LevelWarning}, true
	case "revert":
		return notification{"回切失败，正在退回", e.Message, tray.LevelWarning}, true
	case "failback":
		return notification{"回切首选网络", e.SSID + " → " + e.Target, tray.LevelInfo}, true
	case "error":
		return notification{"wifipilot 出错", e.Message, tray.LevelError}, true
	case "radio":
		return notification{"WiFi 射频已打开", e.Message, tray.LevelInfo}, true
	case "suspend":
		return notification{"已暂停自动切换", e.Message, tray.LevelInfo}, true
	case "status":
		return notification{"没有可用候选", e.Message, tray.LevelWarning}, true
	}
	return notification{}, false
}

// daemon owns the running policy, the tray icon and the settings window.
type daemon struct {
	mu   sync.Mutex
	cfg  config.File
	path string

	a    *app.App
	out  *cliout.Writer
	icon tray.Tray

	tickCh   chan struct{}
	cfgCh    chan config.File
	quit     chan struct{}
	quitOnce sync.Once
}

func (d *daemon) snapshot() config.File {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// Tick implements tray.Handler.
func (d *daemon) Tick() {
	select {
	case d.tickCh <- struct{}{}:
	default:
	}
}

// Quit implements tray.Handler.
func (d *daemon) Quit() { d.quitOnce.Do(func() { close(d.quit) }) }

// OpenConfig implements tray.Handler. It runs on the tray thread, which is the
// thread that owns the settings window.
func (d *daemon) OpenConfig() {
	opts := configui.Options{
		ConfigPath: d.path,
		Load:       d.snapshot,
		Save: func(c config.File) error {
			if err := c.Save(d.path); err != nil {
				return err
			}
			d.mu.Lock()
			d.cfg = c
			d.mu.Unlock()
			select {
			case d.cfgCh <- c:
			default:
			}
			return nil
		},
		Autostart: func() bool {
			on, _, err := autostart.Status()
			return err == nil && on
		},
		SetAutostart: func(on bool) error {
			if !on {
				return autostart.Disable()
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			return autostart.Enable(exe, "tray")
		},
		OpenFile: func() {
			_ = exec.Command("notepad.exe", d.path).Start()
		},
	}
	if err := configui.Show(opts); err != nil {
		d.a.Log.Write(map[string]any{"kind": "ui_error", "message": err.Error()})
		if d.icon != nil {
			d.icon.Notify("无法打开设置", err.Error(), tray.LevelError)
		}
		return
	}
	d.a.Log.Write(map[string]any{"kind": "ui", "message": "settings window opened"})
	if ok, err := tray.DPIAware(); !ok {
		d.a.Log.Write(map[string]any{"kind": "ui_warning", "message": fmt.Sprintf("the process is not DPI aware: %v", err)})
	}
}

// ReloadConfig implements tray.Handler: it re-reads the configuration file so
// a change made by "wifipilot config set" or a text editor reaches the running
// policy without a restart.
func (d *daemon) ReloadConfig() {
	cfg, err := config.Load(d.path)
	if err == nil {
		err = cfg.Validate()
	}
	if err != nil {
		d.a.Log.Write(map[string]any{"kind": "config_error", "message": err.Error()})
		if d.icon != nil {
			d.icon.Notify("配置未生效", err.Error(), tray.LevelError)
		}
		return
	}
	if cfg.Interface != d.snapshot().Interface {
		d.a.Log.Write(map[string]any{"kind": "config_note", "message": "the wireless interface match changed; restart to apply it"})
	}
	d.mu.Lock()
	d.cfg = cfg
	d.mu.Unlock()
	select {
	case d.cfgCh <- cfg:
	default:
	}
	d.a.Log.Write(map[string]any{"kind": "config_reloaded", "message": "configuration reloaded"})
}

// configShow is the payload of "config show": the configuration plus where
// it was read from and whether that file exists, so the location of the
// configuration is discoverable.
type configShow struct {
	config.File
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
}

// notifyRunningTray asks a running tray to re-read the configuration file so a
// change made from the command line reaches the policy without a restart. It
// reports whether a tray was found and whether the key needs a restart anyway.
func notifyRunningTray(key string) (reloaded, restartRequired bool) {
	restartRequired = key == "interface"
	release, already, err := tray.AcquireInstance()
	if err != nil {
		return false, restartRequired
	}
	if !already {
		release()
		return false, restartRequired
	}
	if err := uidbg.Broadcast(tray.CommandReloadConfig); err != nil {
		return false, restartRequired
	}
	return true, restartRequired
}

// ---------------------------------------------------------------- history ---

func cmdHistory(args []string) int {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	var c common
	c.register(fs)
	limit := fs.Int("limit", 20, "how many recent records to show")
	kinds := fs.String("kind", "", "comma separated event kinds to keep, for example switch,verified")
	since := fs.Duration("since", 0, "only records newer than this duration")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	cfg, err := c.load()
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	path := c.logPath
	if path == "" {
		path = cfg.LogPath
	}
	if path == "" {
		path = config.DefaultLogPath()
	}
	recs, err := readLogRecords(path)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	want := map[string]bool{}
	for _, k := range strings.Split(*kinds, ",") {
		if k = strings.TrimSpace(k); k != "" {
			want[strings.ToLower(k)] = true
		}
	}
	cutoff := time.Time{}
	if *since > 0 {
		cutoff = time.Now().Add(-*since)
	}
	filtered := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		if len(want) > 0 {
			kind, _ := rec["kind"].(string)
			if !want[strings.ToLower(kind)] {
				continue
			}
		}
		if !cutoff.IsZero() && recordTime(rec).Before(cutoff) {
			continue
		}
		filtered = append(filtered, rec)
	}
	if *limit > 0 && len(filtered) > *limit {
		filtered = filtered[len(filtered)-*limit:]
	}
	if w.Format() == cliout.FormatText {
		txt := w.Text()
		if len(filtered) == 0 {
			txt.Note("no records in " + path)
		} else {
			cols := []cliout.Column{{Title: "TIME"}, {Title: "KIND"}, {Title: "SSID"}, {Title: "TARGET"}, {Title: "TRIGGER"}, {Title: "MESSAGE"}}
			rows := make([][]string, 0, len(filtered))
			for _, rec := range filtered {
				rows = append(rows, []string{
					recordTime(rec).Format("2006-01-02 15:04:05"),
					recStr(rec["kind"]), recStr(rec["ssid"]), recStr(rec["target"]),
					recStr(rec["trigger"]), recStr(rec["message"]),
				})
			}
			txt.Table("History ("+path+")", cols, rows)
		}
	}
	if err := w.Data(map[string]any{"path": path, "records": filtered}); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

// readLogRecords reads the log and its rotated siblings, oldest first. Lines
// that are not JSON objects with a time field are skipped, so a truncated
// tail from a crash does not hide the history before it.
func readLogRecords(path string) ([]map[string]any, error) {
	var out []map[string]any
	for _, name := range []string{path, path + ".1", path + ".2", path + ".3"} {
		f, err := os.Open(name)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				continue
			}
			if _, ok := rec["time"]; !ok {
				continue
			}
			out = append(out, rec)
		}
		scanErr := sc.Err()
		f.Close()
		if scanErr != nil {
			return nil, scanErr
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return recordTime(out[i]).Before(recordTime(out[j])) })
	return out, nil
}

func recordTime(rec map[string]any) time.Time {
	s, _ := rec["time"].(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func recStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func (d *daemon) publish(dec policy.Decision) {
	if d.icon == nil {
		return
	}
	st := d.a.Ctl.Status()
	detail := dec.Reason
	if runes := []rune(detail); len(runes) > 60 {
		detail = string(runes[:60])
	}
	d.icon.SetStatus(tray.Status{
		SSID:      st.Current,
		Health:    dec.Sample.Health,
		Detail:    detail,
		Suspended: st.Suspended,
	})
}

func resetTimer(t *time.Timer, d time.Duration) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(d)
}

// Start quiet monitoring after a short run of healthy evaluations.
const adaptiveHealthyTicks = 3
const quietProbeInterval = 30 * time.Second

// stepInterval returns the interval to use for the next evaluation and the
// updated healthy streak. While the current network keeps answering, the
// daemon evaluates less often; any other verdict snaps back to the configured
// interval, so consecutive failure checks run at the configured cadence.
func stepInterval(base time.Duration, adaptive bool, streak int, dec policy.Decision) (time.Duration, int) {
	if !adaptive || dec.Action != policy.ActionNone || dec.Sample.Health != policy.Healthy {
		return base, 0
	}
	streak = min(streak+1, adaptiveHealthyTicks)
	if streak == adaptiveHealthyTicks {
		return max(base, quietProbeInterval), streak
	}
	return base, streak
}

func runDaemon(c common, w *cliout.Writer, cfg config.File, dryRun, withTray, openSettings bool) int {
	if !dryRun {
		release, already, err := tray.AcquireDaemon()
		if err != nil {
			return fail(w, cliout.ExitError, fmt.Errorf("automatic controller guard: %w", err))
		}
		if already {
			return fail(w, cliout.ExitError, errors.New("WiFiPilot automatic control is already running in this session"))
		}
		defer release()
	}
	a, err := c.newApp(cfg, os.Stdout)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	defer a.Close()

	d := &daemon{
		cfg:    cfg,
		path:   c.configPath(),
		a:      a,
		out:    w,
		tickCh: make(chan struct{}, 1),
		cfgCh:  make(chan config.File, 1),
		quit:   make(chan struct{}),
	}

	a.OnEvent(func(e policy.Event) {
		if d.icon != nil {
			if n, ok := notifyFor(e); ok {
				d.icon.Notify(n.title, n.body, n.level)
			}
		}
		if w.Format() != cliout.FormatText {
			emit(w, map[string]any{
				"type":    "event",
				"time":    e.Time.Format(time.RFC3339Nano),
				"kind":    e.Kind,
				"ssid":    e.SSID,
				"target":  e.Target,
				"health":  e.Health.String(),
				"trigger": string(e.Trigger),
				"message": e.Message,
			})
		}
	})

	var trayErr chan error
	if withTray {
		release, already, err := tray.AcquireInstance()
		if err != nil {
			return fail(w, cliout.ExitError, fmt.Errorf("single instance check: %w", err))
		}
		defer release()
		if already {
			return fail(w, cliout.ExitError, errors.New("another wifipilot tray is already running"))
		}
		icon, err := tray.New(d)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		d.icon = icon
		trayErr = make(chan error, 1)
		go func() { trayErr <- icon.Run() }()
		if openSettings {
			icon.Post(d.OpenConfig)
		}
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	base := cfg.Policy().CheckInterval
	adaptive := cfg.AdaptiveInterval
	interval := base
	healthyStreak := 0
	changes, stopWatching := netif.WatchChanges()
	defer stopWatching()
	timer := time.NewTimer(interval)
	defer timer.Stop()

	var lastTick time.Time
	tick := func() {
		dec := a.Ctl.Tick(dryRun)
		d.publish(dec)
		interval, healthyStreak = stepInterval(base, adaptive, healthyStreak, dec)
		lastTick = time.Now()
	}
	tick()
	resetTimer(timer, interval)

	for {
		select {
		case <-d.quit:
			if d.icon != nil {
				d.icon.Stop()
			}
			return w.ExitCode()
		case err := <-trayErr:
			if err != nil {
				return fail(w, cliout.ExitError, err)
			}
			return w.ExitCode()
		case <-sig:
			if d.icon != nil {
				d.icon.Stop()
			}
			return w.ExitCode()
		case <-changes:
			// A burst of Windows notifications must not inflate the failure streak.
			if interval > base {
				if remaining := time.Until(lastTick.Add(base)); remaining > 0 {
					resetTimer(timer, remaining)
				} else {
					tick()
					resetTimer(timer, interval)
				}
			}
		case <-d.tickCh:
			tick()
			resetTimer(timer, interval)
		case newCfg := <-d.cfgCh:
			if err := a.Apply(newCfg); err != nil {
				if d.icon != nil {
					d.icon.Notify("设置未生效", err.Error(), tray.LevelError)
				}
				d.a.Log.Write(map[string]any{"kind": "config_error", "message": err.Error()})
			} else {
				base = newCfg.Policy().CheckInterval
				adaptive = newCfg.AdaptiveInterval
				healthyStreak = 0
				interval = base
			}
			resetTimer(timer, interval)
		case <-timer.C:
			tick()
			resetTimer(timer, interval)
		}
	}
}

// ---------------------------------------------------------------- config ---

type configKey struct {
	key     string
	typ     string
	summary string
	get     func(config.File) any
	set     func(*config.File, string) error
}

func intKey(key, summary string, get func(config.File) int, set func(*config.File, int)) configKey {
	return configKey{
		key: key, typ: "int", summary: summary,
		get: func(c config.File) any { return get(c) },
		set: func(c *config.File, s string) error {
			v, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil {
				return fmt.Errorf("%s needs an integer, got %q", key, s)
			}
			set(c, v)
			return nil
		},
	}
}

func boolKey(key, summary string, get func(config.File) bool, set func(*config.File, bool)) configKey {
	return configKey{
		key: key, typ: "bool", summary: summary,
		get: func(c config.File) any { return get(c) },
		set: func(c *config.File, s string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(s))
			if err != nil {
				return fmt.Errorf("%s needs true or false, got %q", key, s)
			}
			set(c, v)
			return nil
		},
	}
}

func stringKey(key, summary string, get func(config.File) string, set func(*config.File, string)) configKey {
	return configKey{
		key: key, typ: "string", summary: summary,
		get: func(c config.File) any { return get(c) },
		set: func(c *config.File, s string) error {
			set(c, strings.TrimSpace(s))
			return nil
		},
	}
}

func configKeys() []configKey {
	return []configKey{
		stringKey("interface", "substring of the wireless adapter description; empty means the first one",
			func(c config.File) string { return c.Interface },
			func(c *config.File, v string) { c.Interface = v }),
		intKey("check_interval_sec", "how often the policy is evaluated",
			func(c config.File) int { return c.CheckIntervalSec },
			func(c *config.File, v int) { c.CheckIntervalSec = v }),
		intKey("hard_fail_threshold", "consecutive hard failures before a switch",
			func(c config.File) int { return c.HardFailThreshold },
			func(c *config.File, v int) { c.HardFailThreshold = v }),
		intKey("intermittent_threshold", "failures inside the window that force a switch",
			func(c config.File) int { return c.IntermittentThreshold },
			func(c *config.File, v int) { c.IntermittentThreshold = v }),
		intKey("intermittent_window", "size of the sliding window of samples",
			func(c config.File) int { return c.IntermittentWindow },
			func(c *config.File, v int) { c.IntermittentWindow = v }),
		intKey("slow_window_sec", "how long the network may stay slow before a switch",
			func(c config.File) int { return c.SlowWindowSec },
			func(c *config.File, v int) { c.SlowWindowSec = v }),
		intKey("slow_latency_ms", "latency above which a working probe counts as slow",
			func(c config.File) int { return c.SlowLatencyMs },
			func(c *config.File, v int) { c.SlowLatencyMs = v }),
		intKey("cooldown_sec", "minimum time between two soft switches",
			func(c config.File) int { return c.CooldownSec },
			func(c *config.File, v int) { c.CooldownSec = v }),
		intKey("min_switch_gap_sec", "absolute minimum time between two switches",
			func(c config.File) int { return c.MinSwitchGapSec },
			func(c *config.File, v int) { c.MinSwitchGapSec = v }),
		boolKey("failback", "return to the preferred network once it works again",
			func(c config.File) bool { return c.Failback },
			func(c *config.File, v bool) { c.Failback = v }),
		intKey("failback_stable_sec", "how long the current network must be healthy before a failback",
			func(c config.File) int { return c.FailbackStableSec },
			func(c *config.File, v int) { c.FailbackStableSec = v }),
		intKey("backoff_base_sec", "first backoff applied to a network that failed verification",
			func(c config.File) int { return c.BackoffBaseSec },
			func(c *config.File, v int) { c.BackoffBaseSec = v }),
		intKey("backoff_max_sec", "upper bound of the exponential backoff",
			func(c config.File) int { return c.BackoffMaxSec },
			func(c *config.File, v int) { c.BackoffMaxSec = v }),
		boolKey("exclude_hotspot", "keep phone hotspots out of the candidates",
			func(c config.File) bool { return c.ExcludeHotspot },
			func(c *config.File, v bool) { c.ExcludeHotspot = v }),
		boolKey("exclude_metered", "keep metered networks out of the candidates",
			func(c config.File) bool { return c.ExcludeMetered },
			func(c *config.File, v bool) { c.ExcludeMetered = v }),
		boolKey("recover_disconnected", "switch when nothing is associated at all",
			func(c config.File) bool { return c.RecoverDisconnected },
			func(c *config.File, v bool) { c.RecoverDisconnected = v }),
		boolKey("adaptive_interval", "widen the evaluation interval while the network stays healthy",
			func(c config.File) bool { return c.AdaptiveInterval },
			func(c *config.File, v bool) { c.AdaptiveInterval = v }),
		intKey("verify_timeout_sec", "how long to wait for association and the first verdict",
			func(c config.File) int { return c.VerifyTimeoutSec },
			func(c *config.File, v int) { c.VerifyTimeoutSec = v }),
		intKey("probe_timeout_sec", "timeout of a single probe",
			func(c config.File) int { return c.ProbeTimeoutSec },
			func(c *config.File, v int) { c.ProbeTimeoutSec = v }),
		stringKey("log_path", "path of the JSON Lines log",
			func(c config.File) string { return c.LogPath },
			func(c *config.File, v string) { c.LogPath = v }),
	}
}

func findConfigKey(key string) (configKey, bool) {
	for _, k := range configKeys() {
		if strings.EqualFold(k.key, key) {
			return k, true
		}
	}
	return configKey{}, false
}

func cmdConfig(args []string) int {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	if fs.NArg() == 0 {
		return fail(w, cliout.ExitUsage, errors.New("config needs one of: init, show, validate, list, get, set"))
	}
	sub := fs.Arg(0)
	path := c.configPath()

	switch sub {
	case "init":
		if _, err := os.Stat(path); err == nil {
			return fail(w, cliout.ExitInvalid, fmt.Errorf("%s already exists; delete it first to start over", path))
		}
		if err := config.Default().Save(path); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if w.Format() == cliout.FormatText {
			fmt.Println("wrote", path)
		}
		if err := w.Data(map[string]any{"path": path}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	case "show":
		cfg, err := config.Load(path)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		_, statErr := os.Stat(path)
		exists := statErr == nil
		if w.Format() == cliout.FormatText {
			txt := w.Text()
			txt.Rows("Configuration", []cliout.Row{{Label: "Path", Value: path}, {Label: "Exists", Value: fmt.Sprintf("%v", exists)}})
			keys := configKeys()
			rows := make([][]string, 0, len(keys))
			for _, k := range keys {
				rows = append(rows, []string{k.key, fmt.Sprintf("%v", k.get(cfg))})
			}
			txt.Table("Values", []cliout.Column{{Title: "KEY"}, {Title: "VALUE"}}, rows)
		}
		if err := w.Data(configShow{File: cfg, Path: path, Exists: exists}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	case "validate":
		cfg, err := config.Load(path)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if err := cfg.Validate(); err != nil {
			return fail(w, cliout.ExitInvalid, err)
		}
		if w.Format() == cliout.FormatText {
			fmt.Println("ok:", path)
		}
		if err := w.Data(map[string]any{"path": path, "valid": true}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	case "list":
		cfg, err := config.Load(path)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		values := map[string]any{}
		for _, k := range configKeys() {
			values[k.key] = k.get(cfg)
		}
		if w.Format() == cliout.FormatText {
			txt := w.Text()
			cols := []cliout.Column{{Title: "KEY"}, {Title: "TYPE"}, {Title: "VALUE"}}
			keys := configKeys()
			rows := make([][]string, 0, len(keys))
			for _, k := range keys {
				rows = append(rows, []string{k.key, k.typ, fmt.Sprintf("%v", k.get(cfg))})
			}
			txt.Table("Configuration", cols, rows)
		}
		if err := w.Data(map[string]any{"path": path, "values": values}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	case "get":
		if fs.NArg() != 2 {
			return fail(w, cliout.ExitUsage, errors.New("config get needs exactly one key"))
		}
		k, ok := findConfigKey(fs.Arg(1))
		if !ok {
			return fail(w, cliout.ExitNotFound, fmt.Errorf("unknown config key %q", fs.Arg(1)))
		}
		cfg, err := config.Load(path)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		value := k.get(cfg)
		if w.Format() == cliout.FormatText {
			fmt.Println(value)
		}
		if err := w.Data(map[string]any{"key": k.key, "type": k.typ, "value": value}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	case "set":
		if fs.NArg() != 3 {
			return fail(w, cliout.ExitUsage, errors.New("config set needs a key and a value"))
		}
		k, ok := findConfigKey(fs.Arg(1))
		if !ok {
			return fail(w, cliout.ExitNotFound, fmt.Errorf("unknown config key %q", fs.Arg(1)))
		}
		cfg, err := config.Load(path)
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		if err := k.set(&cfg, fs.Arg(2)); err != nil {
			return fail(w, cliout.ExitInvalid, err)
		}
		if err := cfg.Validate(); err != nil {
			return fail(w, cliout.ExitInvalid, err)
		}
		if err := cfg.Save(path); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		value := k.get(cfg)
		reloaded, restart := notifyRunningTray(k.key)
		if w.Format() == cliout.FormatText {
			fmt.Printf("%s = %v (saved to %s)\n", k.key, value, path)
			switch {
			case restart:
				fmt.Println("note: the wireless interface match only changes after a restart")
			case reloaded:
				fmt.Println("note: the running tray was asked to reload the configuration")
			default:
				fmt.Println("note: no tray is running; the change applies at the next start")
			}
		}
		if err := w.Data(map[string]any{"key": k.key, "value": value, "path": path, "reloaded": reloaded, "restart_required": restart}); err != nil {
			return fail(w, cliout.ExitError, err)
		}
		return w.ExitCode()

	default:
		return fail(w, cliout.ExitUsage, fmt.Errorf("unknown config subcommand %q", sub))
	}
}

// -------------------------------------------------------------------- ui ---

func defaultScreenshotPath() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("wifipilot-ui-%d.png", time.Now().Unix()))
}

func cmdUI(args []string) int {
	sub, rest, ok := splitGlobals(args)
	if !ok {
		w := globalsWriter(args)
		w.Fail(cliout.ExitUsage, "", "ui needs one of: windows, controls, screenshot, open, icon")
		return w.ExitCode()
	}
	switch sub {
	case "windows":
		return cmdUIWindows(rest)
	case "controls":
		return cmdUIControls(rest)
	case "screenshot":
		return cmdUIScreenshot(rest)
	case "open":
		return cmdUIOpen(rest)
	case "icon":
		return cmdUIIcon(rest)
	default:
		w := globalsWriter(rest)
		w.Fail(cliout.ExitUsage, "", fmt.Sprintf("unknown ui subcommand %q", sub))
		return w.ExitCode()
	}
}

func cmdUIWindows(args []string) int {
	fs := flag.NewFlagSet("ui windows", flag.ContinueOnError)
	var c common
	c.register(fs)
	process := fs.String("process", "wifipilot.exe", "process name to list windows for; empty lists all")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	wins, err := uidbg.Windows(*process)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	if w.Format() == cliout.FormatText {
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "HWND\tPID\tVISIBLE\tRECT\tTITLE")
		for _, win := range wins {
			fmt.Fprintf(tw, "%d\t%d\t%t\t%dx%d@%d,%d\t%s\n",
				win.Hwnd, win.PID, win.Visible,
				win.Rect.Right-win.Rect.Left, win.Rect.Bottom-win.Rect.Top,
				win.Rect.Left, win.Rect.Top, win.Title)
		}
		_ = tw.Flush()
	}
	if err := w.Data(wins); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func cmdUIControls(args []string) int {
	fs := flag.NewFlagSet("ui controls", flag.ContinueOnError)
	var c common
	c.register(fs)
	process := fs.String("process", "wifipilot.exe", "process that owns the window")
	title := fs.String("title", configui.WindowTitle, "substring of the window title")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	win, ok := uidbg.FindWindow(*process, *title)
	if !ok {
		return fail(w, cliout.ExitNotFound, fmt.Errorf("no window titled %q in %s", *title, *process))
	}
	controls, err := uidbg.Controls(win.Hwnd)
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	if w.Format() == cliout.FormatText {
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintf(tw, "window: %s (%dx%d)\n", win.Title, win.Rect.Right-win.Rect.Left, win.Rect.Bottom-win.Rect.Top)
		fmt.Fprintln(tw, "ID\tCLASS\tCHECKED\tRECT\tTEXT")
		for _, ct := range controls {
			fmt.Fprintf(tw, "%d\t%s\t%t\t%dx%d@%d,%d\t%s\n",
				ct.ID, ct.Class, ct.Checked,
				ct.Rect.Right-ct.Rect.Left, ct.Rect.Bottom-ct.Rect.Top,
				ct.Rect.Left, ct.Rect.Top, ct.Text)
		}
		_ = tw.Flush()
	}
	if err := w.Data(map[string]any{"window": win, "controls": controls}); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func cmdUIScreenshot(args []string) int {
	fs := flag.NewFlagSet("ui screenshot", flag.ContinueOnError)
	var c common
	c.register(fs)
	out := fs.String("out", "", "PNG path (default a file in the temp directory)")
	process := fs.String("process", "wifipilot.exe", "process that owns the window")
	title := fs.String("title", configui.WindowTitle, "substring of the window title")
	screen := fs.Bool("screen", false, "capture the whole screen instead of a window")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	path := *out
	if path == "" {
		path = defaultScreenshotPath()
	}

	var width, height int
	var err error
	subject := "screen"
	if *screen {
		width, height, err = uidbg.CaptureScreen(path)
	} else {
		win, ok := uidbg.FindWindow(*process, *title)
		if !ok {
			return fail(w, cliout.ExitNotFound, fmt.Errorf("no window titled %q in %s", *title, *process))
		}
		subject = win.Title
		width, height, err = uidbg.CaptureWindow(win.Hwnd, path)
	}
	if err != nil {
		return fail(w, cliout.ExitError, err)
	}
	if w.Format() == cliout.FormatText {
		fmt.Printf("saved %s (%dx%d, %s)\n", path, width, height, subject)
	}
	if err := w.Data(map[string]any{"path": path, "width": width, "height": height, "subject": subject}); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

func cmdUIOpen(args []string) int {
	fs := flag.NewFlagSet("ui open", flag.ContinueOnError)
	var c common
	c.register(fs)
	process := fs.String("process", "wifipilot.exe", "process that should answer")
	title := fs.String("title", configui.WindowTitle, "title of the window to wait for")
	wait := fs.Duration("wait", 5*time.Second, "how long to wait for the window")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	if wins, err := uidbg.Windows(*process); err != nil || len(wins) == 0 {
		return fail(w, cliout.ExitNotFound, fmt.Errorf("no %s process with a window is running", *process))
	}
	if err := uidbg.Broadcast(uidbg.CommandOpenSettings); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	deadline := time.Now().Add(*wait)
	for time.Now().Before(deadline) {
		if _, ok := uidbg.FindWindow(*process, *title); ok {
			if w.Format() == cliout.FormatText {
				fmt.Println("settings window opened")
			}
			if err := w.Data(map[string]any{"opened": true}); err != nil {
				return fail(w, cliout.ExitError, err)
			}
			return w.ExitCode()
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fail(w, cliout.ExitTimeout, fmt.Errorf("no window titled %q appeared within %s", *title, *wait))
}

func cmdUIIcon(args []string) int {
	fs := flag.NewFlagSet("ui icon", flag.ContinueOnError)
	var c common
	c.register(fs)
	state := fs.String("state", "healthy", "healthy, degraded, failed or unknown")
	size := fs.Int("size", 32, "icon edge length in pixels")
	out := fs.String("out", "", "PNG path (default a file in the temp directory)")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	data, err := tray.IconPNG(*state, *size)
	if err != nil {
		return fail(w, cliout.ExitInvalid, err)
	}
	path := *out
	if path == "" {
		path = defaultScreenshotPath()
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail(w, cliout.ExitError, err)
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	if w.Format() == cliout.FormatText {
		fmt.Printf("saved %s (%s, %d px)\n", path, *state, *size)
	}
	if err := w.Data(map[string]any{"path": path, "state": *state, "size": *size}); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

// ---------------------------------------------------------- capabilities ---

// capabilitiesGlobalFlags describes the flags that every command accepts.
func capabilitiesGlobalFlags() []cliout.Flag {
	return []cliout.Flag{
		{Name: "config", Type: "string", Summary: "configuration file path"},
		{Name: "log", Type: "string", Summary: "log file path"},
		{Name: "format", Type: "string", Default: "text", Summary: "text, json or jsonl"},
		{Name: "json", Type: "bool", Summary: "shorthand for --format json"},
		{Name: "color", Type: "string", Default: "auto", Summary: "colorize the text output: auto, always or never"},
		{Name: "fields", Type: "list", Summary: "comma separated JSON fields to keep; a dotted path such as current.ssid reaches nested objects"},
		{Name: "quiet", Type: "bool", Summary: "suppress non-essential output"},
		{Name: "timeout", Type: "duration", Summary: "abort the command after this duration"},
	}
}

func cmdCapabilities(args []string) int {
	fs := flag.NewFlagSet("capabilities", flag.ContinueOnError)
	var c common
	c.register(fs)
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}

	globalFlags := capabilitiesGlobalFlags()
	readOnly := []int{cliout.ExitOK, cliout.ExitError, cliout.ExitUsage, cliout.ExitInvalid, cliout.ExitTimeout}
	mutating := []int{cliout.ExitOK, cliout.ExitError, cliout.ExitUsage, cliout.ExitNotFound, cliout.ExitInvalid, cliout.ExitTimeout, cliout.ExitNoCandidate}

	commands := []cliout.Command{
		{Name: "scan", Summary: "list nearby and saved networks", Usage: "wifipilot scan", MutatesNetwork: false, ExitCodes: readOnly},
		{Name: "status", Summary: "current connection, one probe and adapter state", Usage: "wifipilot status", MutatesNetwork: false, ExitCodes: readOnly},
		{Name: "probe", Summary: "run the connectivity probes once", Usage: "wifipilot probe", MutatesNetwork: false,
			ExitCodes: []int{cliout.ExitOK, cliout.ExitDegraded, cliout.ExitUnhealthy, cliout.ExitError, cliout.ExitUsage, cliout.ExitTimeout}},
		{Name: "rank", Summary: "how candidates would be ranked right now", Usage: "wifipilot rank", MutatesNetwork: false, ExitCodes: readOnly},
		{Name: "history", Summary: "recent policy events from the local log", Usage: "wifipilot history [--limit 20] [--kind switch,verified] [--since 24h]", MutatesNetwork: false,
			Flags: []cliout.Flag{
				{Name: "limit", Type: "int", Default: "20", Summary: "how many recent records to show"},
				{Name: "kind", Type: "list", Summary: "comma separated event kinds to keep, for example switch,verified"},
				{Name: "since", Type: "duration", Summary: "only records newer than this duration"},
			}, ExitCodes: readOnly},
		{Name: "once", Summary: "evaluate the policy once", Usage: "wifipilot once [--apply]", MutatesNetwork: true,
			Flags: []cliout.Flag{{Name: "apply", Type: "bool", Summary: "actually switch; default is a dry run"}}, ExitCodes: mutating},
		{Name: "switch", Summary: "connect to a saved network by name", Usage: "wifipilot switch <ssid>", MutatesNetwork: true, ExitCodes: mutating},
		{Name: "run", Summary: "keep evaluating the policy", Usage: "wifipilot run [--dry-run] [--tray] [--open-settings]", MutatesNetwork: true,
			Flags: []cliout.Flag{
				{Name: "dry-run", Type: "bool", Summary: "never switch"},
				{Name: "tray", Type: "bool", Summary: "show a tray icon and notifications"},
				{Name: "open-settings", Type: "bool", Summary: "open the settings window at startup"},
			}, ExitCodes: mutating},
		{Name: "tray", Summary: "daemon with tray icon, notifications and settings", Usage: "wifipilot tray [--dry-run] [--open-settings]", MutatesNetwork: true,
			Flags: []cliout.Flag{
				{Name: "dry-run", Type: "bool", Summary: "never switch"},
				{Name: "open-settings", Type: "bool", Summary: "open the settings window at startup"},
			}, ExitCodes: mutating},
		{Name: "watch", Summary: "stream policy events, bounded by --duration", Usage: "wifipilot watch [--duration 60s] [--interval 10s] [--max-events N] [--ticks] [--dry-run]", MutatesNetwork: true,
			Flags: []cliout.Flag{
				{Name: "duration", Type: "duration", Default: "60s", Summary: "stop after this duration; 0 runs until interrupted"},
				{Name: "interval", Type: "duration", Summary: "evaluation interval"},
				{Name: "max-events", Type: "int", Summary: "stop after this many events"},
				{Name: "ticks", Type: "bool", Summary: "also emit one record per evaluation"},
				{Name: "dry-run", Type: "bool", Default: "true", Summary: "never switch"},
			}, ExitCodes: mutating},
		{Name: "config", Summary: "read and write the configuration", Usage: "wifipilot config init|show|validate|list|get <key>|set <key> <value>", MutatesNetwork: false,
			ExitCodes: []int{cliout.ExitOK, cliout.ExitError, cliout.ExitUsage, cliout.ExitNotFound, cliout.ExitInvalid}},
		{Name: "autostart", Summary: "manage the logon entry", Usage: "wifipilot autostart status|enable|disable", MutatesNetwork: false, ExitCodes: readOnly},
		{Name: "ui", Summary: "inspect and drive the user interface", Usage: "wifipilot ui windows|controls|screenshot|open|icon", MutatesNetwork: false,
			Flags: []cliout.Flag{
				{Name: "out", Type: "string", Summary: "PNG path for screenshot and icon"},
				{Name: "title", Type: "string", Default: configui.WindowTitle, Summary: "window title substring"},
				{Name: "process", Type: "string", Default: "wifipilot.exe", Summary: "process that owns the window"},
				{Name: "screen", Type: "bool", Summary: "capture the whole screen"},
				{Name: "state", Type: "string", Default: "healthy", Summary: "icon state: healthy, degraded, failed, unknown"},
				{Name: "size", Type: "int", Default: "32", Summary: "icon edge length in pixels"},
				{Name: "wait", Type: "duration", Default: "5s", Summary: "how long ui open waits for the window"},
			}, ExitCodes: readOnly},
		{Name: "capabilities", Summary: "this description", Usage: "wifipilot capabilities", MutatesNetwork: false, ExitCodes: readOnly},
		{Name: "mcp", Summary: "serve the Model Context Protocol on stdio", Usage: "wifipilot mcp [--allow-write]", MutatesNetwork: true,
			Flags: []cliout.Flag{{Name: "allow-write", Type: "bool", Summary: "expose the tools that change the network or the system"}}, ExitCodes: readOnly},
		{Name: "version", Summary: "print the version", Usage: "wifipilot version", MutatesNetwork: false, ExitCodes: []int{cliout.ExitOK}},
	}

	defaults := config.Default()
	keys := make([]cliout.ConfigKey, 0, len(configKeys()))
	for _, k := range configKeys() {
		keys = append(keys, cliout.ConfigKey{
			Key:     k.key,
			Type:    k.typ,
			Default: fmt.Sprintf("%v", k.get(defaults)),
			Summary: k.summary,
		})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Key < keys[j].Key })

	caps := cliout.Capabilities{
		Name:        "wifipilot",
		Version:     version,
		Platform:    "windows",
		GlobalFlags: globalFlags,
		Commands:    commands,
		ExitCodes:   cliout.ExitCodeTable(),
		ConfigKeys:  keys,
	}
	if w.Format() == cliout.FormatText {
		// 文本模式下 Data 不会输出任何东西：capabilities 是给自己和脚本看的
		// 机器可读自描述，文本模式就直接把同一份 JSON 打出来，别静默返回空。
		b, err := json.MarshalIndent(caps, "", "  ")
		if err != nil {
			return fail(w, cliout.ExitError, err)
		}
		fmt.Println(string(b))
		return w.ExitCode()
	}
	if err := w.Data(caps); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return w.ExitCode()
}

// ------------------------------------------------------------------- mcp ---

// cmdMCP serves the Model Context Protocol on stdio. Nothing is opened on the
// network: the agent talks JSON-RPC over the process streams.
func cmdMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	var c common
	c.register(fs)
	allowWrite := fs.Bool("allow-write", false, "expose the tools that change the network or the system")
	w, code := parse(fs, &c, args)
	if w == nil {
		return code
	}
	srv := mcp.New("wifipilot", version, *allowWrite)
	for _, t := range mcpTools() {
		srv.Add(t)
	}
	if w.Format() == cliout.FormatText {
		fmt.Fprintln(os.Stderr, "wifipilot mcp: serving the Model Context Protocol on stdio")
	}
	if err := srv.Serve(os.Stdin, os.Stdout); err != nil {
		return fail(w, cliout.ExitError, err)
	}
	return cliout.ExitOK
}

// captureStdout runs fn with the standard output redirected to a pipe and
// returns everything it printed together with the exit code.
func captureStdout(fn func() int) (string, int) {
	r, w, err := os.Pipe()
	if err != nil {
		return "", cliout.ExitError
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	code := fn()
	os.Stdout = old
	_ = w.Close()
	out := <-done
	_ = r.Close()
	return out, code
}

// mcpTools lists the tools the MCP server exposes. The tools marked Write
// stay hidden unless the server was started with --allow-write.
func mcpTools() []mcp.Tool {
	runWith := func(ok []int, args ...string) (string, error) {
		out, code := captureStdout(func() int { return run(append([]string{"--json"}, args...)) })
		for _, c := range ok {
			if c == code {
				return out, nil
			}
		}
		return out, fmt.Errorf("the command exited with code %d", code)
	}
	runJSON := func(args ...string) (string, error) {
		return runWith([]int{cliout.ExitOK}, args...)
	}
	call := func(args ...string) func(map[string]any) (string, error) {
		return func(map[string]any) (string, error) { return runJSON(args...) }
	}
	verdict := []int{cliout.ExitOK, cliout.ExitDegraded, cliout.ExitUnhealthy}
	decision := []int{cliout.ExitOK, cliout.ExitNoCandidate}

	return []mcp.Tool{
		{Name: "status", Description: "Current Wi-Fi connection, radio state and one connectivity probe.", Handler: call("status")},
		{Name: "scan", Description: "Nearby and saved networks with signal and band.", Handler: call("scan")},
		{Name: "probe", Description: "Run the connectivity probes once; a degraded or unhealthy verdict is a result, not a failure.",
			Handler: func(map[string]any) (string, error) { return runWith(verdict, "probe") }},
		{Name: "rank", Description: "How the candidate networks score right now.", Handler: call("rank")},
		{Name: "history", Description: "Recent policy events from the local log.",
			Schema: mcp.Object(map[string]any{"limit": mcp.Prop("integer", "how many recent records to show")}),
			Handler: func(a map[string]any) (string, error) {
				args := []string{"history"}
				if n, ok := a["limit"].(float64); ok && n > 0 {
					args = append(args, "--limit", strconv.Itoa(int(n)))
				}
				return runJSON(args...)
			}},
		{Name: "once_dry_run", Description: "Evaluate the policy once without switching.",
			Handler: func(map[string]any) (string, error) { return runWith(decision, "once") }},
		{Name: "capabilities", Description: "Machine readable description of this CLI.", Handler: call("capabilities")},
		{Name: "config_list", Description: "Configuration keys with their current values.", Handler: call("config", "list")},
		{Name: "config_get", Description: "Read one configuration key.",
			Schema: mcp.Object(map[string]any{"key": mcp.Prop("string", "configuration key, for example hard_fail_threshold")}, "key"),
			Handler: func(a map[string]any) (string, error) {
				return runJSON("config", "get", mcp.String(a, "key"))
			}},
		{Name: "autostart_status", Description: "Whether the logon entry exists.", Handler: call("autostart", "status")},
		{Name: "ui_windows", Description: "Windows of the running wifipilot process.", Handler: call("ui", "windows")},
		{Name: "ui_controls", Description: "Controls of the settings window, with their state.", Handler: call("ui", "controls")},
		{Name: "ui_screenshot", Description: "Capture the settings window to a PNG file and return its path.",
			Schema: mcp.Object(map[string]any{"out": mcp.Prop("string", "PNG path; a temporary file when empty")}),
			Handler: func(a map[string]any) (string, error) {
				args := []string{"ui", "screenshot"}
				if out := mcp.String(a, "out"); out != "" {
					args = append(args, "--out", out)
				}
				return runJSON(args...)
			}},
		{Name: "once_apply", Description: "Evaluate the policy once and switch when it decides to.", Write: true, Handler: call("once", "--apply")},
		{Name: "switch", Description: "Connect to a saved network by name.", Write: true,
			Schema: mcp.Object(map[string]any{"ssid": mcp.Prop("string", "name of a saved network")}, "ssid"),
			Handler: func(a map[string]any) (string, error) {
				return runJSON("switch", mcp.String(a, "ssid"))
			}},
		{Name: "config_set", Description: "Write one configuration key and validate the result.", Write: true,
			Schema: mcp.Object(map[string]any{
				"key":   mcp.Prop("string", "configuration key"),
				"value": mcp.Prop("string", "new value"),
			}, "key", "value"),
			Handler: func(a map[string]any) (string, error) {
				return runJSON("config", "set", mcp.String(a, "key"), mcp.String(a, "value"))
			}},
		{Name: "autostart_enable", Description: "Write the logon entry for the current user.", Write: true, Handler: call("autostart", "enable")},
		{Name: "autostart_disable", Description: "Remove the logon entry.", Write: true, Handler: call("autostart", "disable")},
		{Name: "ui_open", Description: "Ask a running tray to open the settings window.", Write: true, Handler: call("ui", "open")},
	}
}

// hideConsole hides the console window of this process. It is used by the tray
// mode, which lives in the notification area and has nothing to print.
func hideConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	user32 := syscall.NewLazyDLL("user32.dll")
	h, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	if h == 0 {
		return
	}
	user32.NewProc("ShowWindow").Call(h, 0) // SW_HIDE
}
