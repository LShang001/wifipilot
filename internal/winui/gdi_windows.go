//go:build windows

package winui

import (
	"math"
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procBeginPaint        = user32.NewProc("BeginPaint")
	procEndPaint          = user32.NewProc("EndPaint")
	procInvalidateRect    = user32.NewProc("InvalidateRect")
	procGetClientRect     = user32.NewProc("GetClientRect")
	procMoveWindow        = user32.NewProc("MoveWindow")
	procSetFocus          = user32.NewProc("SetFocus")
	procGetFocus          = user32.NewProc("GetFocus")
	procTrackMouseEvent   = user32.NewProc("TrackMouseEvent")
	procSetTimer          = user32.NewProc("SetTimer")
	procKillTimer         = user32.NewProc("KillTimer")
	procSetCapture        = user32.NewProc("SetCapture")
	procReleaseCapture    = user32.NewProc("ReleaseCapture")
	procSetCursor         = user32.NewProc("SetCursor")
	procSetWindowLongPtrW = user32.NewProc("SetWindowLongPtrW")
	procSetWindowLongW    = user32.NewProc("SetWindowLongW")
	procCallWindowProcW   = user32.NewProc("CallWindowProcW")
	procGetKeyState       = user32.NewProc("GetKeyState")
	procScreenToClient    = user32.NewProc("ScreenToClient")
	procClientToScreen    = user32.NewProc("ClientToScreen")
	procGetWindowRect     = user32.NewProc("GetWindowRect")
	procSetWindowRgn      = user32.NewProc("SetWindowRgn")

	procCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procSetBkMode          = gdi32.NewProc("SetBkMode")
	procSetTextColor       = gdi32.NewProc("SetTextColor")
	procSetBkColor         = gdi32.NewProc("SetBkColor")
	procDrawTextW          = user32.NewProc("DrawTextW")
	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procBitBlt             = gdi32.NewProc("BitBlt")
	procCreateRoundRectRgn = gdi32.NewProc("CreateRoundRectRgn")

	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

// More window messages.
const (
	WMPaint        = 0x000F
	WMSetFocus     = 0x0007
	WMKillFocus    = 0x0008
	WMKeyDown      = 0x0100
	WMKeyUp        = 0x0101
	WMMouseMove    = 0x0200
	WMLButtonDown  = 0x0201
	WMMouseWheel   = 0x020A
	WMEraseBkgnd   = 0x0014
	WMSetCursor    = 0x0020
	WMTimer        = 0x0113
	WMNCHitTest    = 0x0084
	WMCTLColorEdit = 0x0133
	WMMouseLeave   = 0x02A3
)

// Hit test results.
const (
	HTClient  = 1
	HTCaption = 2
)

// Virtual keys.
const (
	VKTab     = 0x09
	VKReturn  = 0x0D
	VKEscape  = 0x1B
	VKSpace   = 0x20
	VKLeft    = 0x25
	VKRight   = 0x27
	VKControl = 0x11
	VKS       = 0x53
)

// DrawText flags.
const (
	DTLeft        = 0x00000000
	DTCenter      = 0x00000001
	DTRight       = 0x00000002
	DTVCenter     = 0x00000004
	DTWordBreak   = 0x00000010
	DTSingleLine  = 0x00000020
	DTCalcRect    = 0x00000400
	DTNoPrefix    = 0x00000800
	DTEndEllipsis = 0x00008000
)

// Cursor ids.
const (
	IDCHand = 32649
)

// Edit notifications.
const (
	ENSetFocus  = 0x0100
	ENKillFocus = 0x0200
	ESCenter    = 0x0001
)

// Rect mirrors RECT.
type Rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// Width returns the width of the rectangle.
func (r Rect) Width() int32 { return r.Right - r.Left }

// Height returns the height of the rectangle.
func (r Rect) Height() int32 { return r.Bottom - r.Top }

// Contains reports whether the point is inside the rectangle.
func (r Rect) Contains(x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

// Inset shrinks the rectangle by n on every side.
func (r Rect) Inset(n int32) Rect {
	return Rect{Left: r.Left + n, Top: r.Top + n, Right: r.Right - n, Bottom: r.Bottom - n}
}

// paintStruct mirrors PAINTSTRUCT.
type paintStruct struct {
	Hdc         uintptr
	Erase       int32
	RcPaint     Rect
	Restore     int32
	IncUpdate   int32
	RgbReserved [32]byte
}

// trackMouseEvent mirrors TRACKMOUSEEVENT.
type trackMouseEvent struct {
	Size      uint32
	Flags     uint32
	Track     uintptr
	HoverTime uint32
}

// RGB packs a colour the way GDI expects it.
func RGB(r, g, b uint32) uint32 { return r | g<<8 | b<<16 }

// Blend mixes two colours: t is 0 for a and 1 for b.
func Blend(a, b uint32, t float64) uint32 {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	mix := func(x, y uint32) uint32 {
		return uint32(float64(x)*(1-t) + float64(y)*t + 0.5)
	}
	return RGB(mix(a&0xFF, b&0xFF), mix((a>>8)&0xFF, (b>>8)&0xFF), mix((a>>16)&0xFF, (b>>16)&0xFF))
}

// SolidBrush creates a solid brush; the caller deletes it.
func SolidBrush(rgb uint32) uintptr {
	h, _, _ := procCreateSolidBrush.Call(uintptr(rgb))
	return h
}

// BeginPaint starts painting and returns the device context.
func BeginPaint(hwnd uintptr) (uintptr, bool) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	return hdc, hdc != 0
}

// EndPaint finishes painting.
func EndPaint(hwnd uintptr) {
	var ps paintStruct
	procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
}

// Invalidate asks for a repaint.
func Invalidate(hwnd uintptr, erase bool) {
	e := uintptr(0)
	if erase {
		e = 1
	}
	procInvalidateRect.Call(hwnd, 0, e)
}

// ClientRect returns the client area of a window.
func ClientRect(hwnd uintptr) Rect {
	var r Rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

// ClientToScreen converts a client point to screen coordinates. Both ends
// stay in the coordinate space this process sees, which is what a caller needs
// when it positions another window of its own from a client rectangle.
func ClientToScreen(hwnd uintptr, pt Point) Point {
	procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt
}

// WindowRect returns the window rectangle in screen coordinates.
func WindowRect(hwnd uintptr) Rect {
	var r Rect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

// RoundCorners clips a window to a rounded rectangle of the given radius. The
// window owns the region afterwards, so the caller must not free it.
func RoundCorners(hwnd uintptr, radius int32) {
	if procCreateRoundRectRgn.Find() != nil || procSetWindowRgn.Find() != nil {
		return
	}
	r := ClientRect(hwnd)
	if r.Width() <= 0 || r.Height() <= 0 {
		return
	}
	hrgn, _, _ := procCreateRoundRectRgn.Call(0, 0,
		uintptr(r.Width()+1), uintptr(r.Height()+1),
		uintptr(radius*2), uintptr(radius*2))
	if hrgn == 0 {
		return
	}
	if ok, _, _ := procSetWindowRgn.Call(hwnd, hrgn, 1); ok == 0 {
		procDeleteObject.Call(hrgn)
	}
}

// MoveTo moves and resizes a window.
func MoveTo(hwnd uintptr, x, y, w, h int, repaint bool) {
	r := uintptr(0)
	if repaint {
		r = 1
	}
	procMoveWindow.Call(hwnd, uintptr(int32(x)), uintptr(int32(y)), uintptr(int32(w)), uintptr(int32(h)), r)
}

// SetFocusTo moves the keyboard focus.
func SetFocusTo(hwnd uintptr) { procSetFocus.Call(hwnd) }

// Focus returns the window that owns the keyboard focus.
func Focus() uintptr {
	h, _, _ := procGetFocus.Call()
	return h
}

// Capture captures the mouse for a window.
func Capture(hwnd uintptr) { procSetCapture.Call(hwnd) }

// ReleaseCapture gives the mouse back.
func ReleaseCapture() { procReleaseCapture.Call() }

// CursorClient returns the cursor position relative to a window.
func CursorClient(hwnd uintptr) Point {
	pt := CursorPos()
	procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt
}

// TrackMouseLeave asks for a WM_MOUSELEAVE when the cursor leaves a window.
func TrackMouseLeave(hwnd uintptr) {
	t := trackMouseEvent{Flags: 0x00000002, Track: hwnd} // TME_LEAVE
	t.Size = uint32(unsafe.Sizeof(t))
	procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
}

// StartTimer starts a timer for a window.
func StartTimer(hwnd uintptr, id int, ms int) { procSetTimer.Call(hwnd, uintptr(id), uintptr(ms), 0) }

// StopTimer stops a timer.
func StopTimer(hwnd uintptr, id int) { procKillTimer.Call(hwnd, uintptr(id)) }

// KeyDown reports whether a virtual key is held.
func KeyDown(vk uintptr) bool {
	r, _, _ := procGetKeyState.Call(vk)
	return int32(r)&0x8000 != 0
}

// SetCursorID shows a system cursor.
func SetCursorID(id uintptr) {
	c, _, _ := procLoadCursorW.Call(0, id)
	if c != 0 {
		procSetCursor.Call(c)
	}
}

// Subclass replaces the window procedure of a window and returns the previous
// one. The caller keeps the previous procedure to forward messages.
func Subclass(hwnd uintptr, proc uintptr) (uintptr, bool) {
	gwl := int32(-4) // GWL_WNDPROC
	if procSetWindowLongPtrW.Find() == nil {
		r, _, _ := procSetWindowLongPtrW.Call(hwnd, uintptr(uint32(gwl)), proc)
		return r, true
	}
	r, _, _ := procSetWindowLongW.Call(hwnd, uintptr(uint32(gwl)), proc)
	return r, r != 0
}

// CallProc forwards a message to a window procedure.
func CallProc(proc uintptr, hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	r, _, _ := procCallWindowProcW.Call(proc, hwnd, uintptr(msg), w, l)
	return r
}

// RegisterClassEx registers a window class with an explicit class style and
// background brush.
func RegisterClassEx(name string, proc uintptr, style uint32, background uintptr) (uint16, error) {
	className, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	hinst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, IDCArrow)
	wc := WndClassEx{
		Style:         style,
		LpfnWndProc:   proc,
		HInstance:     hinst,
		HCursor:       cursor,
		HbrBackground: background,
		LpszClassName: className,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return 0, callErr
	}
	return uint16(atom), nil
}

// UseLightTheme reports whether Windows is in the light theme.
func UseLightTheme() bool {
	key, err := syscall.UTF16PtrFromString("Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize")
	if err != nil {
		return true
	}
	var h uintptr
	const hkeyCurrentUser = 0x80000001
	const keyRead = 0x20019
	r, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(key)), 0, keyRead, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return true
	}
	defer procRegCloseKey.Call(h)
	name, err := syscall.UTF16PtrFromString("AppsUseLightTheme")
	if err != nil {
		return true
	}
	var typ uint32
	var val uint32
	size := uint32(4)
	r, _, _ = procRegQueryValueExW.Call(h, uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&val)), uintptr(unsafe.Pointer(&size)))
	if r != 0 {
		return true
	}
	return val != 0
}

