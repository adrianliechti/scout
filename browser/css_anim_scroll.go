package browser

// Anonymous scroll timelines (CSS Scroll-driven Animations §2). Their
// time comes from the scroll offset and range of the source box.

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout"
)

type cssScrollTimeline struct {
	key          cssStyleKey
	source, axis string
	start, end   layout.Length
}

// cssScrollArgs accepts a scroller and an axis in either order.
func cssScrollArgs(timeline string) (source, axis string) {
	args, ok := strings.CutPrefix(timeline, "scroll(")
	if !ok || !strings.HasSuffix(args, ")") {
		return "", ""
	}
	for _, arg := range strings.Fields(strings.TrimSuffix(args, ")")) {
		switch {
		case source == "" && (arg == "root" || arg == "self" || arg == "nearest"):
			source = arg
		case axis == "" && (arg == "block" || arg == "inline" || arg == "x" || arg == "y"):
			axis = arg
		default:
			return "", ""
		}
	}
	if source == "" {
		source = "nearest"
	}
	if axis == "" {
		axis = "block"
	}
	return source, axis
}

// offset reads the finished boxes directly. The DOM scroll accessors
// would ask for layout again while sampling this very timeline.
func (t cssScrollTimeline) offset(c *Context, tree *layout.Tree) (pos, extent float64) {
	b := tree.Root
	if t.source != "root" {
		if t.key.pseudo != "" {
			b = tree.PseudoBox(t.key.n, t.key.pseudo)
		} else {
			b = tree.Box(t.key.n)
		}
		if b == nil {
			return 0, 0
		}
		if t.source == "nearest" {
			b = b.Parent
			for b != nil && b != tree.Root && !b.IsScrollContainer() {
				b = b.Parent
			}
		}
	}
	var sx, sy, mx, my float64
	if b == nil || b == tree.Root || c.isRootScroller(b.Node) {
		b = tree.Root
		sx, sy = c.windowScroll()
		mx, my = c.snapScroll(tree.Width)-tree.Viewport.W, c.snapScroll(tree.Height)-tree.Viewport.H
	} else {
		b = b.ScrollBox()
		if !b.IsScrollContainer() {
			return 0, 0
		}
		sx, sy = b.ScrollOffset()
		mx, my = c.scrollRoom(b)
	}
	vertical := b.Style.WritingMode.Vertical()
	if t.axis == "x" || t.axis == "inline" && !vertical || t.axis == "block" && vertical {
		return math.Abs(sx), mx
	}
	return math.Abs(sy), my
}

// cssSampleScrollAnimations samples once from the finished layout. An
// effect can change the scroll range itself, so the layout that applies
// the sample mustn't sample it again.
func (c *Context) cssSampleScrollAnimations(tree *layout.Tree) bool {
	if tree == nil || tree.Root == nil || c.css == nil || c.css.anim == nil || len(c.css.anim.scroll) == 0 {
		return false
	}
	tree.UpdateScrollSizes()
	changed := false
	for an, t := range c.css.anim.scroll {
		e := &an.eff
		if an.scripted || an.paused && !e.idle {
			continue
		}
		pos, extent := t.offset(c, tree)
		start, end := t.start.Or(extent, 0), t.end.Or(extent, extent)
		idle := extent <= 0
		local := 0.0
		if !idle {
			// An empty attachment range jumps from before to after at
			// its start. An empty scroll range has no time at all.
			switch {
			case pos < start:
				local = -1
			case pos >= end:
				local = e.tm.endTime()
			default:
				local = (pos - start) / (end - start) * e.tm.endTime()
			}
		}
		if e.idle == idle && e.hold == local {
			continue
		}
		e.idle, e.hold = idle, local
		if idle || e.tm.phase(local, false) != cssPhaseAfter {
			an.ended = false
		}
		c.cssAnimTold(an.obj, false, 0)
		c.cssAnimReschedule(t.key, an)
		c.cssAnimChanged(t.key)
		changed = true
	}
	return changed
}
