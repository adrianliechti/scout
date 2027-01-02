package browser

import (
	"math"
	"slices"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Window scrolling (CSSOM View "scroll", "scrollTo", "scrollBy", scrollX/Y)
// and its events. The viewport scrolls between 0 and the end of the
// document, elements between the ends of their content. What moves queues a
// scroll event, one per frame whatever the number of moves ("run the scroll
// steps"), and a scrollend event.

type scrollState struct {
	x, y       float64
	generation uint64 // user or script moved the viewport
}

// scrollState returns c's viewport scroll state.
func (c *Context) scrollState() *scrollState {
	p := c.page
	if p.scrolls == nil {
		p.scrolls = map[*Context]*scrollState{}
	}
	s := p.scrolls[c]
	if s == nil {
		for k := range p.scrolls {
			if k.disposed {
				delete(p.scrolls, k)
			}
		}
		s = &scrollState{}
		p.scrolls[c] = s
	}
	return s
}

// windowScroll returns the viewport's scroll position, as of the last
// layout.
func (c *Context) windowScroll() (float64, float64) {
	if p := c.page; p.scrolls != nil {
		if s := p.scrolls[c]; s != nil {
			return s.x, s.y
		}
	}
	return 0, 0
}

// laidOutScroll is windowScroll after layout has applied initial targets
// and clamped the offset to the document's current extent.
func (c *Context) laidOutScroll() (float64, float64) {
	c.layoutTree()
	return c.windowScroll()
}

// ScrollViewportTo scrolls the viewport to (x, y) as the user does (no
// smooth scrolling), within the document: for a window that scrolls by
// itself, see Compositor. The page gets its scroll events at its next
// animation frame.
func (c *Context) ScrollViewportTo(x, y float64) {
	c.page.userScrolled = time.Now() // (frames go first while the user scrolls)
	if c.reloadScroll != nil && c.scrollRestoration == "auto" {
		// The window can keep scrolling while the parser is still building
		// the new document. Keep its latest position if it doesn't fit yet.
		*c.reloadScroll = [2]float64{x, y}
		c.restoreReloadScroll(false)
		return
	}
	c.scrollViewport(x, y, scrollByUser)
}

// ScrollShift returns how far scroll anchoring moved the page's viewport
// down in all, since the page was made: what is above what the user sees
// grew by that much. A window that scrolls by itself adds what the shift
// grew by since the frame it scrolled from.
func (c *Context) ScrollShift() float64 {
	c.laidOutScroll()
	return c.page.scrollShift
}

// ViewportScroll returns the viewport's scroll position.
func (c *Context) ViewportScroll() (x, y float64) { return c.windowScroll() }

// restoreReloadScroll waits for enough of the document to scroll to the
// saved position. At load, clamp it to the new document's extent.
func (c *Context) restoreReloadScroll(final bool) {
	p := c.reloadScroll
	if p == nil || c.scrollRestoration == "manual" {
		c.reloadScroll = nil
		return
	}
	if !final {
		root := documentElement(c.doc)
		if root == nil {
			return
		}
		mx, my, _ := c.maxScroll(root)
		if p[0] > mx || p[1] > my {
			return
		}
	}
	c.scrollViewportTo(p[0], p[1])
}

// scrollViewportTo moves the viewport to (x, y).
func (c *Context) scrollViewportTo(x, y float64) { c.scrollViewport(x, y, scrollByScript) }

func (c *Context) scrollViewport(x, y float64, by scrollKind) {
	c.reloadScroll = nil // a new user or script scroll takes precedence
	x, y = c.clampViewportScroll(x, y)
	stopped := by != scrollStep && c.rendering.smoothScrollOf(c.doc) >= 0
	if stopped {
		c.endSmoothScroll(c.doc, true)
	}
	s := c.scrollState()
	if x == s.x && y == s.y { // no movement, no event
		if stopped {
			c.scrollEnded(c.doc)
		}
		return
	}
	s.x, s.y = x, y
	s.generation++
	c.didScroll(c.doc)
	if c.ly != nil {
		delete(c.ly.anchors, nil)
	}
	c.scrolled(c.doc, by)
}

// clampViewportScroll returns the scroll position of the viewport nearest
// to (x, y).
func (c *Context) clampViewportScroll(x, y float64) (float64, float64) {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || v < 0 {
			return 0
		}
		if math.IsInf(v, 1) {
			return math.MaxFloat32
		}
		return v
	}
	if root := documentElement(c.doc); root != nil {
		// not beyond the document's end (its start, leftwards, where its
		// scroll origin is at the right)
		mx, my, _ := c.maxScroll(root)
		lo, mx := c.scrollRangeX(root, mx)
		if math.IsNaN(x) {
			x = 0
		}
		return c.snapScroll(math.Min(math.Max(x, lo), mx)), c.snapScroll(math.Min(clamp(y), my))
	}
	return clamp(x), clamp(y)
}

