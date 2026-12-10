//go:build windows

// Package configui shows the native configuration window. It never listens on
// a socket and never needs elevation; every call must come from the thread that
// owns the UI message loop.
package configui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"wifipilot/internal/config"
	"wifipilot/internal/winui"
)

const (
	className = "wifipilot.config.window"

	smCXScreen = 0
	smCYScreen = 1

	idSave   = 300
	idCancel = 301
	idOpen   = 302
	idAuto   = 204

	// Every length below is in pixels at 96 DPI and is scaled at run time.
	winW       = 780
	titleH     = 48
	padX       = 24
	gapX       = 20
	colW       = (winW - 2*padX - gapX) / 2
	cardPadX   = 18
	cardPadTop = 14
	cardHeadH  = 34
	rowH       = 34
	cardPadBot = 12
	contentTop = titleH + 20
	footerH    = 68
	gapY       = 16
	inputH     = 26
	stepW      = 26
	inputW     = 76
	textW      = 168
	toggleW    = 44
	toggleH    = 22
	btnH       = 34
	closeW     = 46
	closeH     = 32

	vkShift = 0x10

	classStyle = 0x0003 | 0x00020000 // CS_HREDRAW | CS_VREDRAW | CS_DROPSHADOW
)

// WindowTitle is the title of the settings window. Automation looks the
// window up by this title.
const WindowTitle = "wifipilot 设置"

// Options wires the window to the running application.
type Options struct {
	// ConfigPath is shown in the window.
	ConfigPath string
	// Load returns the configuration currently in effect.
	Load func() config.File
	// Save persists the edited configuration and applies it.
	Save func(config.File) error
	// Autostart reports whether the logon entry exists.
	Autostart func() bool
	// SetAutostart writes or removes the logon entry.
	SetAutostart func(bool) error
	// OpenFile opens the configuration file in an editor.
	OpenFile func()
}

type field struct {
	id      int
	label   string
	numeric bool
	step    int
	min     int
	max     int
	get     func(config.File) string
	set     func(*config.File, string) error
}

type check struct {
	id    int
	label string
	get   func(config.File) bool
	set   func(*config.File, bool)
}

func intField(id int, label string, step, min, max int, get func(config.File) int, set func(*config.File, int)) field {
	return field{
		id:      id,
		label:   label,
		numeric: true,
		step:    step,
		min:     min,
		max:     max,
		get:     func(c config.File) string { return strconv.Itoa(get(c)) },
		set: func(c *config.File, s string) error {
			v, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil {
				return fmt.Errorf("需要一个整数，收到 %q", s)
			}
			if v < min || v > max {
				return fmt.Errorf("需要在 %d 到 %d 之间，收到 %d", min, max, v)
			}
			set(c, v)
			return nil
		},
	}
}

func fields() []field {
	return []field{
		intField(100, "评估间隔（秒）", 1, 1, 3600,
			func(c config.File) int { return c.CheckIntervalSec },
			func(c *config.File, v int) { c.CheckIntervalSec = v }),
		intField(101, "硬失败阈值", 1, 1, 100,
			func(c config.File) int { return c.HardFailThreshold },
			func(c *config.File, v int) { c.HardFailThreshold = v }),
		intField(102, "间歇阈值", 1, 1, 1000,
			func(c config.File) int { return c.IntermittentThreshold },
			func(c *config.File, v int) { c.IntermittentThreshold = v }),
		intField(103, "间歇窗口", 1, 1, 1000,
			func(c config.File) int { return c.IntermittentWindow },
			func(c *config.File, v int) { c.IntermittentWindow = v }),
		intField(104, "慢速窗口（秒）", 5, 1, 86400,
			func(c config.File) int { return c.SlowWindowSec },
			func(c *config.File, v int) { c.SlowWindowSec = v }),
		intField(105, "慢速延迟（毫秒）", 50, 50, 60000,
			func(c config.File) int { return c.SlowLatencyMs },
			func(c *config.File, v int) { c.SlowLatencyMs = v }),
		intField(106, "冷却（秒）", 5, 0, 86400,
			func(c config.File) int { return c.CooldownSec },
			func(c *config.File, v int) { c.CooldownSec = v }),
		intField(107, "最小切换间隔（秒）", 1, 0, 3600,
			func(c config.File) int { return c.MinSwitchGapSec },
			func(c *config.File, v int) { c.MinSwitchGapSec = v }),
		intField(108, "回切稳定（秒）", 10, 0, 86400,
			func(c config.File) int { return c.FailbackStableSec },
			func(c *config.File, v int) { c.FailbackStableSec = v }),
		intField(109, "退避基数（秒）", 5, 1, 3600,
			func(c config.File) int { return c.BackoffBaseSec },
			func(c *config.File, v int) { c.BackoffBaseSec = v }),
		intField(110, "退避上限（秒）", 30, 1, 86400,
			func(c config.File) int { return c.BackoffMaxSec },
			func(c *config.File, v int) { c.BackoffMaxSec = v }),
		intField(111, "验证超时（秒）", 1, 1, 600,
			func(c config.File) int { return c.VerifyTimeoutSec },
			func(c *config.File, v int) { c.VerifyTimeoutSec = v }),
		intField(112, "探测超时（秒）", 1, 1, 120,
			func(c config.File) int { return c.ProbeTimeoutSec },
			func(c *config.File, v int) { c.ProbeTimeoutSec = v }),
		{
			id:    113,
			label: "无线网卡匹配",
			get:   func(c config.File) string { return c.Interface },
			set: func(c *config.File, s string) error {
				c.Interface = strings.TrimSpace(s)
				return nil
			},
		},
	}
}