// Theme holds the colours the user interface paints with.
type Theme struct {
	Light       bool
	Window      uint32
	Card        uint32
	CardBorder  uint32
	Text        uint32
	Dim         uint32
	Faint       uint32
	Accent      uint32
	AccentText  uint32
	InputBg     uint32
	InputBorder uint32
	TrackOff    uint32
	TrackOn     uint32
	Knob        uint32
	Hover       uint32
	Pressed     uint32
	Danger      uint32
}

// LightTheme returns the light palette.
func LightTheme() Theme {
	return Theme{
		Light:       true,
		Window:      RGB(243, 244, 246),
		Card:        RGB(255, 255, 255),
		CardBorder:  RGB(228, 230, 234),
		Text:        RGB(26, 29, 33),
		Dim:         RGB(95, 102, 114),
		Faint:       RGB(138, 144, 153),
		Accent:      RGB(47, 111, 237),
		AccentText:  RGB(255, 255, 255),
		InputBg:     RGB(246, 247, 249),
		InputBorder: RGB(213, 217, 223),
		TrackOff:    RGB(196, 201, 209),
		TrackOn:     RGB(47, 111, 237),
		Knob:        RGB(255, 255, 255),
		Hover:       RGB(237, 239, 243),
		Pressed:     RGB(226, 229, 234),
		Danger:      RGB(229, 72, 77),
	}
}

