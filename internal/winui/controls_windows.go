//go:build windows

package winui

import (
	"sync"
	"syscall"
	"unsafe"
)

// The custom controls: a switch, a push button and a stepper. Each one is a
// real child window, so automation can find it, read its text and ask for its
// state, while the pixels are drawn here instead of by the system.

const (
	toggleClass  = "wifipilot.toggle"
	buttonClass  = "wifipilot.button"
	stepperClass = "wifipilot.stepper"

	// StateMessage asks a control for its state. A toggle answers 1 when it
	// is on and 0 when it is off.
	StateMessage = WMApp + 1

	animTimer = 1
	animStep  = 0.16
)

type ctrlKind int

const (
	kindToggle ctrlKind = iota + 1
	kindButton
	kindStepper
)

type ctrl struct {
	kind    ctrlKind
	parent  uintptr
	self    uintptr
	id      int
	on      bool
	hover   bool
	pressed bool
	focus   bool
	primary bool
	ghost   bool
	dir     int
	anim    float64
	bg      uint32
	canvas  *Canvas
	cw      int
	ch      int
}

var (
	ctrlMu   sync.Mutex
	ctrlMap  = map[uintptr]*ctrl{}
	ctrlOnce sync.Once
	ctrlProc uintptr
)

func registerCtrlClass(name string) {
	className, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return
	}
	hinst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, IDCArrow)
	wc := WndClassEx{
		Style:         0x0003,
		LpfnWndProc:   ctrlProc,
		HInstance:     hinst,
		HCursor:       cursor,
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
}

func newCtrl(kind ctrlKind, class string, parent uintptr, id int, text string, x, y, w, h int) (uintptr, error) {
	ctrlOnce.Do(func() {
		ctrlProc = syscall.NewCallback(ctrlWndProc)
		registerCtrlClass(toggleClass)
		registerCtrlClass(buttonClass)
		registerCtrlClass(stepperClass)
	})
	hwnd, err := CreateWindow(class, text, WSChild|WSVisible|WSTabStop, 0, x, y, w, h, parent, uintptr(id))
	if err != nil {
		return 0, err
	}
	th := CurrentTheme()
	ctrlMu.Lock()
	ctrlMap[hwnd] = &ctrl{kind: kind, parent: parent, id: id, bg: th.Card}
	ctrlMu.Unlock()
	return hwnd, nil
}

// NewToggle creates a switch. The label is only the window text, which keeps
// automation able to name the control; the parent paints the visible label.
func NewToggle(parent uintptr, id int, label string, on bool, x, y, w, h int) (uintptr, error) {
	hwnd, err := newCtrl(kindToggle, toggleClass, parent, id, label, x, y, w, h)
	if err != nil {
		return 0, err
	}
	ctrlMu.Lock()
	c := ctrlMap[hwnd]
	c.on = on
	if on {
		c.anim = 1
	}
	ctrlMu.Unlock()
	return hwnd, nil
}

// NewButton creates a push button. primary paints it with the accent colour,
// ghost leaves the background alone until the pointer is over it.
func NewButton(parent uintptr, id int, caption string, primary, ghost bool, x, y, w, h int) (uintptr, error) {
	hwnd, err := newCtrl(kindButton, buttonClass, parent, id, caption, x, y, w, h)
	if err != nil {
		return 0, err
	}
	ctrlMu.Lock()
	c := ctrlMap[hwnd]
	c.primary = primary
	c.ghost = ghost
	c.bg = CurrentTheme().Window
	ctrlMu.Unlock()
	return hwnd, nil
}

// NewStepper creates a small minus or plus button. dir is -1 or 1.
func NewStepper(parent uintptr, id, dir int, x, y, w, h int) (uintptr, error) {
	text := "-"
	if dir > 0 {
		text = "+"
	}
	hwnd, err := newCtrl(kindStepper, stepperClass, parent, id, text, x, y, w, h)
	if err != nil {
		return 0, err
	}
	ctrlMu.Lock()
	ctrlMap[hwnd].dir = dir
	ctrlMu.Unlock()
	return hwnd, nil
}

func lookupCtrl(hwnd uintptr) *ctrl {
	ctrlMu.Lock()
	defer ctrlMu.Unlock()
	return ctrlMap[hwnd]
}

// ToggleOn reports whether a switch is on.
func ToggleOn(hwnd uintptr) bool {
	c := lookupCtrl(hwnd)
	return c != nil && c.on
}

// SetToggle turns a switch on or off, with the same animation a click uses.
func SetToggle(hwnd uintptr, on bool) {
	c := lookupCtrl(hwnd)
	if c == nil || c.on == on {
		return
	}
	c.on = on
	StartTimer(hwnd, animTimer, 16)
	Invalidate(hwnd, false)
}

