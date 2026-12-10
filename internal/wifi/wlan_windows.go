//go:build windows

package wifi

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"wifipilot/internal/netif"
	"wifipilot/internal/policy"
)

var (
	wlanapi                         = syscall.NewLazyDLL("wlanapi.dll")
	procWlanOpenHandle              = wlanapi.NewProc("WlanOpenHandle")
	procWlanCloseHandle             = wlanapi.NewProc("WlanCloseHandle")
	procWlanEnumInterfaces          = wlanapi.NewProc("WlanEnumInterfaces")
	procWlanGetAvailableNetworkList = wlanapi.NewProc("WlanGetAvailableNetworkList")
	procWlanGetNetworkBssList       = wlanapi.NewProc("WlanGetNetworkBssList")
	procWlanGetProfileList          = wlanapi.NewProc("WlanGetProfileList")
	procWlanQueryInterface          = wlanapi.NewProc("WlanQueryInterface")
	procWlanSetInterface            = wlanapi.NewProc("WlanSetInterface")
	procWlanConnect                 = wlanapi.NewProc("WlanConnect")
	procWlanDisconnect              = wlanapi.NewProc("WlanDisconnect")
	procWlanScan                    = wlanapi.NewProc("WlanScan")
	procWlanFreeMemory              = wlanapi.NewProc("WlanFreeMemory")
)

const (
	wlanClientVersion       = 2
	opcodeRadioState        = 4
	opcodeCurrentConnection = 7
	connectionModeProfile   = 0
	bssTypeInfrastructure   = 1
	bssTypeAny              = 3
	interfaceStateConnected = 1
	radioStateOn            = 1
	flagConnected           = 0x00000001

	// WLAN_CONNECTION_ATTRIBUTES. Everything up to and including the SSID sits
	// where the SDK header says it does.
	connStateOff   = 0
	connProfileOff = 8
	connSSIDLenOff = 520
	connSSIDOff    = 524

	// WLAN_AVAILABLE_NETWORK. Same story: the profile name and the SSID are at
	// the documented offsets.
	netProfileOff = 0
	netSSIDLenOff = 512
	netSSIDOff    = 516

	// WLAN_BSS_ENTRY. Verified against a live adapter: SSID length at +0, SSID
	// at +4, BSSID at +40, RSSI at +56 and the centre frequency at +92.
	bssSSIDLenOff = 0
	bssSSIDOff    = 4
	bssBSSIDOff   = 40
	bssTypeOff    = 48
	bssPhyOff     = 52
	bssRSSIOff    = 56
	bssLinkOff    = 60
	bssFreqOff    = 92
	bssNeed       = 96

	activeScanInterval = 30 * time.Second
	activeScanWait     = 2500 * time.Millisecond
	maxBssListBytes    = 1 << 20
)

// connLayout holds the offsets of the fields that follow the SSID in
// WLAN_CONNECTION_ATTRIBUTES. Current Windows builds place them four bytes
// later than the SDK header does, and the buffer Windows returns is not a
// reliable way to tell the two apart, so both layouts are tried and the one
// whose values are plausible wins.
type connLayout struct{ phy, signal, rx, tx int }

// netLayout holds the stride of WLAN_AVAILABLE_NETWORK and the offsets of the
// fields that follow the SSID.
type netLayout struct{ stride, signal, flags int }

var (
	connLayouts = []connLayout{
		{phy: 568, signal: 576, rx: 580, tx: 584}, // current Windows builds
		{phy: 564, signal: 572, rx: 576, tx: 580}, // SDK header layout
	}
	netLayouts = []netLayout{
		{stride: 628, signal: 604, flags: 620}, // current Windows builds
		{stride: 624, signal: 600, flags: 616}, // SDK header layout
	}
)

// Windows implements API with wlanapi.dll. Switching uses WlanConnect, which
// needs neither the location service nor elevation.
type Windows struct {
	// InterfaceMatch selects the wireless interface by a case-insensitive
	// substring of its description. Empty means the first interface.
	InterfaceMatch string

	mu       sync.Mutex
	lastScan time.Time
}

