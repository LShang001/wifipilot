package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wifipilot/internal/policy"
)

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.json")
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Fatalf("want the defaults, got %+v", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("load must not create anything, found %v", entries)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wifipilot", "config.json")
	want := Default()
	want.Interface = "Wi-Fi"
	want.CheckIntervalSec = 7
	want.HardFailThreshold = 2
	want.BackoffBaseSec = 15
	want.BackoffMaxSec = 90
	want.Failback = true
	want.Networks = []policy.NetworkPolicy{
		{SSID: "Home", Priority: 0, Enabled: true},
		{SSID: "Office", Priority: 1, Enabled: false},
	}
	if err := want.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Interface != want.Interface {
		t.Errorf("interface = %q, want %q", got.Interface, want.Interface)
	}
	if got.CheckIntervalSec != want.CheckIntervalSec {
		t.Errorf("check_interval_sec = %d, want %d", got.CheckIntervalSec, want.CheckIntervalSec)
	}
	if got.HardFailThreshold != want.HardFailThreshold {
		t.Errorf("hard_fail_threshold = %d, want %d", got.HardFailThreshold, want.HardFailThreshold)
	}
	if got.BackoffBaseSec != want.BackoffBaseSec {
		t.Errorf("backoff_base_sec = %d, want %d", got.BackoffBaseSec, want.BackoffBaseSec)
	}
	if got.BackoffMaxSec != want.BackoffMaxSec {
		t.Errorf("backoff_max_sec = %d, want %d", got.BackoffMaxSec, want.BackoffMaxSec)
	}
	if got.Failback != want.Failback {
		t.Errorf("failback = %v, want %v", got.Failback, want.Failback)
	}
	if !reflect.DeepEqual(got.Networks, want.Networks) {
		t.Errorf("networks = %+v, want %+v", got.Networks, want.Networks)
	}
}

func TestSaveOverwriteLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := Default().Save(path); err != nil {
		t.Fatalf("first save: %v", err)
	}
	f := Default()
	f.CheckIntervalSec = 42
	if err := f.Save(path); err != nil {
		t.Fatalf("second save: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("want only config.json in the directory, got %v", entries)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.CheckIntervalSec != 42 {
		t.Fatalf("check_interval_sec = %d, want 42", got.CheckIntervalSec)
	}
}

func TestSaveIntoDirectoryFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.json")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := Default().Save(target); err == nil {
		t.Fatal("saving into a directory must fail")
	}
	b, err := os.ReadFile(keep)
	if err != nil {
		t.Fatalf("read keep: %v", err)
	}
	if string(b) != "keep" {
		t.Fatalf("keep = %q, want %q", b, "keep")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("a temporary file was left behind: %v", e.Name())
		}
	}
}

func TestSaveFailureKeepsExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	// An unreadable configuration format must survive so it can be repaired.
	before := []byte(`{"traffic_quotas":`)
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	f := Default()
	f.CheckIntervalSec = 99
	if err := f.Save(path); err == nil {
		t.Fatal("save must fail when the existing configuration cannot be preserved")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("the existing file was modified:\n%s\nwant:\n%s", after, before)
	}
}

func TestSaveKeepsDesktopFieldsAndWritesEmptyArrays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	fixture := `{"traffic_quotas":[{"ssid":"A","monthly_gb":7}],"daily_reset_time":"04:00","auto_update":false}`
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.CheckIntervalSec = 15
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["daily_reset_time"] != "04:00" || got["auto_update"] != false || got["check_interval_sec"] != float64(15) {
		t.Fatalf("saved fields: %+v", got)
	}
	if quotas, ok := got["traffic_quotas"].([]any); !ok || len(quotas) != 1 {
		t.Fatalf("missing traffic quotas: %+v", got)
	}
	for _, key := range []string{"networks", "metered"} {
		if field, ok := got[key].([]any); !ok || len(field) != 0 {
			t.Fatalf("%s must be an empty array: %+v", key, got[key])
		}
	}
}

func TestValidateRejectsInvalidValues(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("the default configuration must be valid: %v", err)
	}
	cases := map[string]func(*File){
		"zero check interval":     func(f *File) { f.CheckIntervalSec = 0 },
		"negative check interval": func(f *File) { f.CheckIntervalSec = -1 },
		"zero hard fail threshold": func(f *File) {
			f.HardFailThreshold = 0
		},
		"backoff max below base": func(f *File) {
			f.BackoffBaseSec = 60
			f.BackoffMaxSec = 30
		},
		"duplicate ssid": func(f *File) {
			f.Networks = []policy.NetworkPolicy{{SSID: "Home"}, {SSID: "home"}}
		},
		"negative priority": func(f *File) {
			f.Networks = []policy.NetworkPolicy{{SSID: "Home", Priority: -1}}
		},
	}
	for name, mutate := range cases {
		f := Default()
		mutate(&f)
		if err := f.Validate(); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// legacyRoot points the roaming configuration directory at a temporary folder
// so the migration can be tested without touching the real user profile.
func legacyRoot(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "roaming")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	return dir
}

