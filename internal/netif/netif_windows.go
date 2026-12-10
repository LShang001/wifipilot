//go:build windows

package netif

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var (
	iphlpapi                 = syscall.NewLazyDLL("iphlpapi.dll")
	procGetAdaptersAddresses = iphlpapi.NewProc("GetAdaptersAddresses")
	procNotifyInterface      = iphlpapi.NewProc("NotifyIpInterfaceChange")
	procNotifyAddress        = iphlpapi.NewProc("NotifyUnicastIpAddressChange")
	procCancelNotification   = iphlpapi.NewProc("CancelMibChangeNotify2")
	watchers                 sync.Map
	nextWatcher              atomic.Uintptr
	networkChangedCallback   = syscall.NewCallback(networkChanged)
)

const (
	afUnspec            = 0
	gaaFlags            = 0x0002 | 0x0004 | 0x0008 // skip anycast, multicast, DNS servers
	errorBufferOverflow = 111
	ifOperStatusUp      = 1
	ifTypeTunnel        = 131
	ifTypeIEEE80211     = 71
	afInet              = 2
)

func networkChanged(id, _, _ uintptr) uintptr {
	if value, ok := watchers.Load(id); ok {
		select {
		case value.(chan struct{}) <- struct{}{}:
		default:
		}
	}
	return 0
}

// WatchChanges delivers coalesced IPv4 interface and address changes. These
// signals wake the prober; they do not establish Internet reachability.
func WatchChanges() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	id := nextWatcher.Add(1)
	watchers.Store(id, ch)
	var handles []uintptr
	for _, proc := range []*syscall.LazyProc{procNotifyInterface, procNotifyAddress} {
		var handle uintptr
		if code, _, _ := proc.Call(afInet, networkChangedCallback, id, 0, uintptr(unsafe.Pointer(&handle))); code == 0 {
			handles = append(handles, handle)
		}
	}
	return ch, func() {
		watchers.Delete(id)
		for _, handle := range handles {
			procCancelNotification.Call(handle)
		}
	}
}

// Adapter is one network adapter as Windows reports it.
type Adapter struct {
	Index        uint32
	GUID         string
	Description  string
	FriendlyName string
	IPv4         []string
	Up           bool
	Tunnel       bool
	Wireless     bool
}

// socketAddress mirrors SOCKET_ADDRESS: a pointer to a sockaddr plus its length.
// The pointer is typed so that reading it needs no uintptr conversion.
type socketAddress struct {
	lpSockaddr      *sockaddrIn
	iSockaddrLength int32
}

type sockaddrIn struct {
	Family uint16
	Port   uint16
	Addr   [4]byte
	Zero   [8]byte
}

type ipAdapterUnicastAddress struct {
	Length             uint32
	Flags              uint32
	Next               *ipAdapterUnicastAddress
	Address            socketAddress
	PrefixOrigin       uint32
	SuffixOrigin       uint32
	DadState           uint32
	ValidLifetime      uint32
	PreferredLifetime  uint32
	LeaseLifetime      uint32
	OnLinkPrefixLength uint8
}

// ipAdapterAddresses covers the fields up to Luid. The real structure is
// larger on current Windows builds (Length is 448 there), so only the leading
// fields are declared; nothing beyond Luid is read.
type ipAdapterAddresses struct {
	Length                uint32
	IfIndex               uint32
	Next                  *ipAdapterAddresses
	AdapterName           *byte
	FirstUnicastAddress   *ipAdapterUnicastAddress
	FirstAnycastAddress   uintptr
	FirstMulticastAddress uintptr
	FirstDnsServerAddress uintptr
	DnsSuffix             *uint16
	Description           *uint16
	FriendlyName          *uint16
	PhysicalAddress       [8]byte
	PhysicalAddressLength uint32
	Flags                 uint32
	Mtu                   uint32
	IfType                uint32
	OperStatus            uint32
	Ipv6IfIndex           uint32
	ZoneIndices           [16]uint32
	FirstPrefix           uintptr
	TransmitLinkSpeed     uint64
	ReceiveLinkSpeed      uint64
	FirstWanPrefix        uintptr
	Luid                  uint64
}

// List returns every adapter Windows knows about.
func List() ([]Adapter, error) {
	size := uint32(32768)
	var buf []byte
	for attempt := 0; attempt < 4; attempt++ {
		buf = make([]byte, size)
		ret, _, _ := procGetAdaptersAddresses.Call(
			uintptr(afUnspec),
			uintptr(gaaFlags),
			0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
		)
		if ret == 0 {
			return parse(buf), nil
		}
		if ret != errorBufferOverflow {
			return nil, syscall.Errno(ret)
		}
	}
	return nil, errors.New("GetAdaptersAddresses kept reporting a buffer overflow")
}

func parse(buf []byte) []Adapter {
	var out []Adapter
	for p := (*ipAdapterAddresses)(unsafe.Pointer(&buf[0])); p != nil; p = p.Next {
		a := Adapter{
			Index:        p.IfIndex,
			GUID:         byteString(p.AdapterName),
			Description:  utf16String(p.Description),
			FriendlyName: utf16String(p.FriendlyName),
			Up:           p.OperStatus == ifOperStatusUp,
			Tunnel:       p.IfType == ifTypeTunnel,
			Wireless:     p.IfType == ifTypeIEEE80211,
		}
		for u := p.FirstUnicastAddress; u != nil; u = u.Next {
			sa := u.Address.lpSockaddr
			if sa == nil {
				continue
			}
			if sa.Family != afInet {
				continue
			}
			a.IPv4 = append(a.IPv4, net.IPv4(sa.Addr[0], sa.Addr[1], sa.Addr[2], sa.Addr[3]).String())
		}
		out = append(out, a)
	}
	return out
}

func byteString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for q := unsafe.Pointer(p); *(*byte)(q) != 0; q = unsafe.Add(q, 1) {
		n++
	}
	return string(unsafe.Slice(p, n))
}

func utf16String(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for q := unsafe.Pointer(p); *(*uint16)(q) != 0; q = unsafe.Add(q, 2) {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n))
}

// FindByGUID returns the adapter with the given GUID (case-insensitive, with or
// without braces).
func FindByGUID(guid string) (Adapter, bool) {
	want := normalizeGUID(guid)
	adapters, err := List()
	if err != nil {
		return Adapter{}, false
	}
	for _, a := range adapters {
		if normalizeGUID(a.GUID) == want {
			return a, true
		}
	}
	return Adapter{}, false
}

func normalizeGUID(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '{' || c == '}' {
			continue
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

// AnyTunnelUp reports whether a tunnel adapter (VPN, TUN mode proxy) is up.
func AnyTunnelUp() bool {
	adapters, err := List()
	if err != nil {
		return false
	}
	for _, a := range adapters {
		if a.Tunnel && a.Up {
			return true
		}
	}
	return false
}