func checks() []check {
	return []check{
		{200, "自动回切首选网络",
			func(c config.File) bool { return c.Failback },
			func(c *config.File, v bool) { c.Failback = v }},
		{201, "排除手机热点",
			func(c config.File) bool { return c.ExcludeHotspot },
			func(c *config.File, v bool) { c.ExcludeHotspot = v }},
		{202, "排除计费网络",
			func(c config.File) bool { return c.ExcludeMetered },
			func(c *config.File, v bool) { c.ExcludeMetered = v }},
		{203, "断连时自动恢复",
			func(c config.File) bool { return c.RecoverDisconnected },
			func(c *config.File, v bool) { c.RecoverDisconnected = v }},
		{205, "网络稳定时降低探测频率",
			func(c config.File) bool { return c.AdaptiveInterval },
			func(c *config.File, v bool) { c.AdaptiveInterval = v }},
	}
}

func fieldByID(id int) (field, bool) {
	for _, f := range fields() {
		if f.id == id {
			return f, true
		}
	}
	return field{}, false
}

func checkByID(id int) (check, bool) {
	for _, c := range checks() {
		if c.id == id {
			return c, true
		}
	}
	return check{}, false
}

func fieldsFor(ids map[int]bool) []field {
	out := make([]field, 0, len(ids))
	for _, f := range fields() {
		if ids[f.id] {
			out = append(out, f)
		}
	}
	return out
}

func detectIDs() map[int]bool {
	return map[int]bool{100: true, 101: true, 102: true, 103: true, 104: true, 105: true, 112: true, 113: true}
}

func switchIDs() map[int]bool {
	return map[int]bool{106: true, 107: true, 108: true, 109: true, 110: true, 111: true}
}

func stepID(fieldID, dir int) int {
	n := 0
	if dir > 0 {
		n = 1
	}
	return 1000 + fieldID*2 + n
}

// lrect is a rectangle in 96 DPI pixels.
type lrect struct {
	x, y, w, h int
}

func (r lrect) dev() winui.Rect {
	return winui.Rect{
		Left:   int32(winui.Scale(r.x)),
		Top:    int32(winui.Scale(r.y)),
		Right:  int32(winui.Scale(r.x + r.w)),
		Bottom: int32(winui.Scale(r.y + r.h)),
	}
}

type row struct {
	id         int
	label      string
	isField    bool
	isList     bool
	labelRect  lrect
	inputRect  lrect
	toggleRect lrect
}

type line struct {
	text string
	rect lrect
	dim  bool
}

type card struct {
	title   string
	rect    lrect
	rows    []row
	lines   []line
	divider int
}

type placed struct {
	hwnd       uintptr
	x, y, w, h int
	fixed      bool
}

type window struct {
	opts  Options
	hwnd  uintptr
	theme winui.Theme

	canvas *winui.Canvas
	cw, ch int

	cards     []card
	contentH  int
	winH      int
	footY     int
	scroll    int
	maxScroll int

	edits     map[int]uintptr
	lists     map[int]uintptr
	steps     map[int][2]uintptr
	toggles   map[int]uintptr
	auto      uintptr
	buttons   map[int]uintptr
	placed    []placed
	focusList []uintptr
	focusHwnd uintptr
	editBrush uintptr

	closeRect  lrect
	tracking   bool
	closeHover bool
	closeDown  bool

	hoverID    int
	pendingTip int
	tip        *tipWindow
}

var (
	mu           sync.Mutex
	current      *window
	callbackOnce sync.Once
	callbackProc uintptr

	keyMu         sync.Mutex
	keyOnce       sync.Once
	keyProc       uintptr
	editOrig      = map[uintptr]uintptr{}
	editOwner     = map[uintptr]uintptr{}
	editMultiline = map[uintptr]bool{}

	scratch *winui.Canvas
)

// unscale converts device pixels back to 96 DPI pixels.
func unscale(v int32) int {
	d := winui.DPI()
	if d <= 0 {
		d = 96
	}
	return int(v) * 96 / d
}

// scratchCanvas returns the shared measuring canvas, creating it once.
func scratchCanvas() *winui.Canvas {
	if scratch == nil {
		c, ok := winui.NewCanvas(8, 8)
		if !ok {
			return nil
		}
		scratch = c
	}
	return scratch
}

// measure returns the height a wrapped paragraph needs, in 96 DPI pixels.
func measure(text string, width int, font uintptr) int {
	c := scratchCanvas()
	if c == nil {
		return 20
	}
	r := c.Measure(text, font, int32(winui.Scale(width)), winui.DTWordBreak|winui.DTNoPrefix)
	h := unscale(r.Height())
	if h < 18 {
		h = 18
	}
	return h
}

// measureWidth returns the width one line of text needs, in 96 DPI pixels.
func measureWidth(text string, font uintptr) int {
	c := scratchCanvas()
	if c == nil {
		return 0
	}
	r := c.Measure(text, font, 0, winui.DTSingleLine|winui.DTNoPrefix)
	return unscale(r.Width())
}

