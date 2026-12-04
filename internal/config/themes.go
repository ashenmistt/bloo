package config

// themePreset bundles the colors a named theme controls: the terminal
// background/foreground/16-color palette, the focused/unfocused border
// colors, and the focused border's two-colour gradient (ported from
// each theme's own accent colors, per the request to keep border
// gradients matching the overall theme rather than one fixed color).
type themePreset struct {
	Background, Foreground string
	Palette                [16]string
	FocusedColor            string
	UnfocusedColor          string
	GradientColorA          string
	GradientColorB          string
}

var themePresets = map[string]themePreset{
	"tokyo-night": {
		Background: "#1a1b26",
		Foreground: "#c0caf5",
		Palette: [16]string{
			"#15161e", "#f7768e", "#9ece6a", "#e0af68",
			"#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
			"#414868", "#f7768e", "#9ece6a", "#e0af68",
			"#7aa2f7", "#bb9af7", "#7dcfff", "#c0caf5",
		},
		FocusedColor:   "#7aa2f7",
		UnfocusedColor: "#3b4261",
		GradientColorA: "#7aa2f7",
		GradientColorB: "#bb9af7",
	},
	"catppuccin-mocha": {
		Background: "#1e1e2e",
		Foreground: "#cdd6f4",
		Palette: [16]string{
			"#45475a", "#f38ba8", "#a6e3a1", "#f9e2af",
			"#89b4fa", "#f5c2e7", "#94e2d5", "#bac2de",
			"#585b70", "#f38ba8", "#a6e3a1", "#f9e2af",
			"#89b4fa", "#f5c2e7", "#94e2d5", "#a6adc8",
		},
		FocusedColor:   "#cba6f7",
		UnfocusedColor: "#45475a",
		GradientColorA: "#cba6f7", // mauve
		GradientColorB: "#89b4fa", // blue
	},
	"rose-pine": {
		Background: "#191724",
		Foreground: "#e0def4",
		Palette: [16]string{
			"#26233a", "#eb6f92", "#31748f", "#f6c177",
			"#9ccfd8", "#c4a7e7", "#ebbcba", "#e0def4",
			"#6e6a86", "#eb6f92", "#31748f", "#f6c177",
			"#9ccfd8", "#c4a7e7", "#ebbcba", "#e0def4",
		},
		FocusedColor:   "#c4a7e7",
		UnfocusedColor: "#26233a",
		GradientColorA: "#c4a7e7", // iris
		GradientColorB: "#9ccfd8", // foam
	},
}

// ThemeNames lists the built-in theme presets, for things like a
// config-validation error message or a future picker UI.
func ThemeNames() []string {
	names := make([]string, 0, len(themePresets))
	for name := range themePresets {
		names = append(names, name)
	}
	return names
}

// applyThemePreset overwrites cfg's theme-controlled colors with the
// named preset's. It returns false (and leaves cfg untouched) if name
// isn't a known preset, so callers can fall back safely on a typo'd
// config value.
func applyThemePreset(cfg *Config, name string) bool {
	t, ok := themePresets[name]
	if !ok {
		return false
	}
	cfg.Colors.Background = t.Background
	cfg.Colors.Foreground = t.Foreground
	cfg.Colors.Palette = t.Palette
	cfg.Border.FocusedColor = t.FocusedColor
	cfg.Border.UnfocusedColor = t.UnfocusedColor
	cfg.Border.GradientColorA = t.GradientColorA
	cfg.Border.GradientColorB = t.GradientColorB
	return true
}