// scrollEvent is a scroll or scrollend event the next frame fires.
type scrollEvent struct {
	target *html.Node // an element, or the document for the viewport
	typ    string
}

// scrolled notes that an element (or the document: the viewport)
// scrolled, for the events of the next frame. A script's scroll, or a
// layout's, ends at once, the user's when a frame passes without another.
func (c *Context) scrolled(target *html.Node, by scrollKind) {
	c.cvFrame()
	if u := c.page.popup; u != nil && u.owner == c && (target == c.doc || c.flatContains(target, u.target)) {
		c.page.closePopup()
	}
	r := &c.rendering
	if !c.rendersFrames() {
		return
	}
	c.queueScrollEvent(target, "scroll")
	switch {
	case by == scrollByScript:
		c.scrollEnded(target)
	case by == scrollByUser && !slices.Contains(r.scrolling, target):
		r.scrolling = append(r.scrolling, target)
	}
	c.queueFrame(time.Time{})
}

// scrollEnded has the next frame fire a scrollend event.
func (c *Context) scrollEnded(target *html.Node) {
	if c.rendering.smoothScrollOf(target) >= 0 || !c.rendersFrames() {
		return // (a layout moved what is still on its way)
	}
	c.queueScrollEvent(target, "scrollend")
	c.queueFrame(time.Time{})
}

func (c *Context) queueScrollEvent(target *html.Node, typ string) {
	if e := (scrollEvent{target, typ}); !slices.Contains(c.rendering.scrolls, e) {
		c.rendering.scrolls = append(c.rendering.scrolls, e)
	}
}

// runScrollSteps fires the scroll events of a frame (the document's bubble
// to the window), before its animation frame callbacks.
func (c *Context) runScrollSteps() {
	r := &c.rendering
	if len(r.scrolls) == 0 && len(r.scrolling) == 0 {
		return
	}
	events, scrolling := r.scrolls, r.scrolling
	r.scrolls, r.scrolling = nil, nil
	for _, n := range scrolling {
		if slices.Contains(events, scrollEvent{n, "scroll"}) {
			r.scrolling = append(r.scrolling, n)
		} else {
			events = append(events, scrollEvent{n, "scrollend"})
		}
	}
	for _, e := range events {
		if c.disposed {
			return
		}
		c.fire(e.target, e.typ, e.target == c.doc, false)
	}
}

// scrollAnchor is what a scroller keeps in place when what is before it
// changes its size (layout/scrollanchor.go).
type scrollAnchor struct {
	scroller *html.Node // nil: the viewport
	node     *html.Node
	at       float64 // where it is, from the start of the scroller's view
	// the styles of its box and of those it is in, up to the scroller's
	path []anchorStyle
}

type anchorStyle struct {
	n  *html.Node
	st *layout.Style
}

