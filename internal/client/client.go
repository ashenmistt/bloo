package client

import (
	"cmp"
	"log"
	"math"
	"os"
	"slices"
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
	replay bool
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

func (c *Client) retargetEvent(a *anim.AnimatedValue, event string, target float64) {
	c.retarget(a, c.cfg.Resolve(event), target)
}

// pendingSplit is a pane the server has been asked for but hasn't
// confirmed yet.
type pendingSplit struct {
	placeholder  uint32 // stands in for its id until the server picks one
	targetPaneID uint32 // may be an earlier placeholder; 0 if the workspace is empty
	workspace    int
	cwd          string
	cols, rows   int
	requestedAt  time.Time
}

const (
	// firstLocalID starts the ids the client makes up itself, for
	// placeholders and closing panes, clear of the server's.
	firstLocalID = 1 << 31

	// ptyResizeInterval is the least time between two resizes of one
	// pane, so holding a grow key doesn't bury the shell in SIGWINCH.
	ptyResizeInterval = 100 * time.Millisecond

	// pendingTimeout is when to stop expecting a requested pane. The
	// server stays silent if it fails to spawn a shell.
	pendingTimeout = 5 * time.Second

	maxReconnects = 5
	focusPulseIn  = 0.07 // seconds the focus glow takes to flare up
)

// serverLink is what Client needs from its connection to blood.
type serverLink interface {
	CreatePane(workspace int, cwd string, cols, rows int) error
	Input(paneID uint32, raw []byte) error
	Resize(paneID uint32, cols, rows, pixelW, pixelH int) error
	ClosePane(paneID uint32) error
	SaveLayout(blob []byte) error
	Detach() error
	Close() error
}

// Client orchestrates panes, layout, input and animation. cmd/bloo's
// Game wraps it with the window/HUD glue.
type Client struct {
	cfg  *config.Config
	conn serverLink

	// blood exits with its last pane, so losing the connection is normal;
	// the next new pane reconnects. See handleDisconnect.
	dial       func() (*ServerConn, error)
	online     bool
	dialing    bool
	reconnects int // since the last successful attach
	wantOpen   int // panes to open once attached

	atlas   *render.Atlas
	shaders *render.Shaders

	// shadowScratch is reused across frames (see draw.go's drawWorkspace)
	// as the accumulation target for every visible pane's shadow, so
	// overlapping shadows can be combined with a max blend before being
	// composited onto the real screen once — see render.DrawPaneShadow's
	// doc comment for why that order/blend matters.
	shadowScratch *ebiten.Image

	panes      map[uint32]*Pane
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

	repeat     keyRepeater
	dispatcher *Dispatcher
	pending    []pendingSplit

	transition *wsTransition
	hint       emptyHint

	trail     cursorTrail
	trailWarm bool // see drawCursorTrail

	sessionName string

	now         func() time.Time
	nextLocalID uint32
	borderAngle float64 // radians

	outputMu    sync.Mutex
	outputQueue []outputMsg
	heldOutput  []outputMsg // for panes whose PaneCreated is still on its way

	controlMu    sync.Mutex
	controlQueue []func()

	lastParseTime      time.Duration
	quitRequested      bool
	toggleHUDRequested bool
	copyRequested      bool
	pasteRequested     bool
}

func New(cfg *config.Config, socketPath, sessionName string) (*Client, error) {
	c, err := newClient(cfg)
	if err != nil {
		return nil, err
	}
	c.sessionName = sessionName
	c.dial = func() (*ServerConn, error) { return Connect(socketPath, "bloo", sessionName) }
	conn, err := c.dial()
	if err != nil {
		return nil, err
	}
	c.adopt(conn)
	return c, nil
}

// newClient builds a Client that isn't connected to anything.
func newClient(cfg *config.Config) (*Client, error) {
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
	return &Client{
		cfg: cfg, atlas: atlas, shaders: shaders,
		panes:      make(map[uint32]*Pane),
		workspaces: make(map[int]*layout.Node), zoomed: make(map[int]uint32),
		lastFocus:        make(map[int]uint32),
		currentWorkspace: 1,
		dispatcher:       NewDispatcher(cfg),
		now:              time.Now,
		nextLocalID:      firstLocalID,
		winW:             1280, winH: 800,
	}, nil
}

// adopt makes conn the live connection and starts reading from it.
//
// The callbacks run on ServerConn's reader goroutine. They must never
// touch c.panes/c.workspaces/etc. directly — those are
// main-goroutine-only state, read every frame by Update/Draw — so each
// one just enqueues a closure that Client.Update runs later, on the main
// goroutine. (OnReplay/OnOutput go through their own byte-only queue; see
// enqueueOutput.)
func (c *Client) adopt(conn *ServerConn) {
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
	conn.OnDisconnect = func() { c.enqueueControl(c.handleDisconnect) }
	c.conn, c.online = conn, true
	conn.Start()
}

// handleDisconnect runs when blood goes away, usually because its last
// pane exited, or because another window attached to the session. Either
// way every pane here is dead; the window stays open and empty.
func (c *Client) handleDisconnect() {
	if c.quitRequested || !c.online {
		return
	}
	c.conn.Close()
	c.online = false
	// A pane asked for while blood was already exiting is still wanted.
	c.wantOpen += len(c.pending)
	c.pending, c.heldOutput = nil, nil
	for _, p := range c.panes {
		if !p.closing {
			c.startClosing(p)
		}
	}
	clear(c.workspaces)
	clear(c.zoomed)
	clear(c.lastFocus)
	c.setFocus(0, false)
	if c.wantOpen > 0 {
		c.reconnect()
	}
}

// reconnect dials in the background, since starting blood takes a while
// and must not stall a closing animation.
func (c *Client) reconnect() {
	if c.dialing || c.dial == nil {
		return
	}
	if c.reconnects++; c.reconnects > maxReconnects {
		log.Printf("bloo: giving up on blood after %d attempts", maxReconnects)
		c.reconnects, c.wantOpen = 0, 0
		return
	}
	c.dialing = true
	go func() {
		conn, err := c.dial()
		c.enqueueControl(func() {
			c.dialing = false
			if err != nil {
				log.Printf("bloo: reconnecting: %v", err)
				c.reconnects, c.wantOpen = 0, 0
				return
			}
			c.adopt(conn)
		})
	}()
}

// enqueueControl queues fn to run on the main goroutine during the next
// Update, and wakes the render loop if it's currently idle (otherwise
// a control event arriving while idle — e.g. a pane finishing creation
// — could sit unprocessed until the next keypress).
func (c *Client) enqueueControl(fn func()) {
	c.controlMu.Lock()
	c.controlQueue = append(c.controlQueue, fn)
	c.controlMu.Unlock()
	ebiten.ScheduleFrame() //nolint:staticcheck // wakes platform.IdleUntilEvent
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
	c.reconnects = 0
	if len(ok.Panes) == 0 {
		n := max(c.wantOpen, 1)
		c.wantOpen = 0
		for range n {
			c.ActionNewPane()
		}
		return
	}
	c.wantOpen = 0

	workspaces, zoomed := decodeLayoutBlob(ok.LayoutBlob)
	if workspaces != nil {
		c.workspaces = workspaces
	}
	if zoomed != nil {
		c.zoomed = zoomed
	}

	for _, info := range ok.Panes {
		c.addPane(info.ID, info.Workspace, info.Cwd, info.Cols, info.Rows, layout.Rect{}).restored = true
	}
	// Panes can have come and gone since the layout was saved.
	for ws, tree := range c.workspaces {
		for _, id := range layout.Leaves(tree) {
			if c.panes[id] == nil {
				tree, _ = layout.Close(tree, id)
			}
		}
		c.workspaces[ws] = tree
	}
	slices.SortFunc(ok.Panes, func(a, b proto.PaneInfo) int { return cmp.Compare(a.ID, b.ID) })
	for _, info := range ok.Panes {
		// The tree wins over info.Workspace, which is only where the pane
		// was created.
		if ws, found := c.workspaceOf(info.ID); found {
			c.panes[info.ID].Workspace = ws
		} else {
			c.workspaces[info.Workspace] = c.insertPane(c.workspaces[info.Workspace], 0, info.ID)
		}
	}
	for ws, id := range c.zoomed {
		if !containsPane(c.workspaces[ws], id) {
			delete(c.zoomed, ws)
		}
	}

	// Restored panes should appear instantly where the saved layout puts
	// them, not animate in.
	for ws := range c.workspaces {
		c.placePanes(ws)
	}
	for _, p := range c.panes {
		if c.hiddenByZoom(p) {
			p.Opacity.Jump(0)
		}
	}
	if c.workspaces[c.currentWorkspace] == nil {
		for ws := 1; ws <= 9; ws++ {
			if c.workspaces[ws] != nil {
				c.currentWorkspace = ws
				break
			}
		}
	}
	c.setFocus(c.focusFor(c.currentWorkspace), false)
}

// addPane creates a pane at rest in rect.
func (c *Client) addPane(id uint32, ws int, cwd string, cols, rows int, rect layout.Rect) *Pane {
	// Captured now: this runs on the pane's own goroutine, and c.conn can
	// be replaced meanwhile.
	conn := c.conn
	p := NewPane(id, ws, cwd, cols, rows, c.atlas, rect.X, rect.Y, rect.W, rect.H, c.cfg, c.scale,
		func(b []byte) { conn.Input(id, b) })
	c.panes[id] = p
	return p
}

// handleReplay/handleOutput run on ServerConn's reader goroutine. They
// never touch c.panes or any terminal emulator directly — both are
// main-goroutine-only — they just enqueue raw bytes onto a thread-safe
// queue that Update() drains each frame.
func (c *Client) handleReplay(paneID uint32, data []byte) { c.enqueueOutput(paneID, data, true) }
func (c *Client) handleOutput(paneID uint32, data []byte) { c.enqueueOutput(paneID, data, false) }

func (c *Client) enqueueOutput(paneID uint32, data []byte, replay bool) {
	if len(data) == 0 {
		return
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	c.outputMu.Lock()
	c.outputQueue = append(c.outputQueue, outputMsg{paneID: paneID, data: cp, replay: replay})
	c.outputMu.Unlock()
	// Wake the render loop if it's idle: new PTY output must be parsed
	// and drawn even if nothing was animating when it arrived (a
	// background process printing while idle shouldn't just sit there
	// stale until the next keypress).
	ebiten.ScheduleFrame() //nolint:staticcheck // wakes platform.IdleUntilEvent
}

func (c *Client) takeOutputQueue() []outputMsg {
	c.outputMu.Lock()
	defer c.outputMu.Unlock()
	queue := c.outputQueue
	c.outputQueue = nil
	return queue
}

// routeOutput moves queued bytes into each target pane's own inbox.
// Called once per frame from the main goroutine, before the budgeted
// parse step. The server starts streaming a new pane's output before it
// announces the pane, so bytes for an unknown id are kept while one is
// expected.
func (c *Client) routeOutput(queue []outputMsg) {
	queue = append(c.heldOutput, queue...)
	c.heldOutput = nil
	for _, msg := range queue {
		if p, ok := c.panes[msg.paneID]; ok {
			if msg.replay && p.restored {
				p.QueueReplay(msg.data)
			} else {
				p.QueueOutput(msg.data)
			}
		} else if len(c.pending) > 0 {
			c.heldOutput = append(c.heldOutput, msg)
		}
	}
}

func (c *Client) handlePaneCreated(id uint32) {
	c.dropStalePending()
	// Without a matching request, open it at the focus; the impossible
	// 1x1 makes fitTerminals send its real size.
	ps := pendingSplit{targetPaneID: c.focused, workspace: c.currentWorkspace, cols: 1, rows: 1}
	if len(c.pending) > 0 {
		ps = c.pending[0]
		c.pending = c.pending[1:]
		for i := range c.pending {
			if c.pending[i].targetPaneID == ps.placeholder {
				c.pending[i].targetPaneID = id
			}
		}
	}
	ws := ps.workspace

	c.workspaces[ws] = c.insertPane(c.workspaces[ws], ps.targetPaneID, id)
	if c.zoomed[ws] != 0 {
		c.unzoom(ws) // or the new pane would open behind the zoomed one
	}

	p := c.addPane(id, ws, ps.cwd, ps.cols, ps.rows, c.layoutRects(ws)[id])
	p.Opacity.Jump(0)
	p.Scale.Jump(c.cfg.Animation.OpenScale)
	c.retargetEvent(p.Opacity, config.EventOpenFade, 1)
	c.retargetEvent(p.Scale, config.EventOpen, 1)
	c.applyLayout(ws, config.EventMove)

	if ws == c.currentWorkspace {
		c.setFocus(id, false)
	} else {
		c.lastFocus[ws] = id
	}
	c.saveLayout()
}

func (c *Client) handlePaneExited(paneID uint32, _ int) {
	c.removePane(paneID)
}

// --- actions ---

func (c *Client) focusedPane() *Pane {
	if p, ok := c.panes[c.focused]; ok {
		return p
	}
	return nil
}

func (c *Client) ActionNewPane() {
	if !c.online {
		c.wantOpen++
		c.reconnect()
		return
	}
	c.dropStalePending()
	ws := c.currentWorkspace
	cwd := os.Getenv("HOME")
	target := c.focused
	if fp := c.focusedPane(); fp != nil {
		cwd = fp.Cwd
	}
	// Focus will be on the last pane still on its way, so split that one.
	for _, ps := range c.pending {
		if ps.workspace == ws {
			target, cwd = ps.placeholder, ps.cwd
		}
	}

	// Work out where the pane will end up, so its shell starts at the
	// right size instead of being resized as soon as it opens.
	placeholder := c.newLocalID()
	tree := c.workspaces[ws]
	for _, ps := range c.pending {
		if ps.workspace == ws {
			tree = c.insertPane(tree, ps.targetPaneID, ps.placeholder)
		}
	}
	rect := c.rectsOf(c.insertPane(tree, target, placeholder))[placeholder]
	cols, rows := c.cellsFor(rect.W, rect.H)

	c.pending = append(c.pending, pendingSplit{
		placeholder: placeholder, targetPaneID: target, workspace: ws,
		cwd: cwd, cols: cols, rows: rows, requestedAt: c.now(),
	})
	if err := c.conn.CreatePane(ws, cwd, cols, rows); err != nil {
		log.Printf("bloo: CreatePane: %v", err)
	}
}

func (c *Client) dropStalePending() {
	c.pending = slices.DeleteFunc(c.pending, func(ps pendingSplit) bool {
		return c.now().Sub(ps.requestedAt) > pendingTimeout
	})
}

func (c *Client) newLocalID() uint32 {
	c.nextLocalID++
	return c.nextLocalID
}

func (c *Client) ActionClosePane() {
	if c.focused == 0 {
		return
	}
	id := c.focused
	if err := c.conn.ClosePane(id); err != nil {
		log.Printf("bloo: ClosePane: %v", err)
	}
	c.removePane(id)
}

// removePane takes a pane out of the layout. Its neighbours start moving
// into the space at the same moment it starts to shrink and fade.
func (c *Client) removePane(id uint32) {
	p := c.panes[id]
	if p == nil {
		return
	}
	ws, inTree := c.workspaceOf(id)
	heir := c.heir(ws, id)
	c.startClosing(p)
	if !inTree {
		return
	}
	c.detachFromTree(ws, id, heir)
	c.applyLayout(ws, config.EventMove)
	if c.focused == id {
		c.setFocus(heir, true)
	}
	c.saveLayout()
}

// startClosing turns p into a snapshot that shrinks and fades until
// reapClosedPanes drops it. It gets an id of its own, so nothing the
// server says can reach it, and so a restarted blood can reuse the old one.
func (c *Client) startClosing(p *Pane) {
	delete(c.panes, p.ID)
	p.ID = c.newLocalID()
	c.panes[p.ID] = p
	p.closing, p.departing = true, false
	p.takeInbox()
	c.retargetEvent(p.Scale, config.EventClose, c.cfg.Animation.CloseScale)
	c.retargetEvent(p.Opacity, config.EventCloseFade, 0)
}

// detachFromTree removes a pane from ws's tree and from everything that
// refers to it there.
func (c *Client) detachFromTree(ws int, id, heir uint32) {
	if tree, err := layout.Close(c.workspaces[ws], id); err == nil {
		c.workspaces[ws] = tree
	}
	if c.zoomed[ws] == id {
		delete(c.zoomed, ws)
	}
	if c.lastFocus[ws] == id {
		c.lastFocus[ws] = heir
	}
}

// heir picks who gets focus when a pane goes away: the closest pane of
// the sibling subtree, which is what expands into its space.
func (c *Client) heir(ws int, id uint32) uint32 {
	rects := c.rectsOf(c.workspaces[ws])
	r := rects[id]
	var best uint32
	bestDist := math.Inf(1)
	for _, other := range layout.Leaves(layout.Sibling(c.workspaces[ws], id)) {
		o := rects[other]
		if d := math.Hypot(o.X+o.W/2-r.X-r.W/2, o.Y+o.H/2-r.Y-r.H/2); d < bestDist {
			best, bestDist = other, d
		}
	}
	return best
}

func (c *Client) ActionFocusDir(dir layout.Direction) {
	tree := c.workspaces[c.currentWorkspace]
	if tree == nil || c.focused == 0 {
		return
	}
	if next, ok := layout.FindNeighbor(c.rectsOf(tree), c.focused, dir); ok {
		c.setFocus(next, true)
	}
}

// setFocus is the only place focus changes. id is a pane on the current
// workspace, or 0 for none. pulse flares the glow, for when the eye has
// to find where focus went.
func (c *Client) setFocus(id uint32, pulse bool) {
	p := c.panes[id]
	pulse = pulse && id != c.focused
	c.focused = id
	if p != nil {
		ws := c.currentWorkspace
		c.lastFocus[ws] = id
		if z := c.zoomed[ws]; z != 0 && z != id {
			c.unzoom(ws)
			c.saveLayout()
		}
	}
	for _, other := range c.panes {
		amount := 0.0
		if other == p {
			amount = 1
		}
		c.retargetEvent(other.BorderFocus, config.EventFocus, amount)
	}
	if p != nil && pulse && c.cfg.Animation.Enabled && c.cfg.Border.FocusPulseMs > 0 {
		// Fades back out in advance.
		p.PulseGlow.Reconfigure(anim.Snappy, focusPulseIn)
		p.PulseGlow.SetTarget(1)
	}
}

// focusFor is the pane to focus on arriving at ws.
func (c *Client) focusFor(ws int) uint32 {
	if z := c.zoomed[ws]; containsPane(c.workspaces[ws], z) {
		return z // focusing any other pane would unzoom it
	}
	if last := c.lastFocus[ws]; containsPane(c.workspaces[ws], last) {
		return last
	}
	return firstLeaf(c.workspaces[ws])
}

func (c *Client) ActionSwapDir(dir layout.Direction) {
	tree := c.workspaces[c.currentWorkspace]
	if tree == nil || c.focused == 0 {
		return
	}
	other, ok := layout.FindNeighbor(c.rectsOf(tree), c.focused, dir)
	if !ok {
		return
	}
	newTree, err := layout.Swap(tree, c.focused, other)
	if err != nil {
		return
	}
	c.workspaces[c.currentWorkspace] = newTree
	c.applyLayout(c.currentWorkspace, config.EventSwap)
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
	c.applyLayout(c.currentWorkspace, config.EventResize)
	c.saveLayout()
}

func (c *Client) ActionToggleZoom() {
	ws := c.currentWorkspace
	if c.zoomed[ws] != 0 {
		c.unzoom(ws)
	} else if p := c.focusedPane(); p != nil {
		c.zoomed[ws] = p.ID
		p.raised = true
		c.applyLayout(ws, config.EventZoom)
	}
	c.saveLayout()
}

func (c *Client) unzoom(ws int) {
	if p := c.panes[c.zoomed[ws]]; p != nil {
		p.raised = true
	}
	delete(c.zoomed, ws)
	c.applyLayout(ws, config.EventZoom)
}

func (c *Client) ActionSwitchWorkspace(n int) {
	if n == c.currentWorkspace {
		return
	}
	for id, p := range c.panes {
		if p.departing && containsPane(c.workspaces[n], id) {
			c.land(p)
		}
	}
	c.slideTo(n)
	c.currentWorkspace = n
	c.setFocus(c.focusFor(n), false)
}

// ActionMoveToWorkspace sends the focused pane to workspace n. It fades
// out where it is, like a closing pane, and is waiting in place on n.
func (c *Client) ActionMoveToWorkspace(n int) {
	id, oldWS := c.focused, c.currentWorkspace
	p := c.panes[id]
	if p == nil || n == oldWS {
		return
	}
	heir := c.heir(oldWS, id)
	c.detachFromTree(oldWS, id, heir)
	c.workspaces[n] = c.insertPane(c.workspaces[n], c.focusFor(n), id)
	delete(c.zoomed, n)
	c.lastFocus[n] = id

	p.departing = true
	c.retargetEvent(p.Scale, config.EventClose, c.cfg.Animation.CloseScale)
	c.retargetEvent(p.Opacity, config.EventCloseFade, 0)

	c.applyLayout(oldWS, config.EventMove)
	c.applyLayout(n, config.EventMove)
	c.setFocus(heir, true)
	c.saveLayout()
}

// land puts a pane that left for another workspace in its place there.
func (c *Client) land(p *Pane) {
	p.departing = false
	if ws, ok := c.workspaceOf(p.ID); ok {
		p.Workspace = ws
		p.jumpRect(c.layoutRects(ws)[p.ID])
	}
	p.Scale.Jump(1)
	p.Opacity.Jump(1)
	if c.hiddenByZoom(p) {
		p.Opacity.Jump(0)
	}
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
	if c.online {
		_ = c.conn.Detach()
	}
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

// rectsOf tiles tree over the window, ignoring zoom.
func (c *Client) rectsOf(tree *layout.Node) map[uint32]layout.Rect {
	return layout.ComputeRects(tree, c.workspaceBounds(), c.cfg.Gaps.Inner*c.scale)
}

// layoutRects is where every pane of ws belongs.
func (c *Client) layoutRects(ws int) map[uint32]layout.Rect {
	rects := c.rectsOf(c.workspaces[ws])
	if id := c.zoomed[ws]; id != 0 {
		full := layout.ComputeRects(layout.NewLeaf(id), c.workspaceBounds(), c.cfg.Gaps.Outer*c.scale)
		rects[id] = full[id]
	}
	return rects
}

// insertPane splits target to make room for id. A target that is gone
// falls back to the first pane; splitting an empty tree fills it.
func (c *Client) insertPane(tree *layout.Node, target, id uint32) *layout.Node {
	if tree == nil {
		return layout.NewLeaf(id)
	}
	if !containsPane(tree, target) {
		target = firstLeaf(tree)
	}
	split, err := layout.Split(tree, target, id, c.rectsOf(tree)[target])
	if err != nil {
		log.Printf("bloo: Split: %v", err)
		return tree
	}
	return split
}

func (c *Client) workspaceOf(id uint32) (ws int, ok bool) {
	for ws, tree := range c.workspaces {
		if containsPane(tree, id) {
			return ws, true
		}
	}
	return 0, false
}

func (c *Client) hiddenByZoom(p *Pane) bool {
	z := c.zoomed[p.Workspace]
	return z != 0 && z != p.ID
}

// cellsFor is the terminal size that fits a w x h pane.
func (c *Client) cellsFor(w, h float64) (cols, rows int) {
	cw, ch := c.atlas.CellSize()
	pad := 2 * c.cfg.Font.InnerPadding * c.scale
	return max(int((w-pad)/cw), 1), max(int((h-pad)/ch), 1)
}

// applyLayout sends every pane of a workspace towards where it belongs,
// using event's curve. Panes under a zoomed one fade out in place.
func (c *Client) applyLayout(ws int, event string) {
	spec := c.cfg.Resolve(event)
	for id, r := range c.layoutRects(ws) {
		p := c.panes[id]
		if p == nil || p.departing {
			continue
		}
		if p.Opacity.Value() == 0 {
			p.jumpRect(r) // nothing to see gliding
		} else {
			c.retarget(p.X, spec, r.X)
			c.retarget(p.Y, spec, r.Y)
			c.retarget(p.W, spec, r.W)
			c.retarget(p.H, spec, r.H)
		}
		if c.hiddenByZoom(p) {
			c.retargetEvent(p.Opacity, config.EventCloseFade, 0)
		} else {
			c.retargetEvent(p.Opacity, config.EventOpenFade, 1)
		}
	}
}

// placePanes puts a workspace's panes where they belong, unanimated.
func (c *Client) placePanes(ws int) {
	for id, r := range c.layoutRects(ws) {
		if p := c.panes[id]; p != nil && !p.departing {
			p.jumpRect(r)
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
	if !c.online {
		return
	}
	blob := encodeLayoutBlob(c.workspaces, c.zoomed)
	if err := c.conn.SaveLayout(blob); err != nil {
		log.Printf("bloo: SaveLayout: %v", err)
	}
}

// Resize handles a live window resize and/or device-scale-factor change:
// per spec, "no animation; layout follows the window live." cmd/bloo's
// LayoutF calls this on every frame, so an unchanged size must not touch
// anything: jumping the rects here would cut every animation short.
// The PTYs follow at fitTerminals' limited rate.
func (c *Client) Resize(w, h, scale float64) {
	if w == c.winW && h == c.winH && scale == c.scale {
		return
	}
	if scale != c.scale {
		c.rescale(scale)
	}
	c.winW, c.winH = w, h
	for ws := range c.workspaces {
		c.placePanes(ws)
	}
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
	padding, lineThickness := paneTextureMetrics(c.cfg, scale)
	for id, p := range c.panes {
		if p.closing {
			// Laid out in the old pixels, and gone in a moment anyway.
			p.Term.Close()
			delete(c.panes, id)
			continue
		}
		p.Texture = render.NewPaneTexture(c.atlas, p.Cols, p.Rows,
			parseHexColor(c.cfg.Colors.Foreground), parseHexColor(c.cfg.Colors.Background),
			padding, lineThickness)
		p.Dirty = true
	}
	cw, ch := c.atlas.CellSize()
	log.Printf("bloo: rescale: scale=%v fontSize=%v cellW=%v cellH=%v", scale, math.Round(c.cfg.Font.Size*scale), cw, ch)
}

// SetConfig applies a changed config to everything already open. It is
// safe to call from any goroutine.
func (c *Client) SetConfig(cfg *config.Config) {
	c.enqueueControl(func() {
		c.cfg = cfg
		c.dispatcher = NewDispatcher(cfg)
		c.rescale(c.scale)
		for _, p := range c.panes {
			p.applyColors(cfg)
		}
		for ws := range c.workspaces {
			c.applyLayout(ws, config.EventResize)
		}
	})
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

func (c *Client) Close() {
	for _, p := range c.panes {
		p.Term.Close()
	}
	if c.conn != nil {
		c.conn.Close()
	}
}
