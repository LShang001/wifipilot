//go:build windows

// Package uidbg exposes the running user interface to automation. It lists the
// application's windows, dumps their controls, captures them to a PNG file and
// asks a running tray instance to act. This is the surface an agent uses to
// inspect and drive the UI without a human at the keyboard.
package uidbg

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"wifipilot/internal/winui"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procSendMessageTimeoutW      = user32.NewProc("SendMessageTimeoutW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procShowWindow               = user32.NewProc("ShowWindow")
	procPrintWindow              = user32.NewProc("PrintWindow")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procGetDIBits              = gdi32.NewProc("GetDIBits")

	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
)

const (
	// CommandMessageName is the registered message a running tray listens for.
	CommandMessageName = "wifipilot.ui.command"

	// Commands carried in wParam of that message.
	CommandOpenSettings = 1
	CommandTick         = 2
	CommandQuit         = 3

	hwndBroadcast = 0xFFFF

	wmGetText  = 0x000D
	bmGetCheck = 0x00F0
	bstChecked = 1

	// Flags of SendMessageTimeoutW.
	smtoBlock       = 0x0001
	smtoAbortIfHung = 0x0002

	// msgTimeoutMS bounds how long a message to a window of another
	// process may block the caller.
	msgTimeoutMS = 200

	gwlID = -12

	processQueryLimitedInformation = 0x1000

	srcCopy       = 0x00CC0020
	captureBlt    = 0x40000000
	pwFullContent = 0x00000002
)

// Rect is a window rectangle in screen pixels.
type Rect struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

// Window describes one top level window.
type Window struct {
	Hwnd    uintptr `json:"hwnd"`
	PID     uint32  `json:"pid"`
	Process string  `json:"process"`
	Title   string  `json:"title"`
	Class   string  `json:"class"`
	Visible bool    `json:"visible"`
	Rect    Rect    `json:"rect"`
}