// ControlState asks any custom control for its state: 1 for a switch that is
// on, 0 otherwise.
func ControlState(hwnd uintptr) int {
	return int(SendMessage(hwnd, StateMessage, 0, 0))
}

// ControlStateTimeout is the cross-process safe variant: it never blocks longer
// than ms, so a hung window cannot wedge a debugger or an inspector.
func ControlStateTimeout(hwnd uintptr, ms uint32) (int, bool) {
	r, ok := SendMessageTimeout(hwnd, StateMessage, 0, 0, ms)
	return int(r), ok
}

func (c *ctrl) canvasFor(r Rect) *Canvas {
	w, h := int(r.Width()), int(r.Height())
	if c.canvas != nil && c.cw == w && c.ch == h {
		return c.canvas
	}
	if c.canvas != nil {
		c.canvas.Free()
		// 必须一并清掉尺寸与指针：只 Free 不清缓存的话，下一次同尺寸调用会命中
		// 缓存并返回一块已经释放的画布（use-after-free）。
		c.canvas = nil
		c.cw = 0
		c.ch = 0
	}
	cv, ok := NewCanvas(w, h)
	if !ok {
		return nil
	}
	c.canvas = cv
	c.cw = w
	c.ch = h
	return cv
}

func (c *ctrl) inside(hwnd uintptr) bool {
	pt := CursorClient(hwnd)
	r := ClientRect(hwnd)
	return r.Contains(pt.X, pt.Y)
}

func (c *ctrl) activate(hwnd uintptr) {
	switch c.kind {
	case kindToggle:
		c.on = !c.on
		StartTimer(hwnd, animTimer, 16)
		Invalidate(hwnd, false)
	case kindButton, kindStepper:
		SendMessage(c.parent, WMCommand, uintptr(c.id), hwnd)
	}
}

func (c *ctrl) stepAnim(hwnd uintptr) {
	target := 0.0
	if c.on {
		target = 1
	}
	if c.anim < target {
		c.anim += animStep
		if c.anim > target {
			c.anim = target
		}
	} else if c.anim > target {
		c.anim -= animStep
		if c.anim < target {
			c.anim = target
		}
	}
	Invalidate(hwnd, false)
	if c.anim == target {
		StopTimer(hwnd, animTimer)
	}
}

func (c *ctrl) paint(hwnd uintptr) {
	hdc, ok := BeginPaint(hwnd)
	if !ok {
		return
	}
	r := ClientRect(hwnd)
	cv := c.canvasFor(r)
	if cv != nil {
		th := CurrentTheme()
		switch c.kind {
		case kindToggle:
			c.paintToggle(cv, r, th)
		case kindButton:
			c.paintButton(cv, r, th)
		case kindStepper:
			c.paintStepper(cv, r, th)
		}
		cv.Blit(hdc, 0, 0)
	}
	EndPaint(hwnd)
}

func (c *ctrl) paintToggle(cv *Canvas, r Rect, th Theme) {
	cv.Fill(c.bg)
	track := Blend(th.TrackOff, th.TrackOn, c.anim)
	h := float64(r.Height())
	w := float64(r.Width())
	radius := h / 2
	if c.focus {
		cv.RoundRectBorder(r, radius, float64(Scale(2)), th.Accent, track)
	} else {
		cv.RoundRect(r, radius, track, 1)
	}
	pad := float64(Scale(2))
	knob := h - 2*pad
	x := float64(r.Left) + pad + c.anim*(w-knob-2*pad)
	y := float64(r.Top) + pad
	shadow := Rect{
		Left:   int32(x) + 1,
		Top:    int32(y) + 1,
		Right:  int32(x+knob) + 1,
		Bottom: int32(y+knob) + 1,
	}
	cv.RoundRect(shadow, knob/2, RGB(0, 0, 0), 0.16)
	cv.RoundRect(Rect{Left: int32(x), Top: int32(y), Right: int32(x + knob), Bottom: int32(y + knob)}, knob/2, th.Knob, 1)
}

