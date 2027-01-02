package browser

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// CSSOM View geometry of elements: offset*, client*, scroll* and element
// scrolling, from the layout (layout.go).

// isRootScroller reports whether n's scroll position is the viewport's:
// the root element (and the body in quirks mode).
func (c *Context) isRootScroller(n *html.Node) bool {
	if n == documentElement(c.doc) {
		return true
	}
	return isTag(n, "body") && n.Parent == documentElement(c.doc) && c.quirksMode()
}

func (c *Context) quirksMode() bool {
	return c.doc != nil && c.doc.FirstChild != nil && !hasDoctype(c.doc)
}

func hasDoctype(doc *html.Node) bool {
	for ch := doc.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.DoctypeNode {
			return true
		}
	}
	return false
}

// offsetRect returns offsetLeft, offsetTop, offsetWidth and offsetHeight,
// in px of the unzoomed element, as are the values of clientRect.
func (c *Context) offsetRect(n *html.Node) (x, y, w, h float64) {
	b := c.lyBox(n)
	if b == nil || isTag(n, "wbr") || isTag(n, "br") {
		return 0, 0, 0, 0 // (line breaks have no box in Chrome)
	}
	t := c.layoutTree()
	x, y, w, h = t.OffsetRect(n)
	// undo the scrolling of ancestor scroll containers up to the
	// offsetParent: offsets do not change with scrolling
	p := c.cssOffsetParent(n)
	var pb *layout.Box
	if p != nil && !isTag(p, "body") {
		pb = t.Box(p)
	}
	for a := b.Parent; a != nil; a = a.Parent {
		if a.IsScrollContainer() {
			sx, sy := a.ScrollOffset()
			x, y = x+sx, y+sy
		}
		if a == pb {
			break
		}
	}
	if pb != nil {
		pr := pb.PaddingBox()
		if fc := b.FieldsetContainer(); fc != nil && fc.Parent == pb {
			// Chrome: from the fieldset's content box, which contains
			// it, less the fieldset's border
			pr = fc.BorderBox()
			pr.X, pr.Y = pr.X+pb.Border[layout.Left], pr.Y+pb.Border[layout.Top]
		}
		x -= pr.X
		y -= pr.Y
	}
	z := c.zoomOf(n)
	return x / z, y / z, w / z, h / z
}

// clientRect returns clientLeft, clientTop, clientWidth and clientHeight.
func (c *Context) clientRect(n *html.Node) (l, t, w, h float64) {
	if n == documentElement(c.doc) && c.isConnected(n) {
		vw, vh := c.viewport()
		return 0, 0, vw, vh
	}
	b := c.lyBox(n)
	if b == nil || b.IsInline() && !b.IsReplaced() {
		return 0, 0, 0, 0
	}
	if isTag(n, "body") && c.quirksMode() && n.Parent == documentElement(c.doc) {
		vw, vh := c.viewport()
		return 0, 0, vw, vh
	}
	pr, l, t := b.PaddingBox(), b.Border[layout.Left], b.Border[layout.Top]
	if b.IsTable() {
		pr = b.BorderBox() // (Chrome)
	}
	if x, y := c.fieldPadding(n, b); x != 0 || y != 0 {
		pr.W, pr.H = pr.W-x, pr.H-y
		if x != 0 {
			l += b.Padding[layout.Left]
		} else {
			t += b.Padding[layout.Top]
		}
	}
	z := c.zoomOf(n)
	return l / z, t / z, pr.W / z, pr.H / z
}

// fieldPadding returns the padding along the lines of a text input: Chrome
// has it around what scrolls, not in it (the other inputs' and a
// textarea's scrolls).
func (c *Context) fieldPadding(n *html.Node, b *layout.Box) (x, y float64) {
	if !isTag(n, "input") || b.Field == nil {
		return 0, 0
	}
	if b.Style.WritingMode.Vertical() {
		return 0, b.Padding[layout.Top] + b.Padding[layout.Bottom]
	}
	return b.Padding[layout.Left] + b.Padding[layout.Right], 0
}