// scrollAnchors finds, before a layout, the anchors of what is scrolled
// down, in the layout before it.
func (c *Context) scrollAnchors() []scrollAnchor {
	if c.fullscreen.transition {
		c.fullscreen.transition = false
		return nil
	}
	ly := c.ly
	if ly == nil || ly.last == nil || ly.last.tree == nil || ly.last.tree.Root == nil {
		return nil
	}
	// A header can finish expanding after the viewport reaches the top.
	// Follow the content back to its old position for the tile grid, too.
	x, y := c.windowScroll()
	follow := y > 0 || ly.anchorY != 0
	if !follow && len(ly.scrollers) == 0 {
		return nil
	}
	if ly.last.scrolled != ly.scrolled {
		// (where the elements that scrolled since have their content now)
		ly.last.tree, ly.last.scrolled = ly.last.tree.Reposition(), ly.scrolled
	}
	tree := ly.last.tree
	const spares = 12
	var out []scrollAnchor
	find := func(n *html.Node, b *layout.Box, view layout.Rect, moved float64) {
		if b.Style.WritingMode.Vertical() {
			return
		}
		pad := c.scrollPadding(b)
		view = layout.Rect{X: view.X + pad[3], Y: view.Y + pad[0], W: view.W - pad[1] - pad[3], H: view.H - pad[0] - pad[2]}
		scroller := b
		if n == nil {
			scroller = nil
		}
		found := tree.ScrollAnchors(scroller, view, tree.Box(ly.anchors[n]), spares, c.isConnected)
		for _, a := range found {
			sa := scrollAnchor{scroller: n, node: a.Node, at: a.AnchorTop() - moved}
			for p := a; p != nil; p = p.Parent {
				if p.Node != nil && p.Style != nil && !p.Anonymous() && p.Pseudo == "" {
					sa.path = append(sa.path, anchorStyle{p.Node, p.Style})
				}
				if p == b {
					break
				}
			}
			out = append(out, sa)
		}
	}
	for _, n := range ly.scrollers {
		b := tree.Box(n).ScrollBox()
		o := ly.scroll.get(n)
		if b == nil || !b.IsScrollContainer() || b.Field != nil || o[1] <= 0 {
			continue
		}
		view := b.Xform().Rect(b.PaddingBox())
		find(n, b, view, view.Y)
	}
	if follow {
		find(nil, tree.Root, layout.Rect{X: x, Y: y, W: tree.Viewport.W, H: tree.Viewport.H}, y)
	}
	return out
}

// scrollPadding returns the scroll-padding of a scroller, as laid out.
func (c *Context) scrollPadding(b *layout.Box) [4]float64 {
	if e, ok := c.ly.styles[b.Node]; ok && e.es != nil && b.Node != nil {
		pb := b.PaddingBox()
		return c.scrollEdgesOf(e.es, "scroll-padding-", pb.W, pb.H)
	}
	return [4]float64{}
}

// Becoming or ceasing to be absolutely positioned suppresses anchoring
// in enclosing scrollers, even when n is a sibling of the anchor
// (css-scroll-anchoring-1 §2.2.2).
func (c *Context) anchorPositionChanged(n *html.Node, from, to layout.Position) {
	absolute := func(p layout.Position) bool { return p == layout.PositionAbsolute || p == layout.PositionFixed }
	if absolute(from) == absolute(to) {
		return
	}
	c.ly.anchoring = slices.DeleteFunc(c.ly.anchoring, func(a scrollAnchor) bool {
		return a.scroller == nil || c.flatContains(a.scroller, n)
	})
}

// anchorMoved returns how far a layout moved the anchor of a scroller,
// which is scrolled to y, in it: 0 when a style of its own did.
func (c *Context) anchorMoved(tree *layout.Tree, anchors []scrollAnchor, scroller *html.Node, y float64) float64 {
	ly := c.lyState()
	var a *scrollAnchor
	var b *layout.Box
	for i := range anchors {
		if anchors[i].scroller == scroller {
			if b = tree.Box(anchors[i].node); b != nil {
				a = &anchors[i]
				break
			}
		}
	}
	if a == nil {
		delete(ly.anchors, scroller)
		return 0
	}
	for _, p := range a.path {
		if q := tree.Box(p.n); q == nil || q.Style == nil || p.st.MovesAnchor(q.Style) {
			delete(ly.anchors, scroller)
			return 0
		}
	}
	if ly.anchors == nil {
		ly.anchors = map[*html.Node]*html.Node{}
	}
	ly.anchors[scroller] = a.node
	tree.UpdateScrollSizes()
	at := b.AnchorTop() - y
	if a.scroller != nil {
		s := tree.Box(a.scroller).ScrollBox()
		at = b.AnchorTop() - s.Xform().Rect(s.PaddingBox()).Y
	} else {
		// Keep the exact translation for the compositor. A transition can
		// move all the content by less than one scroll step.
		ly.anchorY += at - a.at
		if y == 0 {
			return 0 // the viewport itself must stay at the top
		}
	}
	return math.Round(at) - math.Round(a.at)
}

