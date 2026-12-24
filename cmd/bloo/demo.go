package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/client"
	"bloo/internal/layout"
	"bloo/internal/server"
)

// The demo harness replays a scripted scenario through Client's exported
// actions, against a private blood it starts and stops itself.
//
//	-demo open -socket /tmp/x/d.sock              real time, frame intervals to CSV
//	-demo open -socket /tmp/x/d.sock -dump dir    fixed 120Hz step, every frame to PNG

var (
	demoFlag    = flag.String("demo", "", "run a scripted scenario and exit: "+strings.Join(demoNames(), ", "))
	demoDump    = flag.String("dump", "", "with -demo: simulate at a fixed 120Hz and write every frame here as PNG")
	demoCSVPath = flag.String("demo-csv", "", "with -demo in real time: frame interval CSV (default demo-<name>.csv)")
)

const (
	demoStep = time.Second / 120
	// demoReply is how long a dump waits after each action, so that
	// blood's answer always lands in the same simulated frame.
	demoReply = 80 * time.Millisecond
	demoTail  = 300 * time.Millisecond
	// demoMaxTail ends a scenario that never settles.
	demoMaxTail = 3 * time.Second
)

type demoAction struct {
	at   time.Duration
	name string
	do   func(*client.Client)
}

type scenario struct {
	setup []demoAction // at is ignored; each waits for the previous to settle
	run   []demoAction
}

func openAt(at time.Duration) demoAction {
	return demoAction{at, "open", (*client.Client).ActionNewPane}
}

func closeAt(at time.Duration) demoAction {
	return demoAction{at, "close", (*client.Client).ActionClosePane}
}

func zoomAt(at time.Duration) demoAction {
	return demoAction{at, "zoom", (*client.Client).ActionToggleZoom}
}

func focusAt(at time.Duration, name string, dir layout.Direction) demoAction {
	return demoAction{at, "focus-" + name, func(c *client.Client) { c.ActionFocusDir(dir) }}
}

func workspaceAt(at time.Duration, n int) demoAction {
	return demoAction{at, fmt.Sprintf("workspace-%d", n), func(c *client.Client) { c.ActionSwitchWorkspace(n) }}
}

func inputAt(at time.Duration, name, text string) demoAction {
	return demoAction{at, name, func(c *client.Client) { c.ActionPaste(text) }}
}

func opens(n int) []demoAction { return slices.Repeat([]demoAction{openAt(0)}, n) }

const ms = time.Millisecond

var scenarios = map[string]scenario{
	"open":      {run: []demoAction{openAt(100 * ms)}},
	"close":     {setup: opens(2), run: []demoAction{closeAt(100 * ms)}},
	"open-many": {run: []demoAction{openAt(100 * ms), openAt(350 * ms), openAt(600 * ms), openAt(850 * ms)}},
	"close-all": {setup: opens(3), run: []demoAction{closeAt(100 * ms), closeAt(250 * ms), closeAt(400 * ms), closeAt(550 * ms)}},
	"rapid": {setup: opens(1), run: []demoAction{
		openAt(100 * ms), closeAt(200 * ms), openAt(300 * ms), openAt(360 * ms),
		closeAt(450 * ms), closeAt(550 * ms), openAt(650 * ms),
	}},
	"focus": {setup: opens(3), run: []demoAction{
		focusAt(100*ms, "left", layout.Left), focusAt(400*ms, "right", layout.Right),
		focusAt(700*ms, "up", layout.Up), focusAt(1000*ms, "down", layout.Down),
	}},
	"cursor": {setup: opens(1), run: []demoAction{
		inputAt(100*ms, "far", "\x1b[34;50H"), inputAt(500*ms, "home", "\x1b[2;3H"),
		inputAt(900*ms, "row", "\x1b[2;55H"), inputAt(1300*ms, "column", "\x1b[30;55H"),
		inputAt(1700*ms, "near", "\x1b[30;50Htyped"), inputAt(2000*ms, "diagonal", "\x1b[10;20H"),
	}},
	"workspace": {
		setup: []demoAction{openAt(0), workspaceAt(0, 2), openAt(0), workspaceAt(0, 1)},
		run:   []demoAction{workspaceAt(100*ms, 2), workspaceAt(900*ms, 1)},
	},
	"zoom": {setup: opens(2), run: []demoAction{zoomAt(100 * ms), zoomAt(800 * ms)}},
	"wake": {run: []demoAction{openAt(3 * time.Second)}},
}