// NewPlatform returns the Wi-Fi layer for this operating system.
func NewPlatform(ifaceMatch string) API { return &Windows{InterfaceMatch: ifaceMatch} }

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func (g guid) String() string {
	return fmt.Sprintf("{%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x}",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1], g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

type interfaceInfo struct {
	GUID        guid
	Description [256]uint16
	State       uint32
}

type interfaceInfoList struct {
	NumberOfItems uint32
	Index         uint32
	Items         [1]interfaceInfo
}

type dot11SSID struct {
	Length uint32
	SSID   [32]byte
}

type profileInfo struct {
	Name  [256]uint16
	Flags uint32
}

type profileInfoList struct {
	NumberOfItems uint32
	Index         uint32
	Items         [1]profileInfo
}

type connectionParameters struct {
	ConnectionMode   uint32
	Profile          *uint16
	Dot11SSID        *dot11SSID
	DesiredBSSIDList uintptr
	BSSIDType        uint32
	Flags            uint32
}

type phyRadioState struct {
	PhyIndex           uint32
	HardwareRadioState uint32
	SoftwareRadioState uint32
}

type radioState struct {
	NumberOfPhys  uint32
	PhyRadioState [1]phyRadioState
}

type session struct {
	handle      uintptr
	guid        guid
	description string
}

func (s *session) close() { procWlanCloseHandle.Call(s.handle, 0) }

func u32(b []byte, off int) uint32 {
	if off < 0 || off+4 > len(b) {
		return 0
	}
	return binary.LittleEndian.Uint32(b[off : off+4])
}

func utf16At(b []byte, off, maxChars int) string {
	if off < 0 || off >= len(b) {
		return ""
	}
	u := make([]uint16, 0, maxChars)
	for i := 0; i < maxChars; i++ {
		p := off + 2*i
		if p+2 > len(b) {
			break
		}
		c := binary.LittleEndian.Uint16(b[p : p+2])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

func utf16ArrayString(a []uint16) string {
	for i, v := range a {
		if v == 0 {
			return syscall.UTF16ToString(a[:i])
		}
	}
	return syscall.UTF16ToString(a)
}

// ssidAt reads a DOT11_SSID at the given offsets and reports whether it looks
// like a real SSID, which is how a wrong layout is detected.
func ssidAt(b []byte, lenOff, dataOff int) (string, bool) {
	n := int(u32(b, lenOff))
	if n <= 0 || n > 32 || dataOff+n > len(b) {
		return "", false
	}
	raw := b[dataOff : dataOff+n]
	allZero := true
	for _, c := range raw {
		if c != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", false
	}
	return string(raw), true
}

func plausibleRate(kbps uint32) bool {
	return kbps == 0 || (kbps >= 1000 && kbps <= 10_000_000)
}

// pickConnLayout returns the layout whose trailing fields hold plausible
// values: a known PHY type, a signal percentage and link rates in kbps.
func pickConnLayout(b []byte) (connLayout, bool) {
	for _, l := range connLayouts {
		if l.tx+4 > len(b) {
			continue
		}
		phy := u32(b, l.phy)
		if phy == 0 || phy > 16 {
			continue
		}
		if u32(b, l.signal) > 100 {
			continue
		}
		if !plausibleRate(u32(b, l.rx)) || !plausibleRate(u32(b, l.tx)) {
			continue
		}
		return l, true
	}
	return connLayout{}, false
}

// netEntryValid reports whether one entry of the available network list
// parses under the given layout.
func netEntryValid(entry []byte, l netLayout) bool {
	if _, valid := ssidAt(entry, netSSIDLenOff, netSSIDOff); !valid {
		return false
	}
	return u32(entry, l.signal) <= 100
}

// pickNetLayout validates a candidate layout on the first entries of the list.
// Only two entries are probed so a wrong stride cannot walk far past the block
// Windows allocated.
func pickNetLayout(base unsafe.Pointer, count int) (netLayout, bool) {
	probe := count
	if probe > 2 {
		probe = 2
	}
	for _, l := range netLayouts {
		need := l.flags + 4
		ok := true
		for i := 0; i < probe; i++ {
			entry := unsafe.Slice((*byte)(unsafe.Add(base, i*l.stride)), need)
			if !netEntryValid(entry, l) {
				ok = false
				break
			}
		}
		if ok {
			return l, true
		}
	}
	return netLayout{}, false
}

func (w *Windows) open() (*session, error) {
	var negotiated uint32
	var handle uintptr
	rc, _, _ := procWlanOpenHandle.Call(
		uintptr(wlanClientVersion), 0,
		uintptr(unsafe.Pointer(&negotiated)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if rc != 0 {
		return nil, fmt.Errorf("WlanOpenHandle failed with code %d", rc)
	}
	var list *interfaceInfoList
	rc, _, _ = procWlanEnumInterfaces.Call(handle, 0, uintptr(unsafe.Pointer(&list)))
	if rc != 0 || list == nil {
		procWlanCloseHandle.Call(handle, 0)
		return nil, fmt.Errorf("WlanEnumInterfaces failed with code %d", rc)
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(list)))
	if list.NumberOfItems == 0 {
		procWlanCloseHandle.Call(handle, 0)
		return nil, errors.New("no wireless interface found")
	}
	base := unsafe.Pointer(&list.Items[0])
	stride := unsafe.Sizeof(list.Items[0])
	want := strings.ToLower(w.InterfaceMatch)
	for i := 0; i < int(list.NumberOfItems); i++ {
		item := (*interfaceInfo)(unsafe.Add(base, uintptr(i)*stride))
		desc := utf16ArrayString(item.Description[:])
		if want != "" && !strings.Contains(strings.ToLower(desc), want) {
			continue
		}
		return &session{handle: handle, guid: item.GUID, description: desc}, nil
	}
	procWlanCloseHandle.Call(handle, 0)
	return nil, fmt.Errorf("no wireless interface matches %q", w.InterfaceMatch)
}

// Adapters lists every wireless interface.
func (w *Windows) Adapters() ([]AdapterInfo, error) {
	var negotiated uint32
	var handle uintptr
	rc, _, _ := procWlanOpenHandle.Call(
		uintptr(wlanClientVersion), 0,
		uintptr(unsafe.Pointer(&negotiated)),
		uintptr(unsafe.Pointer(&handle)),
	)
	if rc != 0 {
		return nil, fmt.Errorf("WlanOpenHandle failed with code %d", rc)
	}
	defer procWlanCloseHandle.Call(handle, 0)

	var list *interfaceInfoList
	rc, _, _ = procWlanEnumInterfaces.Call(handle, 0, uintptr(unsafe.Pointer(&list)))
	if rc != 0 || list == nil {
		return nil, fmt.Errorf("WlanEnumInterfaces failed with code %d", rc)
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(list)))

	base := unsafe.Pointer(&list.Items[0])
	stride := unsafe.Sizeof(list.Items[0])
	out := make([]AdapterInfo, 0, list.NumberOfItems)
	for i := 0; i < int(list.NumberOfItems); i++ {
		item := (*interfaceInfo)(unsafe.Add(base, uintptr(i)*stride))
		out = append(out, AdapterInfo{
			Description: utf16ArrayString(item.Description[:]),
			GUID:        item.GUID.String(),
			State:       item.State,
		})
	}
	return out, nil
}

// queryCurrent returns the raw WLAN_CONNECTION_ATTRIBUTES bytes.
func (s *session) queryCurrent() ([]byte, error) {
	var data unsafe.Pointer
	var size uint32
	rc, _, _ := procWlanQueryInterface.Call(
		s.handle,
		uintptr(unsafe.Pointer(&s.guid)),
		uintptr(opcodeCurrentConnection),
		0,
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&data)),
		0,
	)
	if rc != 0 || data == nil {
		return nil, fmt.Errorf("WlanQueryInterface(current_connection) failed with code %d", rc)
	}
	if size == 0 || size > 4096 {
		procWlanFreeMemory.Call(uintptr(data))
		return nil, fmt.Errorf("WlanQueryInterface(current_connection) returned an implausible size %d", size)
	}
	// Copy before freeing: the caller must never read memory Windows owns.
	out := make([]byte, int(size))
	copy(out, unsafe.Slice((*byte)(data), int(size)))
	procWlanFreeMemory.Call(uintptr(data))
	return out, nil
}

// Scan lists nearby networks. When Windows refuses the scan (the location
// service is off) it falls back to the saved profiles, which is enough for
// failover because switching only ever targets saved profiles.
func (w *Windows) Scan() (ScanResult, error) {
	s, err := w.open()
	if err != nil {
		return ScanResult{}, err
	}
	defer s.close()

	w.maybeTriggerScan(s)

	var list unsafe.Pointer
	rc, _, _ := procWlanGetAvailableNetworkList.Call(
		s.handle,
		uintptr(unsafe.Pointer(&s.guid)),
		0, 0,
		uintptr(unsafe.Pointer(&list)),
	)
	if rc != 0 || list == nil {
		return w.profileFallback()
	}
	defer procWlanFreeMemory.Call(uintptr(list))

	hdr := unsafe.Slice((*byte)(list), 8)
	count := int(binary.LittleEndian.Uint32(hdr[0:4]))
	if count <= 0 || count > 512 {
		return ScanResult{Visible: true}, nil
	}
	base := unsafe.Add(list, 8)
	layout, ok := pickNetLayout(base, count)
	if !ok {
		// An unknown layout: never hand garbage to the policy. Saved profiles
		// are enough to keep failover working.
		return w.profileFallback()
	}

	need := layout.flags + 4
	bySSID := map[string]*policy.Network{}
	order := []string{}
	for i := 0; i < count; i++ {
		entry := unsafe.Slice((*byte)(unsafe.Add(base, i*layout.stride)), need)
		ssid, valid := ssidAt(entry, netSSIDLenOff, netSSIDOff)
		if !valid {
			// The stride stopped matching: keep what parsed so far.
			break
		}
		signal := int(u32(entry, layout.signal))
		if signal > 100 {
			signal = 100
		}
		saved := utf16At(entry, netProfileOff, 256) != ""
		connected := u32(entry, layout.flags)&flagConnected != 0
		if existing, seen := bySSID[ssid]; seen {
			if signal > existing.Signal {
				existing.Signal = signal
			}
			existing.Saved = existing.Saved || saved
			existing.Connected = existing.Connected || connected
			continue
		}
		bySSID[ssid] = &policy.Network{SSID: ssid, Signal: signal, Saved: saved, Connected: connected}
		order = append(order, ssid)
	}

	bands := s.bssBands()
	out := make([]policy.Network, 0, len(order))
	for _, ssid := range order {
		n := bySSID[ssid]
		if band, known := bands[ssid]; known {
			n.Band = band
		}
		out = append(out, *n)
	}
	return ScanResult{Networks: out, Visible: true}, nil
}

// profileFallback reports the saved profiles as the candidate list. Signal and
// band stay unknown, which the policy treats as "no evidence either way".
func (w *Windows) profileFallback() (ScanResult, error) {
	nets, err := w.profilesAsNetworks()
	if err != nil {
		return ScanResult{}, err
	}
	return ScanResult{Networks: nets, Visible: false}, nil
}

// maybeTriggerScan asks the adapter to scan all channels. An associated
// adapter suppresses background scans, so without this the list can stay stuck
// on the current network.
func (w *Windows) maybeTriggerScan(s *session) {
	w.mu.Lock()
	due := time.Since(w.lastScan) > activeScanInterval
	if due {
		w.lastScan = time.Now()
	}
	w.mu.Unlock()
	if !due {
		return
	}
	procWlanScan.Call(s.handle, uintptr(unsafe.Pointer(&s.guid)), 0, 0, 0)
	time.Sleep(activeScanWait)
}

// bssEntryAt recognises a WLAN_BSS_ENTRY at the start of b. The BSS list packs
// variable length information elements, so entries cannot be walked with a
// fixed stride; the fixed part is instead recognised by its own shape inside
// the buffer whose size Windows reports.
func bssEntryAt(b []byte) (ssid string, rssi int32, freq uint32, ok bool) {
	if len(b) < bssNeed {
		return "", 0, 0, false
	}
	n := int(u32(b, bssSSIDLenOff))
	if n < 1 || n > 32 || bssSSIDOff+n > len(b) {
		return "", 0, 0, false
	}
	for _, c := range b[bssSSIDOff : bssSSIDOff+n] {
		if c < 0x20 {
			return "", 0, 0, false
		}
	}
	bssID := b[bssBSSIDOff : bssBSSIDOff+6]
	allZero := true
	for _, c := range bssID {
		if c != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", 0, 0, false
	}
	if t := u32(b, bssTypeOff); t == 0 || t > 2 {
		return "", 0, 0, false
	}
	if u32(b, bssPhyOff) > 16 {
		return "", 0, 0, false
	}
	r := int32(u32(b, bssRSSIOff))
	if r > 0 || r < -120 {
		return "", 0, 0, false
	}
	if u32(b, bssLinkOff) > 100 {
		return "", 0, 0, false
	}
	f := u32(b, bssFreqOff)
	if bandFromFrequency(f) == policy.BandUnknown {
		return "", 0, 0, false
	}
	return string(b[bssSSIDOff : bssSSIDOff+n]), r, f, true
}

// bssBands maps every visible SSID to the band of its strongest access point.
func (s *session) bssBands() map[string]policy.Band {
	out := map[string]policy.Band{}
	best := map[string]int32{}
	// A NULL SSID asks for every network. Filtering by SSID with
	// bSecurityEnabled=FALSE returns nothing on current builds, so the two
	// security settings are tried in turn.
	for _, secured := range []uintptr{1, 0} {
		var list unsafe.Pointer
		rc, _, _ := procWlanGetNetworkBssList.Call(
			s.handle,
			uintptr(unsafe.Pointer(&s.guid)),
			0, // pDot11Ssid = NULL: every network
			uintptr(bssTypeAny),
			secured,
			0,
			uintptr(unsafe.Pointer(&list)),
		)
		if rc != 0 || list == nil {
			continue
		}
		hdr := unsafe.Slice((*byte)(list), 8)
		total := int(binary.LittleEndian.Uint32(hdr[0:4]))
		if total > 8 && total <= maxBssListBytes {
			buf := unsafe.Slice((*byte)(list), total)
			for off := 8; off+bssNeed <= total; off += 4 {
				ssid, rssi, freq, ok := bssEntryAt(buf[off:])
				if !ok {
					continue
				}
				if prev, seen := best[ssid]; seen && prev >= rssi {
					continue
				}
				best[ssid] = rssi
				out[ssid] = bandFromFrequency(freq)
			}
		}
		procWlanFreeMemory.Call(uintptr(list))
		if len(out) > 0 {
			break
		}
	}
	return out
}

func bandFromFrequency(khz uint32) policy.Band {
	switch {
	case khz >= 5925000 && khz <= 7125000:
		return policy.Band6
	case khz >= 4900000 && khz <= 5900000:
		return policy.Band5
	case khz >= 2400000 && khz <= 2500000:
		return policy.Band24
	default:
		return policy.BandUnknown
	}
}

func (w *Windows) profilesAsNetworks() ([]policy.Network, error) {
	profiles, err := w.Profiles()
	if err != nil {
		return nil, err
	}
	cur, _ := w.Current()
	out := make([]policy.Network, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, policy.Network{
			SSID:      p,
			Saved:     true,
			Connected: cur.Connected && cur.SSID == p,
		})
	}
	return out, nil
}