// scrollSize returns scrollWidth and scrollHeight.
func (c *Context) scrollSize(n *html.Node) (float64, float64) {
	if c.isRootScroller(n) && c.isConnected(n) {
		t := c.layoutTree()
		vw, vh := c.viewport()
		if t == nil {
			return vw, vh
		}
		t.UpdateScrollSizes()
		view := t.Scrollport()
		return view.W + math.Max(0, t.Width-vw), view.H + math.Max(0, t.Height-vh)
	}
	b := c.lyBox(n).ScrollBox() // (a fieldset's content box scrolls)
	if b == nil || b.IsInline() && !b.IsReplaced() {
		return 0, 0
	}
	c.layoutTree().UpdateScrollSizes()
	x, y := c.fieldPadding(n, b)
	return b.ScrollW - x, b.ScrollH - y
}

// elementScroll returns scrollLeft and scrollTop: 0 for an element that
// does not scroll, as laid out.
func (c *Context) elementScroll(n *html.Node) (float64, float64) {
	if c.isRootScroller(n) {
		return c.laidOutScroll()
	}
	// The first layout can itself set a nonzero initial position.
	if b := c.lyBox(n).ScrollBox(); b != nil && b.IsScrollContainer() {
		o := c.ly.scroll.get(n)
		return o[0], o[1]
	}
	return 0, 0
}

// maxScroll returns the furthest scroll position of a scroll container.
func (c *Context) maxScroll(n *html.Node) (float64, float64, bool) {
	if c.isRootScroller(n) {
		sw, sh := c.scrollSize(documentElement(c.doc))
		vw, vh := c.viewport()
		if tree := c.layoutTree(); tree != nil {
			v := tree.Scrollport()
			vw, vh = v.W, v.H
		}
		return math.Max(0, c.snapScroll(sw)-vw), math.Max(0, c.snapScroll(sh)-vh), true
	}
	b := c.lyBox(n).ScrollBox()
	if b == nil || !b.IsScrollContainer() {
		return 0, 0, false
	}
	c.layoutTree().UpdateScrollSizes()
	mx, my := c.scrollRoom(b)
	return mx, my, true
}

// scrollRoom returns how far a scroll container scrolls in each direction:
// whole pixels of the device, as its content's and its own sizes are.
func (c *Context) scrollRoom(b *layout.Box) (x, y float64) {
	pr := b.PaddingBox()
	return math.Max(0, c.snapScroll(b.ScrollW)-c.snapScroll(pr.W)), math.Max(0, c.snapScroll(b.ScrollH)-c.snapScroll(pr.H))
}

// scrollRange returns the scroll offsets of a scroll container: from 0, or
// to 0 where its scroll origin is at its right or bottom.
func (c *Context) scrollRange(b *layout.Box) (x0, x1, y0, y1 float64) {
	x1, y1 = c.scrollRoom(b)
	if b.ScrollsRTL() {
		x0, x1 = -x1, 0
	}
	if b.ScrollsUp() {
		y0, y1 = -y1, 0
	}
	return
}

// scrollRangeX returns the horizontal scroll offsets of a scroll container
// with the furthest one mx: 0 to mx, or -mx to 0 when its scroll origin is
// at the right (right to left).
func (c *Context) scrollRangeX(n *html.Node, mx float64) (float64, float64) {
	if c.isRootScroller(n) {
		// the viewport's origin is at the right when the root's is (a
		// vertical-rl or right-to-left root): its document runs left
		if t := c.layoutTree(); t != nil && t.Root != nil && t.Root.ScrollsRTL() {
			return -mx, 0
		}
		return 0, mx
	}
	if b := c.lyBox(n).ScrollBox(); b != nil && b.ScrollsRTL() {
		return -mx, 0
	}
	return 0, mx
}

// scrollRangeY returns the vertical scroll offsets of a scroll container
// with the furthest one my: 0 to my, or -my to 0 when its scroll origin
// is at the bottom (a vertical text field whose text starts there).
func (c *Context) scrollRangeY(n *html.Node, my float64) (float64, float64) {
	if !c.isRootScroller(n) {
		if b := c.lyBox(n); b != nil && b.ScrollsUp() {
			return -my, 0
		}
	}
	return 0, my
}

// setElementScroll scrolls an element (the viewport for the root).
func (c *Context) setElementScroll(n *html.Node, x, y float64) {
	c.scrollElement(n, x, y, scrollByScript)
}

