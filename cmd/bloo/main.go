// Command bloo is the GUI client: it owns the window, the terminal
// emulators, the layout, the animations and the GPU renderer.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/ebitenutil"
	"github.com/hajimehoshi/ebiten/v2/inpututil"

	"bloo/internal/client"
	"bloo/internal/config"
	"bloo/internal/hud"
	"bloo/internal/input"
	"bloo/internal/platform"
	"bloo/internal/server"
)

type game struct {
	client *client.Client

	// scale is the current device (Retina) scale factor, set every frame
	// from LayoutF. CursorPosition() reports in this same scaled/
	// physical coordinate space (see LayoutF's doc comment), so anything
	// here that mixes mouse input with a logical-unit API (WindowPosition,
	// the dragRegionHeight constant) must convert through it explicitly.
	scale float64

	// menuFixed becomes true once platform.ClearQuitShortcut has
	// confirmed it found and cleared the Quit item's key equivalent.
	// GLFW installs its default Cocoa menu asynchronously relative to
	// our Update loop, so the very first call(s) can run before that
	// menu (or its Quit item) exists yet; retrying every frame until it
	// reports success avoids a silent one-shot no-op racing GLFW's own
	// setup.
	menuFixed      bool
	menuFixAttempt int

	monitor      *hud.Monitor
	hudVisible   bool
	lastFrameAt  time.Time
	lastUpdateAt time.Time
	idle         bool
	idleFrames   int

	csvLogger *hud.CSVLogger

	lastStderrLog time.Time

	dragging    bool
	lastCursorX int
	lastCursorY int
}

// dragRegionHeight is how tall a strip at the top of the (now
// undecorated) window still drags it, replacing the native titlebar.
const dragRegionHeight = 28

// pollWindowDrag implements click-and-drag-to-move now that the window
// has no native titlebar (SetWindowDecorated(false)). The trick: diff
// consecutive window-relative CursorPosition samples and add that delta
// to WindowPosition — after moving the window by the delta, the OS
// cursor's window-relative coordinate shifts back by about the same
// amount, so next frame's diff reflects only further real mouse motion.
func (g *game) pollWindowDrag() {
	cx, cy := ebiten.CursorPosition()

	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		if cy < g.scaledDragRegionHeight() {
			g.dragging = true
		}
	}
	if inpututil.IsMouseButtonJustReleased(ebiten.MouseButtonLeft) {
		g.dragging = false
	}

	if g.dragging && ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		dx, dy := cx-g.lastCursorX, cy-g.lastCursorY
		if dx != 0 || dy != 0 {
			// CursorPosition is physical pixels (see LayoutF), but
			// WindowPosition/SetWindowPosition are always
			// device-independent points — convert the delta back before
			// adding it, or the window would drift at twice the mouse's
			// speed on a 2x Retina display.
			scale := g.scale
			if scale <= 0 {
				scale = 1
			}
			wx, wy := ebiten.WindowPosition()
			ebiten.SetWindowPosition(wx+int(float64(dx)/scale), wy+int(float64(dy)/scale))
		}
	}
	g.lastCursorX, g.lastCursorY = cx, cy
}

// scaledDragRegionHeight converts dragRegionHeight (a logical/point
// constant) into the physical-pixel space ebiten.CursorPosition reports
// in once LayoutF is in effect.
func (g *game) scaledDragRegionHeight() int {
	scale := g.scale
	if scale <= 0 {
		scale = 1
	}
	return int(dragRegionHeight * scale)
}

func newGame(cl *client.Client, perfLogPath string) *game {
	g := &game{
		client:       cl,
		monitor:      hud.NewMonitor(),
		lastFrameAt:  time.Now(),
		lastUpdateAt: time.Now(),
	}
	if perfLogPath != "" {
		l, err := hud.NewCSVLogger(perfLogPath)
		if err != nil {
			log.Printf("bloo: perf log: %v", err)
		} else {
			g.csvLogger = l
		}
	}
	return g
}

// maxFrameDT caps the delta time passed to animations. In
// FPSModeVsyncOffMinimum (the idle state the client spends most of its
// time in by design), Update is only called on new input or
// ScheduleFrame — so lastUpdateAt can be stale by a long idle gap. An
// uncapped dt on the first frame back would be huge, and
// AnimatedValue.Advance treats "elapsed >= duration" as "done": every
// in-flight animation would complete in that single giant step, so
// panes would pop into place instead of animating. Capping dt forces
// even the first post-idle frame to behave like a normal frame.
const maxFrameDT = 50 * time.Millisecond

