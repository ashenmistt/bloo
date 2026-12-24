// Package config loads Bloo's TOML config, applies defaults for
// anything missing (a missing file means defaults throughout), and
// resolves animation event names to concrete bezier curves or springs
// for internal/anim to drive.
package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"

	"bloo/internal/anim"
)

type Font struct {
	Family string
	Size   float64
	// LineHeight multiplies the font's natural line height (ascent +
	// descent + line gap). >1 adds breathing room between rows.
	LineHeight float64
	// InnerPadding is empty space (px) between a pane's border and its
	// first/last row/column of text, on all four sides. Text crammed
	// against the border is what makes a terminal look cheap.
	InnerPadding float64
}

type Gaps struct {
	Inner float64 // px between panes
	Outer float64 // px from window edge
}

type Border struct {
	FocusedWidth        float64
	UnfocusedWidth      float64
	FocusedColor        string // hex, e.g. "#7aa2f7"
	UnfocusedColor      string
	UnfocusedBrightness float64 // 0..1, applied to unfocused pane content
	UnfocusedSaturation float64 // 0..1, applied to unfocused pane content (1 = full color, 0 = grayscale)
	CornerRadius        float64

	// GradientColorA/B are the focused border's two-colour gradient
	// (Hyprland's "borderangle" look). RotationSeconds is how long one
	// full rotation takes; 0 disables rotation (a static angled
	// gradient).
	GradientColorA  string
	GradientColorB  string
	RotationSeconds float64

	// Shadow is a soft drop shadow drawn under each pane in the
	// compositor shader, so panes look like they float.
	ShadowRadius  float64 // px, blur softness
	ShadowOpacity float64 // 0..1
	ShadowOffsetY float64 // px, downward offset

	// FocusPulseMs is how long the glow briefly flares and settles
	// when focus changes to a pane.
	FocusPulseMs int
}

type Colors struct {
	Background string
	Foreground string
	Palette    [16]string // ANSI 0-15

	// WindowOpacity is the alpha (0..1) of the area behind/around panes
	// (ScreenTransparent is set in cmd/bloo) — 0 means fully clear, so
	// only the panes themselves are visible floating over the desktop.
	WindowOpacity float64
	// PaneOpacity is each pane's own overall alpha (0..1) multiplier —
	// border, glow and content all fade together, via a blanket
	// draw-call alpha scale (see client/draw.go's drawWorkspace). It's
	// mainly the pane open/close fade-in/out; it is NOT what makes just
	// the background translucent while text/border/cursor stay crisp —
	// that's BackgroundOpacity.
	PaneOpacity float64
	// BackgroundOpacity is the alpha (0..1) of pane backgrounds and the
	// gaps between/around them specifically — never text, the cursor,
	// borders/glow, or a cell with its own explicitly-set background
	// (an SGR background color always stays opaque; see
	// render.PaneTexture.Render). Baked directly into those background
	// colors rather than applied as a blanket alpha scale like
	// PaneOpacity/WindowOpacity, so it can't affect anything drawn on
	// top of them.
	BackgroundOpacity float64
	// UnfocusedBackgroundOpacity replaces BackgroundOpacity on panes
	// without focus; the two crossfade as focus moves.
	UnfocusedBackgroundOpacity float64
}

// Cursor configures the cursor trail, modelled on kitty's options of the
// same names.
type Cursor struct {
	// TrailMs is how long the cursor must rest before the trail follows
	// it (kitty's cursor_trail). 0 disables the trail.
	TrailMs int
	// TrailDecayFast/Slow are the seconds the leading and trailing
	// corners take to close to 1/1024 of their distance.
	TrailDecayFast float64
	TrailDecaySlow float64
	// TrailThreshold is the move, in cells, that must be exceeded on
	// either axis to start a trail.
	TrailThreshold int
}

type Event struct {
	Curve  string        // name into Animation.Curves, or "" for Spring-only events
	Ms     int           // duration in milliseconds, bezier mode
	Spring *SpringParams // if set, spring mode overrides Curve/Ms
}

