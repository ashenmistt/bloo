package client

import (
	"log"
	"math"
	"os"
	"sync"
	"time"

	"github.com/hajimehoshi/ebiten/v2"

	"bloo/internal/anim"
	"bloo/internal/config"
	"bloo/internal/input"
	"bloo/internal/layout"
	"bloo/internal/proto"
	"bloo/internal/render"
)

type outputMsg struct {
	paneID uint32
	data   []byte
}

func newAnimFromSpec(initial float64, spec config.EventSpec) *anim.AnimatedValue {
	if spec.UseSpring {
		return anim.NewSpring(initial, spec.Spring)
	}
	return anim.NewBezier(initial, spec.Curve, spec.Duration.Seconds())
}

// retarget configures a's curve/spring from spec and retargets it to
// target — unless animations are disabled (Config.Animation.Enabled ==
// false), in which case it jumps straight to target instead. Every
// animated transition in the app (pane open/close, layout glides,
// focus/border fades, workspace slides, ...) funnels through here, so
// this is the one place that needs to know about the toggle.
func (c *Client) retarget(a *anim.AnimatedValue, spec config.EventSpec, target float64) {
	if !c.cfg.Animation.Enabled {
		a.Jump(target)
		return
	}
	if spec.UseSpring {
		a.ReconfigureSpring(spec.Spring)
	} else {
		a.Reconfigure(spec.Curve, spec.Duration.Seconds())
	}
	a.SetTarget(target)
}

type pendingSplit struct {
	targetPaneID uint32 // 0 if this is the very first pane in an empty workspace
	workspace    int
	cwd          string
}

type wsTransition struct {
	from, to  int
	progress  *anim.AnimatedValue // 0 -> 1
	direction float64             // +1 or -1
}

// Client orchestrates panes, layout, input and animation. cmd/bloo's
// Game wraps it with the window/HUD glue.
type Client struct {
	cfg  *config.Config
	conn *ServerConn

	atlas   *render.Atlas
	shaders *render.Shaders

	// shadowScratch is reused across frames (see draw.go's drawWorkspace)
	// as the accumulation target for every visible pane's shadow, so
	// overlapping shadows can be combined with a max blend before being
	// composited onto the real screen once — see render.DrawPaneShadow's
	// doc comment for why that order/blend matters.
	shadowScratch *ebiten.Image

	panes      map[uint32]*Pane
	closing    map[uint32]bool
	workspaces map[int]*layout.Node
	zoomed     map[int]uint32
	lastFocus  map[int]uint32

	currentWorkspace int
	focused          uint32

	winW, winH float64
	// scale is the current device (Retina) scale factor; winW/winH and
	// every pane rect/pixel dimension below are in physical pixels, not
	// device-independent points — see Resize and rescale. Starts at 0,
	// an impossible real scale factor, so the very first Resize call
	// always runs rescale and builds the atlas at the real scale instead
	// of a 1x placeholder.
	scale float64

	dispatcher *Dispatcher
	pending    []pendingSplit

	transition *wsTransition

	trail     cursorTrail
	trailWarm bool // see drawCursorTrail

	sessionName string

	startedAt   time.Time
	borderAngle float64 // radians; see Update's comment on how this is derived

	outputMu    sync.Mutex
	outputQueue []outputMsg

	controlMu    sync.Mutex
	controlQueue []func()

	lastParseTime      time.Duration
	quitRequested      bool
	toggleHUDRequested bool
	copyRequested      bool
	pasteRequested     bool
}

