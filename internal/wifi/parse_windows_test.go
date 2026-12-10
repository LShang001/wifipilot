//go:build windows

package wifi

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"wifipilot/internal/policy"
)

func putU32(b []byte, off int, v uint32) {
	binary.LittleEndian.PutUint32(b[off:off+4], v)
}

func putI32(b []byte, off int, v int32) {
	binary.LittleEndian.PutUint32(b[off:off+4], uint32(v))
}

func putSSID(b []byte, lenOff, dataOff int, ssid string) {
	putU32(b, lenOff, uint32(len(ssid)))
	copy(b[dataOff:], ssid)
}

func TestSSIDAt(t *testing.T) {
	b := make([]byte, 600)
	putSSID(b, 520, 524, "ZTE_935A0A_5G")

	if got, ok := ssidAt(b, 520, 524); !ok || got != "ZTE_935A0A_5G" {
		t.Fatalf("ssidAt = %q, %v; want ZTE_935A0A_5G, true", got, ok)
	}
	if _, ok := ssidAt(b, 524, 528); ok {
		t.Fatal("a length field of zero must not parse")
	}
	putU32(b, 520, 33)
	if _, ok := ssidAt(b, 520, 524); ok {
		t.Fatal("a length above 32 must not parse")
	}
	for i := 524; i < 524+32; i++ {
		b[i] = 0
	}
	putU32(b, 520, 4)
	if _, ok := ssidAt(b, 520, 524); ok {
		t.Fatal("an all zero SSID must not parse")
	}
}

func TestPickConnLayoutCurrentWindows(t *testing.T) {
	b := make([]byte, 604)
	putSSID(b, connSSIDLenOff, connSSIDOff, "ZTE_935A0A_5G")
	putU32(b, 568, 10)      // PHY type
	putU32(b, 576, 87)      // signal
	putU32(b, 580, 1153000) // rx
	putU32(b, 584, 1633000) // tx

	l, ok := pickConnLayout(b)
	if !ok {
		t.Fatal("the measured layout must be recognised")
	}
	if l.signal != 576 || l.rx != 580 || l.tx != 584 {
		t.Fatalf("picked %+v; want the offsets 576/580/584", l)
	}
}

func TestPickConnLayoutSDKHeader(t *testing.T) {
	b := make([]byte, 612)
	putSSID(b, connSSIDLenOff, connSSIDOff, "office")
	putU32(b, 564, 8)      // PHY type
	putU32(b, 572, 60)     // signal
	putU32(b, 576, 300000) // rx
	putU32(b, 580, 200000) // tx

	l, ok := pickConnLayout(b)
	if !ok {
		t.Fatal("the SDK header layout must be recognised")
	}
	if l.signal != 572 {
		t.Fatalf("picked signal offset %d; want 572", l.signal)
	}
}

func TestPickConnLayoutRejectsGarbage(t *testing.T) {
	b := make([]byte, 604)
	putSSID(b, connSSIDLenOff, connSSIDOff, "office")
	putU32(b, 568, 2650)    // not a PHY type
	putU32(b, 576, 87)      // signal
	putU32(b, 580, 1153000) // rx
	putU32(b, 584, 1633000) // tx
	if _, ok := pickConnLayout(b); ok {
		t.Fatal("an implausible PHY type must reject the layout")
	}
}

func TestPickNetLayout(t *testing.T) {
	build := func(stride int) []byte {
		buf := make([]byte, stride*2)
		putSSID(buf, netSSIDLenOff, netSSIDOff, "first")
		putSSID(buf[stride:], netSSIDLenOff, netSSIDOff, "second")
		// Signal and flags at the offsets that belong to this stride.
		off := 600
		if stride == 628 {
			off = 604
		}
		putU32(buf, off, 87)
		putU32(buf, stride+off, 42)
		return buf
	}

	buf := build(628)
	l, ok := pickNetLayout(unsafe.Pointer(&buf[0]), 2)
	if !ok {
		t.Fatal("the measured stride must be recognised")
	}
	if l.stride != 628 || l.signal != 604 || l.flags != 620 {
		t.Fatalf("picked %+v; want stride 628 with signal 604 and flags 620", l)
	}

	buf = build(624)
	l, ok = pickNetLayout(unsafe.Pointer(&buf[0]), 2)
	if !ok {
		t.Fatal("the SDK header stride must be recognised")
	}
	if l.stride != 624 {
		t.Fatalf("picked stride %d; want 624", l.stride)
	}

	bad := make([]byte, 628*2)
	if _, ok := pickNetLayout(unsafe.Pointer(&bad[0]), 2); ok {
		t.Fatal("an empty list must not resolve to a layout")
	}
}