func (c *Context) scrollElement(n *html.Node, x, y float64, by scrollKind) {
	if n == nil || c.isRootScroller(n) {
		c.scrollViewport(x, y, by)
		return
	}
	x, y, ok := c.clampElementScroll(n, x, y)
	if !ok {
		return
	}
	stopped := by != scrollStep && c.rendering.smoothScrollOf(n) >= 0
	if stopped {
		c.endSmoothScroll(n, true)
	}
	ly := c.lyState()
	if o := ly.scroll.get(n); o[0] == x && o[1] == y {
		if stopped {
			c.scrollEnded(n)
		}
		return
	}
	c.didScroll(n)
	ly.scroll.set(n, [2]float64{x, y})
	if !slices.Contains(ly.scrollers, n) {
		ly.scrollers = append(ly.scrollers, n)
	}
	clear(ly.anchors) // (its own, and those in it)
	c.lyScrolled()
	c.scrolled(n, by)
}

// snapScroll returns the scroll position nearest to v on the device's
// pixels, where Chrome's scrollers stop.
func (c *Context) snapScroll(v float64) float64 {
	r := c.page.profile().DevicePixelRatio
	if r <= 0 || math.IsInf(v, 0) {
		return v
	}
	return math.Round(v*r) / r
}

// clampElementScroll returns the scroll position of an element nearest to
// (x, y), if it is a scroll container.
func (c *Context) clampElementScroll(n *html.Node, x, y float64) (float64, float64, bool) {
	mx, my, ok := c.maxScroll(n)
	if !ok {
		return 0, 0, false
	}
	clamp := func(v, lo, hi float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		return c.snapScroll(math.Min(math.Max(v, lo), hi))
	}
	lo, hi := c.scrollRangeX(n, mx)
	top, bottom := c.scrollRangeY(n, my)
	return clamp(x, lo, hi), clamp(y, top, bottom), true
}

// scrollIntoView scrolls the viewport (and scroll containers) so that n is
// visible, aligned as block and inline say ("start", "center", "end",
// "nearest"), with a ScrollBehavior.
func (c *Context) scrollIntoView(n *html.Node, block, inline, behavior string) {
	c.scrollIntoViewIn(n, block, inline, behavior, reachAll)
}

// scrollEdges returns the scroll-margin (prefix "scroll-margin-") or
// scroll-padding ("scroll-padding-") of n in px, top, right, bottom and
// left; percentages of base (the scrollport's width or height), auto 0.
func (c *Context) scrollEdges(n *html.Node, prefix string, baseW, baseH float64) [4]float64 {
	var out [4]float64
	if n == nil || n.Type != html.ElementNode {
		return out
	}
	if es := c.cssStyleOf(n, ""); es != nil {
		return c.scrollEdgesOf(es, prefix, baseW, baseH)
	}
	return out
}

func (c *Context) scrollEdgesOf(es *cssElemStyle, prefix string, baseW, baseH float64) [4]float64 {
	var out [4]float64
	for i, side := range []string{"top", "right", "bottom", "left"} {
		v := c.cssGet(es, prefix+side)
		base := baseH
		if i%2 == 1 {
			base = baseW
		}
		switch {
		case strings.HasSuffix(v, "px"):
			out[i], _ = strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
			out[i] *= c.cssZoom(es)
		case strings.HasSuffix(v, "%"):
			f, _ := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
			out[i] = f * base / 100
		}
	}
	return out
}

// scrollReach says how far out scrolling something into view goes.
type scrollReach uint8

const (
	reachAll        scrollReach = iota
	reachSameOrigin             // not into documents of another origin around c's
	reachNearest                // the nearest scroll container (container: "nearest")
	reachInitial                // the nearest scroll container, at its initial snap position
)

func (c *Context) scrollTargetRect(t *layout.Tree, n *html.Node) layout.Rect {
	r := t.BoundingRect(n)
	m := c.scrollEdges(n, "scroll-margin-", 0, 0)
	return layout.Rect{X: r.X - m[3], Y: r.Y - m[0], W: r.W + m[1] + m[3], H: r.H + m[0] + m[2]}
}

// scrollIntoViewIn is scrollIntoView, reaching as far as reach says. The target's scroll-margin widens it and each scroller's
// scroll-padding narrows its scrollport.
func (c *Context) scrollIntoViewIn(n *html.Node, block, inline, behavior string, reach scrollReach) {
	c.scrollRectIntoView(n, func(t *layout.Tree) layout.Rect {
		return c.scrollTargetRect(t, n)
	}, block, inline, behavior, reach)
}

