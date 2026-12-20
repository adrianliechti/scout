package browser

// content-visibility (css-contain-2 §4) and contain-intrinsic-size (§3.3):
// the state of the elements with content-visibility: auto, which depends
// on where the layout puts them (layout/contain.go skips their contents
// when they are not relevant to the user), their last remembered sizes,
// and the contentvisibilityautostatechange events.

import (
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// cssExpandIntrinsicSize splits contain-intrinsic-size into its width and
// height: [auto]? [none | <length [0,∞]>], once for both or once each.
func cssExpandIntrinsicSize(vals []cssValue) ([]string, bool) {
	var out []string
	auto := false
	for _, p := range cssSplitSpaces(cssTrimWS(vals)) {
		if len(p) != 1 {
			return nil, false
		}
		v := &p[0]
		switch {
		case v.isIdent("auto") && !auto:
			auto = true
			continue
		case v.isIdent("none"):
			out = append(out, "none")
		default:
			s, ok := cssLengthValue(v, false, true, false)
			if !ok || cssHasAnchorFn([]cssValue{*v}) {
				return nil, false
			}
			out = append(out, s)
		}
		if auto {
			out[len(out)-1] = "auto " + out[len(out)-1]
			auto = false
		}
	}
	switch {
	case auto || len(out) == 0 || len(out) > 2:
		return nil, false
	case len(out) == 1:
		out = append(out, out[0])
	}
	return out, true
}

// lyIntrinsicSize maps a computed contain-intrinsic-width or -height.
func (s *lyStyler) intrinsicSize(es *cssElemStyle, v string, fs float64) layout.IntrinsicSize {
	var is layout.IntrinsicSize
	if rest, ok := strings.CutPrefix(v, "auto "); ok {
		is.Auto, v = true, rest
	}
	if v == "none" || v == "" {
		is.None = true
		return is
	}
	is.Px = s.px(es, v, fs)
	return is
}

// autoVisState is what scout knows of an element with content-visibility:
// auto, or with contain-intrinsic-size: auto.
type autoVisState struct {
	known   bool // its relevance was determined (until then it is skipped, as in Chrome)
	skipped bool
	// the last remembered size of its content box (contain-intrinsic-size:
	// auto), on each axis
	rem    [2]float64
	hasRem [2]bool
	seen   int // the update that last saw it
}

// ContentVisibility implements layout.ContentVisibilityStyler.
func (s *lyStyler) ContentVisibility(n *html.Node) (bool, [2]float64, [2]bool) {
	st := s.c.lyState().av[n]
	if st == nil {
		return true, [2]float64{}, [2]bool{}
	}
	return st.skipped || !st.known, st.rem, st.hasRem
}

// cvMargin is how far from the viewport a box with content-visibility:
// auto is relevant to the user: Chrome grows the box by 150% of the
// viewport's size on each side, clips it by its scroll containers, and
// tells whether that intersects the viewport.
const cvMargin = 1.5

// cvUpdate determines, after a layout, which elements with
// content-visibility: auto are relevant to the user (css-contain-2 §4.1:
// near the viewport, or holding the focus), remembers the sizes of
// those with contain-intrinsic-size: auto that are laid out with their
// contents, and queues their contentvisibilityautostatechange events. It
// reports whether a state changed, which the layout then takes in (the
// changed elements are laid out again).
func (c *Context) cvUpdate(tree *layout.Tree) bool {
	ly := c.lyState()
	if tree == nil || tree.Root == nil {
		return false
	}
	vw, vh := c.viewport()
	sx, sy := c.windowScroll()
	ly.avScroll, ly.avTree = [2]float64{sx, sy}, tree
	view := layout.Rect{X: sx, Y: sy, W: vw, H: vh}
	margin := [2]float64{cvMargin * vw, cvMargin * vh}
	full := ly.avView != nil
	if full {
		// a full-page screenshot: the whole document is in view
		view = layout.Rect{X: ly.avView[0], Y: ly.avView[1], W: ly.avView[2], H: ly.avView[3]}
		margin = [2]float64{}
	}
	ly.avGen++
	changed := false
	var dirty, first, changes []*html.Node
	var walk func(b *layout.Box, clip layout.Rect, clipped bool)
	walk = func(b *layout.Box, clip layout.Rect, clipped bool) {
		st := b.Style
		n := b.Node
		if n != nil && b.Pseudo == "" && n.Type == html.ElementNode && !b.IsInline() && !b.Anonymous() &&
			(st.ContentVisibility == layout.CVAuto || st.IntrinsicW.Auto || st.IntrinsicH.Auto) {
			s := ly.av[n]
			if s == nil {
				s = &autoVisState{}
				if ly.av == nil {
					ly.av = map[*html.Node]*autoVisState{}
				}
				ly.av[n] = s
			}
			s.seen = ly.avGen
			if st.ContentVisibility == layout.CVAuto {
				r := b.BorderBox()
				if xs := b.Rects(); len(xs) > 0 {
					r = xs[0]
				}
				if b.Fixed() {
					r = r.Translate(sx, sy)
				}
				// (Chrome's observer grows the target by the margin, then
				// clips it by its scrollers and intersects the viewport)
				r = layout.Rect{X: r.X - margin[0], Y: r.Y - margin[1], W: r.W + 2*margin[0], H: r.H + 2*margin[1]}
				if clipped {
					if !cvOverlaps(r, clip) {
						r = layout.Rect{X: -1e9, Y: -1e9}
					} else {
						r = r.Intersect(clip)
					}
				}
				relevant := c.cvFocusWithin(n) || cvOverlaps(r, view)
				if !s.known {
					// Chrome starts it skipped, then finds it relevant
					s.known, s.skipped = true, true
					first = append(first, n)
				}
				if s.skipped == relevant {
					s.skipped = !relevant
					changes = append(changes, n)
					dirty = append(dirty, n)
					changed = true
				}
			}
			if !b.Skipped() && st.Contain&(layout.ContainSizeW|layout.ContainSizeH) == 0 && !full {
				// its last remembered size: its content box's
				cb := b.ContentBox()
				rem, has := [2]float64{cb.W, cb.H}, [2]bool{st.IntrinsicW.Auto, st.IntrinsicH.Auto}
				s.rem, s.hasRem = rem, has
			}
		}
		if b.Skipped() {
			return // (relevance is about what is rendered)
		}
		if b.IsScrollContainer() || st.OverflowX != layout.OverflowVisible || st.OverflowY != layout.OverflowVisible {
			pb := b.PaddingBox()
			if b.Fixed() {
				pb = pb.Translate(sx, sy)
			}
			if clipped {
				pb = pb.Intersect(clip)
			}
			clip, clipped = pb, true
		}
		for _, ch := range b.Children {
			walk(ch, clip, clipped)
		}
	}
	walk(tree.Root, layout.Rect{}, false)
	for n, s := range ly.av {
		if s.seen != ly.avGen && !c.isConnected(n) {
			delete(ly.av, n)
		}
	}
	// the events: those of the elements seen first (skipped), then the
	// changes, as Chrome orders them
	for _, n := range first {
		if !full {
			c.cvQueueEvent(n, true)
		}
	}
	for _, n := range changes {
		if !full {
			c.cvQueueEvent(n, ly.av[n].skipped)
		}
	}
	if changed {
		c.lyStateChanged(dirty...)
	}
	return changed
}

// cvOverlaps reports whether r intersects v (an edge in common is not
// enough, as for an IntersectionObserver).
func cvOverlaps(r, v layout.Rect) bool {
	return r.X < v.Right() && r.Right() > v.X && r.Y < v.Bottom() && r.Bottom() > v.Y ||
		(r.W == 0 || r.H == 0) && r.X >= v.X && r.X <= v.Right() && r.Y >= v.Y && r.Y <= v.Bottom()
}

// cvFocusWithin reports whether n holds the focused element (the
// selection, the top layer and find-in-page also make an element
// relevant to the user in Chrome; scout's skipped contents stay in its
// text output, find and accessibility tree anyway).
func (c *Context) cvFocusWithin(n *html.Node) bool {
	for f := c.focused; f != nil; f = c.cssInheritParent(f) {
		if f == n {
			return true
		}
	}
	return false
}

// cvQueueEvent queues a contentvisibilityautostatechange event at n.
func (c *Context) cvQueueEvent(n *html.Node, skipped bool) {
	if c.realm == nil {
		return
	}
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		if !c.isConnected(n) {
			return js.Undefined, nil
		}
		ev := c.newEventObject("ContentVisibilityAutoStateChangeEvent", "contentvisibilityautostatechange", true, true)
		c.setEventField(ev, "skipped", skipped)
		c.dispatch(c.wrap(n).Object(), ev)
		return js.Undefined, nil
	}), 0, false, nil)
}