func cardOfFields(title string, x, y int, fs []field) card {
	h := cardPadTop + cardHeadH + len(fs)*rowH + cardPadBot
	c := card{title: title, rect: lrect{x: x, y: y, w: colW, h: h}}
	inner := colW - 2*cardPadX
	right := x + colW - cardPadX
	for i, f := range fs {
		top := y + cardPadTop + cardHeadH + i*rowH
		cy := top + (rowH-inputH)/2
		ctrlW := textW
		box := lrect{x: right - textW, y: cy, w: textW, h: inputH}
		if f.numeric {
			ctrlW = stepW + 6 + inputW + 6 + stepW
			box = lrect{x: right - stepW - 6 - inputW, y: cy, w: inputW, h: inputH}
		}
		c.rows = append(c.rows, row{
			id:        f.id,
			label:     f.label,
			isField:   true,
			labelRect: lrect{x: x + cardPadX, y: top, w: inner - ctrlW - 12, h: rowH},
			inputRect: box,
		})
	}
	return c
}

func cardOfToggles(title string, x, y int) card {
	specs := make([]struct {
		id    int
		label string
	}, 0, len(checks())+1)
	for _, c := range checks() {
		specs = append(specs, struct {
			id    int
			label string
		}{c.id, c.label})
	}
	specs = append(specs, struct {
		id    int
		label string
	}{idAuto, "开机自动启动（当前用户）"})

	h := cardPadTop + cardHeadH + len(specs)*rowH + cardPadBot
	c := card{title: title, rect: lrect{x: x, y: y, w: colW, h: h}}
	inner := colW - 2*cardPadX
	right := x + colW - cardPadX
	for i, s := range specs {
		top := y + cardPadTop + cardHeadH + i*rowH
		c.rows = append(c.rows, row{
			id:         s.id,
			label:      s.label,
			labelRect:  lrect{x: x + cardPadX, y: top, w: inner - toggleW - 12, h: rowH},
			toggleRect: lrect{x: right - toggleW, y: top + (rowH-toggleH)/2, w: toggleW, h: toggleH},
		})
	}
	return c
}

func (w *window) cardOfInfo(title string, x, y, targetBottom int) card {
	inner := colW - 2*cardPadX
	body := winui.UIFont(400, 12)
	tips := []string{
		"探测会校验状态码与正文，避免认证门户造成的假在线。",
		"只在当前网络不可用时切换；不读取、不传输任何 Wi-Fi 密码。",
		"日志只写入本地文件，设置窗口不监听任何端口。",
		"无线网卡匹配项修改后需要重启 wifipilot 才会生效。",
	}
	cur := y + cardPadTop + cardHeadH
	c := card{title: title}
	for _, tip := range tips {
		text := "· " + tip
		h := measure(text, inner, body)
		c.lines = append(c.lines, line{text: text, rect: lrect{x: x + cardPadX, y: cur, w: inner, h: h}, dim: true})
		cur += h + 8
	}
	cur += 6
	c.divider = cur
	cur += 12
	c.lines = append(c.lines, line{text: "配置文件", rect: lrect{x: x + cardPadX, y: cur, w: inner, h: 20}, dim: true})
	cur += 22
	path := w.opts.ConfigPath
	if path == "" {
		path = "（默认位置）"
	}
	ph := measure(path, inner, body)
	c.lines = append(c.lines, line{text: path, rect: lrect{x: x + cardPadX, y: cur, w: inner, h: ph}, dim: true})
	cur += ph + cardPadBot

	h := targetBottom - y
	if h < cur-y {
		h = cur - y
	}
	c.rect = lrect{x: x, y: y, w: colW, h: h}
	return c
}

// layout computes every rectangle in 96 DPI pixels. It runs before the window
// exists, so it must not touch any window handle.
func (w *window) layout() {
	leftX := padX
	rightX := padX + colW + gapX

	c1 := cardOfFields("检测与探测", leftX, contentTop, fieldsFor(detectIDs()))
	c2 := cardOfToggles("行为开关", leftX, c1.rect.y+c1.rect.h+gapY)
	c3 := cardOfFields("切换与退避", rightX, contentTop, fieldsFor(switchIDs()))
	c4 := w.cardOfInfo("说明", rightX, c3.rect.y+c3.rect.h+gapY, c2.rect.y+c2.rect.h)

	bottom := c2.rect.y + c2.rect.h
	if c4.rect.y+c4.rect.h > bottom {
		bottom = c4.rect.y + c4.rect.h
	}
	c5 := cardOfLists("网络列表", leftX, bottom+gapY)
	w.cards = []card{c1, c2, c3, c4, c5}
	bottom = c5.rect.y + c5.rect.h
	w.contentH = bottom - contentTop
	w.winH = contentTop + w.contentH + 20 + footerH
	w.closeRect = lrect{x: winW - closeW - 8, y: (titleH - closeH) / 2, w: closeW, h: closeH}
}