// keepScrolls brings the scroll positions back into the ranges a new
// layout gives them, as Chrome does: a list that got shorter shows its
// end. The offsets of elements that don't scroll now (hidden ones) stay
// for when they do again. Before, what is scrolled moves with its anchor.
func (c *Context) keepScrolls(tree *layout.Tree) *layout.Tree {
	if tree == nil {
		return nil
	}
	ly := c.lyState()
	anchors := ly.anchoring
	if ly.initial != nil {
		ly.initial.dirty = true
	}
	moved := false
	for _, n := range ly.scrollers {
		b := tree.Box(n).ScrollBox()
		if b == nil || !b.IsScrollContainer() {
			continue
		}
		tree.UpdateScrollSizes()
		x0, x1, y0, y1 := c.scrollRange(b)
		o := ly.scroll.get(n)
		y := o[1] + c.anchorMoved(tree, anchors, n, o[1])
		if to := [2]float64{math.Min(math.Max(o[0], x0), x1), math.Min(math.Max(y, y0), y1)}; to != o {
			ly.scroll.set(n, to)
			moved = true
			if y != o[1] {
				c.smoothScrollMoved(n, to[1])
			}
			c.scrolled(n, scrollByScript)
		}
	}
	if moved {
		c.lyScrolled()
		tree = tree.Reposition()
		if lc := c.layoutCache; lc != nil {
			lc.tree, lc.scrolled = tree, ly.scrolled
		}
	}
	// A fullscreen player can shrink the document and clamp the original
	// offset. Restore it against the new layout on exit.
	ox, oy := c.windowScroll()
	x, y := ox, oy
	if saved := c.fullscreen.restore; saved != nil {
		c.fullscreen.restore = nil
		x, y = saved[0], saved[1]
	}
	if (x != 0 || y != 0 || x != ox || y != oy || ly.anchorY != 0) && tree.Root != nil {
		tree.UpdateScrollSizes()
		vw, vh := c.viewport()
		mx, my := math.Max(0, c.snapScroll(tree.Width)-vw), math.Max(0, c.snapScroll(tree.Height)-vh)
		lo := 0.0
		if tree.Root.ScrollsRTL() {
			lo, mx = -mx, 0
		}
		moved := c.anchorMoved(tree, anchors, nil, y)
		ty := y + moved
		if nx, ny := math.Min(math.Max(x, lo), mx), math.Min(math.Max(ty, 0), my); nx != ox || ny != oy {
			s := c.scrollState()
			s.x, s.y = nx, ny
			if moved != 0 && c == c.page.ctx {
				c.page.scrollShift += ny - y
			}
			if moved != 0 {
				c.smoothScrollMoved(c.doc, ny)
			}
			c.scrolled(c.doc, scrollByScript)
		}
	}
	return tree
}

// scrollsRemoved forgets the scroll positions of the elements in removed
// nodes, which are at their start when they are inserted again.
func (c *Context) scrollsRemoved(gone func(*html.Node) bool) {
	ly := c.ly
	if ly == nil || len(ly.scrollers) == 0 {
		return
	}
	ly.scrollers = slices.DeleteFunc(ly.scrollers, func(n *html.Node) bool {
		if !gone(n) {
			return false
		}
		ly.scroll.del(n)
		if ly.initial != nil {
			ly.initial.managed.del(n)
		}
		delete(ly.anchors, n)
		return true
	})
}

