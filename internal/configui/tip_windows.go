//go:build windows

package configui

import (
	"sync"
	"syscall"

	"wifipilot/internal/winui"
)

const (
	tipClassName = "wifipilot.tip.window"

	// Every length below is in pixels at 96 DPI and is scaled at run time.
	tipMaxW   = 320
	tipMinW   = 150
	tipPadX   = 14
	tipPadY   = 12
	tipGap    = 6
	tipTitleH = 20
	tipRadius = 10
	tipOffset = 8

	// tipTimer arms the tooltip: the pointer has to rest on a name this long,
	// so sweeping across the window does not flash one explanation after another.
	tipTimer   = 1
	tipDelayMs = 350

	wmMouseActivate = 0x0021
	maNoActivate    = 3
	htTransparent   = ^uintptr(0)
)

// tipWindow is the popup that explains one parameter. It never takes focus and
// never eats the pointer, so the settings window underneath keeps reporting
// the hover.
type tipWindow struct {
	hwnd   uintptr
	canvas *winui.Canvas
	cw, ch int
	title  string
	body   string
	theme  winui.Theme
}

var (
	tipOnce sync.Once
	tipProc uintptr

	// tipCurrent is guarded by mu, like current.
	tipCurrent *tipWindow
)

// tipSize returns the size the tooltip needs for a row, in 96 DPI pixels.
func (w *window) tipSize(r row) (int, int) {
	body := helpFor(r.id)
	contentW := measureWidth(r.label, winui.UIFont(600, 13))
	if bw := measureWidth(body, winui.UIFont(400, 12)); bw > contentW {
		contentW = bw
	}
	if contentW > tipMaxW {
		contentW = tipMaxW
	}
	if contentW < tipMinW {
		contentW = tipMinW
	}
	bodyH := measure(body, contentW, winui.UIFont(400, 12))
	return contentW + 2*tipPadX, tipPadY + tipTitleH + tipGap + bodyH + tipPadY
}

// showTip puts the explanation of a row next to its label.
func (w *window) showTip(r row) {
	body := helpFor(r.id)
	if body == "" {
		return
	}
	width, height := w.tipSize(r)
	dw, dh := winui.Scale(width), winui.Scale(height)

	// The label is drawn on the window itself, so its place on screen comes
	// from the client rectangle. ClientToScreen keeps both ends in the space
	// this process sees, which is also the space the tooltip is created in;
	// mixing in GetWindowRect would mix two spaces on a scaled display.
	anchor := r.labelRect.dev()
	anchor.Top -= int32(w.scroll)
	anchor.Bottom -= int32(w.scroll)
	below := winui.ClientToScreen(w.hwnd, winui.Point{X: anchor.Left, Y: anchor.Bottom})
	above := winui.ClientToScreen(w.hwnd, winui.Point{X: anchor.Left, Y: anchor.Top})
	margin := winui.Scale(tipOffset)
	x := int(below.X)
	y := int(below.Y) + margin
	screenW := winui.SystemMetric(smCXScreen)
	screenH := winui.SystemMetric(smCYScreen)
	if y+dh > screenH-margin {
		y = int(above.Y) - dh - margin
	}
	if y < margin {
		y = margin
	}
	if x+dw > screenW-margin {
		x = screenW - margin - dw
	}
	if x < margin {
		x = margin
	}

	if w.tip == nil || !winui.IsWindow(w.tip.hwnd) {
		tipOnce.Do(func() { tipProc = syscall.NewCallback(tipWndProc) })
		// Registering twice fails with ERROR_CLASS_ALREADY_EXISTS, which is
		// fine: the class is still there from the previous tooltip.
		winui.RegisterClassEx(tipClassName, tipProc, 0x0003, 0)
		t := &tipWindow{title: r.label, body: body, theme: w.theme}
		mu.Lock()
		tipCurrent = t
		mu.Unlock()
		hwnd, err := winui.CreateWindow(tipClassName, "", winui.WSPopup,
			winui.WSExTopMost|winui.WSExToolWindow|winui.WSExNoActivate|winui.WSExTransparent,
			x, y, dw, dh, 0, 0)
		if err != nil || hwnd == 0 {
			mu.Lock()
			if tipCurrent == t {
				tipCurrent = nil
			}
			mu.Unlock()
			return
		}
		t.hwnd = hwnd
		w.tip = t
	} else {
		w.tip.title = r.label
		w.tip.body = body
		w.tip.theme = w.theme
		winui.MoveTo(w.tip.hwnd, x, y, dw, dh, true)
	}
	winui.RoundCorners(w.tip.hwnd, int32(winui.Scale(tipRadius)))
	winui.Show(w.tip.hwnd, winui.SWShowNoActivate)
	winui.Invalidate(w.tip.hwnd, false)
}

