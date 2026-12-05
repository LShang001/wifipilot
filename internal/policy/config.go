package policy

import (
	"errors"
	"fmt"
	"time"
)

// NetworkPolicy is the per-SSID configuration. Priority is an integer where a
// lower value means more preferred; 0 is the most preferred.
type NetworkPolicy struct {
	SSID     string `json:"ssid"`
	Priority int    `json:"priority"`
	Enabled  bool   `json:"enabled"`
}

// Config holds every tunable of the failover policy.
type Config struct {
	// CheckInterval is how often the controller is ticked by the caller.
	CheckInterval time.Duration
	// HardFailThreshold is the number of consecutive Failed samples on the
	// current network that forces a switch.
	HardFailThreshold int
	// IntermittentThreshold is the number of Failed samples inside the recent
	// window (IntermittentWindow) that forces a switch even without a streak.
	IntermittentThreshold int
	IntermittentWindow    int
	// SlowWindow is how long the network must stay Degraded before a switch.
	SlowWindow time.Duration
	// SlowLatency is the latency above which a working probe counts as Degraded.
	SlowLatency time.Duration
	// Cooldown is the minimum time between two switches for soft triggers
	// (intermittent, sustained slow, failback). Hard failures ignore it.
	Cooldown time.Duration
	// MinSwitchGap is the absolute minimum time between two switch requests.
	MinSwitchGap time.Duration
	// Failback enables returning to the preferred network once it is available.
	// The preferred network is verified after switching; if it has no internet
	// the controller reverts and backs off.
	Failback bool
	// FailbackStable is how long the current network must be healthy before a
	// failback attempt is made.
	FailbackStable time.Duration
	// BackoffBase and BackoffMax bound the per-SSID exponential backoff applied
	// to a network that failed verification.
	BackoffBase time.Duration
	BackoffMax  time.Duration
	// ExcludeHotspot keeps phone hotspots out of the automatic candidate list.
	ExcludeHotspot bool
	// ExcludeMetered keeps networks marked as metered out of the candidates.
	ExcludeMetered bool
	// RecoverDisconnected allows switching when nothing is associated at all.
	RecoverDisconnected bool
	// VerifyTimeout is how long the controller waits for association and for
	// the first verdict on a network it just switched to.
	VerifyTimeout time.Duration
	// Networks is the managed list. When empty every saved network is a
	// candidate and priority is not used.
	Networks []NetworkPolicy
}

// DefaultConfig returns conservative defaults.
func DefaultConfig() Config {
	return Config{
		CheckInterval:         10 * time.Second,
		HardFailThreshold:     3,
		IntermittentThreshold: 6,
		IntermittentWindow:    20,
		SlowWindow:            120 * time.Second,
		SlowLatency:           2500 * time.Millisecond,
		Cooldown:              60 * time.Second,
		MinSwitchGap:          15 * time.Second,
		Failback:              false,
		FailbackStable:        300 * time.Second,
		BackoffBase:           30 * time.Second,
		BackoffMax:            30 * time.Minute,
		ExcludeHotspot:        true,
		ExcludeMetered:        true,
		RecoverDisconnected:   true,
		VerifyTimeout:         30 * time.Second,
	}
}

// Validate reports configuration values that cannot work.
func (c Config) Validate() error {
	if c.CheckInterval <= 0 {
		return errors.New("check_interval must be positive")
	}
	if c.HardFailThreshold < 1 {
		return errors.New("hard_fail_threshold must be at least 1")
	}
	if c.IntermittentWindow < 1 {
		return errors.New("intermittent_window must be at least 1")
	}
	if c.IntermittentThreshold < 1 || c.IntermittentThreshold > c.IntermittentWindow {
		return errors.New("intermittent_threshold must be between 1 and intermittent_window")
	}
	if c.SlowLatency <= 0 {
		return errors.New("slow_latency must be positive")
	}
	if c.SlowWindow <= 0 {
		return errors.New("slow_window must be positive")
	}
	if c.MinSwitchGap < 0 || c.Cooldown < 0 {
		return errors.New("min_switch_gap and cooldown must not be negative")
	}
	if c.BackoffBase <= 0 || c.BackoffMax < c.BackoffBase {
		return errors.New("backoff_max must be at least backoff_base and both positive")
	}
	if c.VerifyTimeout <= 0 {
		return errors.New("verify_timeout must be positive")
	}
	seen := map[string]bool{}
	for _, n := range c.Networks {
		if n.SSID == "" {
			return errors.New("network ssid must not be empty")
		}
		key := normalize(n.SSID)
		if seen[key] {
			return fmt.Errorf("duplicate network ssid %q", n.SSID)
		}
		seen[key] = true
		if n.Priority < 0 {
			return fmt.Errorf("network %q: priority must not be negative", n.SSID)
		}
	}
	return nil
}