func New(cfg *config.Config, socketPath, sessionName string) (*Client, error) {
	// A 1x placeholder: the real device scale factor isn't known until
	// the window exists. Ebitengine guarantees Layout/LayoutF runs
	// before the first Update or Draw, so this is rebuilt at the real
	// physical size (see rescale) before anything is ever drawn with it.
	atlas, err := render.NewAtlas(cfg.Font.Size, cfg.Font.LineHeight)
	if err != nil {
		return nil, err
	}
	shaders, err := render.NewShaders()
	if err != nil {
		return nil, err
	}

	c := &Client{
		cfg: cfg, atlas: atlas, shaders: shaders,
		panes: make(map[uint32]*Pane), closing: make(map[uint32]bool),
		workspaces: make(map[int]*layout.Node), zoomed: make(map[int]uint32),
		lastFocus:        make(map[int]uint32),
		currentWorkspace: 1,
		dispatcher:       NewDispatcher(cfg),
		sessionName:      sessionName,
		startedAt:        time.Now(),
		winW:             1280, winH: 800,
	}

	conn, err := Connect(socketPath, "bloo", sessionName)
	if err != nil {
		return nil, err
	}
	c.conn = conn
	// OnAttachOk/OnPaneCreated/OnPaneExited run on ServerConn's reader
	// goroutine. They must never touch c.panes/c.workspaces/etc.
	// directly — those are main-goroutine-only state, read every frame
	// by Update/Draw — so each one just enqueues a closure that
	// Client.Update runs later, on the main goroutine. (OnReplay/
	// OnOutput already go through their own byte-only queue; see
	// enqueueOutput.)
	conn.OnAttachOk = func(ok proto.AttachOk) {
		c.enqueueControl(func() { c.handleAttachOk(ok) })
	}
	conn.OnReplay = c.handleReplay
	conn.OnOutput = c.handleOutput
	conn.OnPaneCreated = func(id uint32) {
		c.enqueueControl(func() { c.handlePaneCreated(id) })
	}
	conn.OnPaneExited = func(id uint32, code int) {
		c.enqueueControl(func() { c.handlePaneExited(id, code) })
	}

	return c, nil
}

// enqueueControl queues fn to run on the main goroutine during the next
// Update, and wakes the render loop if it's currently idle (otherwise
// a control event arriving while idle — e.g. a pane finishing creation
// — could sit unprocessed until the next keypress).
func (c *Client) enqueueControl(fn func()) {
	c.controlMu.Lock()
	c.controlQueue = append(c.controlQueue, fn)
	c.controlMu.Unlock()
	ebiten.ScheduleFrame() //nolint:staticcheck // see cmd/bloo's note on FPSModeVsyncOffMinimum
}

func (c *Client) drainControlQueue() {
	c.controlMu.Lock()
	queue := c.controlQueue
	c.controlQueue = nil
	c.controlMu.Unlock()
	for _, fn := range queue {
		fn()
	}
}

func (c *Client) handleAttachOk(ok proto.AttachOk) {
	workspaces, zoomed := decodeLayoutBlob(ok.LayoutBlob)
	if workspaces != nil {
		c.workspaces = workspaces
	}
	if zoomed != nil {
		c.zoomed = zoomed
	}

	for _, info := range ok.Panes {
		rect := c.defaultRectFor(info.Workspace)
		id := info.ID
		p := NewPane(info.ID, info.Workspace, info.Cwd, info.Cols, info.Rows, c.atlas, rect.X, rect.Y, rect.W, rect.H, c.cfg, c.scale,
			func(b []byte) { c.conn.Input(id, b) })
		// Restored panes should appear instantly where the saved
		// layout puts them, not animate in.
		p.X.Jump(rect.X)
		p.Y.Jump(rect.Y)
		p.W.Jump(rect.W)
		p.H.Jump(rect.H)
		c.panes[info.ID] = p
		if c.workspaces[info.Workspace] == nil {
			c.workspaces[info.Workspace] = layout.NewLeaf(info.ID)
		}
	}
	c.recomputeAllRects(true)

	if len(ok.Panes) == 0 {
		// Fresh session: create the very first pane.
		c.pending = append(c.pending, pendingSplit{workspace: c.currentWorkspace, cwd: os.Getenv("HOME")})
		cols, rows := c.cellsForNewPane(c.currentWorkspace)
		if err := c.conn.CreatePane(c.currentWorkspace, os.Getenv("HOME"), cols, rows); err != nil {
			log.Printf("bloo: CreatePane: %v", err)
		}
	} else {
		for id := range c.panes {
			c.focused = id
			break
		}
	}
}

// handleReplay/handleOutput run on ServerConn's reader goroutine. They
// never touch c.panes or any terminal emulator directly — both are
// main-goroutine-only — they just enqueue raw bytes onto a thread-safe
// queue that Update() drains each frame.
func (c *Client) handleReplay(paneID uint32, data []byte) { c.enqueueOutput(paneID, data) }
func (c *Client) handleOutput(paneID uint32, data []byte) { c.enqueueOutput(paneID, data) }