// hideTip hides the tooltip but keeps the window for the next one.
func (w *window) hideTip() {
	if w.tip != nil && winui.IsWindow(w.tip.hwnd) {
		winui.Show(w.tip.hwnd, winui.SWHide)
	}
}

// destroyTip releases the tooltip window; the settings window owns it.
func (w *window) destroyTip() {
	if w.tip == nil {
		return
	}
	t := w.tip
	w.tip = nil
	if winui.IsWindow(t.hwnd) {
		winui.Destroy(t.hwnd)
	}
}

func (t *tipWindow) paint() {
	hdc, ok := winui.BeginPaint(t.hwnd)
	if !ok {
		return
	}
	r := winui.ClientRect(t.hwnd)
	cw, ch := int(r.Width()), int(r.Height())
	if t.canvas == nil || t.cw != cw || t.ch != ch {
		if t.canvas != nil {
			t.canvas.Free()
		}
		cv, ok := winui.NewCanvas(cw, ch)
		if !ok {
			winui.EndPaint(t.hwnd)
			return
		}
		t.canvas = cv
		t.cw, t.ch = cw, ch
	}
	cv := t.canvas
	th := t.theme
	full := winui.Rect{Left: 0, Top: 0, Right: r.Right, Bottom: r.Bottom}
	cv.Fill(th.Card)
	cv.RoundRectBorder(full, float64(winui.Scale(tipRadius)), 1, th.CardBorder, th.Card)

	pad := int32(winui.Scale(tipPadX))
	titleTop := int32(winui.Scale(tipPadY))
	titleRect := winui.Rect{Left: pad, Top: titleTop, Right: r.Right - pad, Bottom: titleTop + int32(winui.Scale(tipTitleH))}
	cv.Text(t.title, titleRect, winui.UIFont(600, 13), th.Text,
		winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTEndEllipsis|winui.DTNoPrefix)
	bodyRect := winui.Rect{
		Left:   pad,
		Top:    titleRect.Bottom + int32(winui.Scale(tipGap)),
		Right:  r.Right - pad,
		Bottom: r.Bottom - int32(winui.Scale(tipPadY)),
	}
	cv.Text(t.body, bodyRect, winui.UIFont(400, 12), th.Dim,
		winui.DTLeft|winui.DTWordBreak|winui.DTNoPrefix)
	cv.Blit(hdc, 0, 0)
	winui.EndPaint(t.hwnd)
}

func tipWndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	mu.Lock()
	t := tipCurrent
	mu.Unlock()
	if t == nil || t.hwnd != hwnd {
		return winui.DefProc(hwnd, msg, wparam, lparam)
	}
	switch msg {
	case winui.WMPaint:
		t.paint()
		return 0
	case winui.WMEraseBkgnd:
		return 1
	case wmMouseActivate:
		return maNoActivate
	case winui.WMNCHitTest:
		return htTransparent
	case winui.WMDestroy:
		if t.canvas != nil {
			t.canvas.Free()
			t.canvas = nil
		}
		mu.Lock()
		if tipCurrent == t {
			tipCurrent = nil
		}
		mu.Unlock()
		return 0
	}
	return winui.DefProc(hwnd, msg, wparam, lparam)
}
