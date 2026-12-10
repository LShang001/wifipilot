package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"wifipilot/internal/policy"
	"wifipilot/internal/probe"
)

// File is the on-disk configuration. Durations are seconds or milliseconds so
// the file stays readable and hand-editable.
type File struct {
	Interface             string                 `json:"interface"`
	CheckIntervalSec      int                    `json:"check_interval_sec"`
	HardFailThreshold     int                    `json:"hard_fail_threshold"`
	IntermittentThreshold int                    `json:"intermittent_threshold"`
	IntermittentWindow    int                    `json:"intermittent_window"`
	SlowWindowSec         int                    `json:"slow_window_sec"`
	SlowLatencyMs         int                    `json:"slow_latency_ms"`
	CooldownSec           int                    `json:"cooldown_sec"`
	MinSwitchGapSec       int                    `json:"min_switch_gap_sec"`
	Failback              bool                   `json:"failback"`
	FailbackStableSec     int                    `json:"failback_stable_sec"`
	BackoffBaseSec        int                    `json:"backoff_base_sec"`
	BackoffMaxSec         int                    `json:"backoff_max_sec"`
	ExcludeHotspot        bool                   `json:"exclude_hotspot"`
	ExcludeMetered        bool                   `json:"exclude_metered"`
	RecoverDisconnected   bool                   `json:"recover_disconnected"`
	AdaptiveInterval      bool                   `json:"adaptive_interval"`
	VerifyTimeoutSec      int                    `json:"verify_timeout_sec"`
	Networks              []policy.NetworkPolicy `json:"networks"`
	HotspotPatterns       []string               `json:"hotspot_patterns"`
	Metered               []string               `json:"metered"`
	Probes                []probe.Endpoint       `json:"probes"`
	ProbeTimeoutSec       int                    `json:"probe_timeout_sec"`
	LogPath               string                 `json:"log_path"`
}

// Default returns a usable configuration with no managed list, which means
// "every saved network is a candidate".
func Default() File {
	return File{
		CheckIntervalSec:      10,
		HardFailThreshold:     3,
		IntermittentThreshold: 6,
		IntermittentWindow:    20,
		SlowWindowSec:         120,
		SlowLatencyMs:         2500,
		CooldownSec:           60,
		MinSwitchGapSec:       15,
		Failback:              false,
		FailbackStableSec:     300,
		BackoffBaseSec:        30,
		BackoffMaxSec:         1800,
		ExcludeHotspot:        true,
		ExcludeMetered:        true,
		RecoverDisconnected:   true,
		AdaptiveInterval:      true,
		VerifyTimeoutSec:      30,
		HotspotPatterns: []string{
			"iPhone", "iPad", "Android", "Hotspot", "热点", "Personal Hotspot",
			"HUAWEI", "Xiaomi", "Redmi", "realme", "OPPO", "vivo", "Galaxy",
			"Honor", "HONOR", "OnePlus", "Pixel", "P40", "Mate", "NOVA",
		},
		Probes:          probe.DefaultEndpoints(),
		ProbeTimeoutSec: 5,
	}
}

// DefaultPath is %AppData%\wifipilot\config.json.
//
// The configuration is small, hand editable and belongs to the user, so it
// stays in the roaming configuration directory and follows the profile to
// other machines.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "wifipilot.json"
	}
	return filepath.Join(dir, "wifipilot", "config.json")
}

// DefaultLogPath is %AppData%\wifipilot\logs\wifipilot.jsonl.
//
// 与桌面版同一位置：两套实现共用配置与日志，用户在一个地方就能看到完整历史。
// 不能放 %LocalAppData%\wifipilot：桌面版安装目录就是 %LocalAppData%\WiFiPilot，
// Windows 路径不分大小写，日志会落进程序目录、卸载时被连带删掉（pit-013）。
func DefaultLogPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "wifipilot.jsonl"
	}
	return filepath.Join(dir, "wifipilot", "logs", "wifipilot.jsonl")
}

// LoadOrRecover 读配置。文件损坏时把原文件改名留底，用默认配置继续跑，
// 返回一条可以直接写给用户看的告警。程序起不来比丢一份能找回的配置更糟。
func LoadOrRecover(path string) (File, string) {
	f, err := Load(path)
	if err == nil {
		return f, ""
	}
	if path == "" {
		path = DefaultPath()
	}
	warn := fmt.Sprintf("configuration %s is unreadable (%v); starting from defaults", path, err)
	backup := fmt.Sprintf("%s.bad-%s", path, time.Now().Format("20060102150405"))
	if renameErr := os.Rename(path, backup); renameErr == nil {
		warn += fmt.Sprintf(", previous file kept at %s", backup)
	}
	return Default(), warn
}