type SpringParams struct {
	Stiffness float64
	Damping   float64
}

type Animation struct {
	// Enabled toggles every eased transition in the app (pane open/close
	// pop, layout glides, focus/border/glow fades, workspace slides,
	// ...) on or off. When false, Config.Resolve's results are still
	// computed normally, but every call site that resolves an event and
	// retargets an AnimatedValue funnels through Client.retarget (see
	// client.go), which jumps straight to the target instead of easing
	// into it — so this is the one flag that needs checking, not
	// something every call site special-cases.
	Enabled bool
	Curves  map[string][4]float64
	Events  map[string]Event
	// OpenScale/CloseScale are the pop sizes a pane grows from and
	// shrinks to (Hyprland's "popin 87%").
	OpenScale  float64
	CloseScale float64
}

type Config struct {
	Theme     string // one of ThemeNames(); unknown values are ignored (keep defaults)
	Font      Font
	Gaps      Gaps
	Border    Border
	Colors    Colors
	Cursor    Cursor
	Animation Animation
	Keybinds  map[string]string // action name -> key chord override, e.g. "new_pane" -> "cmd+enter"
}

// Animation event names. Open/close drive a pane's scale and
// open_fade/close_fade its alpha, separately, as Hyprland splits
// windowsIn/windowsOut from fadeIn/fadeOut. Move is every other pane
// making room.
const (
	EventOpen      = "open"
	EventOpenFade  = "open_fade"
	EventClose     = "close"
	EventCloseFade = "close_fade"
	EventMove      = "move"
	EventFocus     = "focus"
	EventSwap      = "swap"
	EventResize    = "resize"
	EventZoom      = "zoom"
	EventWorkspace = "workspace"
)

// easySpring is Hyprland's default window spring: about 2% overshoot,
// settled in roughly 400ms.
func easySpring() *SpringParams {
	return &SpringParams{Stiffness: 238.1191, Damping: 24.21279333}
}

// glideSpring is easySpring with overshoot cut to 0.2%: a tiled pane that
// overshoots like a floating one gets clipped by the window edge.
func glideSpring() *SpringParams {
	return &SpringParams{Stiffness: 238.1191, Damping: 27.8}
}

// Default returns Bloo's built-in defaults, used whenever the config
// file is missing or a key is unset within it.
func Default() *Config {
	cfg := &Config{
		Theme: "tokyo-night",
		Font: Font{
			Family: "JetBrains Mono",
			Size:   13,
			// JetBrains Mono's own metrics already include generous line
			// spacing; 1.2 on top of that was double-applying it.
			LineHeight:   1.0,
			InnerPadding: 11,
		},
		Gaps: Gaps{Inner: 6, Outer: 12},
		Border: Border{
			FocusedWidth:        2,
			UnfocusedWidth:      1,
			UnfocusedBrightness: 0.9,
			UnfocusedSaturation: 0.7,
			CornerRadius:        10,
			RotationSeconds:     10,
			ShadowRadius:        24,
			ShadowOpacity:       0.35,
			ShadowOffsetY:       4,
			FocusPulseMs:        200,
		},
		Colors: Colors{
			// App chrome is fully clear: only the panes themselves
			// float over the desktop. Panes get their own frosted
			// "glass" look via BackgroundOpacity instead.
			WindowOpacity:     0,
			PaneOpacity:       1,
			BackgroundOpacity: 0.72,

			UnfocusedBackgroundOpacity: 0.62,
		},
		Cursor: Cursor{
			TrailMs:        3,
			TrailDecayFast: 0.1,
			TrailDecaySlow: 0.4,
			TrailThreshold: 2,
		},
		Animation: Animation{
			Enabled: true,
			// Curves and the "easy" spring are Hyprland's defaults.
			Curves: map[string][4]float64{
				"snappy":        {0.23, 1.0, 0.32, 1.0},
				"bouncy":        {0.05, 0.9, 0.1, 1.05},
				"easeOutQuint":  {0.23, 1.0, 0.32, 1.0},
				"easeInOut":     {0.65, 0.05, 0.36, 1.0},
				"linear":        {0, 0, 1, 1},
				"almost_linear": {0.5, 0.5, 0.75, 1.0},
			},
			Events: map[string]Event{
				EventOpen:      {Spring: easySpring()},
				EventOpenFade:  {Curve: "almost_linear", Ms: 200},
				EventClose:     {Curve: "easeInOut", Ms: 260},
				EventCloseFade: {Curve: "almost_linear", Ms: 240},
				EventMove:      {Spring: glideSpring()},
				EventFocus:     {Curve: "easeOutQuint", Ms: 400},
				EventSwap:      {Spring: glideSpring()},
				EventResize:    {Spring: glideSpring()},
				EventZoom:      {Spring: glideSpring()},
				EventWorkspace: {Spring: easySpring()},
			},
			OpenScale:  0.87,
			CloseScale: 0.87,
		},
		Keybinds: map[string]string{},
	}
	applyThemePreset(cfg, cfg.Theme)
	return cfg
}

