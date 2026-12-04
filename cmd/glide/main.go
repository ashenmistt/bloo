// Command glide is the GUI client: it owns the window, the terminal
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

	"glide-go/internal/client"
	"glide-go/internal/config"
	"glide-go/internal/hud"
	"glide-go/internal/input"
	"glide-go/internal/server"
)

type game struct {
	client *client.Client

	monitor      *hud.Monitor
	hudVisible   bool
	lastFrameAt  time.Time
	lastUpdateAt time.Time
	idle         bool
	idleFrames   int

	csvLogger *hud.CSVLogger

	lastStderrLog time.Time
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
			log.Printf("glide: perf log: %v", err)
		} else {
			g.csvLogger = l
		}
	}
	return g
}

func (g *game) Update() error {
	now := time.Now()
	dt := now.Sub(g.lastUpdateAt)
	g.lastUpdateAt = now

	if isCmdShiftPJustPressed() {
		g.hudVisible = !g.hudVisible
		if g.hudVisible {
			g.monitor.ResetDropped()
		}
	}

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
			drawHUD(screen, stats, g.idle)
		}
		if g.csvLogger != nil {
			_ = g.csvLogger.WriteRow(stats)
		}
	}

	if debugStderrLog && renderStart.Sub(g.lastStderrLog) >= time.Second {
		g.lastStderrLog = renderStart
		log.Printf("glide: fps=%.1f idle=%v", ebiten.ActualFPS(), g.idle)
	}
}

var debugStderrLog = false

func (g *game) Layout(outsideWidth, outsideHeight int) (int, int) {
	g.client.Resize(float64(outsideWidth), float64(outsideHeight))
	return outsideWidth, outsideHeight
}

// pollMouse implements "click focuses a pane ... the scroll wheel
// scrolls back through history (or sends mouse events if the program
// asked for them)". Drag-to-select and gap-dragging to resize splits
// are not implemented (see the final report for scope notes).
func (g *game) pollMouse() {
	x, y := ebiten.CursorPosition()
	fx, fy := float64(x), float64(y)
	mods := input.Modifiers{
		Shift: ebiten.IsKeyPressed(ebiten.KeyShift),
		Ctrl:  ebiten.IsKeyPressed(ebiten.KeyControl),
		Alt:   ebiten.IsKeyPressed(ebiten.KeyAlt),
	}

	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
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

func drawHUD(screen *ebiten.Image, st hud.Stats, idle bool) {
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
	ebitenutil.DebugPrintAt(screen, text, 16, 16)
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
	socketFlag := flag.String("socket", "", "override the glided socket path (default: $TMPDIR/glide-$UID/glided.sock)")
	sessionFlag := flag.String("session", "main", "session name to attach to")
	flag.Parse()
	debugStderrLog = os.Getenv("GLIDE_DEBUG_LOG") != ""

	socketPath := *socketFlag
	if socketPath == "" {
		socketPath = server.DefaultSocketPath()
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		log.Fatalf("glide: resolving config path: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("glide: loading config: %v", err)
	}
	if w, err := config.WatchFile(cfgPath, 200*time.Millisecond, func(newCfg *config.Config, err error) {
		if err != nil {
			log.Printf("glide: config reload: %v", err)
			return
		}
		*cfg = *newCfg
	}); err == nil {
		defer w.Close()
	}

	cl, err := client.New(cfg, socketPath, *sessionFlag)
	if err != nil {
		log.Fatalf("glide: %v", err)
	}
	defer cl.Close()

	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowTitle("Glide")
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetVsyncEnabled(true)

	g := newGame(cl, *perfLog)
	if err := ebiten.RunGameWithOptions(g, &ebiten.RunGameOptions{ScreenTransparent: true}); err != nil {
		log.Fatal(err)
	}
}
