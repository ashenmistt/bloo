package client

import (
	"image/color"
	"strconv"
	"strings"
)

// parseHexColor parses "#rrggbb" or "#rgb" into a color.Color, falling
// back to opaque black on any malformed input (config values are
// user-edited TOML, so this must never panic).
func parseHexColor(hex string) color.Color {
	s := strings.TrimPrefix(hex, "#")
	var r, g, b uint8
	switch len(s) {
	case 6:
		r = hexByte(s[0:2])
		g = hexByte(s[2:4])
		b = hexByte(s[4:6])
	case 3:
		r = hexByte(string(s[0]) + string(s[0]))
		g = hexByte(string(s[1]) + string(s[1]))
		b = hexByte(string(s[2]) + string(s[2]))
	}
	return color.RGBA{R: r, G: g, B: b, A: 0xff}
}

func hexByte(s string) uint8 {
	v, err := strconv.ParseUint(s, 16, 8)
	if err != nil {
		return 0
	}
	return uint8(v)
}

func parsePalette(hex [16]string) (ansi [16]color.Color) {
	for i, h := range hex {
		ansi[i] = parseHexColor(h)
	}
	return ansi
}
