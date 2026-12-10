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

	// SSID 本身可以带逗号：从右往左认「true/false」和非负整数，
	// 认不出就整段都算 SSID。
	if got, err := parseNetworks("Home, 2F"); err != nil || got[0].SSID != "Home, 2F" {
		t.Errorf("a comma inside the name = %+v, %v; want SSID \"Home, 2F\"", got, err)
	}
	if got, err := parseNetworks("Home, 2F, 5, false"); err != nil ||
		got[0].SSID != "Home, 2F" || got[0].Priority != 5 || got[0].Enabled {
		t.Errorf("name with a comma plus explicit fields = %+v, %v", got, err)
	}
	// 右边两段认不出来时按名字处理，而不是报错：手写一行带逗号的名字
	// 以前会直接无法保存，比把字段算进名字更糟。
	if got, err := parseNetworks("Home, x"); err != nil || got[0].SSID != "Home, x" {
		t.Errorf("unknown trailing field should be part of the name, got %+v, %v", got, err)
	}
	if _, err := parseNetworks("Home, -1"); err == nil {
		t.Error("a negative priority must be rejected")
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

	// 名字带逗号时也要能原样往返：界面上保存过的行一定带完整的两个字段。
	withComma := []policy.NetworkPolicy{{SSID: "Home, 2F", Priority: 7, Enabled: false}}
	backComma, err := parseNetworks(formatNetworks(withComma))
	if err != nil {
		t.Fatalf("parseNetworks(formatNetworks) with a comma: %v", err)
	}
	if len(backComma) != 1 || backComma[0] != withComma[0] {
		t.Errorf("comma name round trip = %+v; want %+v", backComma, withComma)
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
