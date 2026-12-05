package policy

import "time"

// Health is the connectivity verdict of one probe sample.
type Health int

const (
	// Unknown means the probe could not produce a verdict (for example the
	// previous probe is still running). It never counts as a failure.
	Unknown Health = iota
	Healthy
	Degraded
	Failed
)

func (h Health) String() string {
	switch h {
	case Healthy:
		return "healthy"
	case Degraded:
		return "degraded"
	case Failed:
		return "failed"
	default:
		return "unknown"
	}
}

// Reason explains why a sample got its verdict.
type Reason string

const (
	ReasonOK           Reason = "ok"
	ReasonUnassociated Reason = "not_associated"
	ReasonNoAddress    Reason = "no_address"
	ReasonDNS          Reason = "dns_failure"
	ReasonTLS          Reason = "tls_failure"
	ReasonPortal       Reason = "captive_portal"
	ReasonTimeout      Reason = "timeout"
	ReasonTransport    Reason = "transport_failure"
	ReasonSlow         Reason = "slow"
	ReasonBusy         Reason = "probe_busy"
)

// Sample is one connectivity observation of the currently associated network.
type Sample struct {
	Health  Health
	Latency time.Duration
	Reasons []Reason
}

// Band is the Wi-Fi band of the strongest BSSID seen for an SSID.
type Band int

const (
	BandUnknown Band = iota
	Band24
	Band5
	Band6
)

func (b Band) String() string {
	switch b {
	case Band24:
		return "2.4GHz"
	case Band5:
		return "5GHz"
	case Band6:
		return "6GHz"
	default:
		return "unknown"
	}
}

// Network is one SSID observed by the Wi-Fi layer.
type Network struct {
	SSID      string
	Signal    int // 0..100
	Band      Band
	Saved     bool
	Connected bool
	Hotspot   bool
	Metered   bool
}

// State is a snapshot of the Wi-Fi layer.
type State struct {
	RadioOn bool
	Current string
	// Visible is false when the Wi-Fi layer could not list nearby networks and
	// only knows the saved profiles.
	Visible  bool
	Networks []Network
}