func demoNames() []string {
	names := make([]string, 0, len(scenarios))
	for name := range scenarios {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

type demo struct {
	*game
	scenario
	name string
	dump string

	started   bool
	settledAt time.Time // when setup last saw something change
	start     time.Time
	simTime   time.Duration
	quiet     time.Duration
	lastEvent time.Duration

	// Written by timers, read by Update.
	wakeMu   sync.Mutex
	wakeSent time.Time

	pending   bool // the current simulated frame is not dumped yet
	frame     int
	event     string
	prev      time.Time
	csv       *bufio.Writer
	csvFile   *os.File
	encodes   sync.WaitGroup
	encodeSem chan struct{}
	intervals []demoInterval
	updateDur time.Duration
}

type demoInterval struct {
	ms     float64
	event  string
	asleep bool
}

func newDemo(g *game, name, dump, csvPath string) (*demo, error) {
	d := &demo{game: g, scenario: scenarios[name], name: name, dump: dump,
		encodeSem: make(chan struct{}, runtime.GOMAXPROCS(0))}
	header := "frame,t_ms,interval_ms,update_ms,draw_ms,wake_ms,asleep,event"
	if dump != "" {
		if err := os.MkdirAll(dump, 0o755); err != nil {
			return nil, err
		}
		stale, _ := filepath.Glob(filepath.Join(dump, "frame_*.png"))
		for _, f := range stale {
			os.Remove(f)
		}
		csvPath = filepath.Join(dump, "panes.csv")
		header = "frame,t_ms,event,pane,workspace,x,y,w,h,scale,opacity,focused,closing"
		if name == "wake" {
			d.run = []demoAction{openAt(100 * ms)} // simulated idle is just identical frames
		}
	} else if csvPath == "" {
		csvPath = "demo-" + name + ".csv"
	}
	f, err := os.Create(csvPath)
	if err != nil {
		return nil, err
	}
	d.csvFile, d.csv = f, bufio.NewWriter(f)
	fmt.Fprintln(d.csv, header)
	d.lastEvent = d.run[len(d.run)-1].at
	return d, nil
}

// wakeAfter mimics a PTY or socket event arriving while asleep.
func (d *demo) wakeAfter(delay time.Duration) {
	time.AfterFunc(delay, func() {
		d.wakeMu.Lock()
		d.wakeSent = time.Now()
		d.wakeMu.Unlock()
		ebiten.ScheduleFrame() //nolint:staticcheck
	})
}

func (d *demo) Update() error {
	if !d.started {
		return d.updateSetup()
	}
	if d.dump != "" {
		return d.updateSimulated()
	}
	return d.updateRealTime()
}

func (d *demo) updateSetup() error {
	now := time.Now()
	dt := min(now.Sub(d.lastUpdateAt), maxFrameDT)
	d.lastUpdateAt = now
	if d.client.Update(dt) || len(d.client.InspectPanes()) == 0 || d.settledAt.IsZero() {
		d.settledAt = now
	}
	if now.Sub(d.settledAt) < 400*time.Millisecond {
		return nil
	}
	d.settledAt = now
	if len(d.setup) > 0 {
		d.setup[0].do(d.client)
		d.setup = d.setup[1:]
		return nil
	}
	d.started, d.start, d.prev = true, now, now
	if d.dump == "" {
		for _, a := range d.run {
			d.wakeAfter(a.at)
		}
		d.wakeAfter(d.lastEvent + demoMaxTail/2)
	}
	return nil
}

func (d *demo) runDue(t time.Duration) {
	var fired []string
	for len(d.run) > 0 && d.run[0].at <= t {
		d.run[0].do(d.client)
		fired = append(fired, d.run[0].name)
		d.run = d.run[1:]
	}
	d.event = strings.Join(fired, "+")
}

func (d *demo) updateSimulated() error {
	if d.pending {
		return nil // Draw has not captured this step yet
	}
	d.runDue(d.simTime)
	if d.event != "" {
		time.Sleep(demoReply)
	}
	if d.client.Update(demoStep) {
		d.quiet = 0
	} else {
		d.quiet += demoStep
	}
	since := d.simTime - d.lastEvent
	if since > demoMaxTail || (since > demoTail && d.quiet > 100*time.Millisecond) {
		return ebiten.Termination
	}
	for _, p := range d.client.InspectPanes() {
		fmt.Fprintf(d.csv, "%d,%.3f,%s,%d,%d,%.3f,%.3f,%.3f,%.3f,%.5f,%.5f,%t,%t\n",
			d.frame, msF(d.simTime), d.event, p.ID, p.Workspace, p.X, p.Y, p.W, p.H, p.Scale, p.Opacity, p.Focused, p.Closing)
	}
	d.pending = true
	return nil
}

func (d *demo) updateRealTime() error {
	now := time.Now()
	wasIdle := d.idle
	t := now.Sub(d.start)

	d.wakeMu.Lock()
	var wake time.Duration
	if !d.wakeSent.IsZero() {
		wake = now.Sub(d.wakeSent)
		d.wakeSent = time.Time{}
	}
	d.wakeMu.Unlock()

	d.runDue(t)
	if err := d.game.Update(); err != nil {
		return err
	}
	d.updateDur = time.Since(now)

	interval := now.Sub(d.prev)
	d.prev = now
	d.intervals = append(d.intervals, demoInterval{msF(interval), d.event, wasIdle})
	fmt.Fprintf(d.csv, "%d,%.3f,%.3f,%.3f,%.3f,%.3f,%t,%s\n",
		d.frame, msF(t), msF(interval), msF(d.updateDur), msF(d.drawDur), msF(wake), wasIdle, d.event)
	d.frame++
	if t >= d.lastEvent+demoMaxTail/2 {
		return ebiten.Termination
	}
	return nil
}

func (d *demo) Draw(screen *ebiten.Image) {
	d.game.Draw(screen)
	if !d.pending {
		return
	}
	d.pending = false

	// Ebitengine's pixels are premultiplied. Labelling them NRGBA makes
	// png store them untouched instead of dividing by alpha, which would
	// clip glows. Composite with out = frame + background*(1-alpha).
	b := screen.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	screen.ReadPixels(img.Pix)
	path := filepath.Join(d.dump, fmt.Sprintf("frame_%04d.png", d.frame))
	d.frame++
	d.simTime += demoStep

	d.encodeSem <- struct{}{}
	d.encodes.Go(func() {
		defer func() { <-d.encodeSem }()
		if err := writePNG(path, img); err != nil {
			log.Printf("bloo: demo: %v", err)
		}
	})
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return errors.Join(enc.Encode(f, img), f.Close())
}

func (d *demo) finish() {
	d.encodes.Wait()
	if err := errors.Join(d.csv.Flush(), d.csvFile.Close()); err != nil {
		log.Printf("bloo: demo: %v", err)
	}
	if d.dump != "" {
		log.Printf("bloo: demo %s: %d frames in %s", d.name, d.frame, d.dump)
		return
	}

	// Frames that slept first are not late, so they are left out.
	var awake []float64
	late := 0
	for _, iv := range d.intervals {
		if !iv.asleep {
			awake = append(awake, iv.ms)
			if iv.ms > 1.5*msF(demoStep) {
				late++
			}
		}
	}
	if len(awake) > 0 {
		slices.Sort(awake)
		log.Printf("bloo: demo %s: %d frames, p50 %.2fms p99 %.2fms max %.2fms, %d over 12.5ms, intervals in %s",
			d.name, len(awake), awake[len(awake)/2], awake[len(awake)*99/100], awake[len(awake)-1], late, d.csvFile.Name())
	}
	for i, iv := range d.intervals {
		if iv.event == "" {
			continue
		}
		var next []string
		for _, n := range d.intervals[i+1 : min(i+11, len(d.intervals))] {
			next = append(next, fmt.Sprintf("%.1f", n.ms))
		}
		log.Printf("  %-12s then %s", iv.event, strings.Join(next, " "))
	}
}

// startDemoServer runs a private blood whose panes print fixed content
// and then echo their input, so no shell, prompt or history is involved.
func startDemoServer(socketPath string) (stop func(), err error) {
	resolved, err := filepath.Abs(socketPath)
	if err != nil {
		return nil, err
	}
	if socketPath == "" || resolved == filepath.Clean(server.DefaultSocketPath()) {
		return nil, errors.New("-demo needs an explicit, non-default -socket")
	}
	if conn, err := net.Dial("unix", resolved); err == nil {
		conn.Close()
		return nil, fmt.Errorf("a blood is already serving %s; -demo starts its own", resolved)
	}
	if fi, err := os.Stat(resolved); err == nil && fi.Mode()&os.ModeSocket == 0 {
		return nil, fmt.Errorf("%s exists and is not a socket", resolved)
	}

	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "bloo-demo-")
	if err != nil {
		return nil, err
	}
	shell := filepath.Join(dir, "shell")
	content := filepath.Join(dir, "content")
	script := fmt.Sprintf("#!/bin/sh\nstty raw -echo\ncat '%s'\nexec cat\n", content)
	if err := errors.Join(
		os.WriteFile(content, []byte(demoContent()), 0o600),
		os.WriteFile(shell, []byte(script), 0o700),
	); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}

	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "blood"), "-socket", resolved)
	cmd.Env = append(os.Environ(), "SHELL="+shell)
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	stop = func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		os.Remove(resolved)
		os.RemoveAll(dir)
	}
	for range 100 {
		if conn, err := net.Dial("unix", resolved); err == nil {
			conn.Close()
			return stop, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	return nil, errors.New("demo blood did not start")
}

// demoContent is a screenful of coloured text with a prompt at the end.
func demoContent() string {
	colors := []string{"203;166;247", "137;180;250", "166;227;161", "249;226;175", "243;139;168", "148;226;213"}
	words := []string{"func", "render", "pane", "return", "spring", "cursor", "glow", "layout", "frame", "shader"}
	var b strings.Builder
	for line := range 30 {
		fmt.Fprintf(&b, "\x1b[38;2;108;112;134m%3d\x1b[0m ", line+1)
		for i := range 3 + line*7%5 {
			k := line*3 + i*5
			fmt.Fprintf(&b, "\x1b[38;2;%sm%s\x1b[0m ", colors[k%len(colors)], words[k%len(words)])
		}
		b.WriteString("\r\n")
	}
	b.WriteString("\x1b[1;38;2;166;227;161m~/bloo\x1b[0m $ ")
	return b.String()
}