// DefaultPath returns ~/.config/bloo/config.toml.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "bloo", "config.toml"), nil
}

// rawConfig mirrors Config but with pointers on every leaf scalar, so
// Load can tell "absent from the TOML file" (nil) apart from "explicitly
// zero" and merge accordingly. Map fields (Curves, Events, Keybinds) are
// merged key-by-key.
type rawConfig struct {
	Theme     *string           `toml:"theme"`
	Font      *rawFont          `toml:"font"`
	Gaps      *rawGaps          `toml:"gaps"`
	Border    *rawBorder        `toml:"border"`
	Colors    *rawColors        `toml:"colors"`
	Cursor    *rawCursor        `toml:"cursor"`
	Animation *rawAnimation     `toml:"animation"`
	Keybinds  map[string]string `toml:"keybinds"`
}

type rawFont struct {
	Family       *string  `toml:"family"`
	Size         *float64 `toml:"size"`
	LineHeight   *float64 `toml:"line_height"`
	InnerPadding *float64 `toml:"inner_padding"`
}

type rawGaps struct {
	Inner *float64 `toml:"inner"`
	Outer *float64 `toml:"outer"`
}

type rawBorder struct {
	FocusedWidth        *float64 `toml:"focused_width"`
	UnfocusedWidth      *float64 `toml:"unfocused_width"`
	FocusedColor        *string  `toml:"focused_color"`
	UnfocusedColor      *string  `toml:"unfocused_color"`
	UnfocusedBrightness *float64 `toml:"unfocused_brightness"`
	UnfocusedSaturation *float64 `toml:"unfocused_saturation"`
	CornerRadius        *float64 `toml:"corner_radius"`
	GradientColorA      *string  `toml:"gradient_color_a"`
	GradientColorB      *string  `toml:"gradient_color_b"`
	RotationSeconds     *float64 `toml:"rotation_seconds"`
	ShadowRadius        *float64 `toml:"shadow_radius"`
	ShadowOpacity       *float64 `toml:"shadow_opacity"`
	ShadowOffsetY       *float64 `toml:"shadow_offset_y"`
	FocusPulseMs        *int     `toml:"focus_pulse_ms"`
}

type rawColors struct {
	Background        *string     `toml:"background"`
	Foreground        *string     `toml:"foreground"`
	Palette           *[16]string `toml:"palette"`
	WindowOpacity     *float64    `toml:"window_opacity"`
	PaneOpacity       *float64    `toml:"pane_opacity"`
	BackgroundOpacity *float64    `toml:"background_opacity"`

	UnfocusedBackgroundOpacity *float64 `toml:"unfocused_background_opacity"`
}

type rawCursor struct {
	TrailMs        *int     `toml:"trail"`
	TrailDecayFast *float64 `toml:"trail_decay_fast"`
	TrailDecaySlow *float64 `toml:"trail_decay_slow"`
	TrailThreshold *int     `toml:"trail_start_threshold"`
}

