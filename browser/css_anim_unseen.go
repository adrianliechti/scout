package browser

import (
	"math"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Animations nobody sees. A page's endless animations (skeletons, pulsing
// dots, tickers) go on wherever they are: below the viewport, in a
// transparent menu, clipped away. Each frame of one would have the
// document restyled, laid out and compared with what the window has, for
// nothing. Browsers leave them behind until something can tell: Chrome
// runs such animations beside the page, Firefox skips their samples. Here
// cssAnimTick leaves the style of an element out of view as it is when its
// effects only paint, or move it, and never end; the next tick that finds
// it in view brings it up to date (as does cssAnimCatchUp, for a script
// that reads the style and for a screenshot).

const (
	// unseenMargin is how far out of view, in CSS px, an element's
	// animations go on: shadows and blurs reach beyond its box, and it may
	// scroll into view before the next tick.
	unseenMargin = 200
	// unseenRest is how long an element is taken to be out of view while
	// the layout changes, before looking again. Scrolling looks at once.
	unseenRest = 100 * time.Millisecond
	// unseenBoxes is how many boxes the look at a tick takes in: the
	// elements left then count as seen.
	unseenBoxes = 4000
	// animRest is how long endless animations in view rest between two
	// samples, in units of the time the processors spent on a frame of
	// them, and animRestMax the most: a page at rest takes about a third
	// of a processor for them at most, on slow computers with fewer frames.
	animRest    = 2
	animRestMax = 1000.0 / 15
)

// cssUnseenKey is what an element's being in view depends on.
type cssUnseenKey struct {
	tree     *layout.Tree
	sx, sy   float64
	vw, vh   float64
	scrolled int
	outer    int
}

// cssEffectReach tells what an effect changes of its element.
type cssEffectReach struct {
	lays  bool     // more than how it is painted and where: its layout, or what scripts and events see
	moves bool     // where it is painted
	vars  []string // custom properties, which change what uses them (cssUnseen.varReach)
}

func (e *cssEffect) reaches() *cssEffectReach {
	if e.reach == nil {
		e.reach = &cssEffectReach{}
		for _, p := range e.props {
			if !e.constant(p) {
				e.reach.add(p)
			}
		}
	}
	return e.reach
}

func (r *cssEffectReach) add(prop string) {
	switch prop {
	case "opacity", "color", "box-shadow", "text-shadow", "filter", "backdrop-filter", "clip-path",
		"fill", "stroke", "stroke-width", "stroke-dashoffset", "stroke-dasharray", "d", "r", "cx", "cy":
	case "transform", "transform-origin", "translate", "rotate", "scale", "offset-distance", "offset-rotate":
		r.moves = true
	default:
		if strings.HasPrefix(prop, "--") {
			r.vars = append(r.vars, prop)
			return
		}
		r.lays = r.lays || !strings.HasPrefix(prop, "background-") && !strings.HasPrefix(prop, "mask-") &&
			!strings.HasSuffix(prop, "-color") && !strings.HasSuffix(prop, "-opacity")
	}
}

// constant reports whether prop has one value in all keyframes, from the
// first to the last: declarations that a style sheet's tool repeats in each
// (content: var(--tw-content)).
func (e *cssEffect) constant(prop string) bool {
	v, from, to := "", false, false
	for _, f := range e.frames {
		d, ok := f.block.lookup(prop)
		if !ok || d.important {
			continue
		}
		if (from || to) && d.value != v {
			return false
		}
		if v = d.value; f.offset > 0 && !from {
			return false
		}
		from = true
		to = to || f.offset == 1
	}
	return from && to
}

// cssUnseen looks for the animated elements that are out of view, at one
// tick.
type cssUnseen struct {
	c      *Context
	a      *cssAnimState
	now    float64
	at     time.Time
	key    cssUnseenKey
	ready  bool // key and region are set
	region layout.Rect
	boxes  int  // left to look at
	rests  bool // the endless animations in view rest at this tick (animRest)
}

// newUnseen prepares a tick at now.
func (c *Context) newUnseen(a *cssAnimState, now float64) cssUnseen {
	u := cssUnseen{c: c, a: a, now: now, at: time.Now()}
	if c.page != nil {
		rest := min(animRest*c.page.frameCost, animRestMax)
		// (now is of a frame: the one that ends nearest the rest)
		u.rests = now >= a.endless && now-a.endless < rest-cssFrameMs/2
	}
	return u
}

// skips reports whether the tick may leave k's style behind.
func (u *cssUnseen) skips(k cssStyleKey, ae *cssAnimElem) bool {
	c, a := u.c, u.a
	if len(a.trans[k]) > 0 {
		return false
	}
	moves, running := false, false
	endless := func(e *cssEffect) bool {
		switch ph, t := e.state(u.now); {
		case t != 0:
			running = true
		case ph == cssPhaseAfter || e.held || e.idle:
			return true // (it stays as it is)
		}
		if !math.IsInf(e.tm.iterations, 1) {
			return false
		}
		r := e.reaches()
		if len(r.vars) > 0 && !r.lays {
			v := u.varReach(k, r.vars)
			v.moves = v.moves || r.moves
			r = &v
		}
		moves = moves || r.moves
		return !r.lays
	}
	for _, an := range a.anims[k] {
		if !endless(&an.eff) {
			return false
		}
	}
	for _, w := range c.cssWebAnimsOf(k.n, k.pseudo) {
		if !endless(&w.eff) {
			return false
		}
	}
	if !running {
		return false
	}
	if u.rests {
		return true
	}
	if u.unseen(k, ae, moves) {
		return true
	}
	u.a.endless = u.now
	return false
}

// varReach tells what custom properties change of k that its effects
// animate: often the angle of a gradient around a button. They count as
// layout unless they are registered not to inherit and only k's own
// painted properties use them.
func (u *cssUnseen) varReach(k cssStyleKey, names []string) (r cssEffectReach) {
	st := u.c.css
	es := st.styles[k.n]
	if k.pseudo != "" {
		es = st.pseudoStyles[k.n][k.pseudo]
	}
	if es == nil || es.vals != nil && es.vals.given || !u.c.cssLocalAnimVars(st, es, names) {
		r.lays = true
		return r
	}
	props, _ := cssVarProps(es.matched, names)
	for _, p := range props {
		r.add(p)
	}
	return r
}

// unseen reports whether k is out of view.
func (u *cssUnseen) unseen(k cssStyleKey, ae *cssAnimElem, moves bool) bool {
	if !u.ready {
		u.look()
	}
	switch old := ae.seenKey; {
	case ae.seenAt.IsZero():
	case old == u.key:
		return ae.unseen
	case u.at.Sub(ae.seenAt) < unseenRest:
		if old.tree = u.key.tree; old == u.key {
			return ae.unseen
		}
	}
	if u.key.tree == nil {
		return !ae.seenAt.IsZero() && ae.unseen
	}
	ae.seenKey, ae.seenAt = u.key, u.at
	ae.unseen = !u.sees(k.n, moves)
	return ae.unseen
}

// look notes what is in view of the document's last layout.
func (u *cssUnseen) look() {
	c := u.c
	u.ready, u.boxes = true, unseenBoxes
	u.key = cssUnseenKey{scrolled: c.lyState().scrolled, outer: c.outerGen()}
	if lc := c.layoutCache; lc != nil {
		u.key.tree = lc.tree
	}
	u.key.sx, u.key.sy = c.windowScroll()
	u.key.vw, u.key.vh = c.viewport()
	u.region = c.cssSeenRegion(0)
}

// cssSeenRegion is the part of the viewport of c's document that is in
// view (for a frame's, in the documents around it), with unseenMargin
// around it: in the document's coordinates, scrolled as it is.
func (c *Context) cssSeenRegion(depth int) layout.Rect {
	const m = unseenMargin
	vw, vh := c.viewport()
	r := layout.Rect{X: -m, Y: -m, W: vw + 2*m, H: vh + 2*m}
	f := c.bctx()
	if f == nil || f.parent == nil || f.owner == nil || f.owner.disposed || depth >= maxPaintedFrameDepth {
		return r
	}
	o := f.owner
	if o.layoutCache == nil || o.layoutCache.tree == nil {
		return r // (laid out again before the next frame)
	}
	b := o.layoutCache.tree.Box(f.element)
	if b == nil || cssFaded(b) {
		return layout.Rect{}
	}
	out, ok := cssClips(o, b, o.cssSeenRegion(depth+1))
	if !ok {
		return layout.Rect{}
	}
	cb := o.toViewport(b, b.Xform().Rect(b.ContentBox()))
	if !overlaps(out, layout.Rect{X: cb.x, Y: cb.y, W: cb.w, H: cb.h}) {
		return layout.Rect{}
	}
	return r
}

// cssFaded reports whether a box around b is transparent.
func cssFaded(b *layout.Box) bool {
	for p := b.Parent; p != nil; p = p.Parent {
		if p.Style != nil && p.Style.Opacity == 0 {
			return true
		}
	}
	return false
}

// cssClips returns the part of region (in c's viewport) that the boxes
// around b leave of it; ok is false when none is left.
func cssClips(c *Context, b *layout.Box, region layout.Rect) (_ layout.Rect, ok bool) {
	for p := b.ContainerBox(); p != nil; p = p.ContainerBox() {
		if r, clips := p.OverflowClip(nil); clips {
			v := c.toViewport(p, r)
			region = overlap(region, layout.Rect{X: v.x, Y: v.y, W: v.w, H: v.h})
		}
		if region.W <= 0 || region.H <= 0 {
			return layout.Rect{}, false
		}
	}
	return region, region.W > 0 && region.H > 0
}

func overlap(a, b layout.Rect) layout.Rect {
	x, y := max(a.X, b.X), max(a.Y, b.Y)
	return layout.Rect{X: x, Y: y, W: min(a.X+a.W, b.X+b.W) - x, H: min(a.Y+a.H, b.Y+b.H) - y}
}

func overlaps(a, b layout.Rect) bool {
	return a.X <= b.X+b.W && b.X <= a.X+a.W && a.Y <= b.Y+b.H && b.Y <= a.Y+a.H
}

// sees reports whether any of n's boxes, or of those in them, may be in
// view. An element that moves is out of view only when what is around it
// clips it away, or a viewport's height above or below: it may come from
// the sides.
func (u *cssUnseen) sees(n *html.Node, moves bool) bool {
	c, t := u.c, u.key.tree
	b := t.Box(n)
	for p := n; b == nil; b = t.Box(p) {
		if p.Namespace != "svg" || p.Parent == nil {
			return true // (it has no box of its own: what it shows is elsewhere)
		}
		p = p.Parent // (a drawing's)
	}
	for _, b := range t.Boxes(b.Node) {
		if cssFaded(b) {
			continue
		}
		region, ok := cssClips(c, b, u.region)
		if !ok && moves {
			continue // (it contains everything in it)
		}
		if ok && moves {
			region.Y, region.H = region.Y-u.key.vh, region.H+2*u.key.vh
			region.X, region.W = -1e9, 2e9
		}
		var in func(b *layout.Box, region layout.Rect, ok bool) bool
		in = func(b *layout.Box, region layout.Rect, ok bool) bool {
			if u.boxes--; u.boxes < 0 {
				return true
			}
			if ok && (b.Style == nil || b.Style.Visibility == layout.Visible) {
				v := c.toViewport(b, b.Xform().Rect(b.BorderBox()))
				if overlaps(region, layout.Rect{X: v.x, Y: v.y, W: v.w, H: v.h}) {
					return true
				}
			}
			if len(b.Children) == 0 {
				return false
			}
			inside, some := region, ok
			if r, clips := b.OverflowClip(nil); clips && ok && !moves {
				v := c.toViewport(b, r)
				inside = overlap(region, layout.Rect{X: v.x, Y: v.y, W: v.w, H: v.h})
				some = inside.W > 0 && inside.H > 0
			}
			for _, ch := range b.Children {
				r, ok := inside, some
				if !moves && ch.Style != nil && (ch.Style.Position == layout.PositionAbsolute || ch.Style.Position == layout.PositionFixed) {
					r, ok = cssClips(c, ch, u.region) // (it may be in a box further up)
				}
				if in(ch, r, ok) {
					return true
				}
			}
			return false
		}
		if in(b, region, ok) {
			return true
		}
	}
	return false
}

// cssAnimCatchUp brings the styles of n and of the elements around it up
// to date with the animations that left them behind (cssUnseen), of those
// that move them alone with moves: a script reads them. With n nil it does
// for every element.
func (c *Context) cssAnimCatchUp(n *html.Node, moves bool) {
	st := c.css
	if st == nil || st.anim == nil || len(st.anim.elems) == 0 || st.pinned {
		return
	}
	if c.cssValidateCache(); st.anim.behind == 0 {
		return
	}
	a := st.anim
	now := a.sampled
	catch := func(k cssStyleKey) {
		ae := a.elems[k]
		if ae == nil || !ae.behind {
			return
		}
		if moves && !c.cssAnimMoves(k) {
			return
		}
		ae.behind = false
		a.behind--
		ae.sig = c.cssAnimSig(k, now)
		c.cssAnimDrop(st, k)
	}
	if n == nil {
		for k := range a.elems {
			catch(k)
		}
		return
	}
	for p := n; p != nil; {
		if p.Type == html.ElementNode {
			for _, ps := range cssAnimPseudos {
				catch(cssStyleKey{p, ps})
			}
		}
		var ok bool
		if p, ok = c.renderParent(p); !ok {
			return
		}
	}
}

// cssAnimCatchUpAll has every element of c's document and of the frames in
// it show its animations where they are: for a screenshot, which may show
// what is out of view.
func (c *Context) cssAnimCatchUpAll() {
	c.cssAnimCatchUp(nil, false)
	for _, f := range c.childFrames() {
		if f.ctx != nil && !f.ctx.disposed {
			f.ctx.cssAnimCatchUpAll()
		}
	}
}

// cssAnimMoves reports whether an effect of k moves it, or may.
func (c *Context) cssAnimMoves(k cssStyleKey) bool {
	for _, an := range c.css.anim.anims[k] {
		if r := an.eff.reaches(); r.moves || len(r.vars) > 0 {
			return true
		}
	}
	for _, w := range c.cssWebAnimsOf(k.n, k.pseudo) {
		if r := w.eff.reaches(); r.moves || len(r.vars) > 0 {
			return true
		}
	}
	return false
}