// DarkTheme returns the dark palette.
func DarkTheme() Theme {
	return Theme{
		Light:       false,
		Window:      RGB(27, 28, 31),
		Card:        RGB(36, 38, 42),
		CardBorder:  RGB(50, 53, 59),
		Text:        RGB(236, 238, 241),
		Dim:         RGB(160, 167, 177),
		Faint:       RGB(123, 130, 140),
		Accent:      RGB(76, 141, 255),
		AccentText:  RGB(255, 255, 255),
		InputBg:     RGB(30, 32, 36),
		InputBorder: RGB(58, 62, 69),
		TrackOff:    RGB(74, 79, 87),
		TrackOn:     RGB(76, 141, 255),
		Knob:        RGB(255, 255, 255),
		Hover:       RGB(45, 48, 53),
		Pressed:     RGB(53, 57, 64),
		Danger:      RGB(255, 99, 105),
	}
}

// CurrentTheme returns the palette that matches the system theme. The
// WIFIPILOT_UI_THEME environment variable overrides it with "light" or
// "dark", which is how a screenshot can be taken in the other theme.
func CurrentTheme() Theme {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WIFIPILOT_UI_THEME"))) {
	case "light":
		return LightTheme()
	case "dark":
		return DarkTheme()
	}
	if UseLightTheme() {
		return LightTheme()
	}
	return DarkTheme()
}