func (g *game) Update() error {
	if !g.menuFixed && g.menuFixAttempt < 180 {
		g.menuFixed = platform.ClearQuitShortcut()
		g.menuFixAttempt++
	}

	now := time.Now()
	dt := now.Sub(g.lastUpdateAt)
	if dt > maxFrameDT {
		dt = maxFrameDT
	}
	g.lastUpdateAt = now

	if isCmdShiftPJustPressed() {
		g.hudVisible = !g.hudVisible
		if g.hudVisible {
			g.monitor.ResetDropped()
		}
	}

	g.pollWindowDrag()
	g.pollMouse()

	animating := g.client.Update(dt)

	if g.client.ConsumeToggleHUD() {
		g.hudVisible = !g.hudVisible
		if g.hudVisible {
			g.monitor.ResetDropped()
		}
	}
	if g.client.ConsumePasteRequested() {
		if text, err := readClipboard(); err == nil && text != "" {
			g.client.ActionPaste(text)
		}
	}
	g.client.ConsumeCopyRequested() // selection isn't implemented yet; nothing to copy.

	if g.client.QuitRequested() {
		return ebiten.Termination
	}

	if animating {
		g.idleFrames = 0
		if g.idle {
			g.idle = false
			ebiten.SetFPSMode(ebiten.FPSModeVsyncOn) //nolint:staticcheck // see note on FPSModeVsyncOffMinimum below
		}
	} else {
		g.idleFrames++
	}

	if !g.idle {
		if g.idleFrames > 3 {
			g.idle = true
			// Deprecated as of Ebitengine v2.5, but still the only API
			// that actually stops the render/update loop between
			// frames (the suggested replacement,
			// SetScreenClearedEveryFrame(false), only skips redundant
			// GPU clears — it doesn't stop ticking at the display's
			// refresh rate, so it can't get CPU to ~0% while idle).
			// Verified empirically: see the milestone-1 spike notes.
			ebiten.SetFPSMode(ebiten.FPSModeVsyncOffMinimum) //nolint:staticcheck
		} else {
			ebiten.ScheduleFrame() //nolint:staticcheck
		}
	}

	return nil
}

func (g *game) Draw(screen *ebiten.Image) {
	renderStart := time.Now()

	renderTime := g.client.Draw(screen)

	frameTime := renderStart.Sub(g.lastFrameAt)
	g.lastFrameAt = renderStart
	g.monitor.RecordFrame(frameTime, g.client.LastParseTime(), renderTime)

	if g.hudVisible || g.csvLogger != nil {
		stats := g.monitor.Snapshot(ebiten.ActualFPS(), ebiten.ActualFPS())
		if g.hudVisible {
			g.drawHUD(screen, stats, g.idle)
		}
		if g.csvLogger != nil {
			_ = g.csvLogger.WriteRow(stats)
		}
	}

	if debugStderrLog && renderStart.Sub(g.lastStderrLog) >= time.Second {
		g.lastStderrLog = renderStart
		log.Printf("bloo: fps=%.1f idle=%v", ebiten.ActualFPS(), g.idle)
	}
}

var debugStderrLog = false

// Layout is required by the ebiten.Game interface, but is never actually
// called: implementing LayoutFer below makes Ebitengine call LayoutF
// instead (see its doc comment in run.go). Kept only so *game still
// satisfies ebiten.Game.
func (g *game) Layout(outsideWidth, outsideHeight int) (int, int) {
	return outsideWidth, outsideHeight
}

// LayoutF returns Bloo's logical screen size in *physical* pixels
// (outsideWidth/outsideHeight, Ebitengine's device-independent window
// size, multiplied by the monitor's device scale factor) rather than
// passing the device-independent size straight through. That's the
// whole fix for "text looks soft/jagged on Retina": with a plain
// Layout returning outsideWidth/outsideHeight unchanged, Bloo's own
// Draw(screen) — and everything in it, the glyph atlas included —
// only ever worked in 1x logical pixels, and Ebitengine's own
// final-screen compositor (gameforui.go) then nearest-neighbor-scaled
// that whole 1x image up to the real framebuffer. Rendering at the
// physical size from the start means there's no upscale step left to
// blur anything.
//
// Client.Resize (via Client.rescale) reacts to a scale change by
// rebuilding the glyph atlas at Font.Size*scale and every pane's
// texture — see its doc comment.
func (g *game) LayoutF(outsideWidth, outsideHeight float64) (float64, float64) {
	scale := ebiten.Monitor().DeviceScaleFactor()
	g.scale = scale
	w, h := outsideWidth*scale, outsideHeight*scale
	g.client.Resize(w, h, scale)
	return w, h
}