// Current returns the current association, falling back to netsh when
// WlanQueryInterface is refused (location service off) or the returned
// structure cannot be understood.
func (w *Windows) Current() (Connection, error) {
	s, err := w.open()
	if err != nil {
		return Connection{}, err
	}
	defer s.close()

	b, err := s.queryCurrent()
	if err != nil {
		return w.currentViaNetsh()
	}
	if u32(b, connStateOff) != interfaceStateConnected {
		return Connection{Connected: false}, nil
	}
	ssid, ok := ssidAt(b, connSSIDLenOff, connSSIDOff)
	if !ok {
		return w.currentViaNetsh()
	}
	layout, ok := pickConnLayout(b)
	if !ok {
		return w.currentViaNetsh()
	}
	signal := int(u32(b, layout.signal))
	if signal > 100 {
		signal = 100
	}
	return Connection{
		Connected:  true,
		SSID:       ssid,
		Signal:     signal,
		RxRateKbps: u32(b, layout.rx),
		TxRateKbps: u32(b, layout.tx),
		Profile:    utf16At(b, connProfileOff, 256),
	}, nil
}

func (w *Windows) currentViaNetsh() (Connection, error) {
	// 直接起 netsh 有两个坑：中文系统上输出是 OEM 代码页（GBK），按 UTF-8 读会把
	// 中文 SSID 变成乱码；发布进程没有控制台，起子进程会闪黑框。
	cmd := exec.Command("cmd", "/c", "chcp 65001>nul && netsh wlan show interfaces")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return Connection{}, fmt.Errorf("WlanQueryInterface and the netsh fallback both failed: %w", err)
	}
	return parseNetshInterfaces(string(out), w.InterfaceMatch), nil
}