// Show opens the settings window, or brings the existing one to the front.
func Show(opts Options) error {
	// The lock guards the current pointer only. It must never be held across a
	// Win32 call: creating a window dispatches messages synchronously into
	// wndProc, which takes the same lock, and the thread would deadlock.
	mu.Lock()
	existing := current
	mu.Unlock()

	if existing != nil && winui.IsWindow(existing.hwnd) {
		winui.Show(existing.hwnd, winui.SWShowNormal)
		winui.Foreground(existing.hwnd)
		return nil
	}

	callbackOnce.Do(func() { callbackProc = syscall.NewCallback(wndProc) })
	// Registering twice fails with ERROR_CLASS_ALREADY_EXISTS, which is fine:
	// the class is still there from the previous window.
	winui.RegisterClassEx(className, callbackProc, classStyle, 0)

	w := &window{
		opts:    opts,
		theme:   winui.CurrentTheme(),
		edits:   map[int]uintptr{},
		lists:   map[int]uintptr{},
		steps:   map[int][2]uintptr{},
		toggles: map[int]uintptr{},
		buttons: map[int]uintptr{},
	}
	w.layout()

	width := winui.Scale(winW)
	height := winui.Scale(w.winH)
	maxH := winui.SystemMetric(smCYScreen) - winui.Scale(80)
	if maxH > winui.Scale(320) && height > maxH {
		w.maxScroll = winui.Scale(contentTop+w.contentH+20) - (maxH - winui.Scale(footerH))
		height = maxH
	}
	w.footY = unscale(int32(height)) - footerH

	x := (winui.SystemMetric(smCXScreen) - width) / 2
	y := (winui.SystemMetric(smCYScreen) - height) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	hwnd, err := winui.CreateWindow(
		className, WindowTitle,
		winui.WSPopup|winui.WSClipChildren|winui.WSClipSiblings,
		winui.WSExAppWindow,
		x, y, width, height,
		0, 0,
	)
	if err != nil {
		return fmt.Errorf("create the settings window: %w", err)
	}
	w.hwnd = hwnd
	mu.Lock()
	current = w
	mu.Unlock()

	winui.ApplyModernChrome(hwnd, !w.theme.Light)
	w.build()
	winui.Show(hwnd, winui.SWShowNormal)
	winui.Foreground(hwnd)
	if len(w.focusList) > 0 {
		winui.SetFocusTo(w.focusList[0])
	}
	return nil
}

func (w *window) place(hwnd uintptr, r lrect, fixed bool) {
	w.placed = append(w.placed, placed{
		hwnd:  hwnd,
		x:     winui.Scale(r.x),
		y:     winui.Scale(r.y),
		w:     winui.Scale(r.w),
		h:     winui.Scale(r.h),
		fixed: fixed,
	})
}

func (w *window) build() {
	cfg := w.opts.Load()
	font := winui.UIFont(400, 13)

	for _, c := range w.cards {
		for _, r := range c.rows {
			if r.isList {
				w.buildList(r, cfg, font)
				continue
			}
			if r.isField {
				f, ok := fieldByID(r.id)
				if !ok {
					continue
				}
				style := uint32(winui.WSChild | winui.WSVisible | winui.WSTabStop | winui.ESAutoHScroll)
				if f.numeric {
					style |= winui.ESNumber | winui.ESCenter
				}
				box := r.inputRect
				edit := lrect{x: box.x + 8, y: box.y, w: box.w - 16, h: box.h}
				h, err := winui.CreateWindow("EDIT", f.get(cfg), style, 0,
					winui.Scale(edit.x), winui.Scale(edit.y), winui.Scale(edit.w), winui.Scale(edit.h),
					w.hwnd, uintptr(f.id))
				if err != nil || h == 0 {
					continue
				}
				winui.SendMessage(h, winui.WMSetFont, font, 1)
				w.edits[f.id] = h
				w.place(h, edit, false)
				w.hookEdit(h, false)
				w.focusList = append(w.focusList, h)
				if !f.numeric {
					continue
				}
				pair := [2]uintptr{}
				minus := lrect{x: box.x - 6 - stepW, y: box.y, w: stepW, h: box.h}
				plus := lrect{x: box.x + box.w + 6, y: box.y, w: stepW, h: box.h}
				if m, err := winui.NewStepper(w.hwnd, stepID(f.id, -1), -1,
					winui.Scale(minus.x), winui.Scale(minus.y), winui.Scale(minus.w), winui.Scale(minus.h)); err == nil && m != 0 {
					pair[0] = m
					w.place(m, minus, false)
				}
				if p, err := winui.NewStepper(w.hwnd, stepID(f.id, 1), 1,
					winui.Scale(plus.x), winui.Scale(plus.y), winui.Scale(plus.w), winui.Scale(plus.h)); err == nil && p != 0 {
					pair[1] = p
					w.place(p, plus, false)
				}
				w.steps[f.id] = pair
				continue
			}

			on := false
			if r.id == idAuto {
				if w.opts.Autostart != nil {
					on = w.opts.Autostart()
				}
			} else if c, ok := checkByID(r.id); ok {
				on = c.get(cfg)
			}
			t := r.toggleRect
			h, err := winui.NewToggle(w.hwnd, r.id, r.label, on,
				winui.Scale(t.x), winui.Scale(t.y), winui.Scale(t.w), winui.Scale(t.h))
			if err != nil || h == 0 {
				continue
			}
			w.toggles[r.id] = h
			if r.id == idAuto {
				w.auto = h
			}
			w.place(h, t, false)
			w.focusList = append(w.focusList, h)
		}
	}

	// Footer buttons, right aligned: 保存 is the primary action.
	const (
		saveW   = 96
		cancelW = 88
		openW   = 132
		btnGap  = 10
	)
	fy := w.footY + (footerH-btnH)/2
	right := winW - padX
	w.button("保存", idSave, right-saveW, fy, saveW, true, false)
	w.button("取消", idCancel, right-saveW-btnGap-cancelW, fy, cancelW, false, false)
	w.button("打开配置文件", idOpen, right-saveW-btnGap-cancelW-btnGap-openW, fy, openW, false, true)

	w.applyPositions()
}

func (w *window) button(caption string, id, x, y, cw int, primary, ghost bool) {
	h, err := winui.NewButton(w.hwnd, id, caption, primary, ghost,
		winui.Scale(x), winui.Scale(y), winui.Scale(cw), winui.Scale(btnH))
	if err != nil || h == 0 {
		return
	}
	w.buttons[id] = h
	w.place(h, lrect{x: x, y: y, w: cw, h: btnH}, true)
	w.focusList = append(w.focusList, h)
}

