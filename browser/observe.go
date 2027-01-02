package browser

import (
	"math"
	"slices"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// The observers of a document's layout: ResizeObserver and
// IntersectionObserver (observers.js). They look at the layout in a frame
// (rendering.go) when it, or the window's scroll position, may have
// changed since they last did: checkLayouts compares the counts of what a
// layout depends on after every task, so a document that stands still costs
// nothing.

// observing is what the observers of a realm saw last.
type observing struct {
	on        bool
	frames    bool         // there are cross-origin documents to tell their size (sizeFrames)
	fresh     bool         // there are new targets: look at the layout even if it is the same
	queued    bool         // the intersection observer notification task is pending
	lazy      []*html.Node // images and iframes waiting for the viewport (html_image_lazy.go)
	lazyFresh bool         // there are new ones
	// gen is layoutGen when the observers last looked, seen the layouts
	// they looked at
	gen  int
	seen layoutSeen
	// lazySeen is the one the deferred elements were looked for in
	lazySeen layoutSeen
	next     time.Time     // when they may look again: they leave a slow page time in between
	took     time.Duration // by the last look
}

// layoutInputs is what a document's layout and its place in the viewport
// depend on, but for running animations.
type layoutInputs struct {
	mut, epoch, styled, scrolled, fonts, css int
	elems                                    uint64
	focused, hovered, pressed, target        *html.Node
	shown                                    focusLook
	sx, sy                                   float64
	vw, vh                                   int
}

// layoutSeen identifies a layout and the scroll position.
type layoutSeen struct {
	layout   *layoutState
	scrolled int
	sx, sy   float64
	outer    int // the enclosing documents' layoutGen
}

const (
	// observeRest is the share of the time that observers' layouts may
	// take: the next look comes after this many times what the last two
	// took each, up to observeMaxRest. A single slow one, as a page's first
	// layout is, delays nothing.
	observeRest    = 3
	observeMaxRest = 200 * time.Millisecond
	// observeAnimated is how often observers look at a layout that running
	// animations change, observeMoving the same while a transition or an
	// animation runs that ends.
	observeAnimated = 100 * time.Millisecond
	observeMoving   = 2 * frameInterval
)

// layoutGen is a count that grows when the layout or the scroll position
// of c's document, or of one it is embedded in, may have changed.
func (c *Context) layoutGen() int {
	ly, st := c.lyState(), c.cssState()
	in := layoutInputs{mut: c.mutationVersion, epoch: ly.epoch, styled: ly.styled, scrolled: ly.scrolled,
		css: st.version, elems: c.elemStateVersion, focused: c.focused, shown: c.focusLook(), hovered: c.hovered, pressed: c.pressed, target: c.target,
		vw: c.page.viewportW, vh: c.page.viewportH}
	if c.webfonts != nil {
		in.fonts = c.webfonts.gen
	}
	in.sx, in.sy = c.windowScroll()
	if in != ly.inputs {
		ly.inputs = in
		ly.gen++
	}
	return ly.gen + c.outerGen()
}

// outerGen is the layoutGen of the document c's frame is in.
func (c *Context) outerGen() int {
	if f := c.bctx(); f != nil && f.parent != nil && f.owner != nil && !f.owner.disposed {
		return f.owner.layoutGen()
	}
	return 0
}

// checkLayouts queues a frame for the documents whose observers have a
// changed layout to look at, and the effects' steps of those whose styles
// may start some: a DOM change queues them itself, a hovered element or
// another viewport does here.
func (p *Page) checkLayouts() {
	if len(p.observing) == 0 && len(p.effects) == 0 && len(p.focusing) == 0 || p.hidden.Load() {
		return
	}
	p.focusing = slices.DeleteFunc(p.focusing, func(c *Context) bool { return c.disposed || c.focused == nil })
	for _, c := range p.focusing {
		// (whether the focused element can still have the focus)
		if gen := c.layoutGen(); gen != c.rendering.focusGen {
			c.rendering.focusGen = gen
			c.queueFrame(time.Time{})
		}
	}
	p.effects = slices.DeleteFunc(p.effects, func(c *Context) bool { return c.disposed })
	for _, c := range p.effects {
		if a := c.css.anim; a != nil && c.layoutGen() != a.gen {
			a.gen = c.layoutGen()
			c.cssAnimSchedule()
		}
	}
	for _, c := range p.observing {
		if o := &c.rendering.observing; c.rendering.timer == 0 && !c.disposed && c.layoutGen() != o.gen {
			c.queueFrame(o.next)
		}
	}
}

// observe turns the observers' watch on (with new targets) or off.
func (c *Context) observe(on bool) {
	o := &c.rendering.observing
	if !on {
		c.stopObserving()
		return
	}
	c.observingStarts()
	o.on = true
	if !o.fresh {
		o.fresh = true
		c.queueFrame(time.Time{})
	}
}

func (c *Context) stopObserving() {
	o := &c.rendering.observing
	if !o.on {
		return
	}
	o.on, o.fresh, o.seen = false, false, layoutSeen{}
	c.observingEnded()
}

// looks reports whether something looks at the document's layout.
func (o *observing) looks() bool { return o.on || o.frames || len(o.lazy) > 0 }

// observingStarts puts c on the list of those with something that looks at
// their layout, before it does.
func (c *Context) observingStarts() {
	if !c.rendering.observing.looks() {
		c.page.observing = append(c.page.observing, c)
	}
}

// watchFrames has frames look at the size of cross-origin documents in it.
func (c *Context) watchFrames() {
	o := &c.rendering.observing
	if o.frames {
		return
	}
	if !o.looks() {
		o.gen = c.layoutGen()
	}
	c.observingStarts()
	o.frames = true
}

func (c *Context) unwatchFrames() {
	c.rendering.observing.frames = false
	c.observingEnded()
}

// observingEnded takes c off the list when nothing looks at its layout.
func (c *Context) observingEnded() {
	if !c.rendering.observing.looks() {
		c.page.observing = slices.DeleteFunc(slices.Clone(c.page.observing), func(x *Context) bool { return x == c })
	}
}

// observeLayout is a frame's step for the observers.
func (c *Context) observeLayout() {
	o := &c.rendering.observing
	if !o.looks() || c.disposed {
		return
	}
	start := time.Now()
	if start.Before(o.next) && !o.fresh {
		if c.layoutGen() != o.gen {
			c.queueFrame(o.next)
		}
		return
	}
	c.layoutTree()
	o.gen = c.layoutGen()
	if o.frames {
		c.sizeFrames()
	}
	seen := c.layoutSeen()
	if len(o.lazy) > 0 && (o.lazyFresh || seen != o.lazySeen) {
		o.lazySeen = seen
		c.loadNearElements()
	}
	if o.on && (o.fresh || seen != o.seen) {
		o.fresh, o.seen = false, seen
		c.resizeSteps()
		if c.disposed || !o.on {
			return
		}
		if fn := c.helper("observeIntersections"); fn != nil {
			if changed, _ := c.Call(fn, js.Undefined); changed.Truthy() && !o.queued {
				o.queued = true
				c.queueTask(0, c.notifyIntersections)
			}
		}
	}
	end := time.Now()
	took := end.Sub(start)
	last := min(took, o.took)
	if c.mainParser != nil {
		last = max(took, o.took) // (there is more to come at once)
	}
	o.next = end.Add(min(observeRest*last, observeMaxRest))
	o.took = took
	if wait := c.animating(); wait > 0 && (o.on || o.frames && wait == observeMoving) && c.rendering.timer == 0 {
		c.queueFrame(end.Add(wait))
		if t := c.timerMap[c.rendering.timer]; t != nil {
			t.quiet = true
		}
	}
}

// notifyIntersections runs all the callbacks in one task. Separate calls
// let microtasks run between callbacks without another frame adding
// records to the observers still waiting for their turn.
func (c *Context) notifyIntersections() {
	c.rendering.observing.queued = false
	pending, deliver := c.helper("pendingIntersections"), c.helper("deliverIntersections")
	if pending == nil || deliver == nil {
		return
	}
	list, err := c.Call(pending, js.Undefined)
	observers, ok := asObj(list)
	if err != nil || !ok {
		return
	}
	n, _ := arrayLen(observers)
	for i := 0; i < n && !c.disposed; i++ {
		o, _ := observers.GetIndex(i)
		_, _ = c.Call(deliver, js.Undefined, o)
	}
}

func (c *Context) layoutSeen() layoutSeen {
	s := layoutSeen{layout: c.layoutCache, scrolled: c.lyState().scrolled, outer: c.outerGen()}
	s.sx, s.sy = c.windowScroll()
	return s
}

// animating returns how soon to look again at a layout that animations or
// transitions change, 0 when none runs or is about to: none that lays an
// element out or moves it, in view (cssUnseen).
func (c *Context) animating() (wait time.Duration) {
	if c.css == nil || c.css.anim == nil || len(c.css.anim.elems) == 0 {
		return 0
	}
	a := c.css.anim
	now := c.cssAnimFrame()
	look := func(e *cssEffect) {
		ph, t := e.state(now)
		if t == 0 && (ph != cssPhaseBefore || e.held) || wait == observeMoving {
			return
		}
		if r := e.reaches(); !r.lays && !r.moves {
			return
		}
		wait = observeAnimated
		if !math.IsInf(e.tm.iterations, 1) {
			wait = observeMoving
		}
	}
	for k, ae := range a.elems {
		if ae.behind {
			continue
		}
		if len(a.trans[k]) > 0 {
			return observeMoving
		}
		for _, an := range a.anims[k] {
			look(&an.eff)
		}
		for _, w := range c.cssWebAnimsOf(k.n, k.pseudo) {
			look(&w.eff)
		}
	}
	return wait
}

// resizeSteps delivers the resize observations: those of elements deeper
// and deeper in the tree, as callbacks resize further elements, so that it
// ends. What is left then is for the next frame, and reported.
func (c *Context) resizeSteps() {
	gather, deliver := c.helper("gatherResizes"), c.helper("deliverResizes")
	if gather == nil || deliver == nil {
		return
	}
	o := &c.rendering.observing
	depth, ran := 0.0, false
	for {
		// [how many observers have active observations, the depth of the
		// shallowest, whether others were skipped]
		v, err := c.Call(gather, js.Undefined, js.Number(depth))
		res, ok := asObj(v)
		if err != nil || !ok {
			return
		}
		n := int(toInt(jsGet(res, "0")))
		if n == 0 {
			if jsGet(res, "2").Truthy() {
				if fn := c.helper("resizeLoop"); fn != nil {
					_, _ = c.Call(fn, js.Undefined)
				}
				if o.on {
					o.fresh = true
					c.queueFrame(time.Time{})
				}
				return
			}
			break
		}
		for i := 0; i < n && !c.disposed; i++ {
			_, _ = c.Call(deliver, js.Undefined, js.Int(int64(i)))
		}
		if c.disposed || !o.on {
			return
		}
		ran = true
		depth = toNum(jsGet(res, "1"))
		c.layoutTree()
	}
	if ran {
		// (what the callbacks changed was looked at)
		o.gen, o.seen = c.layoutGen(), c.layoutSeen()
	}
}

// ---------------------------------------------------------------------------
// Geometry

// layoutHome returns the context of the page whose document n is in, nil
// for a node outside every document.
func (c *Context) layoutHome(n *html.Node) *Context {
	if c.isConnected(n) {
		return c
	}
	r := rootOf(n)
	for c.shadowHosts.get(r) != nil {
		r = rootOf(c.shadowHosts.get(r))
	}
	if h := c.docContext(r); h != nil && h.isConnected(n) {
		return h
	}
	return nil
}

// treeDepth is how deep n is in the flat tree (1: a root).
func (c *Context) treeDepth(n *html.Node) int {
	d := 0
	for ; n != nil; n = c.cssInheritParent(n) {
		if n.Type == html.ElementNode {
			d++
		}
	}
	return d
}

// resizeSizes is what a ResizeObserverEntry has of an element: the inline
// and block sizes of its content box and border box and of its content box
// in device pixels, then its content rectangle.
type resizeSizes struct {
	content, border, device [2]float64
	rect                    rect
}

// resizeSizes measures n; ok is false for an SVG element inside a drawing,
// whose bounding box counts (observers.js).
func (c *Context) resizeSizes(n *html.Node) (s resizeSizes, ok bool) {
	h := c.layoutHome(n)
	if h == nil {
		return s, true
	}
	b := h.layoutTree().Box(n)
	if b == nil {
		return s, n.Namespace != "svg"
	}
	if b.IsInline() && !b.IsReplaced() {
		return s, true
	}
	cb, bb := b.ContentBox(), b.BorderBox()
	s.content, s.border = [2]float64{cb.W, cb.H}, [2]float64{bb.W, bb.H}
	s.rect = rect{b.Padding[layout.Left], b.Padding[layout.Top], cb.W, cb.H}
	if z := h.zoomOf(n); z != 1 {
		unit := func(v float64) float64 { return math.Floor(v/z*64) / 64 }
		s.content, s.border = [2]float64{unit(cb.W), unit(cb.H)}, [2]float64{unit(bb.W), unit(bb.H)}
		s.rect = rect{s.rect.x / z, s.rect.y / z, s.rect.w / z, s.rect.h / z}
	}
	dpr := c.page.profile().DevicePixelRatio
	v := h.toViewport(b, cb)
	snap := func(at, size float64) float64 { return math.Round((at+size)*dpr) - math.Round(at*dpr) }
	s.device = [2]float64{snap(v.x, cb.W), snap(v.y, cb.H)}
	if b.Style != nil && b.Style.WritingMode != layout.HorizontalTB {
		for _, p := range []*[2]float64{&s.content, &s.border, &s.device} {
			p[0], p[1] = p[1], p[0]
		}
	}
	return s, true
}

// edges is a rectangle by its edges: one that is inside out is empty,
// which one without an area is not.
type edges struct{ l, t, r, b float64 }

func edgesOf(r rect) edges { return edges{r.x, r.y, r.x + r.w, r.y + r.h} }

func (e edges) intersect(o edges) edges {
	return edges{math.Max(e.l, o.l), math.Max(e.t, o.t), math.Min(e.r, o.r), math.Min(e.b, o.b)}
}

func (e edges) empty() bool { return e.r < e.l || e.b < e.t }

func (e edges) rect() rect { return rect{e.l, e.t, math.Max(0, e.r-e.l), math.Max(0, e.b-e.t)} }

func (e edges) grow(m [4]float64) edges {
	return edges{e.l - m[layout.Left], e.t - m[layout.Top], e.r + m[layout.Right], e.b + m[layout.Bottom]}
}

// observerRoot is what an IntersectionObserver observes intersections
// with.
type observerRoot struct {
	n              *html.Node // the root element or document; nil: the top-level viewport
	margin, scroll [4]observerLen
	scrolls        bool // there is a scroll margin
}

// observerLen is a margin in px or percent.
type observerLen struct {
	v       float64
	percent bool
}

func observerMargin(m [4]observerLen) func(w, h float64) [4]float64 {
	return func(w, h float64) (out [4]float64) {
		for i, l := range m {
			out[i] = l.v
			if l.percent {
				if i == layout.Left || i == layout.Right {
					out[i] = l.v * w / 100
				} else {
					out[i] = l.v * h / 100
				}
			}
		}
		return out
	}
}

// intersection is what an observation of a target finds.
type intersection struct {
	hit       bool
	ratio     float64
	target    rect
	inter     rect
	root      rect
	knowsRoot bool // the root's bounds may be told (not a cross-origin document's)
}

var observerRootClass = js.NewClass(js.ClassSpec{Name: "ObserverRoot", NoToStringTag: true})

// intersect computes how much of n is in view: n's box, clipped by the
// boxes that contain it up to the root and by the root itself
// (https://w3c.github.io/IntersectionObserver/ §3.2.7).
func (c *Context) intersect(o *observerRoot, n *html.Node) (is intersection) {
	is.knowsRoot = true
	h := c.layoutHome(n)
	if h == nil {
		return is
	}
	tree := h.layoutTree()
	b := tree.Box(n)
	if b == nil && n.Namespace == "svg" {
		for p := n.Parent; p != nil && b == nil; p = p.Parent {
			b = tree.Box(p) // a drawing's: what clips it clips n
		}
	}
	if b == nil {
		return is
	}
	bounds := h.box(n)
	in := edgesOf(bounds)

	// the root and its rectangle
	margin := observerMargin(o.margin)
	var rootBox *layout.Box
	rootDoc := h // whose viewport the root is, if not an element
	switch {
	case o.n == nil:
		for f := rootDoc.bctx(); f != nil && f.parent != nil && f.owner != nil && !f.owner.disposed; f = rootDoc.bctx() {
			rootDoc = f.owner
		}
		is.knowsRoot = rootDoc == h || c.readsDocument(rootDoc)
	case o.n.Type == html.DocumentNode:
		if o.n != h.doc {
			return is
		}
	default:
		if rootBox = tree.Box(o.n); rootBox == nil || rootBox == b {
			return is
		}
		p := b.ContainerBox()
		for p != nil && p != rootBox {
			p = p.ContainerBox()
		}
		if p == nil {
			return is // not inside the root
		}
	}
	is.target = bounds
	var root edges
	if rootBox != nil {
		r := rootBox.Xform().Rect(rootBox.BorderBox())
		if clip, ok := rootBox.OverflowClip(nil); ok {
			r = clip
			if r.W > 1e9 || r.H > 1e9 { // (clips one axis)
				r = rootBox.Xform().Rect(rootBox.PaddingBox())
			}
		}
		root = edgesOf(h.toViewport(rootBox, r))
	} else {
		vw, vh := rootDoc.viewport()
		root = edges{0, 0, vw, vh}
	}
	if is.knowsRoot { // (a cross-origin document's root has no margin)
		root = root.grow(margin(root.r-root.l, root.b-root.t))
	}
	is.root = root.rect()

	var grow func(w, h float64) [4]float64
	if o.scrolls {
		grow = observerMargin(o.scroll)
	}
	d, dx, dy := h, 0.0, 0.0 // in is in d's viewport, offset by (dx, dy) from h's
	for {
		for p := b; p != nil; p = p.ContainerBox() {
			if p != b || d != h {
				if p == rootBox {
					break
				}
				if r, ok := p.OverflowClip(grow); ok {
					in = in.intersect(edgesOf(d.toViewport(p, r)))
				}
			}
			if r, ok := p.OwnClip(); ok {
				in = in.intersect(edgesOf(d.toViewport(p, r)))
			}
			if in.empty() {
				return is
			}
		}
		if rootBox != nil || d == rootDoc {
			break
		}
		// on in the document the frame is in
		f := d.bctx()
		vw, vh := d.viewport()
		clip := edges{0, 0, vw, vh}
		if grow != nil {
			clip = clip.grow(grow(vw, vh))
		}
		in = in.intersect(clip)
		if in.empty() || !f.owner.isRendered(f.element) {
			return is
		}
		d = f.owner
		if b = d.layoutTree().Box(f.element); b == nil {
			return is
		}
		cb := d.toViewport(b, b.Xform().Rect(b.ContentBox()))
		in = edges{in.l + cb.x, in.t + cb.y, in.r + cb.x, in.b + cb.y}
		dx, dy = dx+cb.x, dy+cb.y
	}
	in = in.intersect(root)
	if in.empty() {
		return is
	}
	is.hit, is.ratio = true, 1
	r := in.rect()
	if a := bounds.w * bounds.h; a > 0 {
		is.ratio = math.Min(1, r.w*r.h/a)
	}
	r.x, r.y = r.x-dx, r.y-dy
	is.inter = r
	return is
}

// readsDocument reports whether c's scripts may read o's document.
func (c *Context) readsDocument(o *Context) bool {
	return c == o || c.docState == o.docState || c.originKey() == o.originKey()
}

// installObserverNatives defines the observers' native helpers.
func (c *Context) installObserverNatives(n *js.Object) {
	vm := c.realm()
	// observeLayout(on): there are targets, new ones among them, or none
	// are left.
	_ = n.Set("observeLayout", newFn(vm, "observeLayout", func(call *js.Call) (js.Value, error) {
		c.observe(call.Arg(0).Truthy())
		return js.Undefined, nil
	}))
	// resized(element, box, inline, block): undefined when box (0: the
	// content box, 1: the border box, 2: the content box in device pixels)
	// still has the sizes; null for an SVG element to measure by its
	// bounding box; else [content inline, block, border inline, block,
	// device inline, block, x, y, width, height].
	_ = n.Set("resized", newFn(vm, "resized", func(call *js.Call) (js.Value, error) {
		el := c.nodeArg(call.Arg(0))
		if el == nil {
			return js.Undefined, nil
		}
		s, ok := c.resizeSizes(el)
		if !ok {
			return js.Null, nil
		}
		cur := s.content
		switch toInt(call.Arg(1)) {
		case 1:
			cur = s.border
		case 2:
			cur = s.device
		}
		if cur[0] == toNum(call.Arg(2)) && cur[1] == toNum(call.Arg(3)) {
			return js.Undefined, nil
		}
		return numbers(vm, s.content[0], s.content[1], s.border[0], s.border[1], s.device[0], s.device[1],
			s.rect.x, s.rect.y, s.rect.w, s.rect.h), nil
	}))
	_ = n.Set("treeDepth", newFn(vm, "treeDepth", func(call *js.Call) (js.Value, error) {
		el := c.nodeArg(call.Arg(0))
		if el == nil {
			return js.Int(0), nil
		}
		return js.Int(int64(c.treeDepth(el))), nil
	}))
	// observerRoot(root or null, margin, scrollMargin) is the root of an
	// IntersectionObserver for intersect; the margins are [value, unit]
	// pairs: top, right, bottom, left.
	_ = n.Set("observerRoot", newFn(vm, "observerRoot", func(call *js.Call) (js.Value, error) {
		o := &observerRoot{n: c.nodeArg(call.Arg(0))}
		read := func(v js.Value, to *[4]observerLen) (any bool) {
			for i := range to {
				p, ok := asObj(jsIndex(v, i))
				if !ok {
					continue
				}
				to[i] = observerLen{toNum(jsGet(p, "0")), toStr(jsGet(p, "1")) == "%"}
				any = any || to[i].v != 0
			}
			return any
		}
		read(call.Arg(1), &o.margin)
		o.scrolls = read(call.Arg(2), &o.scroll)
		return vm.NewInstance(observerRootClass, o).Value(), nil
	}))
	// intersect(root, element) is undefined when none of element is in
	// view, unless full is set; else [ratio, the element's rectangle, the
	// intersection's, the root's (unless it is unknown)], with ratio -1
	// when none is in view.
	_ = n.Set("intersect", newFn(vm, "intersect", func(call *js.Call) (js.Value, error) {
		ro := call.Arg(0).Object()
		el := c.nodeArg(call.Arg(1))
		if ro == nil || el == nil {
			return js.Undefined, nil
		}
		o, ok := ro.Host().(*observerRoot)
		if !ok {
			return js.Undefined, nil
		}
		is := c.intersect(o, el)
		ratio := is.ratio
		if !is.hit {
			if !call.Arg(2).Truthy() {
				return js.Undefined, nil
			}
			ratio = -1
		}
		t, i, r := is.target, is.inter, is.root
		if !is.knowsRoot {
			return numbers(vm, ratio, t.x, t.y, t.w, t.h, i.x, i.y, i.w, i.h), nil
		}
		return numbers(vm, ratio, t.x, t.y, t.w, t.h, i.x, i.y, i.w, i.h, r.x, r.y, r.w, r.h), nil
	}))
}

func numbers(vm *js.Realm, f ...float64) js.Value {
	vals := make([]js.Value, len(f))
	for i, v := range f {
		vals[i] = js.Number(v)
	}
	return vm.NewArrayOf(vals).Value()
}

// jsIndex returns v[i] of an array, undefined for anything else.
func jsIndex(v js.Value, i int) js.Value {
	if o, ok := asObj(v); ok {
		return jsGet(o, string(rune('0'+i)))
	}
	return js.Undefined
}
