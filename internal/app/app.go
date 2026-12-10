package app

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"wifipilot/internal/config"
	"wifipilot/internal/logx"
	"wifipilot/internal/netif"
	"wifipilot/internal/policy"
	"wifipilot/internal/probe"
	"wifipilot/internal/wifi"
)

// App wires the platform layer to the policy.
type App struct {
	Cfg    config.File
	API    wifi.API
	Prober *probe.Prober
	Ctl    *policy.Controller
	Log    *logx.Logger

	extra func(policy.Event)

	interfaceMatch string
	sourceIPMu     sync.Mutex
	sourceIPWarned bool
}

// New builds the application. console, when not nil, receives one line per
// policy event in addition to the JSON log.
func New(cfg config.File, logPath string, console io.Writer) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	log, err := logx.New(logPath)
	if err != nil {
		return nil, err
	}
	a := &App{Cfg: cfg, API: wifi.NewPlatform(cfg.Interface), Log: log, interfaceMatch: strings.ToLower(cfg.Interface)}
	a.Prober = probe.New(probe.Options{
		Endpoints:   cfg.Probes,
		Timeout:     time.Duration(cfg.ProbeTimeoutSec) * time.Second,
		SlowLatency: time.Duration(cfg.SlowLatencyMs) * time.Millisecond,
		SourceIP:    a.sourceIP,
	})
	emit := func(e policy.Event) {
		log.Event(e)
		if console != nil {
			fmt.Fprintf(console, "%s [%s] %s\n", e.Time.Format("15:04:05"), e.Kind, e.Message)
		}
		if a.extra != nil {
			a.extra(e)
		}
	}
	a.Ctl = policy.New(cfg.Policy(), a, a.Prober, a, a, policy.WithEmitter(emit))
	return a, nil
}

// Close releases the log file.
func (a *App) Close() error { return a.Log.Close() }

// OnEvent installs an additional event sink. It is called on the goroutine that
// ticks the controller, after the log and the console.
func (a *App) OnEvent(f func(policy.Event)) { a.extra = f }

// Apply swaps the configuration at runtime: the policy tunables and the prober
// change for the next tick. The wireless interface match needs a restart.
func (a *App) Apply(cfg config.File) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	a.Cfg = cfg
	a.Prober = probe.New(probe.Options{
		Endpoints:   cfg.Probes,
		Timeout:     time.Duration(cfg.ProbeTimeoutSec) * time.Second,
		SlowLatency: time.Duration(cfg.SlowLatencyMs) * time.Millisecond,
		SourceIP:    a.sourceIP,
	})
	a.Ctl.SetConfig(cfg.Policy())
	a.Ctl.SetProber(a.Prober)
	return nil
}

// Read implements policy.Reader.
func (a *App) Read() (policy.State, error) {
	radio, err := a.API.RadioOn()
	if err != nil {
		// If the radio state cannot be read, assume it is on: a failing scan
		// surfaces the real problem.
		radio = true
	}
	scan, err := a.API.Scan()
	if err != nil {
		return policy.State{}, err
	}
	cur, err := a.API.Current()
	if err != nil {
		cur = wifi.Connection{}
	}
	st := policy.State{RadioOn: radio, Current: cur.SSID, Visible: scan.Visible}
	for _, n := range scan.Networks {
		n.Hotspot = a.isHotspot(n.SSID)
		n.Metered = a.isMetered(n.SSID)
		if n.Connected && st.Current == "" {
			st.Current = n.SSID
		}
		st.Networks = append(st.Networks, n)
	}
	return st, nil
}

// Switch implements policy.Switcher.
func (a *App) Switch(ssid string) error { return a.API.Connect(ssid) }

// TurnOn implements policy.Radio.
func (a *App) TurnOn() error { return a.API.TurnOn() }

// SourceIP returns the IPv4 address of the Wi-Fi adapter, used to bind probes
// so a VPN or TUN adapter cannot answer for the Wi-Fi link.
func (a *App) SourceIP() string { return a.sourceIP() }

func (a *App) sourceIP() string {
	ip := a.wifiAddress()
	a.noteSourceIP(ip)
	return ip
}

// noteSourceIP records once per change that no local address could be bound, so
// a probe answered by a VPN or TUN adapter does not pass unnoticed.
func (a *App) noteSourceIP(ip string) {
	a.sourceIPMu.Lock()
	defer a.sourceIPMu.Unlock()
	if ip != "" {
		a.sourceIPWarned = false
		return
	}
	if a.sourceIPWarned {
		return
	}
	a.sourceIPWarned = true
	a.Log.Write(map[string]any{
		"kind":    "probe_warning",
		"message": "no usable IPv4 address on the selected Wi-Fi adapter",
	})
}

func (a *App) wifiAddress() string {
	adapters, err := a.API.Adapters()
	if err != nil {
		return ""
	}
	want := a.interfaceMatch
	for _, ad := range adapters {
		if want != "" && !strings.Contains(strings.ToLower(ad.Description), want) {
			continue
		}
		na, ok := netif.FindByGUID(ad.GUID)
		if !ok || !na.Up {
			return ""
		}
		for _, ip := range na.IPv4 {
			if !strings.HasPrefix(ip, "169.254.") {
				return ip
			}
		}
		break
	}
	return ""
}

func (a *App) isHotspot(ssid string) bool { return matchesAny(ssid, a.Cfg.HotspotPatterns) }

func (a *App) isMetered(ssid string) bool { return matchesAny(ssid, a.Cfg.Metered) }

func matchesAny(ssid string, patterns []string) bool {
	lower := strings.ToLower(ssid)
	for _, p := range patterns {
		if p != "" && strings.Contains(lower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}
