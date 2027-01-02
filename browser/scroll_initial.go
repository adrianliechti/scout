package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Each scroll container follows its first scroll-initial-target as the
// document lays out until a script or the user takes over that scroller.
type initialScrolls struct {
	dirty, applying bool
	managed         nodeMap[bool]
}

func (c *Context) didScroll(n *html.Node) {
	if c.ly != nil && c.ly.initial != nil && !c.ly.initial.applying {
		c.ly.initial.managed.set(n, false)
	}
}

func (c *Context) applyInitialScrolls(t *layout.Tree) *layout.Tree {
	init := c.ly.initial
	if !init.dirty || init.applying {
		return t
	}
	init.applying = true
	defer func() { init.applying, init.dirty = false, false }()
	seen := map[*html.Node]bool{}
	t.Root.Walk(func(b *layout.Box) bool {
		if b.Style == nil || !b.Style.InitialScrollTarget || b.Node == nil || b.Node.Type != html.ElementNode || b.Pseudo != "" || b == t.Root {
			return true
		}
		dest := c.doc
		for a := b.Parent; a != nil; a = a.Parent {
			if an := a.ScrollNode(); a.IsScrollContainer() && an != nil && !c.isRootScroller(an) {
				dest = an
				break
			}
		}
		if seen[dest] || dest == c.doc && b.Fixed() {
			return true
		}
		seen[dest] = true
		use, ok := init.managed.lookup(dest)
		if !ok {
			x, y := c.windowScroll()
			if dest != c.doc {
				o := c.ly.scroll.get(dest)
				x, y = o[0], o[1]
			}
			use = x == 0 && y == 0
			init.managed.set(dest, use)
		}
		if !use {
			return true
		}
		block, inline := c.snapAlignment(b.Node, "start")
		c.scrollIntoViewIn(b.Node, block, inline, "instant", reachInitial)
		return true
	})
	if len(seen) > 0 {
		t = c.computeLayoutTree()
	}
	return t
}

func (c *Context) snapAlignment(n *html.Node, fallback string) (block, inline string) {
	block, inline = fallback, fallback
	if es := c.ly.styles[n].es; es != nil {
		if a := strings.Fields(c.cssGet(es, "scroll-snap-align")); len(a) > 0 {
			if a[0] != "none" {
				block = a[0]
			}
			if last := a[len(a)-1]; last != "none" {
				inline = last
			}
		}
	}
	return
}

// A mandatory snap axis can have a different destination from the
// initial target. Choose its closest valid alignment in this scrollport.
func (c *Context) snapInitialPosition(t *layout.Tree, box *layout.Box, x, y float64,
	project func(layout.Rect, string, string) (float64, float64)) (float64, float64) {
	n := box.ScrollNode()
	if box == t.Root {
		n = documentElement(c.doc)
	}
	es := c.ly.styles[n].es
	if es == nil {
		return x, y
	}
	fields := strings.Fields(c.cssGet(es, "scroll-snap-type"))
	if len(fields) != 2 || fields[1] != "mandatory" {
		return x, y
	}
	axis := fields[0]
	vertical := box.Style != nil && box.Style.WritingMode.Vertical()
	snapX := axis == "both" || axis == "x" || axis == "block" && vertical || axis == "inline" && !vertical
	snapY := axis == "both" || axis == "y" || axis == "block" && !vertical || axis == "inline" && vertical
	bestX, bestY, dx, dy := x, y, math.Inf(1), math.Inf(1)
	box.Walk(func(b *layout.Box) bool {
		if b == box {
			return true
		}
		if box == t.Root && b.Fixed() {
			return false
		}
		if b.Node != nil && b.Node.Type == html.ElementNode && b.Pseudo == "" {
			block, inline := c.snapAlignment(b.Node, "")
			if block != "" || inline != "" {
				ax, ay := project(c.scrollTargetRect(t, b.Node), block, inline)
				if vertical {
					block, inline = inline, block
				}
				if d := math.Abs(ax - x); snapX && inline != "" && d < dx {
					bestX, dx = ax, d
				}
				if d := math.Abs(ay - y); snapY && block != "" && d < dy {
					bestY, dy = ay, d
				}
			}
		}
		return !b.IsScrollContainer() || c.isRootScroller(b.ScrollNode())
	})
	return bestX, bestY
}