type rawAnimation struct {
	Enabled *bool                 `toml:"enabled"`
	Curves  map[string][4]float64 `toml:"curves"`
	Events  map[string]rawEvent   `toml:"events"`

	OpenScale  *float64 `toml:"open_scale"`
	CloseScale *float64 `toml:"close_scale"`
}

type rawEvent struct {
	Curve  *string       `toml:"curve"`
	Ms     *int          `toml:"ms"`
	Spring *SpringParams `toml:"spring"`
}

// Load reads path and merges it onto Default(). A missing file is not an
// error: it simply means defaults throughout.
func Load(path string) (*Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}
	var raw rawConfig
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return nil, fmt.Errorf("config: parsing %s: %w", path, err)
	}
	// Apply a theme switch first, so explicit [colors]/[border] fields
	// below it in the file still win over whatever the theme set.
	if raw.Theme != nil && *raw.Theme != cfg.Theme {
		if applyThemePreset(cfg, *raw.Theme) {
			cfg.Theme = *raw.Theme
		}
	}
	applyRaw(cfg, &raw)
	return cfg, nil
}

func applyRaw(cfg *Config, raw *rawConfig) {
	if raw.Font != nil {
		if raw.Font.Family != nil {
			cfg.Font.Family = *raw.Font.Family
		}
		if raw.Font.Size != nil {
			cfg.Font.Size = *raw.Font.Size
		}
		if raw.Font.LineHeight != nil {
			cfg.Font.LineHeight = *raw.Font.LineHeight
		}
		if raw.Font.InnerPadding != nil {
			cfg.Font.InnerPadding = *raw.Font.InnerPadding
		}
	}
	if raw.Gaps != nil {
		if raw.Gaps.Inner != nil {
			cfg.Gaps.Inner = *raw.Gaps.Inner
		}
		if raw.Gaps.Outer != nil {
			cfg.Gaps.Outer = *raw.Gaps.Outer
		}
	}
	if raw.Border != nil {
		b := raw.Border
		if b.FocusedWidth != nil {
			cfg.Border.FocusedWidth = *b.FocusedWidth
		}
		if b.UnfocusedWidth != nil {
			cfg.Border.UnfocusedWidth = *b.UnfocusedWidth
		}
		if b.FocusedColor != nil {
			cfg.Border.FocusedColor = *b.FocusedColor
		}
		if b.UnfocusedColor != nil {
			cfg.Border.UnfocusedColor = *b.UnfocusedColor
		}
		if b.UnfocusedBrightness != nil {
			cfg.Border.UnfocusedBrightness = *b.UnfocusedBrightness
		}
		if b.CornerRadius != nil {
			cfg.Border.CornerRadius = *b.CornerRadius
		}
		if b.UnfocusedSaturation != nil {
			cfg.Border.UnfocusedSaturation = *b.UnfocusedSaturation
		}
		if b.GradientColorA != nil {
			cfg.Border.GradientColorA = *b.GradientColorA
		}
		if b.GradientColorB != nil {
			cfg.Border.GradientColorB = *b.GradientColorB
		}
		if b.RotationSeconds != nil {
			cfg.Border.RotationSeconds = *b.RotationSeconds
		}
		if b.ShadowRadius != nil {
			cfg.Border.ShadowRadius = *b.ShadowRadius
		}
		if b.ShadowOpacity != nil {
			cfg.Border.ShadowOpacity = *b.ShadowOpacity
		}
		if b.ShadowOffsetY != nil {
			cfg.Border.ShadowOffsetY = *b.ShadowOffsetY
		}
		if b.FocusPulseMs != nil {
			cfg.Border.FocusPulseMs = *b.FocusPulseMs
		}
	}
	if raw.Colors != nil {
		c := raw.Colors
		if c.Background != nil {
			cfg.Colors.Background = *c.Background
		}
		if c.Foreground != nil {
			cfg.Colors.Foreground = *c.Foreground
		}
		if c.Palette != nil {
			cfg.Colors.Palette = *c.Palette
		}
		if c.WindowOpacity != nil {
			cfg.Colors.WindowOpacity = *c.WindowOpacity
		}
		if c.PaneOpacity != nil {
			cfg.Colors.PaneOpacity = *c.PaneOpacity
		}
		if c.BackgroundOpacity != nil {
			cfg.Colors.BackgroundOpacity = *c.BackgroundOpacity
			// Setting only the one key means "all panes", not "just the
			// focused one".
			cfg.Colors.UnfocusedBackgroundOpacity = *c.BackgroundOpacity
		}
		if c.UnfocusedBackgroundOpacity != nil {
			cfg.Colors.UnfocusedBackgroundOpacity = *c.UnfocusedBackgroundOpacity
		}
	}
	if raw.Cursor != nil {
		c := raw.Cursor
		if c.TrailMs != nil {
			cfg.Cursor.TrailMs = *c.TrailMs
		}
		if c.TrailDecayFast != nil {
			cfg.Cursor.TrailDecayFast = *c.TrailDecayFast
		}
		if c.TrailDecaySlow != nil {
			cfg.Cursor.TrailDecaySlow = *c.TrailDecaySlow
		}
		if c.TrailThreshold != nil {
			cfg.Cursor.TrailThreshold = *c.TrailThreshold
		}
	}
	if raw.Animation != nil {
		if raw.Animation.Enabled != nil {
			cfg.Animation.Enabled = *raw.Animation.Enabled
		}
		if raw.Animation.OpenScale != nil {
			cfg.Animation.OpenScale = *raw.Animation.OpenScale
		}
		if raw.Animation.CloseScale != nil {
			cfg.Animation.CloseScale = *raw.Animation.CloseScale
		}
		maps.Copy(cfg.Animation.Curves, raw.Animation.Curves)
		for name, ev := range raw.Animation.Events {
			merged := cfg.Animation.Events[name]
			// Naming a curve or duration opts out of a default spring,
			// which would otherwise silently win in Resolve.
			if ev.Curve != nil {
				merged.Curve = *ev.Curve
				merged.Spring = nil
			}
			if ev.Ms != nil {
				merged.Ms = *ev.Ms
				merged.Spring = nil
			}
			if merged.Spring == nil && ev.Spring == nil && merged.Ms == 0 && ev.Ms == nil {
				merged.Ms = 250
			}
			if ev.Spring != nil {
				merged.Spring = ev.Spring
			}
			cfg.Animation.Events[name] = merged
		}
	}
	maps.Copy(cfg.Keybinds, raw.Keybinds)
}