func (c *ctrl) paintButton(cv *Canvas, r Rect, th Theme) {
	cv.Fill(c.bg)
	radius := float64(Scale(8))
	text := th.Text
	weight := int32(400)
	switch {
	case c.primary:
		fill := th.Accent
		if c.pressed {
			fill = Blend(th.Accent, RGB(0, 0, 0), 0.14)
		} else if c.hover {
			fill = Blend(th.Accent, RGB(255, 255, 255), 0.12)
		}
		if c.focus {
			cv.RoundRectBorder(r, radius, float64(Scale(2)), Blend(th.Accent, RGB(255, 255, 255), 0.45), fill)
		} else {
			cv.RoundRect(r, radius, fill, 1)
		}
		text = th.AccentText
		weight = 600
	case c.ghost:
		if c.pressed {
			cv.RoundRect(r, radius, th.Pressed, 1)
		} else if c.hover {
			cv.RoundRect(r, radius, th.Hover, 1)
		}
		if c.focus {
			cv.RoundRectBorder(r, radius, float64(Scale(2)), th.Accent, c.bg)
		}
		text = th.Accent
	default:
		fill := th.Card
		if c.pressed {
			fill = th.Pressed
		} else if c.hover {
			fill = th.Hover
		}
		border := th.InputBorder
		width := float64(Scale(1))
		if c.focus {
			border = th.Accent
			width = float64(Scale(2))
		}
		cv.RoundRectBorder(r, radius, width, border, fill)
	}
	cv.Text(c.caption(), r, UIFont(weight, 13), text, DTCenter|DTVCenter|DTSingleLine|DTNoPrefix)
}

func (c *ctrl) paintStepper(cv *Canvas, r Rect, th Theme) {
	cv.Fill(c.bg)
	radius := float64(Scale(7))
	fill := th.InputBg
	if c.pressed {
		fill = th.Pressed
	} else if c.hover {
		fill = th.Hover
	}
	border := th.InputBorder
	width := float64(Scale(1))
	if c.focus {
		border = th.Accent
		width = float64(Scale(2))
	}
	cv.RoundRectBorder(r, radius, width, border, fill)
	length := int32(Scale(10))
	thick := int32(Scale(2))
	if thick < 1 {
		thick = 1
	}
	cx := (r.Left + r.Right) / 2
	cy := (r.Top + r.Bottom) / 2
	color := th.Dim
	if c.hover || c.pressed {
		color = th.Text
	}
	cv.RoundRect(Rect{Left: cx - length/2, Top: cy - thick/2, Right: cx + length/2, Bottom: cy - thick/2 + thick}, float64(thick)/2, color, 1)
	if c.dir > 0 {
		cv.RoundRect(Rect{Left: cx - thick/2, Top: cy - length/2, Right: cx - thick/2 + thick, Bottom: cy + length/2}, float64(thick)/2, color, 1)
	}
}

func (c *ctrl) caption() string { return GetText(c.self) }

func ctrlWndProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	c := lookupCtrl(hwnd)
	if c == nil {
		return DefProc(hwnd, msg, w, l)
	}
	c.self = hwnd

	switch msg {
	case WMPaint:
		c.paint(hwnd)
		return 0
	case WMEraseBkgnd:
		return 1
	case WMMouseMove:
		if !c.hover {
			c.hover = true
			TrackMouseLeave(hwnd)
		}
		Invalidate(hwnd, false)
		return 0
	case WMMouseLeave:
		c.hover = false
		c.pressed = false
		Invalidate(hwnd, false)
		return 0
	case WMLButtonDown:
		c.pressed = true
		Capture(hwnd)
		Invalidate(hwnd, false)
		return 0
	case WMLButtonUp:
		was := c.pressed
		c.pressed = false
		ReleaseCapture()
		Invalidate(hwnd, false)
		if was && c.inside(hwnd) {
			c.activate(hwnd)
		}
		return 0
	case WMSetFocus:
		c.focus = true
		Invalidate(hwnd, false)
		return 0
	case WMKillFocus:
		c.focus = false
		Invalidate(hwnd, false)
		return 0
	case WMKeyDown:
		switch w {
		case VKSpace, VKReturn:
			c.activate(hwnd)
			return 0
		case VKLeft:
			if c.kind == kindToggle {
				SetToggle(hwnd, false)
				return 0
			}
		case VKRight:
			if c.kind == kindToggle {
				SetToggle(hwnd, true)
				return 0
			}
		}
	case WMTimer:
		if int(w) == animTimer {
			c.stepAnim(hwnd)
		}
		return 0
	case WMSetCursor:
		SetCursorID(IDCHand)
		return 1
	case StateMessage:
		if c.kind == kindToggle && c.on {
			return 1
		}
		return 0
	case WMDestroy:
		ctrlMu.Lock()
		delete(ctrlMap, hwnd)
		ctrlMu.Unlock()
		if c.canvas != nil {
			c.canvas.Free()
			c.canvas = nil
		}
		return 0
	}
	return DefProc(hwnd, msg, w, l)
}