// netshBlock 是一块「接口」输出。
type netshBlock struct {
	desc    string
	ssid    string
	profile string
	signal  int
}

// parseNetshInterfaces 解析 `netsh wlan show interfaces`。
//
// 中文系统的键名是「名称 / 描述 / 信号 / 配置文件」，英文系统是 Name / Description /
// Signal / Profile，两套都认；多网卡时优先选描述匹配 want 的那块，
// 而不是拿输出里最后出现的 SSID。
func parseNetshInterfaces(text, want string) Connection {
	var blocks []netshBlock
	var cur netshBlock
	started := false
	for _, line := range strings.Split(text, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		isName := key == "name" || key == "名称"
		if isName && started {
			blocks = append(blocks, cur)
			cur = netshBlock{}
		}
		if isName {
			started = true
		}
		switch key {
		case "description", "描述":
			cur.desc = val
		case "ssid":
			cur.ssid = val
		case "signal", "信号":
			cur.signal = parsePercent(val)
		case "profile", "配置文件":
			cur.profile = val
		}
	}
	if started {
		blocks = append(blocks, cur)
	}

	pick := -1
	want = strings.ToLower(want)
	for i, b := range blocks {
		if want != "" && strings.Contains(strings.ToLower(b.desc), want) {
			pick = i
			break
		}
	}
	if pick < 0 {
		for i, b := range blocks {
			if b.ssid != "" {
				pick = i
				break
			}
		}
	}
	if pick < 0 && len(blocks) > 0 {
		pick = 0
	}
	if pick < 0 {
		return Connection{}
	}
	b := blocks[pick]
	return Connection{Connected: b.ssid != "", SSID: b.ssid, Signal: b.signal, Profile: b.profile}
}

