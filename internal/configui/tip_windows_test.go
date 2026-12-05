//go:build windows

package configui

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"wifipilot/internal/config"
	"wifipilot/internal/winui"
)

func TestEveryRowHasHelp(t *testing.T) {
	w := &window{opts: Options{ConfigPath: "C:\\test\\config.json"}}
	w.layout()
	rows := 0
	for _, c := range w.cards {
		for _, r := range c.rows {
			rows++
			help := helpFor(r.id)
			if strings.TrimSpace(help) == "" {
				t.Errorf("row %d (%s) has no help text", r.id, r.label)
				continue
			}
			if n := len([]rune(help)); n > 120 {
				t.Errorf("row %d help is %d runes; keep it readable in a tooltip", r.id, n)
			}
		}
	}
	if rows == 0 {
		t.Fatal("the layout produced no rows")
	}
}

func TestTipSizeFitsTheText(t *testing.T) {
	w := &window{opts: Options{ConfigPath: "C:\\test\\config.json"}}
	w.layout()
	for _, c := range w.cards {
		for _, r := range c.rows {
			width, height := w.tipSize(r)
			if width < tipMinW+2*tipPadX || width > tipMaxW+2*tipPadX {
				t.Errorf("row %d tooltip width = %d; want %d to %d", r.id, width, tipMinW+2*tipPadX, tipMaxW+2*tipPadX)
			}
			if height < 2*tipPadY+tipTitleH {
				t.Errorf("row %d tooltip height = %d; want at least %d", r.id, height, 2*tipPadY+tipTitleH)
			}
		}
	}
}

func TestHoverShowsAndDismissesTheTip(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	opts := Options{
		ConfigPath:   "C:\\test\\config.json",
		Load:         func() config.File { return config.Default() },
		Save:         func(config.File) error { return nil },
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

	r := w.cards[0].rows[0]
	lr := r.labelRect.dev()
	inside := winui.Point{X: (lr.Left + lr.Right) / 2, Y: (lr.Top + lr.Bottom) / 2}
	w.hover(inside)
	if w.hoverID != r.id {
		t.Fatalf("hover id = %d; want %d", w.hoverID, r.id)
	}
	if w.pendingTip != r.id {
		t.Fatalf("pending tooltip = %d; want %d", w.pendingTip, r.id)
	}

	w.showTip(r)
	if w.tip == nil || !winui.IsWindow(w.tip.hwnd) {
		t.Fatal("the tooltip window was not created")
	}
	tipHwnd := w.tip.hwnd
	pump(100 * time.Millisecond)

	// Moving off every label must cancel the pending tooltip and hide it.
	w.hover(winui.Point{X: 1, Y: 1})
	if w.hoverID != 0 || w.pendingTip != 0 {
		t.Fatalf("after leaving the labels hover = %d, pending = %d; want 0 and 0", w.hoverID, w.pendingTip)
	}

	winui.Destroy(w.hwnd)
	pump(150 * time.Millisecond)
	if winui.IsWindow(tipHwnd) {
		t.Error("the tooltip window outlived the settings window")
	}
	mu.Lock()
	still := current
	mu.Unlock()
	if still != nil {
		t.Fatal("the window was not cleared after it was destroyed")
	}
}