// installWindowScroll defines scroll, scrollTo, scrollBy and the scroll
// position attributes on the window.
func (c *Context) installWindowScroll(w *js.Object, replaceable func(name string, get func() js.Value)) {
	vm := c.realm()
	finite := func(v js.Value) float64 {
		f := toNum(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	// target reads scroll(x, y) or scroll({left, top}) relative to (bx, by).
	target := func(call *js.Call, name string, bx, by float64, rel bool) (float64, float64, string, bool) {
		x, y := c.windowScroll()
		if call.Len() >= 2 {
			dx, dy := finite(call.Args()[0]), finite(call.Args()[1])
			if rel {
				return x + dx, y + dy, "auto", true
			}
			return dx, dy, "auto", true
		}
		opt := call.Arg(0)
		if isNullish(opt) {
			return x, y, "auto", call.Len() > 0 || rel
		}
		o, ok := asObj(opt)
		if !ok {
			c.throwType("Failed to execute '" + name + "' on 'Window': The provided value is not of type 'ScrollToOptions'.")
		}
		behavior := scrollBehavior(c, o, name, "Window")
		nx, ny := bx, by
		if rel {
			nx, ny = x, y
		}
		if v := jsGet(o, "left"); !v.IsUndefined() {
			if rel {
				nx = x + finite(v)
			} else {
				nx = finite(v)
			}
		}
		if v := jsGet(o, "top"); !v.IsUndefined() {
			if rel {
				ny = y + finite(v)
			} else {
				ny = finite(v)
			}
		}
		return nx, ny, behavior, true
	}
	scrollTo := func(name string) func(*js.Call) (js.Value, error) {
		return func(call *js.Call) (js.Value, error) {
			return c.scrollPromise(func() {
				if !c.windowThis(call.This()) {
					c.throwType("Illegal invocation")
				}
				x, y := c.windowScroll()
				if nx, ny, behavior, ok := target(call, name, x, y, false); ok {
					c.scrollTo(documentElement(c.doc), nx, ny, behavior)
				}
			})
		}
	}
	_ = w.Set("scroll", newFn(vm, "scroll", scrollTo("scroll")))
	_ = w.Set("scrollTo", newFn(vm, "scrollTo", scrollTo("scrollTo")))
	_ = w.Set("scrollBy", newFn(vm, "scrollBy", func(call *js.Call) (js.Value, error) {
		return c.scrollPromise(func() {
			if !c.windowThis(call.This()) {
				c.throwType("Illegal invocation")
			}
			x, y := c.windowScroll()
			if nx, ny, behavior, ok := target(call, "scrollBy", x, y, true); ok {
				c.scrollTo(documentElement(c.doc), nx, ny, behavior)
			}
		})
	}))
	for _, name := range []string{"scroll", "scrollTo", "scrollBy"} {
		if f, ok := asObj(jsGet(w, name)); ok {
			_ = defineData(f, "name", js.Str(name), false, true, false)
		}
	}
	for _, name := range []string{"scrollX", "pageXOffset"} {
		replaceable(name, func() js.Value { x, _ := c.laidOutScroll(); return js.Number(x) })
	}
	for _, name := range []string{"scrollY", "pageYOffset"} {
		replaceable(name, func() js.Value { _, y := c.laidOutScroll(); return js.Number(y) })
	}
}

// scrollPromise runs the steps of a scroll method (scroll, scrollTo,
// scrollBy, scrollIntoView) and returns its promise, as Chrome does:
// resolved with {interrupted: false} once the scroll is done, or true when
// another took its place, rejected with what the steps threw (an argument
// that is no dictionary).
func (c *Context) scrollPromise(steps func()) (v js.Value, err error) {
	w, outer := &scrollWait{}, c.scrollWait
	c.scrollWait = w
	defer func() {
		c.scrollWait = outer
		if r := recover(); r != nil {
			t, ok := r.(*jsport.HostThrow)
			if !ok {
				panic(r)
			}
			v, err = c.rejectedPromise(jsErrorValue(c.realm(), t.Unwrap())), nil
		}
	}()
	steps()
	if w.left == 0 {
		return c.resolvedPromise(c.scrollResult(false)), nil
	}
	p, resolve, _ := c.realm().NewPromise()
	w.resolve = func(v js.Value) { resolve(v) }
	return p.Value(), nil
}

// scrollBehavior returns the behavior of a ScrollOptions dictionary o, and
// throws if it is no ScrollBehavior.
func scrollBehavior(c *Context, o *js.Object, method, iface string) string {
	if b := jsGet(o, "behavior"); !b.IsUndefined() {
		switch v := toStr(b); v {
		case "auto", "instant", "smooth":
			return v
		default:
			c.throwType("Failed to execute '" + method + "' on '" + iface + "': Failed to read the 'behavior' property from 'ScrollOptions': The provided value '" + v + "' is not a valid enum value of type ScrollBehavior.")
		}
	}
	return "auto"
}