func (w *window) applyPositions() {
	for _, p := range w.placed {
		y := p.y
		if !p.fixed {
			y -= w.scroll
		}
		winui.MoveTo(p.hwnd, p.x, y, p.w, p.h, true)
	}
}

func (w *window) scrollBy(d int) {
	if w.maxScroll <= 0 {
		return
	}
	s := w.scroll + d
	if s < 0 {
		s = 0
	}
	if s > w.maxScroll {
		s = w.maxScroll
	}
	if s == w.scroll {
		return
	}
	w.scroll = s
	w.applyPositions()
	w.hoverID = 0
	w.dismissTip()
	winui.Invalidate(w.hwnd, false)
}

func (w *window) moveFocus(back bool) {
	if len(w.focusList) == 0 {
		return
	}
	cur := winui.Focus()
	idx := -1
	for i, h := range w.focusList {
		if h == cur {
			idx = i
			break
		}
	}
	next := 0
	switch {
	case idx >= 0 && back:
		next = (idx - 1 + len(w.focusList)) % len(w.focusList)
	case idx >= 0:
		next = (idx + 1) % len(w.focusList)
	case back:
		next = len(w.focusList) - 1
	}
	winui.SetFocusTo(w.focusList[next])
}

func (w *window) step(fieldID, dir int) {
	h := w.edits[fieldID]
	f, ok := fieldByID(fieldID)
	if h == 0 || !ok {
		return
	}
	v, err := strconv.Atoi(strings.TrimSpace(winui.GetText(h)))
	if err != nil {
		v = f.min
	}
	v += dir * f.step
	if v < f.min {
		v = f.min
	}
	if v > f.max {
		v = f.max
	}
	winui.SetText(h, strconv.Itoa(v))
	winui.SetFocusTo(h)
}

func (w *window) stepOf(hwnd uintptr) (fieldID, dir int, ok bool) {
	for id, pair := range w.steps {
		if pair[0] == hwnd {
			return id, -1, true
		}
		if pair[1] == hwnd {
			return id, 1, true
		}
	}
	return 0, 0, false
}

func (w *window) isEdit(hwnd uintptr) bool {
	for _, h := range w.edits {
		if h == hwnd {
			return true
		}
	}
	for _, h := range w.lists {
		if h == hwnd {
			return true
		}
	}
	return false
}

// ctrlFor returns the editor of a row, whether it is a single line field or a
// multi line list.
func (w *window) ctrlFor(r row) uintptr {
	if r.isList {
		return w.lists[r.id]
	}
	return w.edits[r.id]
}

// rowAt returns the row whose label contains the client point.
func (w *window) rowAt(pt winui.Point) (row, bool) {
	sc := int32(w.scroll)
	for _, c := range w.cards {
		for _, r := range c.rows {
			lr := r.labelRect.dev()
			lr.Top -= sc
			lr.Bottom -= sc
			if lr.Contains(pt.X, pt.Y) {
				return r, true
			}
		}
	}
	return row{}, false
}

// rowByID returns the row with the given id.
func (w *window) rowByID(id int) (row, bool) {
	for _, c := range w.cards {
		for _, r := range c.rows {
			if r.id == id {
				return r, true
			}
		}
	}
	return row{}, false
}

// hover records the row under the pointer and arms the tooltip timer.
func (w *window) hover(pt winui.Point) {
	id := 0
	if r, ok := w.rowAt(pt); ok {
		id = r.id
	}
	if id == w.hoverID {
		return
	}
	w.hoverID = id
	winui.Invalidate(w.hwnd, false)
	w.dismissTip()
	if id != 0 {
		w.pendingTip = id
		winui.StartTimer(w.hwnd, tipTimer, tipDelayMs)
	}
}

// dismissTip hides the tooltip and cancels a pending one.
func (w *window) dismissTip() {
	w.pendingTip = 0
	winui.StopTimer(w.hwnd, tipTimer)
	w.hideTip()
}

// ------------------------------------------------------------------ paint ---

func (w *window) canvasFor(r winui.Rect) *winui.Canvas {
	cw, ch := int(r.Width()), int(r.Height())
	if w.canvas != nil && w.cw == cw && w.ch == ch {
		return w.canvas
	}
	if w.canvas != nil {
		w.canvas.Free()
	}
	cv, ok := winui.NewCanvas(cw, ch)
	if !ok {
		return nil
	}
	w.canvas = cv
	w.cw = cw
	w.ch = ch
	return cv
}

func (w *window) paint() {
	hdc, ok := winui.BeginPaint(w.hwnd)
	if !ok {
		return
	}
	r := winui.ClientRect(w.hwnd)
	cv := w.canvasFor(r)
	if cv != nil {
		cv.Fill(w.theme.Window)
		w.paintContent(cv)
		w.paintTitle(cv, r)
		w.paintFooter(cv, r)
		cv.Blit(hdc, 0, 0)
	}
	winui.EndPaint(w.hwnd)
}