// pollMouse implements "click focuses a pane ... the scroll wheel
// scrolls back through history (or sends mouse events if the program
// asked for them)". Drag-to-select and gap-dragging to resize splits
// are not implemented (see the final report for scope notes).
func (g *game) pollMouse() {
	if g.dragging {
		return // moving the window, not interacting with a pane
	}

	x, y := ebiten.CursorPosition()
	fx, fy := float64(x), float64(y)
	mods := input.Modifiers{
		Shift: ebiten.IsKeyPressed(ebiten.KeyShift),
		Ctrl:  ebiten.IsKeyPressed(ebiten.KeyControl),
		Alt:   ebiten.IsKeyPressed(ebiten.KeyAlt),
	}

	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) && y >= g.scaledDragRegionHeight() {
		if !g.client.SendMouseEvent(input.MousePress, input.MouseLeft, fx, fy, mods) {
			g.client.FocusAt(fx, fy)
		}
	}
	if inpututil.IsMouseButtonJustReleased(ebiten.MouseButtonLeft) {
		g.client.SendMouseEvent(input.MouseRelease, input.MouseLeft, fx, fy, mods)
	} else if ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		g.client.SendMouseEvent(input.MouseDrag, input.MouseLeft, fx, fy, mods)
	}

	if _, dy := ebiten.Wheel(); dy != 0 {
		button := input.MouseWheelUp
		if dy < 0 {
			button = input.MouseWheelDown
		}
		g.client.SendMouseEvent(input.MouseWheel, button, fx, fy, mods)
	}
}

func isCmdShiftPJustPressed() bool {
	cmd := ebiten.IsKeyPressed(ebiten.KeyMeta)
	shift := ebiten.IsKeyPressed(ebiten.KeyShift)
	return cmd && shift && inpututil.IsKeyJustPressed(ebiten.KeyP)
}

// drawHUD's position is scaled by g.scale so it sits a consistent
// physical distance from the corner at any device scale, like every
// other pixel dimension in the renderer; ebitenutil.DebugPrintAt's font
// itself is a fixed bitmap size Ebitengine doesn't expose a scale knob
// for, so at higher device scales this debug-only overlay reads
// relatively small — a deliberate simplification, not a bug, since it's
// not the terminal content the rest of this scale work is about.
func (g *game) drawHUD(screen *ebiten.Image, st hud.Stats, idle bool) {
	status := "animating"
	if idle {
		status = "idle"
	}
	text := fmt.Sprintf(
		"FPS: %.1f (refresh ~%.0fHz)  [%s]\nframe p50/p99: %.2fms / %.2fms\ndropped: %d\nparse: %.2fms  render: %.2fms\nmem: %.1fMB  gc p99: %.2fms",
		st.FPS, st.RefreshHz, status,
		msF(st.P50), msF(st.P99),
		st.DroppedFrames,
		msF(st.ParseTime), msF(st.RenderTime),
		st.MemAllocMB, msF(st.GCPauseP99),
	)
	scale := g.scale
	if scale <= 0 {
		scale = 1
	}
	ebitenutil.DebugPrintAt(screen, text, int(16*scale), int(16*scale))
}

func msF(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// readClipboard shells out to pbpaste (always present on macOS) rather
// than pulling in a clipboard library, since this is the only place the
// client needs clipboard access.
func readClipboard() (string, error) {
	out, err := exec.Command("pbpaste").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func main() {
	perfLog := flag.String("perf-log", "", "write per-frame perf stats to this CSV path")
	socketFlag := flag.String("socket", "", "override the blood socket path (default: $TMPDIR/bloo-$UID/blood.sock)")
	sessionFlag := flag.String("session", "main", "session name to attach to")
	flag.Parse()
	debugStderrLog = os.Getenv("BLOO_DEBUG_LOG") != ""

	socketPath := *socketFlag
	if socketPath == "" {
		socketPath = server.DefaultSocketPath()
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		log.Fatalf("bloo: resolving config path: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("bloo: loading config: %v", err)
	}
	if w, err := config.WatchFile(cfgPath, 200*time.Millisecond, func(newCfg *config.Config, err error) {
		if err != nil {
			log.Printf("bloo: config reload: %v", err)
			return
		}
		*cfg = *newCfg
	}); err == nil {
		defer w.Close()
	}

	cl, err := client.New(cfg, socketPath, *sessionFlag)
	if err != nil {
		log.Fatalf("bloo: %v", err)
	}
	defer cl.Close()

	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowTitle("Bloo")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetVsyncEnabled(true)
	// Ebitengine defaults to 60 TPS (Update calls/sec), independent of
	// the display's actual refresh rate: on a 120Hz/ProMotion display
	// with vsync on, Draw would still run at 120Hz but every other
	// frame would repeat the previous Update's animated values, capping
	// animations at 60Hz-equivalent smoothness. SyncWithFPS ties Update
	// to the real refresh rate instead; every AnimatedValue.Advance call
	// already uses a real wall-clock dt (see Update's dt computation
	// above), not an assumed fixed step, so this is a pure smoothness
	// win with no behavior to adjust elsewhere.
	ebiten.SetTPS(ebiten.SyncWithFPS)
	ebiten.SetWindowDecorated(false) // no native titlebar; see game.pollWindowDrag for the replacement

	g := newGame(cl, *perfLog)
	if err := ebiten.RunGameWithOptions(g, &ebiten.RunGameOptions{ScreenTransparent: true}); err != nil {
		log.Fatal(err)
	}
}