// Load reads a configuration file. A missing file yields the defaults.
func Load(path string) (File, error) {
	f := Default()
	if path == "" {
		path = DefaultPath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("parse %s: %w", path, err)
	}
	return f, nil
}

// Save writes the configuration, creating the directory if needed.
//
// The content goes to a temporary sibling first and is renamed into place
// afterwards, so a save that is killed halfway never leaves a truncated file
// behind that would fail to parse on the next start.
func (f File) Save(path string) error {
	if path == "" {
		path = DefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Both editions use this file. Keep the fields this executable does not own.
	fields := map[string]json.RawMessage{}
	if existing, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(existing, &fields); err != nil || fields == nil {
			return fmt.Errorf("cannot preserve settings in %s: expected a JSON object", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	shared, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(shared, &fields); err != nil {
		return err
	}
	for _, key := range []string{"networks", "hotspot_patterns", "metered", "probes"} {
		if string(fields[key]) == "null" {
			fields[key] = json.RawMessage("[]")
		}
	}
	b, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wifipilot-config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(append(b, '\n'))
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

// Policy converts the file into the policy configuration.
func (f File) Policy() policy.Config {
	return policy.Config{
		CheckInterval:         time.Duration(f.CheckIntervalSec) * time.Second,
		HardFailThreshold:     f.HardFailThreshold,
		IntermittentThreshold: f.IntermittentThreshold,
		IntermittentWindow:    f.IntermittentWindow,
		SlowWindow:            time.Duration(f.SlowWindowSec) * time.Second,
		SlowLatency:           time.Duration(f.SlowLatencyMs) * time.Millisecond,
		Cooldown:              time.Duration(f.CooldownSec) * time.Second,
		MinSwitchGap:          time.Duration(f.MinSwitchGapSec) * time.Second,
		Failback:              f.Failback,
		FailbackStable:        time.Duration(f.FailbackStableSec) * time.Second,
		BackoffBase:           time.Duration(f.BackoffBaseSec) * time.Second,
		BackoffMax:            time.Duration(f.BackoffMaxSec) * time.Second,
		ExcludeHotspot:        f.ExcludeHotspot,
		ExcludeMetered:        f.ExcludeMetered,
		RecoverDisconnected:   f.RecoverDisconnected,
		VerifyTimeout:         time.Duration(f.VerifyTimeoutSec) * time.Second,
		Networks:              f.Networks,
	}
}

// legacyLogPaths lists where older versions kept the log, newest first.
//
// 0.3.x 命令行版写在 %LocalAppData%\wifipilot\logs（与桌面版安装目录撞车）；
// 更早的版本写在 %AppData%\wifipilot\wifipilot.jsonl。
func legacyLogPaths() []string {
	var out []string
	if dir, err := os.UserCacheDir(); err == nil {
		out = append(out, filepath.Join(dir, "wifipilot", "logs", "wifipilot.jsonl"))
	}
	if dir, err := os.UserConfigDir(); err == nil {
		out = append(out, filepath.Join(dir, "wifipilot", "wifipilot.jsonl"))
	}
	return out
}

// MigrateLegacyLog moves the log written by older versions to the current
// location. It never deletes anything and does nothing when the new file
// already exists.
//
// moved reports whether at least one file was moved. A file that cannot be
// moved does not stop the remaining ones, the failures are returned together.
func MigrateLegacyLog(newPath string) (moved bool, err error) {
	if _, err := os.Stat(newPath); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	var errs []error
	for _, old := range legacyLogPaths() {
		if old == "" || samePath(old, newPath) {
			continue
		}
		if _, err := os.Stat(old); err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, fmt.Errorf("stat %s: %w", old, err))
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
			return false, err
		}
		for _, suffix := range []string{"", ".1", ".2", ".3"} {
			src, dst := old+suffix, newPath+suffix
			if _, err := os.Stat(src); err != nil {
				if !os.IsNotExist(err) {
					errs = append(errs, fmt.Errorf("stat %s: %w", src, err))
				}
				continue
			}
			if err := os.Rename(src, dst); err != nil {
				errs = append(errs, fmt.Errorf("move %s: %w", src, err))
				continue
			}
			moved = true
		}
	}
	return moved, errors.Join(errs...)
}

// samePath compares two cleaned paths. Windows paths are compared case
// insensitively because the filesystem ignores the case.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// Validate checks both the file values and the derived policy.
func (f File) Validate() error {
	if f.ProbeTimeoutSec <= 0 {
		return fmt.Errorf("probe_timeout_sec must be positive")
	}
	for _, p := range f.Probes {
		if p.URL == "" {
			return fmt.Errorf("probe url must not be empty")
		}
	}
	return f.Policy().Validate()
}
