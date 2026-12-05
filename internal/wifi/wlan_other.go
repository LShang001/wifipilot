//go:build !windows

package wifi

import (
	"errors"

	"wifipilot/internal/policy"
)

// NewPlatform returns the Wi-Fi layer for this operating system.
func NewPlatform(ifaceMatch string) API { return &unsupported{} }

type unsupported struct{}

var errUnsupported = errors.New("the Wi-Fi layer is only implemented for Windows in this build")

func (unsupported) Adapters() ([]AdapterInfo, error) { return nil, errUnsupported }
func (unsupported) Scan() (ScanResult, error)        { return ScanResult{}, errUnsupported }
func (unsupported) Current() (Connection, error)     { return Connection{}, errUnsupported }
func (unsupported) Connect(string) error             { return errUnsupported }
func (unsupported) Disconnect() error                { return errUnsupported }
func (unsupported) Profiles() ([]string, error)      { return nil, errUnsupported }
func (unsupported) RadioOn() (bool, error)           { return false, errUnsupported }
func (unsupported) TurnOn() error                    { return errUnsupported }

var _ = policy.BandUnknown