func TestBSSEntryAt(t *testing.T) {
	b := make([]byte, 200)
	putSSID(b, bssSSIDLenOff, bssSSIDOff, "ZTE_935A0A_5G")
	copy(b[bssBSSIDOff:], []byte{0x88, 0x9e, 0x96, 0x9b, 0x5a, 0x0a})
	putU32(b, bssTypeOff, 1)
	putU32(b, bssPhyOff, 11)
	putI32(b, bssRSSIOff, -44)
	putU32(b, bssLinkOff, 92)
	putU32(b, bssFreqOff, 5240000)

	ssid, rssi, freq, ok := bssEntryAt(b)
	if !ok {
		t.Fatal("a well formed entry must be recognised")
	}
	if ssid != "ZTE_935A0A_5G" || rssi != -44 || freq != 5240000 {
		t.Fatalf("got %q %d %d; want ZTE_935A0A_5G -44 5240000", ssid, rssi, freq)
	}
	if band := bandFromFrequency(freq); band != policy.Band5 {
		t.Fatalf("band = %v; want %v", band, policy.Band5)
	}

	putI32(b, bssRSSIOff, 44)
	if _, _, _, ok := bssEntryAt(b); ok {
		t.Fatal("a positive RSSI must be rejected")
	}
	putI32(b, bssRSSIOff, -44)

	putU32(b, bssFreqOff, 0)
	if _, _, _, ok := bssEntryAt(b); ok {
		t.Fatal("an unknown frequency must be rejected")
	}
	putU32(b, bssFreqOff, 5240000)

	for i := range b[bssBSSIDOff : bssBSSIDOff+6] {
		b[bssBSSIDOff+i] = 0
	}
	if _, _, _, ok := bssEntryAt(b); ok {
		t.Fatal("a zero BSSID must be rejected")
	}
}

func TestBandFromFrequency(t *testing.T) {
	cases := []struct {
		khz  uint32
		want policy.Band
	}{
		{2412000, policy.Band24},
		{2462000, policy.Band24},
		{5180000, policy.Band5},
		{5240000, policy.Band5},
		{5955000, policy.Band6},
		{6175000, policy.Band6},
		{0, policy.BandUnknown},
		{3000000, policy.BandUnknown},
	}
	for _, c := range cases {
		if got := bandFromFrequency(c.khz); got != c.want {
			t.Fatalf("bandFromFrequency(%d) = %v; want %v", c.khz, got, c.want)
		}
	}
}

func TestParseNetshInterfaces(t *testing.T) {
	// 中文 Windows 的真实形状：键名中文、SSID 里可以带逗号与汉字。
	text := "名称                   : WLAN\n描述                   : Intel(R) Wi-Fi 6E AX211 160MHz\n" +
		"状态                   : 已连接\nSSID                   : 我的网络, 2F\nBSSID                  : aa:bb:cc:dd:ee:ff\n" +
		"信号                   : 87%\n配置文件               : 我的网络, 2F\n\n" +
		"名称                   : WLAN 2\n描述                   : 另一块网卡\nSSID                   : other\n信号                   : 40%\n配置文件               : other\n"

	c := parseNetshInterfaces(text, "Intel")
	if c.SSID != "我的网络, 2F" || c.Signal != 87 || c.Profile != "我的网络, 2F" || !c.Connected {
		t.Fatalf("matched block is wrong: %+v", c)
	}

	// 按描述选中第二块，而不是拿输出里最后出现的 SSID。
	c = parseNetshInterfaces(text, "另一块")
	if c.SSID != "other" || c.Signal != 40 {
		t.Fatalf("second block is wrong: %+v", c)
	}

	// 描述匹配不上时退回第一个真正连着网络的块。
	c = parseNetshInterfaces(text, "不存在的网卡")
	if c.SSID != "我的网络, 2F" {
		t.Fatalf("fallback block is wrong: %+v", c)
	}

	// 英文输出同样认得。
	en := "Name                   : Wi-Fi\nDescription            : Intel(R) AX211\nSSID                   : Home\nSignal                 : 92%\nProfile                : Home\n"
	c = parseNetshInterfaces(en, "Intel")
	if c.SSID != "Home" || c.Signal != 92 {
		t.Fatalf("english output is wrong: %+v", c)
	}

	// 只有断开状态的接口时不能当成已连接。
	c = parseNetshInterfaces("名称 : WLAN\n描述 : Intel(R) AX211\n状态 : 已断开\n", "Intel")
	if c.Connected || c.SSID != "" {
		t.Fatalf("disconnected interface should not be connected: %+v", c)
	}
}