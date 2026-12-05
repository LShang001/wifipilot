//go:build windows

package tray

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"strings"

	"wifipilot/internal/policy"
	"wifipilot/internal/winui"
)

type iconState int

const (
	iconUnknown iconState = iota
	iconHealthy
	iconDegraded
	iconFailed
)

func stateFor(s Status) iconState {
	if s.SSID == "" || s.Suspended {
		return iconUnknown
	}
	switch s.Health {
	case policy.Healthy:
		return iconHealthy
	case policy.Degraded:
		return iconDegraded
	case policy.Failed:
		return iconFailed
	default:
		return iconUnknown
	}
}

func iconColor(st iconState) (r, g, b byte) {
	switch st {
	case iconHealthy:
		return 0x2F, 0xB3, 0x44
	case iconDegraded:
		return 0xE3, 0xA0, 0x08
	case iconFailed:
		return 0xD6, 0x39, 0x39
	default:
		return 0x8A, 0x8F, 0x98
	}
}

// glyph reports whether the unit square point (x, y) belongs to the Wi-Fi mark:
// three arcs above a dot, with y growing downwards.
func glyph(x, y float64) bool {
	dx := x - 0.5
	dy := y - 0.82
	dist := math.Hypot(dx, dy)
	if dist <= 0.09 {
		return true
	}
	ang := math.Atan2(dy, dx)
	if math.Abs(ang+math.Pi/2) > 52*math.Pi/180 {
		return false
	}
	for _, r := range []float64{0.24, 0.42, 0.60} {
		if math.Abs(dist-r) <= 0.055 {
			return true
		}
	}
	return false
}

// renderIcon draws the mark into BGRA pixels and an AND mask.
func renderIcon(st iconState, size int) (pixels, mask []byte) {
	pixels = make([]byte, size*size*4)
	rowBytes := ((size + 31) / 32) * 4
	mask = make([]byte, rowBytes*size)
	r, g, b := iconColor(st)
	const samples = 4
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			cov := 0
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					fx := (float64(x) + (float64(sx)+0.5)/samples) / float64(size)
					fy := (float64(y) + (float64(sy)+0.5)/samples) / float64(size)
					if glyph(fx, fy) {
						cov++
					}
				}
			}
			if cov == 0 {
				continue
			}
			i := (y*size + x) * 4
			pixels[i+0] = b
			pixels[i+1] = g
			pixels[i+2] = r
			pixels[i+3] = byte(cov * 255 / (samples * samples))
		}
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if pixels[(y*size+x)*4+3] == 0 {
				mask[y*rowBytes+x/8] |= 0x80 >> (uint(x) % 8)
			}
		}
	}
	return pixels, mask
}

// IconPNG renders a tray icon state ("healthy", "degraded", "failed" or
// "unknown") to PNG bytes. It is the same drawing the tray uses, so it can be
// inspected without hunting for the icon in the notification area.
func IconPNG(state string, size int) ([]byte, error) {
	var st iconState
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "healthy":
		st = iconHealthy
	case "degraded":
		st = iconDegraded
	case "failed":
		st = iconFailed
	case "", "unknown":
		st = iconUnknown
	default:
		return nil, fmt.Errorf("unknown icon state %q", state)
	}
	if size < 8 {
		size = 16
	}
	if size > 256 {
		size = 256
	}
	pixels, _ := renderIcon(st, size)
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for i := 0; i < size*size; i++ {
		img.Pix[i*4+0] = pixels[i*4+2]
		img.Pix[i*4+1] = pixels[i*4+1]
		img.Pix[i*4+2] = pixels[i*4+0]
		img.Pix[i*4+3] = pixels[i*4+3]
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// iconFor returns the icon handle for a state, creating it once.
func (t *windowsTray) iconFor(st iconState) uintptr {
	if h, ok := t.icons[st]; ok {
		return h
	}
	pixels, mask := renderIcon(st, t.iconSize)
	h, err := winui.CreateIcon(t.iconSize, pixels, mask)
	if err != nil {
		return 0
	}
	t.icons[st] = h
	return h
}