func (w *window) paintContent(cv *winui.Canvas) {
	th := w.theme
	sc := int32(w.scroll)
	body := winui.UIFont(400, 13)
	head := winui.UIFont(600, 13)
	small := winui.UIFont(400, 12)
	radius := float64(winui.Scale(12))
	pad := int32(winui.Scale(cardPadX))
	for _, c := range w.cards {
		cr := c.rect.dev()
		cr.Top -= sc
		cr.Bottom -= sc
		cv.RoundRectBorder(cr, radius, 1, th.CardBorder, th.Card)

		headTop := cr.Top + int32(winui.Scale(cardPadTop))
		headRect := winui.Rect{Left: cr.Left + pad, Top: headTop, Right: cr.Right - pad, Bottom: headTop + int32(winui.Scale(cardHeadH))}
		cv.Text(c.title, headRect, head, th.Text, winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTNoPrefix)
		rule := headTop + int32(winui.Scale(cardHeadH-6))
		cv.Line(cr.Left+pad, rule, cr.Right-pad, rule+1, th.CardBorder, 0.8)

		for i, r := range c.rows {
			lr := r.labelRect.dev()
			lr.Top -= sc
			lr.Bottom -= sc
			labelColor := th.Text
			if w.hoverID == r.id {
				labelColor = th.Accent
			}
			cv.Text(r.label, lr, body, labelColor,
				winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTEndEllipsis|winui.DTNoPrefix)
			if r.isField || r.isList {
				br := r.inputRect.dev()
				br.Top -= sc
				br.Bottom -= sc
				border := th.InputBorder
				bw := float64(winui.Scale(1))
				if w.focusHwnd != 0 && w.focusHwnd == w.ctrlFor(r) {
					border = th.Accent
					bw = float64(winui.Scale(2))
				}
				cv.RoundRectBorder(br, float64(winui.Scale(8)), bw, border, th.InputBg)
			}
			if i < len(c.rows)-1 && !r.isList {
				y := lr.Bottom - int32(winui.Scale(1))
				cv.Line(cr.Left+pad, y, cr.Right-pad, y+1, th.CardBorder, 0.5)
			}
		}

		if c.divider > 0 {
			y := int32(winui.Scale(c.divider)) - sc
			cv.Line(cr.Left+pad, y, cr.Right-pad, y+1, th.CardBorder, 0.8)
		}
		for _, l := range c.lines {
			rr := l.rect.dev()
			rr.Top -= sc
			rr.Bottom -= sc
			color := th.Text
			font := body
			if l.dim {
				color = th.Dim
				font = small
			}
			cv.Text(l.text, rr, font, color, winui.DTLeft|winui.DTWordBreak|winui.DTNoPrefix)
		}
	}
}

func (w *window) paintTitle(cv *winui.Canvas, r winui.Rect) {
	th := w.theme
	bar := int32(winui.Scale(titleH))
	cv.RoundRect(winui.Rect{Left: 0, Top: 0, Right: r.Right, Bottom: bar}, 0, th.Window, 1)
	cv.Line(0, bar-1, r.Right, bar, th.CardBorder, 1)

	g := int32(winui.Scale(26))
	gx := int32(winui.Scale(20))
	gy := (bar - g) / 2
	drawMark(cv, winui.Rect{Left: gx, Top: gy, Right: gx + g, Bottom: gy + g}, th.Accent, th.AccentText)

	titleFont := winui.UIFont(600, 15)
	tLeft := gx + g + int32(winui.Scale(12))
	tRight := r.Right - int32(winui.Scale(closeW+24))
	tRect := winui.Rect{Left: tLeft, Top: 0, Right: tRight, Bottom: bar}
	cv.Text(WindowTitle, tRect, titleFont, th.Text,
		winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTNoPrefix)
	tw := cv.Measure(WindowTitle, titleFont, 0, winui.DTSingleLine|winui.DTNoPrefix).Width()
	subRect := winui.Rect{Left: tLeft + tw + int32(winui.Scale(12)), Top: 0, Right: tRight, Bottom: bar}
	cv.Text("自动换网策略", subRect, winui.UIFont(400, 12), th.Faint,
		winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTEndEllipsis|winui.DTNoPrefix)

	cr := w.closeRect.dev()
	if w.closeHover || w.closeDown {
		fill := th.Danger
		if w.closeDown {
			fill = winui.Blend(th.Danger, winui.RGB(0, 0, 0), 0.18)
		}
		cv.RoundRect(cr, float64(winui.Scale(8)), fill, 1)
	}
	color := th.Dim
	if w.closeHover || w.closeDown {
		color = th.AccentText
	}
	drawCross(cv, cr, color)
}

func (w *window) paintFooter(cv *winui.Canvas, r winui.Rect) {
	th := w.theme
	fh := int32(winui.Scale(footerH))
	top := r.Bottom - fh
	cv.RoundRect(winui.Rect{Left: 0, Top: top, Right: r.Right, Bottom: r.Bottom}, 0, th.Window, 1)
	cv.Line(0, top, r.Right, top+1, th.CardBorder, 1)
	hint := "Enter 保存 · Esc 关闭 · Tab 切换焦点 · Ctrl+S 保存"
	hr := winui.Rect{
		Left:   int32(winui.Scale(padX)),
		Top:    top,
		Right:  r.Right - int32(winui.Scale(400)),
		Bottom: r.Bottom,
	}
	cv.Text(hint, hr, winui.UIFont(400, 12), th.Faint,
		winui.DTLeft|winui.DTVCenter|winui.DTSingleLine|winui.DTEndEllipsis|winui.DTNoPrefix)
}

// markPoint reports whether a point of the unit square belongs to the Wi-Fi
// mark: a dot with three arcs above it.
func markPoint(x, y float64) bool {
	dx := x - 0.5
	dy := y - 0.80
	dist := math.Hypot(dx, dy)
	if dist <= 0.075 {
		return true
	}
	ang := math.Atan2(dy, dx)
	if math.Abs(ang+math.Pi/2) > 50*math.Pi/180 {
		return false
	}
	for _, rr := range []float64{0.22, 0.38, 0.54} {
		if math.Abs(dist-rr) <= 0.05 {
			return true
		}
	}
	return false
}

