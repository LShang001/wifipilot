//go:build windows

package configui

import (
	"runtime"
	"testing"
	"time"

	"wifipilot/internal/config"
	"wifipilot/internal/winui"
)

func pump(d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !winui.PumpOnce() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestShowBuildsEveryControl(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	saved := 0
	opts := Options{
		ConfigPath:   "C:\\test\\config.json",
		Load:         func() config.File { return config.Default() },
		Save:         func(config.File) error { saved++; return nil },
		Autostart:    func() bool { return false },
		SetAutostart: func(bool) error { return nil },
		OpenFile:     func() {},
	}
	if err := Show(opts); err != nil {
		t.Fatalf("Show: %v", err)
	}
	pump(300 * time.Millisecond)

	mu.Lock()
	w := current
	mu.Unlock()
	if w == nil {
		t.Fatal("the window was not recorded")
	}
	if !winui.IsWindow(w.hwnd) {
		t.Fatal("the window handle is not a window")
	}
	if got, want := len(w.edits), len(fields()); got != want {
		t.Fatalf("edit controls = %d; want %d", got, want)
	}
	if got, want := len(w.toggles), len(checks())+1; got != want {
		t.Fatalf("toggle controls = %d; want %d", got, want)
	}
	if w.auto == 0 {
		t.Fatal("the autostart toggle was not created")
	}
	if got, want := len(w.buttons), 3; got != want {
		t.Fatalf("buttons = %d; want %d", got, want)
	}
	if got, want := len(w.lists), len(lists()); got != want {
		t.Fatalf("list editors = %d; want %d", got, want)
	}
	numeric := 0
	for _, f := range fields() {
		if f.numeric {
			numeric++
		}
	}
	if got := len(w.steps); got != numeric {
		t.Fatalf("stepper pairs = %d; want %d", got, numeric)
	}
	if w.contentH <= 0 {
		t.Fatalf("content height = %d; want a positive value", w.contentH)
	}

	// The first field must show the default interval.
	cfg := config.Default()
	if got := winui.GetText(w.edits[fields()[0].id]); got != "10" {
		t.Fatalf("first field = %q; want %q (default check interval %d)", got, "10", cfg.CheckIntervalSec)
	}

	// The toggles must start from the configuration.
	if !winui.ToggleOn(w.toggles[201]) {
		t.Error("exclude hotspot must start on")
	}
	if winui.ToggleOn(w.toggles[200]) {
		t.Error("failback must start off")
	}

	// A stepper changes the value and the field keeps its bounds.
	w.step(100, 1)
	if got := winui.GetText(w.edits[100]); got != "11" {
		t.Errorf("after one step up the interval = %q; want %q", got, "11")
	}
	for i := 0; i < 6; i++ {
		w.step(101, -1)
	}
	if got := winui.GetText(w.edits[101]); got != "1" {
		t.Errorf("hard fail threshold = %q; want it clamped to %q", got, "1")
	}

	// A second Show must focus the existing window instead of creating another.
	if err := Show(opts); err != nil {
		t.Fatalf("second Show: %v", err)
	}
	pump(100 * time.Millisecond)

	winui.Destroy(w.hwnd)
	pump(100 * time.Millisecond)
	mu.Lock()
	still := current
	mu.Unlock()
	if still != nil {
		t.Fatal("the window was not cleared after it was destroyed")
	}
	if saved != 0 {
		t.Fatalf("Save was called %d times without the save button", saved)
	}
}

func TestLayoutFitsTheWindow(t *testing.T) {
	w := &window{opts: Options{ConfigPath: "C:\\test\\config.json"}}
	w.layout()
	if len(w.cards) != 5 {
		t.Fatalf("cards = %d; want 5", len(w.cards))
	}
	full := winW - 2*padX
	for i, c := range w.cards {
		want := colW
		if i == len(w.cards)-1 {
			want = full // the list card spans the whole window
		}
		if c.rect.w != want {
			t.Errorf("card %q width = %d; want %d", c.title, c.rect.w, want)
		}
		if c.rect.y < contentTop {
			t.Errorf("card %q starts at %d, above the content area", c.title, c.rect.y)
		}
	}
	if got, want := w.winH, contentTop+w.contentH+20+footerH; got != want {
		t.Errorf("window height = %d; want %d", got, want)
	}
}