// Control describes one child window.
type Control struct {
	ID      int    `json:"id"`
	Class   string `json:"class"`
	Text    string `json:"text"`
	Visible bool   `json:"visible"`
	Checked bool   `json:"checked"`
	Rect    Rect   `json:"rect"`
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

var (
	cbOnce     sync.Once
	cbEnum     uintptr
	cbChildren uintptr

	enumMu      sync.Mutex
	enumWindows []Window
	enumProcess string
	enumKids    []Control
	enumParent  uintptr
)

// dpiOnce guards the one time DPI opt in. Every rectangle this package
// reports and every pixel it captures has to be in physical screen pixels:
// an unaware process gets scaled values from GetWindowRect and
// GetSystemMetrics, so its coordinates do not match the real screen and its
// screen capture covers only part of it. The call has to happen before the
// first window is created, which holds for every command that reaches here.
var dpiOnce sync.Once

var (
	procSetProcessDpiAwarenessContext       = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetWindowDpiAwarenessContext        = user32.NewProc("GetWindowDpiAwarenessContext")
	procGetAwarenessFromDpiAwarenessContext = user32.NewProc("GetAwarenessFromDpiAwarenessContext")
)

// perMonitorAware is DPI_AWARENESS_PER_MONITOR_AWARE, which is what this
// process becomes once ensureDPIAware has run.
const perMonitorAware = 2

// drawsInOurPixelSpace reports whether the window paints in the same pixel
// space this process sees. PrintWindow paints an unaware window in its own
// logical units, so on a scaled display its content lands in the top left
// corner of a physically sized bitmap and the rest stays black; such windows
// have to be captured from the screen instead.
func drawsInOurPixelSpace(hwnd uintptr) bool {
	if procGetWindowDpiAwarenessContext.Find() != nil || procGetAwarenessFromDpiAwarenessContext.Find() != nil {
		// Older systems: keep the previous behaviour of trying PrintWindow.
		return true
	}
	ctx, _, _ := procGetWindowDpiAwarenessContext.Call(hwnd)
	if ctx == 0 {
		return true
	}
	aw, _, _ := procGetAwarenessFromDpiAwarenessContext.Call(ctx)
	return int32(aw) == perMonitorAware
}

// ensureDPIAware opts the process into per monitor DPI awareness v2.
//
// It does not call winui.MakeDPIAware on purpose: that helper narrows the
// context to 32 bits, so the call fails and the process stays unaware. Fixing
// it there would also make the tray and the settings window render at the
// real DPI instead of being stretched by the system, which is a separate
// change; here only the inspection commands have to see physical pixels.
func ensureDPIAware() {
	dpiOnce.Do(func() {
		if procSetProcessDpiAwarenessContext.Find() != nil {
			return
		}
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is (DPI_AWARENESS_CONTEXT)-4,
		// a pointer sized value, so it has to keep its sign when it becomes a
		// uintptr. Through a uint32 it turns into 0xFFFFFFFC, which the API
		// rejects with ERROR_INVALID_PARAMETER.
		ctx := int32(-4)
		procSetProcessDpiAwarenessContext.Call(uintptr(ctx))
	})
}

// sendTimeout sends a message to a window and waits at most timeoutMS for
// the answer. A window whose thread is busy or hung must not block the caller
// forever, so the call gives up and reports that the message went
// unanswered.
func sendTimeout(hwnd uintptr, msg uint32, w, l uintptr, timeoutMS uint32) (uintptr, bool) {
	// The result of the message arrives in a pointer sized variable.
	res := new(uintptr)
	// The native call takes the flags before the timeout.
	ok, _, _ := procSendMessageTimeoutW.Call(
		hwnd,
		uintptr(msg),
		w,
		l,
		uintptr(smtoBlock|smtoAbortIfHung),
		uintptr(timeoutMS),
		uintptr(unsafe.Pointer(res)),
	)
	runtime.KeepAlive(res)
	if ok == 0 {
		return 0, false
	}
	return *res, true
}

// timedOutBuffers holds the buffers of the WM_GETTEXT calls that ran into
// the timeout. The message can still be answered afterwards and write the
// text into the buffer, so it must not go back to the garbage collector.
var timedOutBuffers [][]uint16

var timedOutMu sync.Mutex

func keepBuffer(buf []uint16) {
	timedOutMu.Lock()
	timedOutBuffers = append(timedOutBuffers, buf)
	timedOutMu.Unlock()
}

// textOf returns the text of a window or control.
//
// WM_GETTEXT is marshalled by the system, so it works across processes, but
// the caller waits until the owning thread handles the message; a window
// whose thread is busy or hung would block the enumeration forever. The
// message therefore carries a timeout, and GetWindowTextW is the fallback:
// it does not send a message to a window of another process, so it never
// blocks.
func textOf(hwnd uintptr) string {
	buf := make([]uint16, 512)
	// WM_GETTEXT takes the number of characters the buffer holds as its
	// wParam, the null terminator included.
	r, ok := sendTimeout(hwnd, wmGetText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), msgTimeoutMS)
	if ok {
		if r > 0 {
			return syscall.UTF16ToString(buf)
		}
	} else {
		// The message may still be answered after the timeout, so the
		// buffer is kept and the fallback gets one of its own.
		keepBuffer(buf)
		buf = make([]uint16, 512)
	}
	buf[0] = 0
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func classOf(hwnd uintptr) string {
	buf := make([]uint16, 256)
	procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

// winRect mirrors the Win32 RECT, whose fields are 32 bit longs. Reading it
// into a struct of Go ints would misalign every field on a 64 bit build.
type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func rectOf(hwnd uintptr) Rect {
	var r winRect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return Rect{Left: int(r.Left), Top: int(r.Top), Right: int(r.Right), Bottom: int(r.Bottom)}
}

func processName(pid uint32) string {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return ""
	}
	return filepath.Base(syscall.UTF16ToString(buf))
}

func enumWindowProc(hwnd, lparam uintptr) uintptr {
	var pid uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	name := processName(pid)
	if enumProcess != "" && !strings.EqualFold(name, enumProcess) {
		return 1
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	enumWindows = append(enumWindows, Window{
		Hwnd:    hwnd,
		PID:     pid,
		Process: name,
		Title:   textOf(hwnd),
		Class:   classOf(hwnd),
		Visible: vis != 0,
		Rect:    rectOf(hwnd),
	})
	return 1
}

func enumChildProc(hwnd, lparam uintptr) uintptr {
	// GWL_ID is negative, so it has to be converted at run time: a constant
	// conversion of -12 to uint32 does not compile.
	gwl := int32(gwlID)
	id, _, _ := procGetWindowLongW.Call(hwnd, uintptr(uint32(gwl)))
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	class := classOf(hwnd)
	checked := false
	if strings.HasPrefix(strings.ToLower(class), "wifipilot.") {
		// 自定义控件用状态消息回答，但同样要带超时：另一个 wifipilot 进程
		// 卡住时无超时的 SendMessage 会把 uidbg 一起挂死。
		v, ok := winui.ControlStateTimeout(hwnd, msgTimeoutMS)
		checked = ok && v == 1
	} else if strings.EqualFold(class, "Button") {
		// A button of another process must not stall the enumeration, so
		// its state is read with a timeout. A button that does not answer
		// counts as unchecked.
		v, ok := sendTimeout(hwnd, bmGetCheck, 0, 0, msgTimeoutMS)
		checked = ok && v == bstChecked
	}
	enumKids = append(enumKids, Control{
		ID:      int(int32(id)),
		Class:   classOf(hwnd),
		Text:    textOf(hwnd),
		Visible: vis != 0,
		Checked: checked,
		Rect:    rectOf(hwnd),
	})
	return 1
}

// Windows lists the top level windows of the given process. An empty process
// name lists every window.
func Windows(process string) ([]Window, error) {
	ensureDPIAware()
	cbOnce.Do(func() {
		cbEnum = syscall.NewCallback(enumWindowProc)
		cbChildren = syscall.NewCallback(enumChildProc)
	})

	enumMu.Lock()
	defer enumMu.Unlock()
	enumWindows = nil
	enumProcess = process
	if _, _, err := procEnumWindows.Call(cbEnum, 0); err != nil && err != syscall.Errno(0) {
		return nil, fmt.Errorf("EnumWindows failed: %w", err)
	}
	out := make([]Window, len(enumWindows))
	copy(out, enumWindows)
	enumWindows = nil
	return out, nil
}

// FindWindow returns the first window of the process whose title contains the
// given substring, case insensitively.
func FindWindow(process, title string) (Window, bool) {
	wins, err := Windows(process)
	if err != nil {
		return Window{}, false
	}
	for _, w := range wins {
		if title == "" || strings.Contains(strings.ToLower(w.Title), strings.ToLower(title)) {
			return w, true
		}
	}
	return Window{}, false
}

// Controls lists the child windows of a window.
func Controls(hwnd uintptr) ([]Control, error) {
	ensureDPIAware()
	cbOnce.Do(func() {
		cbEnum = syscall.NewCallback(enumWindowProc)
		cbChildren = syscall.NewCallback(enumChildProc)
	})

	enumMu.Lock()
	defer enumMu.Unlock()
	enumKids = nil
	enumParent = hwnd
	if _, _, err := procEnumChildWindows.Call(hwnd, cbChildren, 0); err != nil && err != syscall.Errno(0) {
		return nil, fmt.Errorf("EnumChildWindows failed: %w", err)
	}
	out := make([]Control, len(enumKids))
	copy(out, enumKids)
	enumKids = nil
	return out, nil
}

// Broadcast asks every top level window in this session to handle a command.
// The tray window answers it; other windows ignore it.
func Broadcast(command int) error {
	name, err := syscall.UTF16PtrFromString(CommandMessageName)
	if err != nil {
		return err
	}
	msg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(name)))
	if msg == 0 {
		return fmt.Errorf("RegisterWindowMessage(%s) failed", CommandMessageName)
	}
	procPostMessageW.Call(hwndBroadcast, msg, uintptr(command), 0)
	return nil
}