func parsePercent(s string) int {
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// Profiles lists the saved profiles of the selected interface.
func (w *Windows) Profiles() ([]string, error) {
	s, err := w.open()
	if err != nil {
		return nil, err
	}
	defer s.close()

	var list *profileInfoList
	rc, _, _ := procWlanGetProfileList.Call(s.handle, uintptr(unsafe.Pointer(&s.guid)), 0, uintptr(unsafe.Pointer(&list)))
	if rc != 0 || list == nil {
		return nil, fmt.Errorf("WlanGetProfileList failed with code %d", rc)
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(list)))

	base := unsafe.Pointer(&list.Items[0])
	stride := unsafe.Sizeof(list.Items[0])
	out := make([]string, 0, list.NumberOfItems)
	for i := 0; i < int(list.NumberOfItems); i++ {
		item := (*profileInfo)(unsafe.Add(base, uintptr(i)*stride))
		if name := utf16ArrayString(item.Name[:]); name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

// Connect asks Windows to associate with a saved profile.
func (w *Windows) Connect(ssid string) error {
	s, err := w.open()
	if err != nil {
		return err
	}
	defer s.close()

	profile, err := syscall.UTF16PtrFromString(ssid)
	if err != nil {
		return err
	}
	params := connectionParameters{
		ConnectionMode: connectionModeProfile,
		Profile:        profile,
		BSSIDType:      bssTypeInfrastructure,
	}
	rc, _, _ := procWlanConnect.Call(s.handle, uintptr(unsafe.Pointer(&s.guid)), uintptr(unsafe.Pointer(&params)), 0)
	if rc != 0 {
		return fmt.Errorf("WlanConnect(%q) failed with code %d", ssid, rc)
	}
	return nil
}

// Disconnect drops the current association.
func (w *Windows) Disconnect() error {
	s, err := w.open()
	if err != nil {
		return err
	}
	defer s.close()
	rc, _, _ := procWlanDisconnect.Call(s.handle, uintptr(unsafe.Pointer(&s.guid)), 0)
	if rc != 0 {
		return fmt.Errorf("WlanDisconnect failed with code %d", rc)
	}
	return nil
}

// RadioOn reports whether the Wi-Fi radio is switched on.
func (w *Windows) RadioOn() (bool, error) {
	s, err := w.open()
	if err != nil {
		return false, err
	}
	defer s.close()

	var data unsafe.Pointer
	var size uint32
	rc, _, _ := procWlanQueryInterface.Call(
		s.handle,
		uintptr(unsafe.Pointer(&s.guid)),
		uintptr(opcodeRadioState),
		0,
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&data)),
		0,
	)
	if rc != 0 || data == nil {
		return false, fmt.Errorf("WlanQueryInterface(radio_state) failed with code %d", rc)
	}
	defer procWlanFreeMemory.Call(uintptr(data))

	rs := (*radioState)(data)
	base := unsafe.Pointer(&rs.PhyRadioState[0])
	stride := unsafe.Sizeof(rs.PhyRadioState[0])
	for i := 0; i < int(rs.NumberOfPhys); i++ {
		st := (*phyRadioState)(unsafe.Add(base, uintptr(i)*stride))
		if st.HardwareRadioState == radioStateOn && st.SoftwareRadioState == radioStateOn {
			return true, nil
		}
	}
	return false, nil
}

