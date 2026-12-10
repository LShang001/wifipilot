//go:build windows

package configui

import (
	"fmt"
	"strconv"
	"strings"

	"wifipilot/internal/config"
	"wifipilot/internal/policy"
	"wifipilot/internal/probe"
	"wifipilot/internal/winui"
)

// List rows are laid out full width: the label on the left, a multi line text
// area on the right with one entry per line.
const (
	listLabelW = 168
	listH      = 64
	listGap    = 12
)

// listSpec is one editable list. Keeping the lists in a text area avoids add
// and remove buttons while still making them editable without the JSON file.
type listSpec struct {
	id    int
	label string
	get   func(config.File) string
	set   func(*config.File, string) error
}

func lists() []listSpec {
	return []listSpec{
		{400, "托管网络列表",
			func(c config.File) string { return formatNetworks(c.Networks) },
			func(c *config.File, s string) error {
				v, err := parseNetworks(s)
				if err != nil {
					return err
				}
				c.Networks = v
				return nil
			}},
		{401, "手机热点关键字",
			func(c config.File) string { return strings.Join(c.HotspotPatterns, "\r\n") },
			func(c *config.File, s string) error { c.HotspotPatterns = parseLines(s); return nil }},
		{402, "计费网络名单",
			func(c config.File) string { return strings.Join(c.Metered, "\r\n") },
			func(c *config.File, s string) error { c.Metered = parseLines(s); return nil }},
		{403, "探测端点",
			func(c config.File) string { return formatProbes(c.Probes) },
			func(c *config.File, s string) error {
				v, err := parseProbes(s)
				if err != nil {
					return err
				}
				c.Probes = v
				return nil
			}},
	}
}

func listByID(id int) (listSpec, bool) {
	for _, l := range lists() {
		if l.id == id {
			return l, true
		}
	}
	return listSpec{}, false
}

// cardOfLists builds the card that holds every editable list.
func cardOfLists(title string, x, y int) card {
	specs := lists()
	full := winW - 2*padX
	inner := full - 2*cardPadX
	h := cardPadTop + cardHeadH + len(specs)*(listH+listGap) - listGap + cardPadBot
	c := card{title: title, rect: lrect{x: x, y: y, w: full, h: h}}
	top := y + cardPadTop + cardHeadH
	for i, s := range specs {
		ry := top + i*(listH+listGap)
		c.rows = append(c.rows, row{
			id:        s.id,
			label:     s.label,
			isList:    true,
			labelRect: lrect{x: x + cardPadX, y: ry + (listH-rowH)/2, w: listLabelW, h: rowH},
			inputRect: lrect{x: x + cardPadX + listLabelW + 12, y: ry, w: inner - listLabelW - 12, h: listH},
		})
	}
	return c
}

// buildList creates the multi line editor of one list row.
func (w *window) buildList(r row, cfg config.File, font uintptr) {
	spec, ok := listByID(r.id)
	if !ok {
		return
	}
	box := r.inputRect
	edit := lrect{x: box.x + 8, y: box.y + 4, w: box.w - 16, h: box.h - 8}
	style := uint32(winui.WSChild | winui.WSVisible | winui.WSTabStop |
		winui.ESMultiline | winui.ESWantReturn | winui.ESAutoVScroll | winui.WSVScroll)
	h, err := winui.CreateWindow("EDIT", spec.get(cfg), style, 0,
		winui.Scale(edit.x), winui.Scale(edit.y), winui.Scale(edit.w), winui.Scale(edit.h),
		w.hwnd, uintptr(spec.id))
	if err != nil || h == 0 {
		return
	}
	winui.SendMessage(h, winui.WMSetFont, font, 1)
	w.lists[spec.id] = h
	w.place(h, edit, false)
	w.hookEdit(h, true)
	w.focusList = append(w.focusList, h)
}

func parseLines(s string) []string {
	var out []string
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func formatNetworks(nets []policy.NetworkPolicy) string {
	lines := make([]string, 0, len(nets))
	for _, n := range nets {
		lines = append(lines, fmt.Sprintf("%s, %d, %t", n.SSID, n.Priority, n.Enabled))
	}
	return strings.Join(lines, "\r\n")
}

// parseNetworks reads one network per line: "ssid, priority, enabled". The
// priority and the enabled flag are optional and default to 0 and true.
//
// 从右往左切：SSID 本身可以带逗号（如「Home, 2F」），从左切会把名字切断、
// 还会把「2F」当优先级解析失败。右边的两个字段按 true/false 与非负整数识别，
// 认不出来就整段都算 SSID。
func parseNetworks(s string) ([]policy.NetworkPolicy, error) {
	var out []policy.NetworkPolicy
	for i, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		n := policy.NetworkPolicy{Priority: 0, Enabled: true}
		rest := line
		if cut := strings.LastIndex(rest, ","); cut >= 0 {
			tail := strings.TrimSpace(rest[cut+1:])
			if on, err := strconv.ParseBool(tail); err == nil {
				n.Enabled = on
				rest = rest[:cut]
				if cut2 := strings.LastIndex(rest, ","); cut2 >= 0 {
					p, err := strconv.Atoi(strings.TrimSpace(rest[cut2+1:]))
					if err != nil || p < 0 {
						return nil, fmt.Errorf("第 %d 行的优先级需要是非负整数", i+1)
					}
					n.Priority = p
					rest = rest[:cut2]
				}
			} else if p, err := strconv.Atoi(tail); err == nil {
				// 只写了优先级，没写启用状态。
				if p < 0 {
					return nil, fmt.Errorf("第 %d 行的优先级需要是非负整数", i+1)
				}
				n.Priority = p
				rest = rest[:cut]
			}
		}
		n.SSID = strings.TrimSpace(rest)
		if n.SSID == "" {
			return nil, fmt.Errorf("第 %d 行缺少网络名称", i+1)
		}
		out = append(out, n)
	}
	return out, nil
}

func formatProbes(eps []probe.Endpoint) string {
	lines := make([]string, 0, len(eps))
	for _, ep := range eps {
		line := ep.URL
		if ep.Status != 0 || ep.Body != "" {
			line += " | " + strconv.Itoa(ep.Status)
		}
		if ep.Body != "" {
			line += " | " + ep.Body
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\r\n")
}

// parseProbes reads one endpoint per line: "url | status | body". The status
// and the body fragment are optional; a status of 0 accepts any 2xx answer.
func parseProbes(s string) ([]probe.Endpoint, error) {
	var out []probe.Endpoint
	for i, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		url := strings.TrimSpace(parts[0])
		if url == "" {
			return nil, fmt.Errorf("第 %d 行缺少地址", i+1)
		}
		ep := probe.Endpoint{URL: url}
		if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
			st, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil || st < 0 {
				return nil, fmt.Errorf("第 %d 行的状态码需要是非负整数，0 表示接受任意 2xx", i+1)
			}
			ep.Status = st
		}
		if len(parts) > 2 {
			ep.Body = strings.TrimSpace(parts[2])
		}
		out = append(out, ep)
	}
	return out, nil
}