// CaptureWindow writes the window to a PNG file. PrintWindow is tried first so
// the capture also works when the window is covered by another one.
func CaptureWindow(hwnd uintptr, path string) (int, int, error) {
	ensureDPIAware()
	r := rectOf(hwnd)
	w, h := r.Right-r.Left, r.Bottom-r.Top
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("the window has no area to capture")
	}
	procSetForegroundWindow.Call(hwnd)
	procShowWindow.Call(hwnd, 5) // SW_SHOW
	if drawsInOurPixelSpace(hwnd) {
		if err := capture(hwnd, r, w, h, path, true); err == nil {
			return w, h, nil
		}
	}
	if err := capture(hwnd, r, w, h, path, false); err != nil {
		return 0, 0, err
	}
	return w, h, nil
}

// CaptureScreen writes the primary screen to a PNG file.
func CaptureScreen(path string) (int, int, error) {
	ensureDPIAware()
	w, _, _ := procGetSystemMetrics.Call(0) // SM_CXSCREEN
	h, _, _ := procGetSystemMetrics.Call(1) // SM_CYSCREEN
	width, height := int(int32(w)), int(int32(h))
	if width <= 0 || height <= 0 {
		return 0, 0, fmt.Errorf("the screen size is unknown")
	}
	r := Rect{Left: 0, Top: 0, Right: width, Bottom: height}
	if err := capture(0, r, width, height, path, false); err != nil {
		return 0, 0, err
	}
	return width, height, nil
}

var procGetSystemMetrics = user32.NewProc("GetSystemMetrics")

func capture(hwnd uintptr, r Rect, w, h int, path string, usePrint bool) error {
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdcScreen)

	hdcMem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdcMem == 0 {
		return fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(hdcMem)

	hbm, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(w), uintptr(h))
	if hbm == 0 {
		return fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(hbm)

	prev, _, _ := procSelectObject.Call(hdcMem, hbm)
	defer procSelectObject.Call(hdcMem, prev)

	if usePrint {
		ok, _, _ := procPrintWindow.Call(hwnd, hdcMem, pwFullContent)
		if ok == 0 {
			return fmt.Errorf("PrintWindow failed")
		}
	} else {
		ok, _, _ := procBitBlt.Call(hdcMem, 0, 0, uintptr(w), uintptr(h),
			hdcScreen, uintptr(int32(r.Left)), uintptr(int32(r.Top)), srcCopy|captureBlt)
		if ok == 0 {
			return fmt.Errorf("BitBlt failed")
		}
	}

	bi := bitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:    int32(w),
		Height:   -int32(h), // top-down rows
		Planes:   1,
		BitCount: 32,
	}
	buf := make([]byte, w*h*4)
	n, _, _ := procGetDIBits.Call(hdcMem, hbm, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), 0)
	if n == 0 {
		return fmt.Errorf("GetDIBits failed")
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Pix[i*4+0] = buf[i*4+2]
		img.Pix[i*4+1] = buf[i*4+1]
		img.Pix[i*4+2] = buf[i*4+0]
		img.Pix[i*4+3] = 0xFF
	}

	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