// scrollRectIntoView scrolls the scrollers around n's box until a place in
// it, which rect returns in a layout, is in view.
func (c *Context) scrollRectIntoView(n *html.Node, rect func(*layout.Tree) layout.Rect, block, inline, behavior string, reach scrollReach) {
	t := c.layoutTree()
	b := t.Box(n)
	if b == nil {
		return
	}
	align := func(pos, size, viewStart, viewSize float64, how string) float64 {
		switch how {
		case "if-hidden":
			if pos+size <= viewStart || pos >= viewStart+viewSize {
				return pos + size/2 - viewSize/2
			}
			return viewStart
		case "center":
			return pos + size/2 - viewSize/2
		case "end":
			return pos + size - viewSize
		case "if-needed":
			// scrollIntoViewIfNeeded(true): shown, nothing; partly shown,
			// the nearest edge; hidden, centered
			if pos+size <= viewStart || pos >= viewStart+viewSize {
				return pos + size/2 - viewSize/2
			}
			how = "nearest"
		}
		switch how {
		case "nearest":
			before, after := pos < viewStart, pos+size > viewStart+viewSize
			switch {
			case before == after: // (all shown, or beyond both edges)
				return viewStart
			case before == (size < viewSize):
				return pos
			}
			return pos + size - viewSize
		}
		return pos
	}
	// the target where the smooth scrolls of the scrollers around it
	// bring it
	var ahead [2]float64
	// the scrollers in the target's way already scrolled, whose scrollports
	// are what the ones around them bring into view
	type port struct {
		b     *html.Node
		pad   [4]float64
		ahead [2]float64
	}
	var ports []port
	target := func() layout.Rect {
		r := rect(t)
		r.X, r.Y = r.X-ahead[0], r.Y-ahead[1]
		for _, p := range ports {
			b := t.Box(p.b).ScrollBox()
			if b == nil {
				continue
			}
			v := b.PaddingBox()
			x0, y0 := v.X+p.pad[3]-ahead[0]+p.ahead[0], v.Y+p.pad[0]-ahead[1]+p.ahead[1]
			x1, y1 := x0+v.W-p.pad[3]-p.pad[1], y0+v.H-p.pad[0]-p.pad[2]
			rx, ry := min(max(r.X, x0), x1), min(max(r.Y, y0), y1)
			r = layout.Rect{X: rx, Y: ry, W: max(0, min(r.X+r.W, x1)-rx), H: max(0, min(r.Y+r.H, y1)-ry)}
		}
		return r
	}
	// alignIn aligns span [pos, pos+size) in a scrollport of viewSize at
	// scroll position view, padded by padStart and padEnd.
	alignIn := func(pos, size, view, viewSize, padStart, padEnd float64, how string) float64 {
		return align(pos-padStart, size, view, viewSize-padStart-padEnd, how)
	}
	// the physical axes' alignments in a scroller of style st: block and
	// inline are its writing mode's axes, start its start edges (the right
	// in vertical-rl or right to left, the bottom of upward lines)
	axes := func(st *layout.Style, block, inline string) (hx, hy string) {
		if block == "focus" { // (what gets the focus: sideways only if no part shows)
			return "if-hidden", "if-needed"
		}
		hx, hy = inline, block
		if st == nil {
			return
		}
		far := [2]bool{st.RTL, false}
		if st.WritingMode.Vertical() {
			hx, hy = block, inline
			far = [2]bool{st.WritingMode.FlowRL(), st.RTL != (st.WritingMode == layout.SidewaysLR)}
		}
		flip := func(h string) string {
			switch h {
			case "start":
				return "end"
			case "end":
				return "start"
			}
			return h
		}
		if far[0] {
			hx = flip(hx)
		}
		if far[1] {
			hy = flip(hy)
		}
		return
	}
	r := target()
	// Map both the requested target and any snap areas into the same
	// scrollport coordinates, including its logical start edges and padding.
	offsets := func(box *layout.Box, view layout.Rect, sx, sy float64, p [4]float64) (float64, float64) {
		var st *layout.Style
		if box != nil {
			st = box.Style
		}
		project := func(area layout.Rect, block, inline string) (float64, float64) {
			hx, hy := axes(st, block, inline)
			return alignIn(area.X-view.X, area.W, sx, view.W, p[3], p[1], hx),
				alignIn(area.Y-view.Y, area.H, sy, view.H, p[0], p[2], hy)
		}
		x, y := project(r, block, inline)
		if reach == reachInitial && box != nil {
			return c.snapInitialPosition(t, box, x, y, project)
		}
		return x, y
	}
	// scroll containers between n and the viewport
	for a := b.Parent; a != nil; a = a.Parent {
		an := a.ScrollNode()
		if !a.IsScrollContainer() || an == nil || c.isRootScroller(an) {
			continue
		}
		pr := a.PaddingBox()
		sx, sy := a.ScrollOffset()
		p := c.scrollEdges(an, "scroll-padding-", pr.W, pr.H)
		// a sticky box stuck to the scrollport ignores its padding
		for s := b; s != nil && s != a; s = s.Parent {
			if s.Style != nil && s.Style.Position == layout.PositionSticky {
				p = [4]float64{}
				break
			}
		}
		nx, ny := offsets(a, pr.Translate(-sx, -sy), sx, sy, p)
		smooth := c.scrollsSmoothly(an, behavior)
		if smooth {
			if ex, ey, ok := c.clampElementScroll(an, nx, ny); ok {
				ahead[0], ahead[1] = ahead[0]+ex-sx, ahead[1]+ey-sy
			}
		}
		c.scrollTo(an, nx, ny, behavior)
		if reach == reachNearest || reach == reachInitial {
			return
		}
		t = c.layoutTree()
		ports = append(ports, port{an, p, ahead})
		r = target()
	}
	if b.Fixed() {
		c.scrollFrameIntoView(r, block, inline, behavior, reach)
		return
	}
	view := t.Scrollport()
	vw, vh := view.W, view.H
	sx, sy := c.windowScroll()
	p := c.scrollEdges(documentElement(c.doc), "scroll-padding-", vw, vh)
	nx, ny := offsets(t.Root, view, sx, sy, p)
	c.scrollTo(documentElement(c.doc), nx, ny, behavior)
	c.scrollFrameIntoView(r, block, inline, behavior, reach)
}