// cvSkipped reports whether n's contents are skipped by its
// content-visibility: hidden, or auto when not relevant to the user.
func (c *Context) cvSkipped(n *html.Node) bool {
	if c.cssSkipsContents(n) {
		return true
	}
	if n.Type != html.ElementNode || c.cssProp(n, "content-visibility") != "auto" {
		return false
	}
	b := c.lyBox(n)
	return b != nil && b.Skipped()
}

// cvFrame runs, at the next frame, the rendering update that determines
// content-visibility: auto's states, when a script listens for their
// changes: scout lays pages out on demand, Chrome at every frame.
func (c *Context) cvFrame() {
	ly := c.lyState()
	if !ly.avListen || ly.avFrame || c.disposed || c.realm == nil {
		return
	}
	ly.avFrame = true
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		ly.avFrame = false
		if !c.disposed && c.doc != nil {
			c.layoutTree()
		}
		return js.Undefined, nil
	}), 16*time.Millisecond, false, nil)
}

// cvListen notes a listener for contentvisibilityautostatechange events.
func (c *Context) cvListen(typ string) {
	if typ != "contentvisibilityautostatechange" {
		return
	}
	c.lyState().avListen = true
	c.cvFrame()
}

// cvFullPage lays the document out with the contents of every element
// with content-visibility: auto rendered, for a full-page screenshot: the
// captured area is the whole document, so all of it is on screen. (Chrome's
// full-page screenshots, as Playwright takes them, leave the off-screen
// ones skipped.) restore lays it out as it was, without events.
func (c *Context) cvFullPage() (restore func()) {
	ly := c.lyState()
	c.layoutTree() // (the styles say whether there are any)
	if !ly.avStyles {
		return func() {}
	}
	saved := make(map[*html.Node]autoVisState, len(ly.av))
	for n, s := range ly.av {
		saved[n] = *s
	}
	vw, vh := c.viewport()
	for range 4 {
		tree := c.layoutTree()
		if tree == nil {
			break
		}
		w, h := max(vw, tree.Width), max(vh, tree.Height)
		if ly.avView != nil && ly.avView[2] >= w && ly.avView[3] >= h {
			break
		}
		ly.avView = &[4]float64{0, 0, w, h}
	}
	return func() {
		ly.avView = nil
		var dirty []*html.Node
		for n, s := range ly.av {
			old, ok := saved[n]
			if !ok {
				continue
			}
			if old.skipped != s.skipped || old.known != s.known {
				dirty = append(dirty, n)
			}
			*s = old
		}
		if len(dirty) > 0 {
			c.lyStateChanged(dirty...)
		}
	}
}
