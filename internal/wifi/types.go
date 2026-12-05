package wifi

import "wifipilot/internal/policy"

// AdapterInfo describes one wireless interface.
type AdapterInfo struct {
	Description string
	GUID        string
	State       uint32
}

// Connection describes the current association.
type Connection struct {
	Connected  bool
	SSID       string
	Signal     int
	RxRateKbps uint32
	TxRateKbps uint32
	Profile    string
}

// ScanResult is the outcome of a scan.
type ScanResult struct {
	Networks []policy.Network
	// Visible is false when the operating system refused to list nearby
	// networks (Windows 11 needs the location service for that) and the list
	// was built from saved profiles only. Signal and band are unknown then.
	Visible bool
}

// API is the platform Wi-Fi layer the policy runs on.
type API interface {
	Adapters() ([]AdapterInfo, error)
	Scan() (ScanResult, error)
	Current() (Connection, error)
	Connect(ssid string) error
	Disconnect() error
	Profiles() ([]string, error)
	RadioOn() (bool, error)
	TurnOn() error
}
