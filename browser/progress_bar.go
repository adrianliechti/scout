package browser

import (
	"math"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// The bar of a <progress> without a value moves to and fro (paint.gauge),
// while it is in view.

// busyPeriod is how long the bar takes there and back
// (LayoutThemeDefault::AnimationDurationForProgressBar), and busyRate how
// often a second it moves.
const (
	busyPeriod = 2500 * time.Millisecond
	busyRate   = 30
)

type busyBars struct {
	nodes map[*html.Node]struct{} // that were styled as such
	start time.Time
	phase float64 // where they are in the period (0 to 1)
}

// noteBar keeps track of a progress element that is styled.
func (c *Context) noteBar(n *html.Node, native bool) {
	b := &c.lyState().busy
	if _, value := getAttr(n, "value"); value || !native {
		delete(b.nodes, n)
		return
	}
	if b.nodes == nil {
		b.nodes = map[*html.Node]struct{}{}
	}
	b.nodes[n] = struct{}{}
}

// moveBars moves the bars when it is time for that and one is in view.
func (c *Context) moveBars(now time.Time) {
	ly := c.lyState()
	b := &ly.busy
	if len(b.nodes) == 0 || ly.last == nil || ly.last.tree == nil {
		return
	}
	if b.start.IsZero() {
		b.start = now
	}
	at := float64(now.Sub(b.start)%busyPeriod) / float64(busyPeriod)
	steps := busyRate * busyPeriod.Seconds()
	phase := math.Floor(at*steps) / steps
	if phase == b.phase {
		return
	}
	sx, sy := c.windowScroll()
	view := layout.Rect{X: sx, Y: sy, W: ly.last.vw, H: ly.last.vh}
	seen := false
	for n := range b.nodes {
		if !c.isConnected(n) {
			delete(b.nodes, n)
			continue
		}
		box := ly.last.tree.Box(n)
		if box == nil {
			continue
		}
		r := box.BorderBox()
		seen = seen || box.Fixed() || r.X < view.X+view.W && r.X+r.W > view.X && r.Y < view.Y+view.H && r.Y+r.H > view.Y
	}
	if seen {
		b.phase = phase
		ly.imageRevision++
	}
}