func drawMark(cv *winui.Canvas, r winui.Rect, bg, fg uint32) {
	size := float64(r.Width())
	if size <= 0 {
		return
	}
	cv.RoundRect(r, size/2, bg, 1)
	const samples = 3
	for py := r.Top; py < r.Bottom; py++ {
		for px := r.Left; px < r.Right; px++ {
			cov := 0
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					fx := (float64(px-r.Left) + (float64(sx)+0.5)/samples) / size
					fy := (float64(py-r.Top) + (float64(sy)+0.5)/samples) / size
					if markPoint(fx, fy) {
						cov++
					}
				}
			}
			if cov > 0 {
				cv.Dot(px, py, fg, float64(cov)/float64(samples*samples))
			}
		}
	}
}

func segDist(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = ((px-ax)*dx + (py-ay)*dy) / l2
	}
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func drawCross(cv *winui.Canvas, r winui.Rect, rgb uint32) {
	side := r.Width()
	if r.Height() < side {
		side = r.Height()
	}
	pad := int32(winui.Scale(11))
	if side <= 2*pad {
		pad = side / 4
	}
	cx := (r.Left + r.Right) / 2
	cy := (r.Top + r.Bottom) / 2
	x0, y0 := float64(cx-side/2+pad), float64(cy-side/2+pad)
	x1, y1 := float64(cx+side/2-pad), float64(cy+side/2-pad)
	if x1 <= x0 || y1 <= y0 {
		return
	}
	thick := float64(winui.DPI()) * 1.6 / 96
	for py := r.Top; py < r.Bottom; py++ {
		for px := r.Left; px < r.Right; px++ {
			cx, cy := float64(px)+0.5, float64(py)+0.5
			d := math.Min(segDist(cx, cy, x0, y0, x1, y1), segDist(cx, cy, x0, y1, x1, y0))
			cov := thick/2 - d + 0.5
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			cv.Dot(px, py, rgb, cov)
		}
	}
}

// ------------------------------------------------------------------- save ---

func (w *window) save() {
	cfg := w.opts.Load()

	for _, f := range fields() {
		h := w.edits[f.id]
		if h == 0 {
			continue
		}
		if err := f.set(&cfg, winui.GetText(h)); err != nil {
			winui.MessageBox(w.hwnd, "设置未保存", f.label+"："+err.Error(),
				winui.MBOK|winui.MBIconWarning)
			return
		}
	}
	for _, c := range checks() {
		if h := w.toggles[c.id]; h != 0 {
			c.set(&cfg, winui.ToggleOn(h))
		}
	}
	for _, l := range lists() {
		h := w.lists[l.id]
		if h == 0 {
			continue
		}
		if err := l.set(&cfg, winui.GetText(h)); err != nil {
			winui.MessageBox(w.hwnd, "设置未保存", l.label+"："+err.Error(),
				winui.MBOK|winui.MBIconWarning)
			return
		}
	}

	if err := cfg.Validate(); err != nil {
		winui.MessageBox(w.hwnd, "设置未保存", "配置无效："+err.Error(),
			winui.MBOK|winui.MBIconWarning)
		return
	}
	if err := w.opts.Save(cfg); err != nil {
		winui.MessageBox(w.hwnd, "设置未保存", "写入配置失败："+err.Error(),
			winui.MBOK|winui.MBIconError)
		return
	}

	// 开机自启放最后写：它改的是注册表，失败也没法跟着配置一起回滚。
	// 先保存配置再改自启，就不会出现「注册表改了但配置没保存」的半截状态。
	if w.auto != 0 && w.opts.SetAutostart != nil && w.opts.Autostart != nil {
		want := winui.ToggleOn(w.auto)
		if want != w.opts.Autostart() {
			if err := w.opts.SetAutostart(want); err != nil {
				winui.MessageBox(w.hwnd, "配置已保存，开机自启未生效",
					"配置已保存并立即生效，但开机自启没有改成功："+err.Error(),
					winui.MBOK|winui.MBIconWarning)
				winui.Destroy(w.hwnd)
				return
			}
		}
	}
	winui.MessageBox(w.hwnd, "已保存",
		"配置已保存并立即生效。无线网卡匹配项需要重启 wifipilot 才会生效。",
		winui.MBOK|winui.MBIconInformation)
	winui.Destroy(w.hwnd)
}

// ---------------------------------------------------------------- messages ---

func wndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	mu.Lock()
	w := current
	mu.Unlock()
	if w == nil || w.hwnd != hwnd {
		return winui.DefProc(hwnd, msg, wparam, lparam)
	}

	switch msg {
	case winui.WMPaint:
		w.paint()
		return 0
	case winui.WMEraseBkgnd:
		return 1
	case winui.WMCTLColorEdit:
		winui.SetTextColorFor(wparam, w.theme.Text)
		winui.SetBkColorFor(wparam, w.theme.InputBg)
		if w.editBrush == 0 {
			w.editBrush = winui.SolidBrush(w.theme.InputBg)
		}
		return w.editBrush
	case winui.WMCommand:
		code := int(uint32(wparam) >> 16)
		child := lparam
		if child != 0 && w.isEdit(child) {
			if code == winui.ENSetFocus {
				w.focusHwnd = child
				winui.Invalidate(hwnd, false)
			} else if code == winui.ENKillFocus {
				if w.focusHwnd == child {
					w.focusHwnd = 0
				}
				winui.Invalidate(hwnd, false)
			}
			return 0
		}
		if child == 0 {
			return 0
		}
		if fieldID, dir, ok := w.stepOf(child); ok {
			w.step(fieldID, dir)
			return 0
		}
		switch int(uint32(wparam) & 0xFFFF) {
		case idSave:
			w.save()
		case idCancel:
			winui.Destroy(hwnd)
		case idOpen:
			if w.opts.OpenFile != nil {
				w.opts.OpenFile()
			}
		}
		return 0
	case winui.WMKeyDown:
		switch wparam {
		case winui.VKEscape:
			winui.Destroy(hwnd)
			return 0
		case winui.VKReturn:
			w.save()
			return 0
		case winui.VKTab:
			w.moveFocus(winui.KeyDown(vkShift))
			return 0
		case winui.VKS:
			if winui.KeyDown(winui.VKControl) {
				w.save()
				return 0
			}
		}
	case winui.WMMouseWheel:
		delta := int(int16(uint32(wparam) >> 16))
		w.scrollBy(-delta * winui.Scale(40) / 120)
		return 0
	case winui.WMNCHitTest:
		pt := winui.CursorClient(hwnd)
		if int32(pt.Y) < int32(winui.Scale(titleH)) && !w.closeRect.dev().Contains(pt.X, pt.Y) {
			return winui.HTCaption
		}
		return winui.HTClient
	case winui.WMMouseMove:
		pt := winui.CursorClient(hwnd)
		hover := w.closeRect.dev().Contains(pt.X, pt.Y)
		if hover != w.closeHover {
			w.closeHover = hover
			winui.Invalidate(hwnd, false)
		}
		w.hover(pt)
		if !w.tracking {
			w.tracking = true
			winui.TrackMouseLeave(hwnd)
		}
		return 0
	case winui.WMMouseLeave:
		w.tracking = false
		if w.closeHover || w.closeDown {
			w.closeHover = false
			w.closeDown = false
			winui.Invalidate(hwnd, false)
		}
		if w.hoverID != 0 {
			w.hoverID = 0
			winui.Invalidate(hwnd, false)
		}
		w.dismissTip()
		return 0
	case winui.WMTimer:
		if int(wparam) == tipTimer {
			winui.StopTimer(hwnd, tipTimer)
			id := w.pendingTip
			w.pendingTip = 0
			if id != 0 && id == w.hoverID {
				if r, ok := w.rowByID(id); ok {
					w.showTip(r)
				}
			}
		}
		return 0
	case winui.WMKillFocus:
		w.dismissTip()
	case winui.WMLButtonDown:
		w.dismissTip()
		pt := winui.CursorClient(hwnd)
		if w.closeRect.dev().Contains(pt.X, pt.Y) {
			w.closeDown = true
			winui.Invalidate(hwnd, false)
			return 0
		}
	case winui.WMLButtonUp:
		if w.closeDown {
			w.closeDown = false
			pt := winui.CursorClient(hwnd)
			winui.Invalidate(hwnd, false)
			if w.closeRect.dev().Contains(pt.X, pt.Y) {
				winui.Destroy(hwnd)
			}
			return 0
		}
	case winui.WMClose:
		winui.Destroy(hwnd)
		return 0
	case winui.WMDestroy:
		w.destroyTip()
		mu.Lock()
		if current == w {
			current = nil
		}
		mu.Unlock()
		if w.editBrush != 0 {
			winui.DeleteObject(w.editBrush)
			w.editBrush = 0
		}
		if w.canvas != nil {
			w.canvas.Free()
			w.canvas = nil
		}
		keyMu.Lock()
		for _, h := range w.edits {
			delete(editOrig, h)
			delete(editOwner, h)
			delete(editMultiline, h)
		}
		for _, h := range w.lists {
			delete(editOrig, h)
			delete(editOwner, h)
			delete(editMultiline, h)
		}
		keyMu.Unlock()
		return 0
	}
	return winui.DefProc(hwnd, msg, wparam, lparam)
}

// hookEdit makes an edit forward the keys the window handles itself: Tab,
// Enter, Escape, Ctrl+S and the mouse wheel.
func (w *window) hookEdit(hwnd uintptr, multiline bool) {
	keyOnce.Do(func() { keyProc = syscall.NewCallback(editKeyProc) })
	orig, ok := winui.Subclass(hwnd, keyProc)
	if !ok {
		return
	}
	keyMu.Lock()
	editOrig[hwnd] = orig
	editOwner[hwnd] = w.hwnd
	editMultiline[hwnd] = multiline
	keyMu.Unlock()
}

func editKeyProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	keyMu.Lock()
	orig := editOrig[hwnd]
	owner := editOwner[hwnd]
	multiline := editMultiline[hwnd]
	keyMu.Unlock()

	switch msg {
	case winui.WMKeyDown:
		switch wparam {
		case winui.VKReturn:
			// A multi line list keeps Enter for itself: it inserts a new line.
			if !multiline {
				winui.SendMessage(owner, winui.WMKeyDown, wparam, lparam)
				return 0
			}
		case winui.VKTab, winui.VKEscape:
			winui.SendMessage(owner, winui.WMKeyDown, wparam, lparam)
			return 0
		case winui.VKS:
			if winui.KeyDown(winui.VKControl) {
				winui.SendMessage(owner, winui.WMKeyDown, wparam, lparam)
				return 0
			}
		}
	case winui.WMMouseWheel:
		winui.SendMessage(owner, winui.WMMouseWheel, wparam, lparam)
		return 0
	}
	if orig == 0 {
		return winui.DefProc(hwnd, msg, wparam, lparam)
	}
	return winui.CallProc(orig, hwnd, msg, wparam, lparam)
}
