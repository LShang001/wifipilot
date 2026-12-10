//go:build windows

package autostart

import "testing"

// TestQuoteArg 钉住 CommandLineToArgvW 的两条解析规则：
// 引号前的反斜杠成对加倍、结尾反斜杠加倍。写错的话自启项里的路径
// 会被解析成另一个路径，而注册表里的字符串看起来完全正常。
func TestQuoteArg(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", `""`},
		{"wifipilot.exe", "wifipilot.exe"},
		{`C:\Program Files\wifipilot.exe`, `"C:\Program Files\wifipilot.exe"`},
		// 结尾反斜杠：不加倍的话收尾引号被转义，参数会连后面的一起被吞掉。
		{`C:\dir\`, `"C:\dir\\"`},
		{`C:\Program Files\dir\`, `"C:\Program Files\dir\\"`},
		// 引号前面的反斜杠也要加倍（两个反斜杠 + 引号 = 一个反斜杠 + 转义引号）。
		{`a\"b`, `"a\\\"b"`},
	}
	for _, c := range cases {
		if got := quoteArg(c.in); got != c.want {
			t.Errorf("quoteArg(%q) = %s; want %s", c.in, got, c.want)
		}
	}
}