// ApplyModernChrome asks the desktop window manager for rounded corners and a
// dark or light frame. Both calls are best effort: older Windows ignores them.
func ApplyModernChrome(hwnd uintptr, dark bool) {
	if procDwmSetWindowAttribute.Find() != nil {
		return
	}
	mode := uint32(0)
	if dark {
		mode = 1
	}
	const dwmwaUseImmersiveDarkMode = 20
	const dwmwaWindowCornerPreference = 33
	const dwmcpRound = 2
	corner := uint32(dwmcpRound)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&mode)), 4)
	procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)
}

var (
	fontMu    sync.Mutex
	fontCache = map[string]uintptr{}
)

// UIFont returns a cached Segoe UI font. px is the height in pixels at 96 DPI
// and weight is the GDI weight (400 regular, 600 semibold).
func UIFont(weight int32, px int) uintptr {
	fontMu.Lock()
	defer fontMu.Unlock()
	key := string(rune(weight)) + "/" + string(rune(px))
	if h, ok := fontCache[key]; ok {
		return h
	}
	face, err := syscall.UTF16PtrFromString("Segoe UI")
	if err != nil {
		return 0
	}
	height := -int32(float64(px*DPI())/96.0 + 0.5)
	h, _, _ := procCreateFontW.Call(
		uintptr(uint32(height)), 0, 0, 0,
		uintptr(weight), 0, 0, 0,
		1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(face)),
	)
	fontCache[key] = h
	return h
}

// Canvas is a 32 bit off screen surface. Shapes are drawn in software so that
// rounded corners are anti-aliased, and text is drawn with GDI on the same
// surface.
type Canvas struct {
	HDC  uintptr
	hbm  uintptr
	prev uintptr
	buf  []byte
	W    int
	H    int
}

