package client

import (
	"cmp"
	"slices"
)

// PaneState is a read-only snapshot of one pane's animated state, for
// tests and the demo harness.
type PaneState struct {
	ID         uint32
	Workspace  int
	X, Y, W, H float64
	Scale      float64
	Opacity    float64
	Focused    bool
	Closing    bool
}

// InspectPanes returns every live pane's current state, ordered by ID.
func (c *Client) InspectPanes() []PaneState {
	out := make([]PaneState, 0, len(c.panes))
	for id, p := range c.panes {
		out = append(out, PaneState{
			ID: id, Workspace: p.Workspace,
			X: p.X.Value(), Y: p.Y.Value(), W: p.W.Value(), H: p.H.Value(),
			Scale: p.Scale.Value(), Opacity: p.Opacity.Value(),
			Focused: id == c.focused, Closing: p.closing,
		})
	}
	slices.SortFunc(out, func(a, b PaneState) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
