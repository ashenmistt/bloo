package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "does-not-exist.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	def := Default()
	if cfg.Font.Family != def.Font.Family || cfg.Gaps.Inner != def.Gaps.Inner {
		t.Fatalf("expected defaults, got %+v", cfg)
	}
}

func TestLoadPartialOverrideKeepsOtherDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
[font]
size = 16.0

[gaps]
inner = 4
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Font.Size != 16.0 {
		t.Fatalf("Font.Size = %v, want 16", cfg.Font.Size)
	}
	// Family wasn't specified, must retain default.
	if cfg.Font.Family != Default().Font.Family {
		t.Fatalf("Font.Family = %q, want default %q", cfg.Font.Family, Default().Font.Family)
	}
	if cfg.Gaps.Inner != 4 {
		t.Fatalf("Gaps.Inner = %v, want 4", cfg.Gaps.Inner)
	}
	// Outer gap wasn't specified, must retain default.
	if cfg.Gaps.Outer != Default().Gaps.Outer {
		t.Fatalf("Gaps.Outer = %v, want default %v", cfg.Gaps.Outer, Default().Gaps.Outer)
	}
}

func TestLoadCustomCurveAndEventOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
[animation.curves]
custom = [0.1, 0.2, 0.3, 0.4]

[animation.events]
open = { curve = "custom", ms = 500 }
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	spec := cfg.Resolve(EventOpen)
	if spec.UseSpring {
		t.Fatal("expected bezier mode")
	}
	if spec.Duration != 500*time.Millisecond {
		t.Fatalf("duration = %v, want 500ms", spec.Duration)
	}
	if spec.Curve.X1 != 0.1 || spec.Curve.Y2 != 0.4 {
		t.Fatalf("curve = %+v", spec.Curve)
	}
	// An event we didn't override (close) must keep its default.
	closeSpec := cfg.Resolve(EventClose)
	if closeSpec.Duration != 260*time.Millisecond {
		t.Fatalf("close duration = %v, want default 260ms", closeSpec.Duration)
	}
}

func TestResolveSpringOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
[animation.events.workspace.spring]
stiffness = 300
damping = 30
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	spec := cfg.Resolve(EventWorkspace)
	if !spec.UseSpring {
		t.Fatal("expected spring mode")
	}
	if spec.Spring.Stiffness != 300 || spec.Spring.Damping != 30 {
		t.Fatalf("spring = %+v", spec.Spring)
	}
}

func TestResolveUnknownEventFallsBackSafely(t *testing.T) {
	cfg := Default()
	spec := cfg.Resolve("not_a_real_event")
	if spec.Duration <= 0 {
		t.Fatalf("expected a sane fallback duration, got %v", spec.Duration)
	}
}

func TestKeybindOverrideMerges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
[keybinds]
new_pane = "cmd+n"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Keybinds["new_pane"] != "cmd+n" {
		t.Fatalf("Keybinds[new_pane] = %q", cfg.Keybinds["new_pane"])
	}
}

func TestWatchFileReloadsOnSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[font]\nsize = 10\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	changes := make(chan *Config, 4)
	w, err := WatchFile(path, 20*time.Millisecond, func(cfg *Config, err error) {
		if err == nil {
			changes <- cfg
		}
	})
	if err != nil {
		t.Fatalf("WatchFile: %v", err)
	}
	defer w.Close()

	// Give the watcher a moment to start, then save a change.
	time.Sleep(100 * time.Millisecond)
	if err := os.WriteFile(path, []byte("[font]\nsize = 22\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case cfg := <-changes:
		if cfg.Font.Size != 22 {
			t.Fatalf("reloaded Font.Size = %v, want 22", cfg.Font.Size)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for live reload")
	}
}

func TestThemeSwitchViaConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
theme = "catppuccin-mocha"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Colors.Background != "#1e1e2e" {
		t.Fatalf("Background = %q, want catppuccin-mocha's #1e1e2e", cfg.Colors.Background)
	}
}

func TestThemeSwitchStillAllowsExplicitOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const content = `
theme = "rose-pine"

[colors]
background = "#000000"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Colors.Background != "#000000" {
		t.Fatalf("Background = %q, want explicit override #000000 to win over theme", cfg.Colors.Background)
	}
	// Foreground wasn't explicitly overridden, so it should still come
	// from the rose-pine theme, not the tokyo-night default.
	if cfg.Colors.Foreground != "#e0def4" {
		t.Fatalf("Foreground = %q, want rose-pine's #e0def4", cfg.Colors.Foreground)
	}
}

func TestUnknownThemeNameIgnored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("theme = \"not-a-real-theme\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Colors.Background != Default().Colors.Background {
		t.Fatalf("expected default theme to be kept for an unknown theme name, got %q", cfg.Colors.Background)
	}
}

func TestCurveOverridesDefaultSpring(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[cursor]\ntrail = 0\n[colors]\nbackground_opacity = 0.5\n[animation.events.open]\ncurve = \"linear\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if spec := cfg.Resolve(EventOpen); spec.UseSpring || spec.Duration <= 0 {
		t.Fatalf("open = %+v, want a bezier with a real duration", spec)
	}
	if spec := cfg.Resolve(EventMove); !spec.UseSpring {
		t.Fatal("untouched events must keep their default spring")
	}
	if cfg.Cursor.TrailMs != 0 || cfg.Cursor.TrailThreshold != 2 {
		t.Fatalf("cursor = %+v, want trail off and other defaults kept", cfg.Cursor)
	}
	if cfg.Colors.UnfocusedBackgroundOpacity != 0.5 {
		t.Fatal("background_opacity alone must apply to unfocused panes too")
	}
}