func (c *Client) enqueueOutput(paneID uint32, data []byte) {
	if len(data) == 0 {
		return
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	c.outputMu.Lock()
	c.outputQueue = append(c.outputQueue, outputMsg{paneID: paneID, data: cp})
	c.outputMu.Unlock()
	// Wake the render loop if it's idle: new PTY output must be parsed
	// and drawn even if nothing was animating when it arrived (a
	// background process printing while idle shouldn't just sit there
	// stale until the next keypress).
	ebiten.ScheduleFrame() //nolint:staticcheck // see cmd/bloo's note on FPSModeVsyncOffMinimum
}

// drainOutputQueue moves queued bytes into each target pane's own
// inbox. Called once per frame from the main goroutine, before the
// budgeted parse step.
func (c *Client) drainOutputQueue() {
	c.outputMu.Lock()
	queue := c.outputQueue
	c.outputQueue = nil
	c.outputMu.Unlock()

	for _, msg := range queue {
		if p, ok := c.panes[msg.paneID]; ok {
			p.QueueOutput(msg.data)
		}
	}
}

func (c *Client) handlePaneCreated(id uint32) {
	if len(c.pending) == 0 {
		return
	}
	ps := c.pending[0]
	c.pending = c.pending[1:]

	cols, rows := c.cellsForNewPane(ps.workspace)
	rect := c.defaultRectFor(ps.workspace)
	p := NewPane(id, ps.workspace, ps.cwd, cols, rows, c.atlas, rect.X, rect.Y, rect.W, rect.H, c.cfg, c.scale,
		func(b []byte) { c.conn.Input(id, b) })
	c.panes[id] = p

	tree := c.workspaces[ps.workspace]
	if tree == nil {
		c.workspaces[ps.workspace] = layout.NewLeaf(id)
	} else if ps.targetPaneID != 0 {
		rects := layout.ComputeRects(tree, c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
		targetRect := rects[ps.targetPaneID]
		newTree, err := layout.Split(tree, ps.targetPaneID, id, layoutRect(targetRect))
		if err != nil {
			log.Printf("bloo: Split: %v", err)
		} else {
			c.workspaces[ps.workspace] = newTree
		}
	}

	c.animateLayoutChange(ps.workspace, config.EventOpen)
	p.Opacity.Jump(0)
	// 0.87, matching the spec's open-pop scale, not the smaller 0.92
	// this used to carry: Scale was computed but never actually drawn
	// until now (see render.DrawPane), so this value never had a
	// visible effect to tune against before.
	p.Scale.Jump(0.87)
	spec := c.cfg.Resolve(config.EventOpen)
	c.retarget(p.Opacity, spec, 1)
	c.retarget(p.Scale, spec, 1)

	if ps.workspace == c.currentWorkspace {
		c.focused = id
	}
	c.saveLayout()
}

func (c *Client) handlePaneExited(paneID uint32, _ int) {
	c.removePaneFromTree(paneID)
}

// --- actions ---

func (c *Client) focusedPane() *Pane {
	if p, ok := c.panes[c.focused]; ok {
		return p
	}
	return nil
}

func (c *Client) ActionNewPane() {
	fp := c.focusedPane()
	ws := c.currentWorkspace
	cwd := os.Getenv("HOME")
	var target uint32
	if fp != nil {
		cwd = fp.Cwd
		target = fp.ID
	}
	c.pending = append(c.pending, pendingSplit{targetPaneID: target, workspace: ws, cwd: cwd})
	cols, rows := c.cellsForNewPane(ws)
	if err := c.conn.CreatePane(ws, cwd, cols, rows); err != nil {
		log.Printf("bloo: CreatePane: %v", err)
	}
}

func (c *Client) ActionClosePane() {
	if c.focused == 0 {
		return
	}
	id := c.focused
	if err := c.conn.ClosePane(id); err != nil {
		log.Printf("bloo: ClosePane: %v", err)
	}
	c.removePaneFromTree(id)
}

func (c *Client) removePaneFromTree(id uint32) {
	p, ok := c.panes[id]
	if !ok || c.closing[id] {
		return
	}
	var ws int
	var found bool
	for w, tree := range c.workspaces {
		if containsPane(tree, id) {
			ws, found = w, true
			break
		}
	}
	if !found {
		delete(c.panes, id)
		return
	}

	c.closing[id] = true
	spec := c.cfg.Resolve(config.EventClose)
	c.retarget(p.Opacity, spec, 0)
	// A bit less dramatic than the open pop's 0.87 (not 0.94's old
	// value, same reasoning as handlePaneCreated): close plays over a
	// shorter, snappier curve, where shrinking as far as open's 0.87
	// read as too abrupt once Scale actually rendered.
	c.retarget(p.Scale, spec, 0.90)

	newTree, err := layout.Close(c.workspaces[ws], id)
	if err == nil {
		c.workspaces[ws] = newTree
	}
	if c.focused == id {
		c.focused = firstLeaf(c.workspaces[ws])
	}
	if c.zoomed[ws] == id {
		delete(c.zoomed, ws)
	}
	c.animateLayoutChange(ws, config.EventClose)
	c.saveLayout()
}

func (c *Client) ActionFocusDir(dir layout.Direction) {
	tree := c.workspaces[c.currentWorkspace]
	if tree == nil || c.focused == 0 {
		return
	}
	rects := layout.ComputeRects(tree, c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
	if next, ok := layout.FindNeighbor(rects, c.focused, dir); ok {
		c.setFocus(next)
	}
}

func (c *Client) setFocus(id uint32) {
	if old := c.focusedPane(); old != nil {
		spec := c.cfg.Resolve(config.EventFocus)
		c.retarget(old.BorderFocus, spec, 0)
	}
	c.focused = id
	c.lastFocus[c.currentWorkspace] = id
	if p := c.focusedPane(); p != nil {
		spec := c.cfg.Resolve(config.EventFocus)
		c.retarget(p.BorderFocus, spec, 1)

		// Not a config-resolved event (no curve/duration to disable),
		// but the same "animations off" toggle should still suppress
		// this brief flare-and-decay, not just eased SetTarget calls.
		if !c.cfg.Animation.Enabled {
			p.PulseGlow.Jump(0)
		} else {
			pulseSeconds := float64(c.cfg.Border.FocusPulseMs) / 1000
			p.PulseGlow.Jump(1)
			p.PulseGlow.Reconfigure(anim.Snappy, pulseSeconds)
			p.PulseGlow.SetTarget(0)
		}
	}
}

func (c *Client) ActionSwapDir(dir layout.Direction) {
	tree := c.workspaces[c.currentWorkspace]
	if tree == nil || c.focused == 0 {
		return
	}
	rects := layout.ComputeRects(tree, c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
	other, ok := layout.FindNeighbor(rects, c.focused, dir)
	if !ok {
		return
	}
	newTree, err := layout.Swap(tree, c.focused, other)
	if err != nil {
		return
	}
	c.workspaces[c.currentWorkspace] = newTree
	c.animateLayoutChange(c.currentWorkspace, config.EventSwap)
	c.saveLayout()
}

func (c *Client) ActionGrow(dir layout.Direction) {
	tree := c.workspaces[c.currentWorkspace]
	if tree == nil || c.focused == 0 {
		return
	}
	newTree, err := layout.AdjustRatio(tree, c.focused, dir, 0.05)
	if err != nil {
		return
	}
	c.workspaces[c.currentWorkspace] = newTree
	c.animateLayoutChange(c.currentWorkspace, config.EventResize)
	c.saveLayout()
}

func (c *Client) ActionToggleZoom() {
	ws := c.currentWorkspace
	if c.zoomed[ws] != 0 {
		delete(c.zoomed, ws)
	} else if c.focused != 0 {
		c.zoomed[ws] = c.focused
	}
	c.animateLayoutChange(ws, config.EventZoom)
	c.saveLayout()
}

func (c *Client) ActionSwitchWorkspace(n int) {
	if n == c.currentWorkspace {
		return
	}
	direction := 1.0
	if n < c.currentWorkspace {
		direction = -1
	}
	spec := c.cfg.Resolve(config.EventWorkspace)
	prog := newAnimFromSpec(0, spec)
	if c.cfg.Animation.Enabled {
		prog.SetTarget(1)
	} else {
		prog.Jump(1)
	}
	c.transition = &wsTransition{from: c.currentWorkspace, to: n, progress: prog, direction: direction}

	c.currentWorkspace = n
	if last, ok := c.lastFocus[n]; ok {
		c.focused = last
	} else {
		c.focused = firstLeaf(c.workspaces[n])
	}
}

func (c *Client) ActionMoveToWorkspace(n int) {
	if c.focused == 0 || n == c.currentWorkspace {
		return
	}
	id := c.focused
	p := c.panes[id]
	if p == nil {
		return
	}
	oldWS := c.currentWorkspace
	newTree, err := layout.Close(c.workspaces[oldWS], id)
	if err == nil {
		c.workspaces[oldWS] = newTree
	}
	c.focused = firstLeaf(c.workspaces[oldWS])
	c.animateLayoutChange(oldWS, config.EventClose)

	p.Workspace = n
	if c.workspaces[n] == nil {
		c.workspaces[n] = layout.NewLeaf(id)
	} else {
		rects := layout.ComputeRects(c.workspaces[n], c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
		var anyID uint32
		for pid := range rects {
			anyID = pid
			break
		}
		if anyID != 0 {
			newTree, err := layout.Split(c.workspaces[n], anyID, id, layoutRect(rects[anyID]))
			if err == nil {
				c.workspaces[n] = newTree
			}
		}
	}
	if n == c.currentWorkspace {
		c.animateLayoutChange(n, config.EventOpen)
	}
	c.saveLayout()
}

func (c *Client) ActionPaste(text string) {
	p := c.focusedPane()
	if p == nil {
		return
	}
	data := input.WrapBracketedPaste([]byte(text), p.BracketedPasteMode)
	if err := c.conn.Input(p.ID, data); err != nil {
		log.Printf("bloo: paste Input: %v", err)
	}
}

func (c *Client) ActionDetach() {
	c.saveLayout()
	_ = c.conn.Detach()
	c.quitRequested = true
}

// --- keyboard/text input to the focused pane's PTY ---

func (c *Client) SendKey(key input.Key, r rune, mods input.Modifiers) {
	p := c.focusedPane()
	if p == nil {
		return
	}
	opts := input.EncodeOptions{ApplicationCursorKeys: p.ApplicationCursorKeys}
	if data, ok := input.EncodeKey(key, r, mods, opts); ok {
		if err := c.conn.Input(p.ID, data); err != nil {
			log.Printf("bloo: Input: %v", err)
		}
	}
}

func (c *Client) SendMouse(evType input.MouseEventType, button input.MouseButton, col, row int, mods input.Modifiers) {
	p := c.focusedPane()
	if p == nil {
		return
	}
	if data, ok := input.EncodeMouse(p.MouseMode, evType, button, col, row, mods); ok {
		_ = c.conn.Input(p.ID, data)
	}
}

// --- layout/geometry plumbing ---

func (c *Client) workspaceBounds() layout.Rect {
	return layout.Rect{X: 0, Y: 0, W: c.winW, H: c.winH}
}

func (c *Client) defaultRectFor(ws int) layout.Rect {
	rects := layout.ComputeRects(c.workspaces[ws], c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
	if len(rects) == 0 {
		b := c.workspaceBounds()
		g := c.cfg.Gaps.Outer * c.scale
		return layout.Rect{X: g, Y: g, W: b.W - 2*g, H: b.H - 2*g}
	}
	for _, r := range rects {
		return r
	}
	return layout.Rect{}
}

func (c *Client) cellsForNewPane(ws int) (cols, rows int) {
	rect := c.defaultRectFor(ws)
	cw, ch := c.atlas.CellSize()
	pad := 2 * c.cfg.Font.InnerPadding * c.scale
	return max(int((rect.W-pad)/cw), 1), max(int((rect.H-pad)/ch), 1)
}

// animateLayoutChange recomputes rects for a workspace and retargets
// every pane's animation using the curve/duration for eventName.
func (c *Client) animateLayoutChange(ws int, eventName string) {
	spec := c.cfg.Resolve(eventName)
	tree := c.workspaces[ws]

	if zoomedID, isZoomed := c.zoomed[ws]; isZoomed {
		b := c.workspaceBounds()
		g := c.cfg.Gaps.Outer * c.scale
		full := layout.Rect{X: g, Y: g, W: b.W - 2*g, H: b.H - 2*g}
		for id, p := range c.panesInWorkspace(ws) {
			if id == zoomedID {
				c.retargetPane(p, full, spec)
				c.retarget(p.Opacity, spec, 1)
			} else {
				c.retarget(p.Opacity, spec, 0)
			}
		}
		return
	}

	rects := layout.ComputeRects(tree, c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
	for id, p := range c.panesInWorkspace(ws) {
		if r, ok := rects[id]; ok {
			c.retargetPane(p, r, spec)
			c.retarget(p.Opacity, spec, 1)
		}
	}
}

func (c *Client) retargetPane(p *Pane, r layout.Rect, spec config.EventSpec) {
	c.retarget(p.X, spec, r.X)
	c.retarget(p.Y, spec, r.Y)
	c.retarget(p.W, spec, r.W)
	c.retarget(p.H, spec, r.H)
}

func (c *Client) recomputeAllRects(jump bool) {
	for ws := range c.workspaces {
		rects := layout.ComputeRects(c.workspaces[ws], c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
		for id, p := range c.panesInWorkspace(ws) {
			r, ok := rects[id]
			if !ok {
				continue
			}
			if jump {
				p.X.Jump(r.X)
				p.Y.Jump(r.Y)
				p.W.Jump(r.W)
				p.H.Jump(r.H)
			} else {
				p.X.SetTarget(r.X)
				p.Y.SetTarget(r.Y)
				p.W.SetTarget(r.W)
				p.H.SetTarget(r.H)
			}
		}
	}
}

func (c *Client) panesInWorkspace(ws int) map[uint32]*Pane {
	out := map[uint32]*Pane{}
	for id, p := range c.panes {
		if p.Workspace == ws {
			out[id] = p
		}
	}
	return out
}

func (c *Client) saveLayout() {
	blob := encodeLayoutBlob(c.workspaces, c.zoomed)
	if err := c.conn.SaveLayout(blob); err != nil {
		log.Printf("bloo: SaveLayout: %v", err)
	}
}

// Resize handles a live window resize and/or device-scale-factor change
// (cmd/bloo's LayoutF calls this on essentially every frame with the
// window's current *physical* pixel size and scale — see its doc
// comment): per spec, "no animation; layout follows the window live."
// PTY resize is still debounced to the settle-check in Update, not sent
// on every single resize event.
func (c *Client) Resize(w, h, scale float64) {
	if scale != c.scale {
		c.rescale(scale)
	}
	c.winW, c.winH = w, h
	c.recomputeAllRects(true)
}

// rescale rebuilds the glyph atlas and every pane's texture at the new
// physical font size (Font.Size * scale) whenever the device scale
// factor changes (startup, or the window moved to a monitor with a
// different Retina scale). Bloo renders natively at physical
// resolution — rasterizing glyphs small and then relying on
// Ebitengine's final nearest-neighbor upscale (see gameforui.go) is
// exactly the blur/jagged-edges bug this replaces.
func (c *Client) rescale(scale float64) {
	c.scale = scale
	atlas, err := render.NewAtlas(c.cfg.Font.Size*scale, c.cfg.Font.LineHeight)
	if err != nil {
		log.Printf("bloo: rescale to %vx: rebuilding atlas: %v", scale, err)
		return
	}
	c.atlas = atlas
	padding, lineThickness, backgroundOpacity := paneTextureMetrics(c.cfg, scale)
	for _, p := range c.panes {
		p.Texture = render.NewPaneTexture(c.atlas, p.Cols, p.Rows,
			parseHexColor(c.cfg.Colors.Foreground), parseHexColor(c.cfg.Colors.Background),
			padding, lineThickness, backgroundOpacity)
		p.Dirty = true
	}
	cw, ch := c.atlas.CellSize()
	log.Printf("bloo: rescale: scale=%v fontSize=%v cellW=%v cellH=%v", scale, math.Round(c.cfg.Font.Size*scale), cw, ch)
}

func containsPane(n *layout.Node, id uint32) bool {
	if n == nil {
		return false
	}
	if n.Leaf {
		return n.PaneID == id
	}
	return containsPane(n.First, id) || containsPane(n.Second, id)
}

func firstLeaf(n *layout.Node) uint32 {
	if n == nil {
		return 0
	}
	if n.Leaf {
		return n.PaneID
	}
	if id := firstLeaf(n.First); id != 0 {
		return id
	}
	return firstLeaf(n.Second)
}

func layoutRect(r layout.Rect) layout.Rect { return r }

func (c *Client) Close() {
	for _, p := range c.panes {
		p.Term.Close()
	}
	if c.conn != nil {
		c.conn.Close()
	}
}