// EventSpec is the resolved, ready-to-use form of an Event: either a
// bezier curve with a duration, or a spring.
type EventSpec struct {
	UseSpring bool
	Spring    anim.Spring
	Curve     anim.Bezier
	Duration  time.Duration
}

// Resolve looks up an animation event by name (one of the Event*
// constants) and resolves its curve name against Animation.Curves. If
// the event or curve is unknown, it falls back to anim.Snappy at 200ms so
// a typo in config never breaks animation entirely.
func (c *Config) Resolve(eventName string) EventSpec {
	ev, ok := c.Animation.Events[eventName]
	if !ok {
		return EventSpec{Curve: anim.Snappy, Duration: 200 * time.Millisecond}
	}
	if ev.Spring != nil {
		return EventSpec{
			UseSpring: true,
			Spring:    anim.Spring{Stiffness: ev.Spring.Stiffness, Damping: ev.Spring.Damping},
		}
	}
	curve, ok := c.Animation.Curves[ev.Curve]
	if !ok {
		curve4 := [4]float64{anim.Snappy.X1, anim.Snappy.Y1, anim.Snappy.X2, anim.Snappy.Y2}
		curve = curve4
	}
	return EventSpec{
		Curve:    anim.Bezier{X1: curve[0], Y1: curve[1], X2: curve[2], Y2: curve[3]},
		Duration: time.Duration(ev.Ms) * time.Millisecond,
	}
}