// TurnOn switches the Wi-Fi radio on. WlanSetInterface is tried first because it
// needs no elevation; netsh is the fallback and needs an elevated process.
func (w *Windows) TurnOn() error {
	s, err := w.open()
	if err != nil {
		return err
	}
	defer s.close()

	st := radioState{NumberOfPhys: 1}
	st.PhyRadioState[0] = phyRadioState{
		PhyIndex:           0,
		HardwareRadioState: radioStateOn,
		SoftwareRadioState: radioStateOn,
	}
	rc, _, _ := procWlanSetInterface.Call(
		s.handle,
		uintptr(unsafe.Pointer(&s.guid)),
		uintptr(opcodeRadioState),
		unsafe.Sizeof(st),
		uintptr(unsafe.Pointer(&st)),
		0,
	)
	if rc == 0 {
		return nil
	}

	name := ""
	if na, ok := netif.FindByGUID(s.guid.String()); ok {
		name = na.FriendlyName
	}
	if name == "" {
		return fmt.Errorf("WlanSetInterface(radio_state) failed with code %d and the interface name is unknown", rc)
	}
	out, nerr := exec.Command("netsh", "interface", "set", "interface", "name="+name, "admin=enabled").CombinedOutput()
	if nerr != nil {
		return fmt.Errorf("WlanSetInterface failed with code %d; netsh could not enable %q (an elevated process may be needed): %v: %s",
			rc, name, nerr, strings.TrimSpace(string(out)))
	}
	return nil
}
