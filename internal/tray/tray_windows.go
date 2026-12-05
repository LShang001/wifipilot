//go:build windows

package tray

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"wifipilot/internal/policy"
	"wifipilot/internal/winui"
)

const (
	callbackMessage = winui.WMApp + 1
	opMessage       = winui.WMApp + 2

	iconID = 1

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002
	niifError   = 0x00000003

	menuStatus = 1000
	menuTick   = 1001
	menuConfig = 1002
	menuQuit   = 1003

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100
	tpmNonotify    = 0x0080

	className = "wifipilot.tray.window"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procCreateMutexW     = kernel32.NewProc("CreateMutexW")

	callbackOnce sync.Once
	callbackProc uintptr

	activeMu sync.Mutex
	active   *windowsTray
)

// notifyIconData mirrors NOTIFYICONDATAW.
type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type opKind int

const (
	opStatus opKind = iota
	opNotify
	opFunc
)

type op struct {
	kind   opKind
	status Status
	title  string
	body   string
	level  Level
	fn     func()
}

type windowsTray struct {
	handler Handler

	mu     sync.Mutex
	ops    []op
	status Status
	hwnd   uintptr

	// The fields below are only touched on the tray thread.
	icons          map[iconState]uintptr
	iconSize       int
	iconState      iconState
	added          bool
	taskbarCreated uint32
	uiCommand      uint32
}

func newTray(h Handler) (Tray, error) { return &windowsTray{handler: h}, nil }

// Run creates the hidden window, adds the icon and pumps messages.
func (t *windowsTray) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	activeMu.Lock()
	if active != nil {
		activeMu.Unlock()
		return fmt.Errorf("a tray icon is already running in this process")
	}
	active = t
	activeMu.Unlock()
	defer func() {
		activeMu.Lock()
		active = nil
		activeMu.Unlock()
	}()

	winui.MakeDPIAware()
	callbackOnce.Do(func() { callbackProc = syscall.NewCallback(wndProc) })
	if _, err := winui.RegisterClass(className, callbackProc); err != nil {
		return fmt.Errorf("register the tray window class: %w", err)
	}
	hwnd, err := winui.CreateWindow(className, "wifipilot", winui.WSPopup, winui.WSExToolWindow, 0, 0, 0, 0, 0, 0)
	if err != nil {
		return fmt.Errorf("create the tray window: %w", err)
	}
	t.mu.Lock()
	t.hwnd = hwnd
	t.mu.Unlock()

	t.iconSize = winui.SystemMetric(winui.SMCXSMICON)
	if t.iconSize < 16 {
		t.iconSize = 16
	}
	if t.iconSize > 32 {
		t.iconSize = 32
	}
	t.icons = map[iconState]uintptr{}
	t.taskbarCreated = winui.RegisterMessage("TaskbarCreated")
	t.uiCommand = winui.RegisterMessage("wifipilot.ui.command")

	if err := t.addIcon(); err != nil {
		return err
	}
	t.drain()
	winui.RunLoop()
	t.removeIcon()
	return nil
}

func (t *windowsTray) SetStatus(s Status) {
	t.mu.Lock()
	t.status = s
	t.ops = append(t.ops, op{kind: opStatus, status: s})
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		winui.PostMessage(hwnd, opMessage, 0, 0)
	}
}

func (t *windowsTray) Notify(title, body string, level Level) {
	t.mu.Lock()
	t.ops = append(t.ops, op{kind: opNotify, title: title, body: body, level: level})
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		winui.PostMessage(hwnd, opMessage, 0, 0)
	}
}

func (t *windowsTray) Post(fn func()) {
	if fn == nil {
		return
	}
	t.mu.Lock()
	t.ops = append(t.ops, op{kind: opFunc, fn: fn})
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		winui.PostMessage(hwnd, opMessage, 0, 0)
	}
}

func (t *windowsTray) Stop() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		winui.PostMessage(hwnd, winui.WMClose, 0, 0)
	}
}

// drain applies the queued operations on the tray thread.
func (t *windowsTray) drain() {
	t.mu.Lock()
	ops := t.ops
	t.ops = nil
	t.mu.Unlock()
	for _, o := range ops {
		switch o.kind {
		case opStatus:
			t.applyStatus(o.status)
		case opNotify:
			t.showBalloon(o.title, o.body, o.level)
		case opFunc:
			if o.fn != nil {
				o.fn()
			}
		}
	}
}

func (t *windowsTray) newNID(flags uint32) notifyIconData {
	return notifyIconData{
		hWnd:             t.hwnd,
		uID:              iconID,
		uFlags:           flags,
		uCallbackMessage: callbackMessage,
	}
}

// notify calls Shell_NotifyIcon, falling back to the shorter structure size
// when the shell rejects the full one.
func (t *windowsTray) notify(cmd uint32, nid *notifyIconData) bool {
	sizes := []uint32{
		uint32(unsafe.Sizeof(*nid)),
		uint32(unsafe.Offsetof(nid.guidItem)),
	}
	for _, size := range sizes {
		nid.cbSize = size
		if r, _, _ := procShellNotifyIconW.Call(uintptr(cmd), uintptr(unsafe.Pointer(nid))); r != 0 {
			return true
		}
	}
	return false
}

func (t *windowsTray) addIcon() error {
	t.mu.Lock()
	status := t.status
	t.mu.Unlock()

	st := stateFor(status)
	nid := t.newNID(nifMessage | nifIcon | nifTip)
	nid.hIcon = t.iconFor(st)
	fillUTF16(nid.szTip[:], tooltipFor(status))
	if !t.notify(nimAdd, &nid) {
		return fmt.Errorf("Shell_NotifyIcon(NIM_ADD) failed")
	}
	t.added = true
	t.iconState = st
	return nil
}

