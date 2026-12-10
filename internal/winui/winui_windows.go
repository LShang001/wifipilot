//go:build windows

// Package winui holds the Win32 helpers shared by the tray icon and the
// configuration window. Everything here must be called on the thread that owns
// the message loop.
package winui

import (
	"errors"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procPeekMessageW                  = user32.NewProc("PeekMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procSendMessageTimeoutW           = user32.NewProc("SendMessageTimeoutW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetDpiForSystem               = user32.NewProc("GetDpiForSystem")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procSetWindowTextW                = user32.NewProc("SetWindowTextW")
	procGetWindowTextW                = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	procIsWindow                      = user32.NewProc("IsWindow")
	procCreateIconIndirect            = user32.NewProc("CreateIconIndirect")
	procDestroyIcon                   = user32.NewProc("DestroyIcon")
	procRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")

	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	procCreateBitmap     = gdi32.NewProc("CreateBitmap")
)

// Window styles.
const (
	WSOverlapped   = 0x00000000
	WSPopup        = 0x80000000
	WSCaption      = 0x00C00000
	WSSysMenu      = 0x00080000
	WSThickFrame   = 0x00040000
	WSMinimizeBox  = 0x00020000
	WSVisible      = 0x10000000
	WSChild        = 0x40000000
	WSTabStop      = 0x00010000
	WSGroup        = 0x00020000
	WSBorder       = 0x00800000
	WSClipSiblings = 0x04000000
	WSClipChildren = 0x02000000

	WSExDlgModalFrame = 0x00000001
	WSExTopMost       = 0x00000008
	WSExToolWindow    = 0x00000080
	WSExAppWindow     = 0x00040000
	WSExTransparent   = 0x00000020
	WSExNoActivate    = 0x08000000
)

// Messages.
const (
	WMNull        = 0x0000
	WMQuit        = 0x0012
	WMCreate      = 0x0001
	WMDestroy     = 0x0002
	WMClose       = 0x0010
	WMCommand     = 0x0111
	WMSetFont     = 0x0030
	WMContextMenu = 0x007B
	WMApp         = 0x8000

	WMLButtonUp     = 0x0202
	WMLButtonDblClk = 0x0203
	WMRButtonUp     = 0x0205
)

// Control styles.
const (
	BSDefPushButton = 0x00000001
	BSCheckBox      = 0x00000002
	BSAutoCheckBox  = 0x00000003

	ESNumber      = 0x00002000
	ESAutoHScroll = 0x00000080
	ESMultiline   = 0x00000004
	ESAutoVScroll = 0x00000040
	ESWantReturn  = 0x00001000
	WSVScroll     = 0x00200000

	SSLeft = 0x00000000

	BMGetCheck = 0x00F0
	BMSetCheck = 0x00F1
	BSTChecked = 1
)

// ShowWindow commands.
const (
	SWHide           = 0
	SWShowNormal     = 1
	SWShowNoActivate = 4
	SWShow           = 5
)

// MessageBox flags and results.
const (
	MBOK              = 0x00000000
	MBOKCancel        = 0x00000001
	MBYesNo           = 0x00000004
	MBIconError       = 0x00000010
	MBIconWarning     = 0x00000030
	MBIconInformation = 0x00000040

	IDOK  = 1
	IDYes = 6
	IDNo  = 7
)

// System metrics and resources.
const (
	SMCXSMICON = 49
	SMYSMICON  = 50

	IDCArrow = 32512

	colorBtnFace = 15
)

// WndClassEx mirrors WNDCLASSEXW.
type WndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

// Msg mirrors MSG.
type Msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      Point
}

// Point mirrors POINT.
type Point struct {
	X int32
	Y int32
}

// BitmapInfoHeader mirrors BITMAPINFOHEADER.
type BitmapInfoHeader struct {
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

// IconInfo mirrors ICONINFO.
type IconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

// RegisterClass registers a window class with the given window procedure.
func RegisterClass(name string, proc uintptr) (uint16, error) {
	className, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	hinst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, IDCArrow)
	wc := WndClassEx{
		Style:         0x0003, // CS_HREDRAW | CS_VREDRAW
		LpfnWndProc:   proc,
		HInstance:     hinst,
		HCursor:       cursor,
		HbrBackground: colorBtnFace + 1,
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return 0, callErr
	}
	return uint16(atom), nil
}

