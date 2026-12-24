package client

import (
	"testing"
	"time"
)

func TestEmptyWorkspaceShowsHint(t *testing.T) {
	c := newDrawClient(t, 800, 400, 1)
	if got := c.hintText(); got != "Cmd+Enter for a new pane" {
		t.Fatalf("hint = %q", got)
	}
	frames := 0
	for c.updateHint(8 * time.Millisecond) {
		if frames++; frames > 200 {
			t.Fatal("hint never settles, so the app could never idle")
		}
	}
	if a := c.drawPixels().RGBAAt(400, 200).A; a == 0 {
		t.Fatal("no hint in an empty workspace")
	}
	c.wantOpen = 1
	for c.updateHint(8 * time.Millisecond) {
	}
	if a := c.drawPixels().RGBAAt(400, 200).A; a != 0 {
		t.Fatal("hint still showing while a pane is on its way")
	}
}