func writeLegacyLog(t *testing.T, root, content string) string {
	t.Helper()
	dir := filepath.Join(root, "wifipilot")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, "wifipilot.jsonl")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestMigrateLegacyLogMovesFiles(t *testing.T) {
	root := legacyRoot(t)
	legacy := writeLegacyLog(t, root, "current log")
	if err := os.WriteFile(legacy+".1", []byte("rotated log"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	newPath := filepath.Join(t.TempDir(), "local", "wifipilot", "logs", "wifipilot.jsonl")
	moved, err := MigrateLegacyLog(newPath)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !moved {
		t.Fatal("moved must be true")
	}
	b, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("read new log: %v", err)
	}
	if string(b) != "current log" {
		t.Fatalf("new log = %q, want %q", b, "current log")
	}
	b, err = os.ReadFile(newPath + ".1")
	if err != nil {
		t.Fatalf("read rotated log: %v", err)
	}
	if string(b) != "rotated log" {
		t.Fatalf("rotated log = %q, want %q", b, "rotated log")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("the legacy log must be gone, stat error = %v", err)
	}
}

func TestMigrateLegacyLogKeepsExistingNewFile(t *testing.T) {
	root := legacyRoot(t)
	legacy := writeLegacyLog(t, root, "legacy log")
	newPath := filepath.Join(t.TempDir(), "wifipilot.jsonl")
	if err := os.WriteFile(newPath, []byte("new log"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	moved, err := MigrateLegacyLog(newPath)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if moved {
		t.Fatal("moved must be false")
	}
	b, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("read new log: %v", err)
	}
	if string(b) != "new log" {
		t.Fatalf("new log = %q, want %q", b, "new log")
	}
	b, err = os.ReadFile(legacy)
	if err != nil {
		t.Fatalf("the legacy log must not be touched: %v", err)
	}
	if string(b) != "legacy log" {
		t.Fatalf("legacy log = %q, want %q", b, "legacy log")
	}
}

func TestMigrateLegacyLogWithoutLegacyFile(t *testing.T) {
	legacyRoot(t)
	newPath := filepath.Join(t.TempDir(), "wifipilot.jsonl")
	moved, err := MigrateLegacyLog(newPath)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if moved {
		t.Fatal("moved must be false")
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("nothing must be created, stat error = %v", err)
	}
}

func TestMigrateLegacyLogSamePath(t *testing.T) {
	root := legacyRoot(t)
	legacy := writeLegacyLog(t, root, "legacy log")
	moved, err := MigrateLegacyLog(legacy)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if moved {
		t.Fatal("moved must be false")
	}
	b, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatalf("read legacy log: %v", err)
	}
	if string(b) != "legacy log" {
		t.Fatalf("legacy log = %q, want %q", b, "legacy log")
	}
}

func TestDefaultPaths(t *testing.T) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("no cache directory: %v", err)
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("no config directory: %v", err)
	}
	// 日志与桌面版同址：%AppData%\wifipilot\logs。不能落在 %LocalAppData%\wifipilot，
	// 那是桌面版的安装目录（pit-013）。旧位置只作为搬迁来源保留。
	wantLog := filepath.Join(configDir, "wifipilot", "logs", "wifipilot.jsonl")
	if got := DefaultLogPath(); got != wantLog {
		t.Errorf("DefaultLogPath() = %q, want %q", got, wantLog)
	}
	if strings.HasPrefix(DefaultLogPath(), cacheDir) {
		t.Errorf("the log must not live under the cache directory %q (it collides with the installer)", cacheDir)
	}
	wantLegacy := filepath.Join(cacheDir, "wifipilot", "logs", "wifipilot.jsonl")
	legacy := legacyLogPaths()
	if len(legacy) == 0 || legacy[0] != wantLegacy {
		t.Errorf("legacyLogPaths() = %v, want %q first", legacy, wantLegacy)
	}
	wantCfg := filepath.Join(configDir, "wifipilot", "config.json")
	if got := DefaultPath(); got != wantCfg {
		t.Errorf("DefaultPath() = %q, want %q", got, wantCfg)
	}
}

func TestLoadOrRecoverKeepsTheBrokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, warn := LoadOrRecover(path)
	if warn == "" {
		t.Fatal("a broken file must produce a warning")
	}
	if cfg.CheckIntervalSec != Default().CheckIntervalSec {
		t.Errorf("recovered config = %d interval; want the default", cfg.CheckIntervalSec)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the broken file must be renamed out of the way")
	}
	matches, _ := filepath.Glob(path + ".bad-*")
	if len(matches) != 1 {
		t.Errorf("backups = %v; want exactly one", matches)
	}

	// 正常文件不应走到恢复路径。
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"check_interval_sec":5}`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, warn := LoadOrRecover(good); warn != "" {
		t.Errorf("a valid file must not warn: %q", warn)
	}
}