// NewCanvas creates a canvas of w by h pixels.
func NewCanvas(w, h int) (*Canvas, bool) {
	if w <= 0 || h <= 0 {
		return nil, false
	}
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, false
	}
	defer procReleaseDC.Call(0, hdcScreen)
	hdc, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if hdc == 0 {
		return nil, false
	}
	bi := BitmapInfoHeader{
		Size:     uint32(unsafe.Sizeof(BitmapInfoHeader{})),
		Width:    int32(w),
		Height:   -int32(h),
		Planes:   1,
		BitCount: 32,
	}
	var bits unsafe.Pointer
	hbm, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		procDeleteDC.Call(hdc)
		return nil, false
	}
	prev, _, _ := procSelectObject.Call(hdc, hbm)
	return &Canvas{
		HDC:  hdc,
		hbm:  hbm,
		prev: prev,
		buf:  unsafe.Slice((*byte)(bits), w*h*4),
		W:    w,
		H:    h,
	}, true
}

// Free releases the canvas.
func (c *Canvas) Free() {
	if c == nil {
		return
	}
	// 幂等：重复释放会把已经归还的 HDC/位图再删一次。
	if c.HDC != 0 {
		procSelectObject.Call(c.HDC, c.prev)
		procDeleteDC.Call(c.HDC)
		c.HDC = 0
	}
	if c.hbm != 0 {
		procDeleteObject.Call(c.hbm)
		c.hbm = 0
	}
	c.prev = 0
	c.buf = nil
}

// Blit copies the canvas to a device context.
func (c *Canvas) Blit(hdc uintptr, x, y int) {
	const srcCopy = 0x00CC0020
	procBitBlt.Call(hdc, uintptr(int32(x)), uintptr(int32(y)),
		uintptr(c.W), uintptr(c.H), c.HDC, 0, 0, srcCopy)
}

// Fill paints the whole canvas.
func (c *Canvas) Fill(rgb uint32) {
	cr, cg, cb := byte(rgb), byte(rgb>>8), byte(rgb>>16)
	for i := 0; i < len(c.buf); i += 4 {
		c.buf[i+0] = cb
		c.buf[i+1] = cg
		c.buf[i+2] = cr
		c.buf[i+3] = 0xFF
	}
}

// blend mixes one pixel with a colour.
func (c *Canvas) blend(i int, r, g, b float64, a float64) {
	if a <= 0 {
		return
	}
	if a > 1 {
		a = 1
	}
	mix := func(dst byte, src float64) byte {
		v := float64(dst)*(1-a) + src*a
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		return byte(v + 0.5)
	}
	c.buf[i+0] = mix(c.buf[i+0], b)
	c.buf[i+1] = mix(c.buf[i+1], g)
	c.buf[i+2] = mix(c.buf[i+2], r)
	c.buf[i+3] = 0xFF
}

// Dot blends a single pixel with a colour.
func (c *Canvas) Dot(x, y int32, rgb uint32, alpha float64) {
	if x < 0 || y < 0 || int(x) >= c.W || int(y) >= c.H || alpha <= 0 {
		return
	}
	c.blend((int(y)*c.W+int(x))*4,
		float64(rgb&0xFF), float64((rgb>>8)&0xFF), float64((rgb>>16)&0xFF), alpha)
}

// SetTextColorFor sets the text colour of a device context.
func SetTextColorFor(hdc uintptr, rgb uint32) { procSetTextColor.Call(hdc, uintptr(rgb)) }

// SetBkColorFor sets the background colour of a device context.
func SetBkColorFor(hdc uintptr, rgb uint32) {
	procSetBkColor.Call(hdc, uintptr(rgb))
}

// DeleteObject releases a GDI object.
func DeleteObject(h uintptr) { procDeleteObject.Call(h) }

