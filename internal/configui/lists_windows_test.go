//go:build windows

package configui

import (
	"testing"

	"wifipilot/internal/policy"
	"wifipilot/internal/probe"
)

func TestParseNetworks(t *testing.T) {
	got, err := parseNetworks("Home, 0, true\r\nOffice , 3\r\nGuest\r\n\r\n")
	if err != nil {
		t.Fatalf("parseNetworks: %v", err)
	}
	want := []policy.NetworkPolicy{
		{SSID: "Home", Priority: 0, Enabled: true},
		{SSID: "Office", Priority: 3, Enabled: true},
		{SSID: "Guest", Priority: 0, Enabled: true},
	}
	if len(got) != len(want) {
		t.Fatalf("networks = %d; want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("network %d = %+v; want %+v", i, got[i], want[i])
		}
	}

	if _, err := parseNetworks("Home, x"); err == nil {
		t.Error("a non numeric priority must be rejected")
	}
	if _, err := parseNetworks("Home, -1"); err == nil {
		t.Error("a negative priority must be rejected")
	}
	if _, err := parseNetworks("Home, 0, maybe"); err == nil {
		t.Error("a bad enabled flag must be rejected")
	}
	if _, err := parseNetworks(", 1"); err == nil {
		t.Error("a line without a name must be rejected")
	}
	if v, err := parseNetworks("  \r\n "); err != nil || v != nil {
		t.Errorf("blank input = %v, %v; want nil, nil", v, err)
	}
}

func TestParseProbes(t *testing.T) {
	got, err := parseProbes("http://a/204 | 204\r\nhttp://b/txt | 200 | Hello World\r\nhttp://c/204\r\n")
	if err != nil {
		t.Fatalf("parseProbes: %v", err)
	}
	want := []probe.Endpoint{
		{URL: "http://a/204", Status: 204},
		{URL: "http://b/txt", Status: 200, Body: "Hello World"},
		{URL: "http://c/204"},
	}
	if len(got) != len(want) {
		t.Fatalf("endpoints = %d; want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("endpoint %d = %+v; want %+v", i, got[i], want[i])
		}
	}
	if _, err := parseProbes("http://a | abc"); err == nil {
		t.Error("a non numeric status must be rejected")
	}
	if _, err := parseProbes(" | 204"); err == nil {
		t.Error("a line without an address must be rejected")
	}
}

func TestFormatRoundTrips(t *testing.T) {
	nets := []policy.NetworkPolicy{{SSID: "Home", Priority: 0, Enabled: true}, {SSID: "Office", Priority: 2, Enabled: false}}
	back, err := parseNetworks(formatNetworks(nets))
	if err != nil {
		t.Fatalf("parseNetworks(formatNetworks): %v", err)
	}
	if len(back) != len(nets) || back[1] != nets[1] {
		t.Errorf("networks round trip = %+v; want %+v", back, nets)
	}

	eps := []probe.Endpoint{{URL: "http://a/204", Status: 204}, {URL: "http://b", Status: 200, Body: "ok"}}
	backEps, err := parseProbes(formatProbes(eps))
	if err != nil {
		t.Fatalf("parseProbes(formatProbes): %v", err)
	}
	if len(backEps) != len(eps) || backEps[1] != eps[1] {
		t.Errorf("endpoints round trip = %+v; want %+v", backEps, eps)
	}
}