// scrollFrameIntoView goes on with a place of c's document in the document
// around it.
func (c *Context) scrollFrameIntoView(r layout.Rect, block, inline, behavior string, reach scrollReach) {
	f := c.bctx()
	if f == nil || f.parent == nil || f.owner == nil || f.element == nil || f.owner.disposed ||
		reach == reachNearest || reach == reachInitial || reach == reachSameOrigin && !sameOrigin(c, f.owner) {
		return
	}
	sx, sy := c.windowScroll()
	vw, vh := c.viewport()
	x0, y0 := min(max(r.X-sx, 0), vw), min(max(r.Y-sy, 0), vh)
	x1, y1 := min(max(r.X+r.W-sx, 0), vw), min(max(r.Y+r.H-sy, 0), vh)
	n := f.element
	f.owner.scrollRectIntoView(n, func(lt *layout.Tree) layout.Rect {
		b := lt.Box(n)
		if b == nil {
			return layout.Rect{}
		}
		box, in, bb := lt.BoundingRect(n), b.ContentBox(), b.BorderBox()
		return layout.Rect{X: box.X + in.X - bb.X + x0, Y: box.Y + in.Y - bb.Y + y0, W: x1 - x0, H: y1 - y0}
	}, block, inline, behavior, reach)
}

// ScrollIntoView scrolls n into view if needed (CDP
// DOM.scrollIntoViewIfNeeded, before clicks), at once.
func (c *Context) ScrollIntoView(n *html.Node) {
	if n != nil && n.Type == html.TextNode {
		n = n.Parent
	}
	if n == nil || n.Type != html.ElementNode {
		return
	}
	c.scrollIntoView(n, "if-needed", "if-needed", "instant")
}

