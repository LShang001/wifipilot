//go:build !windows

package netif

import "net"

func WatchChanges() (<-chan struct{}, func()) { return nil, func() {} }

// Adapter is one network interface.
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

// List returns every interface the runtime knows about.
func List() ([]Adapter, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := make([]Adapter, 0, len(ifs))
	for _, i := range ifs {
		a := Adapter{
			Index:        uint32(i.Index),
			GUID:         i.Name,
			Description:  i.Name,
			FriendlyName: i.Name,
			Up:           i.Flags&net.FlagUp != 0,
		}
		addrs, _ := i.Addrs()
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				if v4 := ipnet.IP.To4(); v4 != nil {
					a.IPv4 = append(a.IPv4, v4.String())
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// FindByGUID matches by interface name on non-Windows systems.
func FindByGUID(guid string) (Adapter, bool) {
	adapters, err := List()
	if err != nil {
		return Adapter{}, false
	}
	for _, a := range adapters {
		if a.GUID == guid || a.FriendlyName == guid {
			return a, true
		}
	}
	return Adapter{}, false
}

// AnyTunnelUp is always false outside Windows.
func AnyTunnelUp() bool { return false }