// CreateWindow creates a window or a control. For a control, menu carries the
// control id.
func CreateWindow(class, title string, style, exStyle uint32, x, y, w, h int, parent, menu uintptr) (uintptr, error) {
	className, err := syscall.UTF16PtrFromString(class)
	if err != nil {
		return 0, err
	}
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	hinst, _, _ := procGetModuleHandleW.Call(0)
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(style),
		uintptr(int32(x)), uintptr(int32(y)),
		uintptr(int32(w)), uintptr(int32(h)),
		parent, menu, hinst, 0,
	)
	if hwnd == 0 {
		return 0, callErr
	}
	return hwnd, nil
}

// DefProc forwards a message to the default window procedure.
func DefProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), w, l)
	return r
}

// RunLoop pumps messages until WM_QUIT.
func RunLoop() {
	var msg Msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// Quit asks the message loop to stop.
func Quit() { procPostQuitMessage.Call(0) }

// PumpOnce processes every pending message without blocking. It returns
// false once WM_QUIT has been seen, which lets a caller drive a window from a
// test or from a short lived render-and-capture run.
func PumpOnce() bool {
	for {
		var msg Msg
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 1) // PM_REMOVE
		if r == 0 {
			return true
		}
		if msg.Message == WMQuit {
			return false
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// PostMessage posts a message to a window from any thread.
func PostMessage(hwnd uintptr, msg uint32, w, l uintptr) {
	procPostMessageW.Call(hwnd, uintptr(msg), w, l)
}

// SendMessage sends a message and waits for the result.
func SendMessage(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := procSendMessageW.Call(hwnd, uintptr(msg), w, l)
	return r
}

// SendMessageTimeout 发一条消息，最多等 ms 毫秒。ok 为 false 表示超时或窗口无响应，
// 调用方应按「状态未知」处理，不要当成 0。
//
// 跨进程读窗口状态必须用它：另一个进程卡住时 SendMessage 会把调用方一起挂死。
func SendMessageTimeout(hwnd uintptr, msg uint32, w, l uintptr, ms uint32) (uintptr, bool) {
	const (
		smtBlock        = 0x0001
		smtAbortIfHung  = 0x0002
	)
	var out uintptr
	r, _, _ := procSendMessageTimeoutW.Call(
		hwnd, uintptr(msg), w, l,
		uintptr(smtBlock|smtAbortIfHung), uintptr(ms),
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return 0, false
	}
	return out, true
}

// Show shows or hides a window.
func Show(hwnd uintptr, cmd int32) { procShowWindow.Call(hwnd, uintptr(cmd)) }

// Foreground brings a window to the front.
func Foreground(hwnd uintptr) { procSetForegroundWindow.Call(hwnd) }

// Destroy destroys a window.
func Destroy(hwnd uintptr) { procDestroyWindow.Call(hwnd) }

// IsWindow reports whether the handle still refers to a window.
func IsWindow(hwnd uintptr) bool {
	r, _, _ := procIsWindow.Call(hwnd)
	return r != 0
}

// RegisterMessage registers a system wide message such as TaskbarCreated.
func RegisterMessage(name string) uint32 {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(p)))
	return uint32(r)
}

// SetText replaces the text of a window or control.
func SetText(hwnd uintptr, s string) {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return
	}
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(p)))
}

// GetText reads the text of a window or control.
func GetText(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	buf := make([]uint16, int(n)+2)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

// Checked reports whether a checkbox is ticked.
func Checked(hwnd uintptr) bool {
	return SendMessage(hwnd, BMGetCheck, 0, 0) == BSTChecked
}

// SetChecked ticks or clears a checkbox.
func SetChecked(hwnd uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = BSTChecked
	}
	SendMessage(hwnd, BMSetCheck, v, 0)
}

// MessageBox shows a modal message box and returns the button id.
func MessageBox(hwnd uintptr, title, text string, flags uint32) int {
	tp, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0
	}
	mp, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return 0
	}
	r, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(mp)), uintptr(unsafe.Pointer(tp)), uintptr(flags))
	return int(r)
}

// CursorPos returns the cursor position in screen coordinates.
func CursorPos() Point {
	var pt Point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt
}

var (
	dpiOnce  sync.Once
	dpiValue = 96
	fontOnce sync.Once
	fontH    uintptr

	dpiAwareOnce sync.Once
	dpiAware     bool
	dpiAwareErr  error
)