// installElementGeometry defines the CSSOM View members of Element.
func (c *Context) installElementGeometry(elem *class) {
	vm := c.realm()
	elem.method("getBoundingClientRect", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		c.cssAnimCatchUp(n, true)
		if isTag(n, "wbr") {
			return c.domRect(rect{}), nil // (as in Chrome: it is text, not a box)
		}
		return c.domRect(c.box(n)), nil
	})
	elem.method("getClientRects", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		c.cssAnimCatchUp(n, true)
		if isTag(n, "wbr") {
			return c.rectList(nil), nil
		}
		return c.rectList(c.clientRects(n)), nil
	})
	elem.method("checkVisibility", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.cssCheckVisibility(c.thisElement(call.This()), call.Arg(0))), nil
	})
	num := func(v float64) js.Value { return js.Number(math.Floor(v + 0.5)) }
	elem.getter("clientTop", func(this js.Value) (js.Value, error) {
		_, t, _, _ := c.clientRect(c.thisElement(this))
		return num(t), nil
	})
	elem.getter("clientLeft", func(this js.Value) (js.Value, error) {
		l, _, _, _ := c.clientRect(c.thisElement(this))
		return num(l), nil
	})
	elem.getter("clientWidth", func(this js.Value) (js.Value, error) {
		_, _, w, _ := c.clientRect(c.thisElement(this))
		return num(w), nil
	})
	elem.getter("clientHeight", func(this js.Value) (js.Value, error) {
		_, _, _, h := c.clientRect(c.thisElement(this))
		return num(h), nil
	})
	// the zoom of what scrolls (the viewport has none)
	zoomOf := func(n *html.Node) float64 {
		if c.isRootScroller(n) {
			return 1
		}
		return c.zoomOf(n)
	}
	scrollPos := func(n *html.Node) (x, y float64) {
		x, y = c.elementScroll(n)
		if x == 0 && y == 0 {
			return
		}
		if z := zoomOf(n); z != 1 {
			x, y = float64(float32(x/z)), float64(float32(y/z)) // (Chrome's precision)
		}
		return x, y
	}
	elem.getter("scrollWidth", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		w, _ := c.scrollSize(n)
		return num(w / zoomOf(n)), nil
	})
	elem.getter("scrollHeight", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		_, h := c.scrollSize(n)
		return num(h / zoomOf(n)), nil
	})
	finite := func(v js.Value) float64 {
		f := toNum(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	elem.accessor("scrollTop", func(this js.Value) (js.Value, error) {
		_, y := scrollPos(c.thisElement(this))
		return js.Number(y), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		x, _ := c.elementScroll(n)
		c.scrollTo(n, x, finite(v)*zoomOf(n), "auto")
		return nil
	})
	elem.accessor("scrollLeft", func(this js.Value) (js.Value, error) {
		x, _ := scrollPos(c.thisElement(this))
		return js.Number(x), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		_, y := c.elementScroll(n)
		c.scrollTo(n, finite(v)*zoomOf(n), y, "auto")
		return nil
	})
	scrollArgs := func(call *js.Call, name string, rel bool) (float64, float64, string, bool) {
		n := c.thisElement(call.This())
		x, y := scrollPos(n)
		if call.Len() >= 2 {
			dx, dy := finite(call.Args()[0]), finite(call.Args()[1])
			if rel {
				return x + dx, y + dy, "auto", true
			}
			return dx, dy, "auto", true
		}
		opt := call.Arg(0)
		if isNullish(opt) {
			return x, y, "auto", true
		}
		o, ok := asObj(opt)
		if !ok {
			c.throwType("Failed to execute '" + name + "' on 'Element': The provided value is not of type 'ScrollToOptions'.")
		}
		behavior := scrollBehavior(c, o, name, "Element")
		nx, ny := x, y
		if v := jsGet(o, "left"); !v.IsUndefined() {
			nx = finite(v)
			if rel {
				nx += x
			}
		}
		if v := jsGet(o, "top"); !v.IsUndefined() {
			ny = finite(v)
			if rel {
				ny += y
			}
		}
		return nx, ny, behavior, true
	}
	for _, name := range []string{"scroll", "scrollTo", "scrollBy"} {
		name := name
		elem.method(name, func(call *js.Call) (js.Value, error) {
			return c.scrollPromise(func() {
				if x, y, behavior, ok := scrollArgs(call, name, name == "scrollBy"); ok {
					n := c.thisElement(call.This())
					z := zoomOf(n)
					c.scrollTo(n, x*z, y*z, behavior)
				}
			})
		})
	}
	elem.method("scrollIntoView", func(call *js.Call) (js.Value, error) {
		return c.scrollPromise(func() {
			block, inline, behavior, nearest := "start", "nearest", "auto", false
			arg := call.Arg(0)
			if o, ok := asObj(arg); ok {
				behavior = scrollBehavior(c, o, "scrollIntoView", "Element")
				if v := jsGet(o, "block"); !v.IsUndefined() {
					block = toStr(v)
				}
				if v := jsGet(o, "container"); !v.IsUndefined() {
					switch s := toStr(v); s {
					case "all", "nearest":
						nearest = s == "nearest"
					default:
						c.throwType("Failed to execute 'scrollIntoView' on 'Element': Failed to read the 'container' property from 'ScrollIntoViewOptions': The provided value '" + s + "' is not a valid enum value of type ScrollIntoViewContainer.")
					}
				}
				if v := jsGet(o, "inline"); !v.IsUndefined() {
					inline = toStr(v)
				}
			} else if !isNullish(arg) && !arg.Truthy() {
				// false; null and undefined are an empty dictionary
				block = "end"
			}
			reach := reachAll
			if nearest {
				reach = reachNearest
			}
			c.scrollIntoViewIn(c.thisElement(call.This()), block, inline, behavior, reach)
		})
	})
	elem.method("scrollIntoViewIfNeeded", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		if call.Len() == 0 || call.Arg(0).IsUndefined() || call.Arg(0).Truthy() {
			c.scrollIntoView(n, "if-needed", "if-needed", "auto")
		} else {
			c.scrollIntoView(n, "nearest", "nearest", "auto")
		}
		return js.Undefined, nil
	})
	_ = vm
}