func (t *windowsTray) removeIcon() {
	if !t.added {
		return
	}
	nid := t.newNID(0)
	t.notify(nimDelete, &nid)
	t.added = false
	for st, h := range t.icons {
		winui.DestroyIcon(h)
		delete(t.icons, st)
	}
}

func (t *windowsTray) applyStatus(s Status) {
	st := stateFor(s)
	nid := t.newNID(nifTip)
	fillUTF16(nid.szTip[:], tooltipFor(s))
	if st != t.iconState {
		nid.uFlags |= nifIcon
		nid.hIcon = t.iconFor(st)
	}
	if t.notify(nimModify, &nid) {
		t.iconState = st
	}
}

func (t *windowsTray) showBalloon(title, body string, level Level) {
	nid := t.newNID(nifInfo)
	fillUTF16(nid.szInfoTitle[:], title)
	fillUTF16(nid.szInfo[:], body)
	switch level {
	case LevelWarning:
		nid.dwInfoFlags = niifWarning
	case LevelError:
		nid.dwInfoFlags = niifError
	default:
		nid.dwInfoFlags = niifInfo
	}
	t.notify(nimModify, &nid)
}

func (t *windowsTray) showMenu() {
	hmenu, _, _ := procCreatePopupMenu.Call()
	if hmenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hmenu)

	t.mu.Lock()
	status := t.status
	t.mu.Unlock()

	appendMenu(hmenu, menuStatus, statusLine(status), mfString|mfGrayed)
	appendSeparator(hmenu)
	appendMenu(hmenu, menuTick, "立即评估一次", mfString)
	appendMenu(hmenu, menuConfig, "配置…", mfString)
	appendSeparator(hmenu)
	appendMenu(hmenu, menuQuit, "退出", mfString)

	winui.Foreground(t.hwnd)
	pt := winui.CursorPos()
	cmd, _, _ := procTrackPopupMenu.Call(
		hmenu,
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(uint32(pt.X)), uintptr(uint32(pt.Y)),
		0, t.hwnd, 0,
	)
	// Without this the menu can stay on screen after it loses focus.
	winui.PostMessage(t.hwnd, winui.WMNull, 0, 0)

	switch cmd {
	case menuTick:
		t.handler.Tick()
	case menuConfig:
		t.handler.OpenConfig()
	case menuQuit:
		t.handler.Quit()
	}
}

func appendMenu(hmenu uintptr, id uint32, text string, flags uint32) {
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	procAppendMenuW.Call(hmenu, uintptr(flags), uintptr(id), uintptr(unsafe.Pointer(p)))
}

func appendSeparator(hmenu uintptr) {
	procAppendMenuW.Call(hmenu, mfSeparator, 0, 0)
}

func wndProc(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	activeMu.Lock()
	t := active
	activeMu.Unlock()
	if t == nil {
		return winui.DefProc(hwnd, msg, wparam, lparam)
	}
	switch msg {
	case callbackMessage:
		switch uint32(lparam) {
		case winui.WMLButtonUp, winui.WMRButtonUp, winui.WMContextMenu:
			t.showMenu()
		}
		return 0
	case opMessage:
		t.drain()
		return 0
	case winui.WMClose:
		winui.Destroy(hwnd)
		return 0
	case winui.WMDestroy:
		winui.Quit()
		return 0
	}
	if t.uiCommand != 0 && msg == t.uiCommand {
		// A command from another process, for example "wifipilot ui open".
		switch uint32(wparam) {
		case CommandOpenSettings:
			t.handler.OpenConfig()
		case CommandTick:
			t.handler.Tick()
		case CommandQuit:
			t.handler.Quit()
		case CommandReloadConfig:
			t.handler.ReloadConfig()
		}
		return 0
	}
	if t.taskbarCreated != 0 && msg == t.taskbarCreated {
		// Explorer restarted: put the icon back.
		t.addIcon()
		return 0
	}
	return winui.DefProc(hwnd, msg, wparam, lparam)
}

func fillUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	n := copy(dst[:len(dst)-1], utf16.Encode([]rune(s)))
	dst[n] = 0
}

func healthWord(h policy.Health) string {
	switch h {
	case policy.Healthy:
		return "正常"
	case policy.Degraded:
		return "变慢"
	case policy.Failed:
		return "断网"
	default:
		return "未知"
	}
}

func statusLine(s Status) string {
	switch {
	case s.Suspended:
		return "已挂起（手动接管）"
	case s.SSID == "":
		return "当前：未连接"
	default:
		return "当前：" + s.SSID + "（" + healthWord(s.Health) + "）"
	}
}

func tooltipFor(s Status) string {
	line := "wifipilot — " + statusLine(s)
	if s.Detail != "" {
		line += " · " + s.Detail
	}
	runes := []rune(line)
	if len(runes) > 120 {
		line = string(runes[:120])
	}
	return line
}

func acquireInstance() (func(), bool, error) {
	name, err := syscall.UTF16PtrFromString("Local\\wifipilot.tray.singleton")
	if err != nil {
		return func() {}, false, err
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return func() {}, false, callErr
	}
	handle := syscall.Handle(h)
	// CreateMutexW reports ERROR_ALREADY_EXISTS through the error the call
	// returns. Reading GetLastError afterwards is unreliable: the runtime may
	// run other code between the two calls and reset the thread's last error,
	// which would let a second tray start next to the first one.
	if errno, ok := callErr.(syscall.Errno); ok && errno == syscall.ERROR_ALREADY_EXISTS {
		syscall.CloseHandle(handle)
		return func() {}, true, nil
	}
	return func() { syscall.CloseHandle(handle) }, false, nil
}

// DPIAware reports whether this process opted into per monitor DPI awareness.
func DPIAware() (bool, error) { return winui.DPIAware() }