// DPI returns the system DPI, defaulting to 96.
func DPI() int {
	dpiOnce.Do(func() {
		if procGetDpiForSystem.Find() == nil {
			if v, _, _ := procGetDpiForSystem.Call(); v > 0 {
				dpiValue = int(v)
				return
			}
		}
		dpiValue = 96
	})
	return dpiValue
}

// Scale converts a 96 DPI pixel value to the current DPI.
func Scale(px int) int { return px * DPI() / 96 }

// MakeDPIAware opts the process into per monitor DPI awareness. It must run
// before the first window is created. It reports whether the process is aware
// afterwards, so a silent failure cannot go unnoticed.
func MakeDPIAware() bool {
	dpiAwareOnce.Do(func() {
		if procSetProcessDpiAwarenessContext.Find() != nil {
			dpiAwareErr = errors.New("SetProcessDpiAwarenessContext is not available")
			return
		}
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 is the handle value -4.
		// It has to be sign extended to the full pointer width: passing the
		// truncated 0xFFFFFFFC makes the call fail with ERROR_INVALID_PARAMETER
		// and leaves the process DPI unaware, so Windows stretches every
		// window afterwards. -3 is the older per monitor context, used as a
		// fallback for systems that do not know the v2 value.
		for _, ctx := range []int64{-4, -3} {
			r, _, err := procSetProcessDpiAwarenessContext.Call(uintptr(ctx))
			if r != 0 {
				dpiAware = true
				dpiAwareErr = nil
				return
			}
			dpiAwareErr = err
		}
	})
	return dpiAware
}

// DPIAware reports whether MakeDPIAware succeeded, and why it failed.
func DPIAware() (bool, error) { return dpiAware, dpiAwareErr }

// Font returns the UI font, creating it once.
func Font() uintptr {
	fontOnce.Do(func() {
		face, err := syscall.UTF16PtrFromString("Microsoft YaHei UI")
		if err != nil {
			return
		}
		height := -int32(float64(9*DPI())/72.0 + 0.5)
		h, _, _ := procCreateFontW.Call(
			uintptr(uint32(height)), 0, 0, 0,
			400, 0, 0, 0,
			1, // DEFAULT_CHARSET
			0, // OUT_DEFAULT_PRECIS
			0, // CLIP_DEFAULT_PRECIS
			5, // CLEARTYPE_QUALITY
			0, // DEFAULT_PITCH | FF_DONTCARE
			uintptr(unsafe.Pointer(face)),
		)
		fontH = h
	})
	return fontH
}

// SetFont applies the UI font to a control.
func SetFont(hwnd uintptr) {
	if f := Font(); f != 0 {
		SendMessage(hwnd, WMSetFont, f, 1)
	}
}

// SystemMetric reads one GetSystemMetrics value.
func SystemMetric(index int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(int32(r))
}

// CreateIcon builds an icon from 32 bit BGRA pixels (top-down rows) and an
// AND mask. It returns the icon handle; the caller destroys it.
func CreateIcon(size int, pixels []byte, mask []byte) (uintptr, error) {
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return 0, syscall.EINVAL
	}
	defer procReleaseDC.Call(0, hdc)

	bi := BitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(BitmapInfoHeader{})),
		Width:    int32(size),
		Height:   -int32(size), // top-down
		Planes:   1,
		BitCount: 32,
	}
	var bits unsafe.Pointer
	hbmColor, _, _ := procCreateDIBSection.Call(
		hdc,
		uintptr(unsafe.Pointer(&bi)),
		0, // DIB_RGB_COLORS
		uintptr(unsafe.Pointer(&bits)),
		0, 0,
	)
	if hbmColor == 0 || bits == nil {
		return 0, syscall.EINVAL
	}
	defer procDeleteObject.Call(hbmColor)
	dst := unsafe.Slice((*byte)(bits), size*size*4)
	copy(dst, pixels)

	hbmMask, _, _ := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	if hbmMask == 0 {
		return 0, syscall.EINVAL
	}
	defer procDeleteObject.Call(hbmMask)

	info := IconInfo{FIcon: 1, HbmMask: hbmMask, HbmColor: hbmColor}
	hicon, _, callErr := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&info)))
	if hicon == 0 {
		return 0, callErr
	}
	return hicon, nil
}

// DestroyIcon releases an icon handle.
func DestroyIcon(hicon uintptr) {
	if hicon != 0 {
		procDestroyIcon.Call(hicon)
	}
}