// sdRoundRect is the signed distance from a point to a rounded rectangle.
func sdRoundRect(px, py, x0, y0, x1, y1, r float64) float64 {
	cx, cy := (x0+x1)/2, (y0+y1)/2
	hx, hy := (x1-x0)/2-r, (y1-y0)/2-r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	ox := math.Max(dx, 0)
	oy := math.Max(dy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
}

// RoundRect fills a rounded rectangle with an anti-aliased edge. alpha is
// between 0 and 1.
func (c *Canvas) RoundRect(r Rect, radius float64, rgb uint32, alpha float64) {
	x0, y0 := float64(r.Left), float64(r.Top)
	x1, y1 := float64(r.Right), float64(r.Bottom)
	if x1 <= x0 || y1 <= y0 || alpha <= 0 {
		return
	}
	maxR := math.Min(x1-x0, y1-y0) / 2
	if radius > maxR {
		radius = maxR
	}
	if radius < 0 {
		radius = 0
	}
	cr := float64(rgb & 0xFF)
	cg := float64((rgb >> 8) & 0xFF)
	cb := float64((rgb >> 16) & 0xFF)
	from := int(math.Floor(y0))
	to := int(math.Ceil(y1))
	left := int(math.Floor(x0))
	right := int(math.Ceil(x1))
	for py := from; py < to; py++ {
		if py < 0 || py >= c.H {
			continue
		}
		for px := left; px < right; px++ {
			if px < 0 || px >= c.W {
				continue
			}
			d := sdRoundRect(float64(px)+0.5, float64(py)+0.5, x0, y0, x1, y1, radius)
			cov := 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			c.blend((py*c.W+px)*4, cr, cg, cb, cov*alpha)
		}
	}
}

// RoundRectBorder fills a rounded rectangle and draws a border of the given
// width inside it.
func (c *Canvas) RoundRectBorder(r Rect, radius, border float64, borderRGB, fillRGB uint32) {
	c.RoundRect(r, radius, borderRGB, 1)
	b := int32(border + 0.5)
	if b < 1 {
		b = 1
	}
	inner := r.Inset(b)
	if inner.Right <= inner.Left || inner.Bottom <= inner.Top {
		return
	}
	c.RoundRect(inner, radius-border, fillRGB, 1)
}

// Line draws a horizontal or vertical line.
//
// y0 == y1 画水平线，x0 == x1 画竖线。两者都不等时按水平线处理并画在 min(y0, y1)：
// 以前这种调用会静默什么都不画，界面上表现为「分隔线全部消失」。
func (c *Canvas) Line(x0, y0, x1, y1 int32, rgb uint32, alpha float64) {
	if x0 == x1 && y0 != y1 {
		if y1 < y0 {
			y0, y1 = y1, y0
		}
		c.RoundRect(Rect{Left: x0, Top: y0, Right: x0 + 1, Bottom: y1}, 0, rgb, alpha)
		return
	}
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	y := y0
	if y1 < y {
		y = y1
	}
	c.RoundRect(Rect{Left: x0, Top: y, Right: x1, Bottom: y + 1}, 0, rgb, alpha)
}

// Text draws text inside a rectangle. A zero font keeps the current one.
func (c *Canvas) Text(text string, r Rect, font uintptr, rgb uint32, flags uint32) {
	if text == "" {
		return
	}
	if font != 0 {
		procSelectObject.Call(c.HDC, font)
	}
	procSetBkMode.Call(c.HDC, 1) // TRANSPARENT
	procSetTextColor.Call(c.HDC, uintptr(rgb))
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	rect := r
	n := int32(-1)
	procDrawTextW.Call(c.HDC, uintptr(unsafe.Pointer(p)), uintptr(n),
		uintptr(unsafe.Pointer(&rect)), uintptr(flags))
}

// Measure returns the size DrawText needs for the text, wrapped at maxWidth.
func (c *Canvas) Measure(text string, font uintptr, maxWidth int32, flags uint32) Rect {
	rect := Rect{Left: 0, Top: 0, Right: maxWidth, Bottom: 0}
	if text == "" {
		return rect
	}
	if font != 0 {
		procSelectObject.Call(c.HDC, font)
	}
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return rect
	}
	n := int32(-1)
	procDrawTextW.Call(c.HDC, uintptr(unsafe.Pointer(p)), uintptr(n),
		uintptr(unsafe.Pointer(&rect)), uintptr(flags|DTCalcRect))
	return rect
}