// installOffsetGeometry defines HTMLElement's offset* attributes.
func (c *Context) installOffsetGeometry(he *class) {
	num := func(v float64) js.Value { return js.Number(math.Floor(v + 0.5)) }
	he.getter("offsetTop", func(this js.Value) (js.Value, error) {
		_, y, _, _ := c.offsetRect(c.thisElement(this))
		return num(y), nil
	})
	he.getter("offsetLeft", func(this js.Value) (js.Value, error) {
		x, _, _, _ := c.offsetRect(c.thisElement(this))
		return num(x), nil
	})
	he.getter("offsetWidth", func(this js.Value) (js.Value, error) {
		_, _, w, _ := c.offsetRect(c.thisElement(this))
		return num(w), nil
	})
	he.getter("offsetHeight", func(this js.Value) (js.Value, error) {
		_, _, _, h := c.offsetRect(c.thisElement(this))
		return num(h), nil
	})
}

// elementsFromPoint returns the elements at a viewport point, topmost
// first, retargeted against scope (a document or shadow root); first
// stops at the first one.
func (c *Context) elementsFromPoint(scope *html.Node, x, y float64, first bool) []*html.Node {
	if scope == nil || scope != c.doc && c.shadowHosts.get(scope) == nil {
		return nil
	}
	hits := c.hitTestAll(x, y, false)
	var out []*html.Node
	seen := map[*html.Node]bool{}
	for _, n := range hits {
		n = c.retargetNode(n, scope)
		if n == nil || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
		if first {
			break
		}
	}
	return out
}

// retargetNode retargets n against scope: while n is in a shadow tree that
// does not contain scope, n becomes its host.
func (c *Context) retargetNode(n, scope *html.Node) *html.Node {
	for n != nil {
		r := rootOf(n)
		host := c.shadowHosts.get(r)
		if host == nil {
			return n // in a document tree
		}
		// is r a shadow-including inclusive ancestor of scope?
		for s := scope; s != nil; {
			if s == r {
				return n
			}
			h := c.shadowHosts.get(s)
			if h == nil {
				break
			}
			s = rootOf(h)
		}
		n = host
	}
	return n
}

// LayoutMetrics are the viewport and document sizes in CSS px.
type LayoutMetrics struct {
	ViewportW, ViewportH float64 // the layout viewport
	ScrollX, ScrollY     float64 // the window's scroll position
	ContentW, ContentH   float64 // the document's scrollable size
	DeviceScale          float64 // device pixels per CSS px
}

// LayoutMetrics returns the viewport, scroll position and document size
// (laying the document out).
func (c *Context) LayoutMetrics() LayoutMetrics {
	vw, vh := c.viewport()
	m := LayoutMetrics{ViewportW: vw, ViewportH: vh, ContentW: vw, ContentH: vh, DeviceScale: 1}
	m.ScrollX, m.ScrollY = c.windowScroll()
	if t := c.layoutTree(); t != nil {
		t.UpdateScrollSizes()
		m.ContentW, m.ContentH = max(vw, t.Width), max(vh, t.Height)
	}
	if f := c.page.deviceScale; f > 0 {
		m.DeviceScale = f
	}
	return m
}
