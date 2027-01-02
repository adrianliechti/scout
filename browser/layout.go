package browser

import (
	"image"
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Geometry comes from scout/layout (layout_style.go maps computed styles):
// the layout is computed on demand, when a script or client asks for
// geometry, and cached until the DOM, the styles, the viewport or other
// inputs (image sizes, element scrolling) change. After most changes the
// last layout is brought up to date incrementally (layout_incr.go): styles
// that change only what painting reads are set on its boxes, other
// changes lay out again only the changed elements and their ancestors.

type rect struct{ x, y, w, h float64 }

// layoutState is a computed layout and what it was computed from.
type layoutState struct {
	mut      int
	key      cssCacheKey
	epoch    int
	styled   int
	scrolled int
	fonts    int // the version of the web fonts (fontsGen)
	vw, vh   float64
	tree     *layout.Tree
}

// lyState is a document's layout inputs and caches beyond the DOM and CSS.
type lyState struct {
	busy  busyBars            // the progress bars that move
	drawn map[*html.Node]bool // the inline <svg>s that show HTML (svg_foreign.go)
	epoch int                 // bumped when an input changes (scroll offsets, image sizes)
	// styled is bumped when styles may have changed while the cascade's
	// inputs did not: effects at another frame, a style-only mutation
	// (lyAttrOnly). The layout is updated then (lyUpdate).
	styled int
	// layouts and restyles count the layouts computed, anew or
	// incrementally, and the updates that kept the layout (tests)
	layouts, restyles int
	scroll            nodeMap[[2]float64] // element scroll offsets
	scrollers         []*html.Node        // the elements that have one
	// anchors are the scroll anchors of scrolled elements, and of the
	// viewport (nil), until they scroll again (scroll.go)
	anchors   map[*html.Node]*html.Node
	anchoring []scrollAnchor         // candidates for this layout, unless a style change suppresses them
	anchorY   float64                // cumulative movement of viewport anchors before scroll rounding (CSS px)
	images    map[string]image.Image // decoded images (screenshots)
	pdf       *pdfView               // sheets still waiting for their contents
	office    *officeView            // a text document, whose pages the layout makes
	pdfPages  nodeMap[image.Image]   // page drawings of a PDF document
	imageSets bool                   // styles picked among image-set()s
	// kept is the image an img element showed before its source changed,
	// by element: it is painted until the new one has loaded, as Chrome
	// keeps painting the old image (image_kept.go)
	kept                           map[*html.Node]keptImage
	animations                     map[string]*imagePlayback
	imageRevision, subtreeRevision uint64
	cvSurfaces                     nodeMap[*cvSurface]      // canvas elements' 2D surfaces (canvas2d.go)
	canvasDrawn                    uint64                   // the version of the one drawn last
	cvDecoded                      map[cvDecodeKey]*cvImage // images decoded for drawImage
	styles                         map[*html.Node]lyEntry
	pseudo                         map[cssStyleKey]lyEntry

	// incremental layout (layout_incr.go): the last layout computed, and
	// the changes since, which the next layout updates it with
	last        *layoutState
	changes     []lyChange
	lastMut     int         // the mutation version of last
	seen        int         // the mutation versions since lastMut the changes account for
	full        bool        // a change they don't describe: the next layout is computed anew
	scrolled    int         // bumped when an element scrolls
	incremental int         // incremental layouts since the last computed anew
	generated   lyGenerated // counters and quotes (css_counters.go)
	// content-visibility: auto (content_visibility.go): the elements'
	// states, the update that last saw each (avGen), the tree, window
	// scroll position and focus of the last update, and the view a
	// full-page screenshot makes relevant (x, y, w, h)
	av       map[*html.Node]*autoVisState
	avGen    int
	avTree   *layout.Tree
	avScroll [2]float64
	avView   *[4]float64
	avFocus  *html.Node
	initial  *initialScrolls // scroll-initial-target in a layout style
	avStyles bool            // a layout style had content-visibility: auto or contain-intrinsic-size: auto
	hiddenCV bool            // a layout style had content-visibility: hidden
	// a ::backdrop was styled (top_layer.go)
	backdrops bool
	// the inputs with a list attribute, and whether there are suggestions
	// for them (input_parts.go)
	lists map[*html.Node]bool
	// a script listens for contentvisibilityautostatechange events, and a
	// frame that updates the states is queued (cvFrame)
	avListen, avFrame bool
	// the count of the changes to what the layout depends on, and what it
	// was at the last (layoutGen)
	gen    int
	inputs layoutInputs
}

func (c *Context) lyState() *lyState {
	if c.ly == nil {
		c.ly = &lyState{}
	}
	return c.ly
}

// layoutChanged invalidates the layout after a change of its inputs.
func (c *Context) layoutChanged() {
	c.lyState().epoch++
}

// stylesChanged notes that styles may have changed without a change of
// what the cascade's cache is keyed by (effects sampled at another
// frame): the layout is restyled, laid out again only when the new
// styles change it.
func (c *Context) stylesChanged() {
	c.lyState().styled++
}

// lyInert reports whether a mutation that changes no style (cssMutation)
// leaves the layout as it was: one out of the rendered tree, or a change
// of an attribute the layout does not read itself (replaced elements,
// lists, tables and presentational hints read others).
func (c *Context) lyInert(rec *mutationRecord) bool {
	return !c.isConnected(rec.target) || c.lyAttrOnly(rec, false)
}

// lyAttrOnly reports whether a mutation of a connected element changes
// only an attribute the layout reads through styles alone, if at all:
// class, id, data-* and the like, and with style the style attribute.
// The layout is updated after it (lyUpdate): the cascade drops the styles it changes.
func (c *Context) lyAttrOnly(rec *mutationRecord, style bool) bool {
	t := rec.target
	if rec.typ != "attributes" || t.Type != html.ElementNode || t.Namespace != "" || !c.isConnected(t) {
		return false
	}
	switch name := rec.attrName; {
	case name == "id" && isTag(t, "datalist"): // (its inputs have an arrow)
		return false
	case name == "title" && isTag(t, "img"): // (shown when the image is broken)
		return false
	case name == "class", name == "id", name == "role", name == "title", name == "tabindex",
		strings.HasPrefix(name, "data-"), strings.HasPrefix(name, "aria-"), style && name == "style":
	default:
		return false
	}
	return true
}

// Transitional and frameset HTML 4.01 and XHTML 1.0 documents also
// have the line height quirks, even with a doctype and CSS1Compat.
func limitedQuirks(doc *html.Node) bool {
	if doc == nil {
		return false
	}
	for n := doc.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.DoctypeNode {
			pub, _ := getAttr(n, "public")
			pub = strings.ToLower(pub)
			return strings.HasPrefix(pub, "-//w3c//dtd xhtml 1.0 transitional//") ||
				strings.HasPrefix(pub, "-//w3c//dtd xhtml 1.0 frameset//") ||
				strings.HasPrefix(pub, "-//w3c//dtd html 4.01 transitional//") ||
				strings.HasPrefix(pub, "-//w3c//dtd html 4.01 frameset//")
		}
	}
	return false
}

func (c *Context) layoutOptions(vw, vh, sx, sy float64) layout.Options {
	return layout.Options{
		ViewportWidth: vw, ViewportHeight: vh, ScrollX: sx, ScrollY: sy,
		QuirksMode:        c.quirksMode() && !c.xmlDocs.get(c.doc),
		LimitedQuirksMode: limitedQuirks(c.doc) && !c.xmlDocs.get(c.doc),
	}
}

// layoutTree returns the document's layout, computing it when stale:
// incrementally when it can (layout_incr.go), else anew. A layout that
// finds elements with content-visibility: auto more or less relevant to
// the user than it laid them out lays them out again
// (content_visibility.go).
func (c *Context) layoutTree() *layout.Tree {
	tree := c.computeLayoutTree()
	// The text just laid out can have requested a face whose preload
	// already finished. Return its metrics even on the first DOM read.
	if wf := c.webfonts; wf != nil && c.layoutCache != nil && c.layoutCache.fonts != wf.gen {
		tree = c.computeLayoutTree()
	}
	if c.ly != nil && c.ly.pdf != nil && c.readyState == "complete" {
		x, y := c.windowScroll()
		w, h := c.viewport()
		if c.pdfInView(tree, layout.Rect{X: x, Y: y - h/2, W: w, H: h * 2}) {
			tree = c.computeLayoutTree()
		}
	}
	for c.ly != nil && c.ly.office != nil && c.officePages(tree) {
		tree = c.computeLayoutTree()
	}
	if c.ly != nil && c.ly.initial != nil && tree != nil && tree.Root != nil {
		tree = c.applyInitialScrolls(tree)
	}
	if c.cssSampleScrollAnimations(tree) {
		tree = c.computeLayoutTree()
	}
	ly := c.lyState()
	for pass := 0; tree != nil && pass < 4 && ly.avStyles; pass++ {
		sx, sy := c.windowScroll()
		if tree == ly.avTree && ly.avScroll == [2]float64{sx, sy} && ly.avFocus == c.focused && ly.avView == nil {
			break
		}
		ly.avFocus = c.focused
		if !c.cvUpdate(tree) {
			break
		}
		tree = c.computeLayoutTree()
	}
	return tree
}

// computeLayoutTree is layoutTree without content-visibility's passes.
func (c *Context) computeLayoutTree() *layout.Tree {
	if c.doc == nil {
		return nil
	}
	st := c.cssValidateCache()
	fonts := c.fontsGen()
	defer c.fontsAfterLayout()
	vw, vh := c.viewport()
	ly := c.lyState()
	sx, sy := c.windowScroll()
	if c.layoutCurrent() {
		tree := c.layoutCache.tree
		tree.Scroll(sx, sy) // sticky boxes follow the viewport
		return tree
	}
	if len(ly.lists) > 0 && c.lySuggestions() {
		st = c.cssValidateCache()
	}
	ly.anchoring = c.scrollAnchors()
	defer func() { ly.anchoring = nil }()
	if tree := c.lyUpdate(st, vw, vh, sx, sy); tree != nil {
		// a layout that gives query containers other sizes than the
		// styles read lays out again with them (css_container.go)
		for pass := 1; tree != nil && pass <= 2 && (c.cssUpdateContainerSizes(tree) || ly.generated.again()); pass++ {
			st = c.cssValidateCache()
			tree = c.lyUpdate(st, vw, vh, sx, sy)
		}
		if tree != nil {
			tree = c.keepScrolls(tree)
			tree.Scroll(c.windowScroll())
			return tree
		}
		st = c.cssValidateCache()
	}
	root := documentElement(c.doc)
	var tree *layout.Tree
	st.takeDropped() // (the layout styles every element)
	for pass := 0; root != nil; pass++ {
		s := &lyStyler{c: c, st: st, old: ly.styles, oldPseudo: ly.pseudo,
			styles: make(map[*html.Node]lyEntry, len(ly.styles)+16), pseudo: map[cssStyleKey]lyEntry{},
			refonts: ly.last != nil && ly.last.fonts != fonts}
		st.pin()
		func() {
			defer st.unpin()
			if ly.generated.used {
				ly.generated.texts, ly.generated.stale = s.lyGenerate(root), false
			}
			tree = layout.Layout(root, s, c.layoutOptions(vw, vh, sx, sy))
		}()
		ly.layouts++
		ly.styles, ly.pseudo = s.styles, s.pseudo
		s.old, s.oldPseudo = nil, nil // (the tree keeps the styler)
		// the dropped styles this pass did not take back are of removed
		// or unrendered elements
		st.clearStale()
		c.lyLaidOut(tree, st, vw, vh, true)
		if ly.generated.again() {
			if t := c.lyUpdate(st, vw, vh, sx, sy); t != nil {
				tree = t
			}
		}
		if pass >= 2 || !c.cssUpdateContainerSizes(tree) {
			break
		}
		st = c.cssValidateCache()
		st.takeDropped()
	}
	if tree == nil {
		c.lyLaidOut(tree, st, vw, vh, true)
		return nil
	}
	tree = c.keepScrolls(tree)
	tree.Scroll(c.windowScroll())
	return tree
}

// layoutCurrent reports whether nothing changed since the last layout.
func (c *Context) layoutCurrent() bool {
	lc, ly, st := c.layoutCache, c.lyState(), c.css
	if lc == nil || st == nil {
		return false
	}
	vw, vh := c.viewport()
	return lc.mut == c.mutationVersion && lc.epoch == ly.epoch && lc.vw == vw && lc.vh == vh &&
		lc.key == st.cacheKey && lc.styled == ly.styled && lc.scrolled == ly.scrolled && lc.fonts == c.fontsGen()
}

// lyBox returns the principal box of n, nil if it has none.
func (c *Context) lyBox(n *html.Node) *layout.Box {
	if n == nil || !c.isConnected(n) {
		return nil
	}
	return c.layoutTree().Box(n)
}

func (c *Context) viewport() (float64, float64) {
	if w, h, ok := c.frameViewport(); ok { // child frames: the container's size (frames.go)
		return w, h
	}
	o := c.page.b.opts
	w, h := o.ViewportWidth, o.ViewportHeight
	if c.page.viewportW > 0 {
		w, h = c.page.viewportW, c.page.viewportH
	}
	return float64(w), float64(h)
}

// toViewport converts a document rectangle of box b to viewport
// coordinates (fixed boxes do not scroll).
func (c *Context) toViewport(b *layout.Box, r layout.Rect) rect {
	if b == nil || !b.Fixed() {
		sx, sy := c.windowScroll()
		r.X -= sx
		r.Y -= sy
	}
	return rect{r.X, r.Y, r.W, r.H}
}

// boxSize returns the size of n's border box (the bounding box of an
// inline's fragments).
func (c *Context) boxSize(n *html.Node) (w, h float64) {
	b := c.box(n)
	return b.w, b.h
}

// box returns the bounding border box of n in viewport coordinates
// (getBoundingClientRect).
func (c *Context) box(n *html.Node) rect {
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) {
		return rect{}
	}
	t := c.layoutTree()
	b := t.Box(n)
	if b == nil {
		r, _ := c.svgBox(n) // an SVG element, if any
		return r
	}
	r := c.toViewport(b, t.BoundingRect(n))
	if n.Data == "br" && n.Namespace == "" {
		// a line break's box is an empty text box, even as a flex or grid
		// item: no inline size (its height on a vertical line)
		if b := t.Box(n); b != nil && len(b.Frags) > 0 && b.Frags[0].Vertical {
			r.h = 0
		} else {
			r.w = 0
		}
	}
	return r
}

// clientRects returns the border boxes of n's boxes (getClientRects): one
// per line fragment for inline elements.
func (c *Context) clientRects(n *html.Node) []rect {
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) {
		return nil
	}
	t := c.layoutTree()
	var out []rect
	if b := t.Box(n); b != nil {
		for _, r := range t.Rects(n) {
			out = append(out, c.toViewport(b, r))
		}
	}
	if len(out) == 0 && n.Namespace == "svg" {
		if r, ok := c.svgBox(n); ok {
			out = append(out, r)
		}
	}
	return out
}

// Box returns the bounding box of n in viewport coordinates: x, y, width,
// height.
func (c *Context) Box(n *html.Node) (x, y, w, h float64) {
	b := c.box(n)
	return b.x, b.y, b.w, b.h
}

// BoxModel returns n's content, padding, border and margin boxes in
// viewport coordinates; ok false when n has no box.
func (c *Context) BoxModel(n *html.Node) (content, padding, border, margin [4]float64, ok bool) {
	b := c.lyBox(n)
	if b == nil {
		if r, ok := c.svgBox(n); ok {
			v := [4]float64{r.x, r.y, r.w, r.h}
			return v, v, v, v, true
		}
		return
	}
	xf := b.Xform()
	conv := func(r layout.Rect) [4]float64 {
		v := c.toViewport(b, xf.Rect(r))
		return [4]float64{v.x, v.y, v.w, v.h}
	}
	if b.IsInline() {
		r := c.toViewport(b, c.layoutTree().BoundingRect(n)) // transformed already
		v := [4]float64{r.x, r.y, r.w, r.h}
		return v, v, v, v, true
	}
	return conv(b.ContentBox()), conv(b.PaddingBox()), conv(b.BorderBox()), conv(b.MarginBox()), true
}

// ContentQuads returns the border boxes of n's fragments in viewport
// coordinates.
func (c *Context) ContentQuads(n *html.Node) [][4]float64 {
	var out [][4]float64
	for _, r := range c.clientRects(n) {
		if r.w > 0 || r.h > 0 {
			out = append(out, [4]float64{r.x, r.y, r.w, r.h})
		}
	}
	return out
}

// hitTest returns the element at a viewport point: the topmost rendered
// element there, the root element where there is none, nil outside the
// viewport.
func (c *Context) hitTest(x, y float64) *html.Node {
	if l := c.hitTestAll(x, y, true); len(l) > 0 {
		return l[0]
	}
	return nil
}

func (c *Context) hitTestAll(x, y float64, first bool) []*html.Node {
	vw, vh := c.viewport()
	if math.IsNaN(x) || math.IsNaN(y) {
		return nil
	}
	// Chrome rounds the point to the nearest pixel before the bound check
	if rx, ry := math.Round(x), math.Round(y); rx < 0 || ry < 0 || rx >= vw || ry >= vh {
		return nil
	}
	t := c.layoutTree()
	if t == nil {
		return nil
	}
	sx, sy := c.windowScroll()
	var out []*html.Node
	seen := map[*html.Node]bool{}
	for _, h := range t.HitTestAll(x, y, sx, sy) {
		n := c.hitElement(h.Box)
		if n == nil || seen[n] {
			continue
		}
		if h.Part >= 0 {
			for _, e := range c.svgHits(h.Box, x, y, h.Part, first) {
				if !seen[e] && !c.isInert(e) {
					seen[e] = true
					out = append(out, e)
				}
			}
			if first && len(out) > 0 {
				return out
			}
			continue
		}
		seen[n] = true
		out = append(out, n)
		if first {
			return out
		}
	}
	if root := documentElement(c.doc); root != nil && !seen[root] && c.isRendered(root) {
		out = append(out, root)
	}
	return out
}

// hitElement returns the element a hit box belongs to, skipping inert
// elements.
func (c *Context) hitElement(b *layout.Box) *html.Node {
	for ; b != nil; b = b.Parent {
		n := b.Node
		if n == nil || n.Type != html.ElementNode {
			if n != nil && n.Type == html.TextNode && n.Parent != nil && n.Parent.Type == html.ElementNode && b.Parent == nil {
				return n.Parent
			}
			continue
		}
		if c.isInert(n) {
			return nil
		}
		return n
	}
	return nil
}

// isInert reports whether n is inert: inside an inert subtree, or outside
// the topmost modal dialog.
func (c *Context) isInert(n *html.Node) bool {
	if m := c.topModal(); m != nil && !c.flatContains(m, n) {
		return true
	}
	for p := n; p != nil; p = c.cssInheritParent(p) {
		if p.Type == html.ElementNode && p.Namespace == "" && hasAttr(p, "inert") {
			return true
		}
	}
	return false
}

// HitTest returns the element at a viewport point (nil: none, or a popup).
func (c *Context) HitTest(x, y float64) *html.Node {
	if c.page.popup.contains(x, y) {
		return nil
	}
	return c.hitTest(x, y)
}

// isRendered reports whether n and all its ancestors produce boxes.
func (c *Context) isRendered(n *html.Node) bool {
	if !c.isConnected(n) {
		return false
	}
	st := c.cssValidateCache() // once for the ancestors
	for p := n; p != nil; {    // up the flat tree
		if p.Type == html.ElementNode && !c.renderedSelfIn(p, true, st) {
			return false
		}
		var ok bool
		if p, ok = c.renderParent(p); !ok {
			return false
		}
	}
	return true
}

// renderParent is the flat tree's parent of a node (nil: none). ok is false
// when the node is in a place that is not rendered: a shadow host's child
// that no slot takes, or the fallback content of a slot that has nodes.
func (c *Context) renderParent(n *html.Node) (p *html.Node, ok bool) {
	par := n.Parent
	switch {
	case par == nil:
		return c.shadowHosts.get(n), true // a shadow root: its host
	case par.Type == html.ElementNode && c.shadowRoots.get(par) != nil:
		p = c.assignedSlot(n)
		return p, p != nil
	case isSlot(par) && c.shadowHosts.get(rootOf(par)) != nil && len(c.slottables(par)) > 0:
		return nil, false
	}
	return par, true
}

// IsVisible reports whether an element is rendered.
func (c *Context) IsVisible(n *html.Node) bool {
	return n.Type == html.ElementNode && c.isRendered(n) && !(c.lyState().hiddenCV && c.cssInSkippedContents(n))
}

// SkipsContents reports whether n's content-visibility: hidden skips its
// contents: they are not rendered (unlike content-visibility: auto's,
// which stay in the text and accessibility tree when off screen).
func (c *Context) SkipsContents(n *html.Node) bool { return c.cssSkipsContents(n) }

func (c *Context) isRenderedSelf(n *html.Node) bool {
	return c.renderedSelf(n, n.Type == html.ElementNode && c.isConnected(n))
}

// renderedSelf is isRenderedSelf for a node whose connectedness is known.
func (c *Context) renderedSelf(n *html.Node, connected bool) bool {
	return c.renderedSelfIn(n, connected, nil)
}

// renderedSelfIn is renderedSelf with a style cache the caller validated
// (nil: validate it).
func (c *Context) renderedSelfIn(n *html.Node, connected bool, st *cssState) bool {
	return !closedDetailsChild(n) && c.generatesBox(n, connected, st)
}

func closedDetailsChild(n *html.Node) bool {
	return isTag(n.Parent, "details") && !hasAttr(n.Parent, "open") &&
		(!isTag(n, "summary") || firstChildTag(n.Parent, "summary") != n)
}

// The contents of a closed disclosure are laid out for geometry
// queries, but ::details-content skips them for display and hit testing.
func (c *Context) generatesBox(n *html.Node, connected bool, st *cssState) bool {
	if n.Type != html.ElementNode {
		return true
	}
	if n.Namespace == "" {
		if n.Data == "noscript" && c.scripting {
			return false // whatever its display
		}
		// A connected element's display comes from the cascade, whose UA
		// sheet hides these (hiddenByAttr, css_cascade.go).
		if !connected {
			if nonRenderedTags[n.Data] {
				return false
			}
			switch n.Data {
			case "input":
				if strings.EqualFold(attr(n, "type"), "hidden") {
					return false
				}
			case "dialog":
				if !hasAttr(n, "open") {
					return false
				}
			}
		}
	}
	return !c.hiddenBy(n, connected, st)
}

func firstChildTag(n *html.Node, tag string) *html.Node {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if isTag(ch, tag) {
			return ch
		}
	}
	return nil
}

func (c *Context) hiddenBy(n *html.Node, connected bool, st *cssState) bool {
	if connected {
		if st != nil {
			return c.cssDisplayIn(st, n) == "none" // the cascade (css_computed.go)
		}
		return c.cssDisplayConnected(n) == "none"
	}
	if hasAttr(n, "hidden") {
		// The hidden attribute can be overridden by an inline display.
		for _, p := range parseStyle(c.styleAttr(n)) {
			if p.name == "display" && p.value != "none" {
				return false
			}
		}
		return true
	}
	if s := c.styleAttr(n); s != "" {
		for _, p := range parseStyle(s) {
			if p.name == "display" && strings.HasPrefix(p.value, "none") {
				return true
			}
		}
	}
	return false
}

func (c *Context) domRect(b rect) js.Value {
	ctor, ok := asObj(jsGet(c.window(), "DOMRect"))
	if ok {
		v, err := jsConstruct(ctor.Value(), js.Number(b.x), js.Number(b.y), js.Number(b.w), js.Number(b.h))
		if err == nil {
			return v.Value()
		}
	}
	o := c.realm().NewObject()
	for k, v := range map[string]float64{"x": b.x, "y": b.y, "width": b.w, "height": b.h, "top": b.y, "left": b.x, "right": b.x + b.w, "bottom": b.y + b.h} {
		_ = o.Set(k, js.Number(v))
	}
	return o.Value()
}

// PrefersDark reports whether the page's preferred color scheme is dark.
func (p *Page) PrefersDark() bool {
	var dark bool
	_ = p.Do(func(*Context) { dark = p.prefersDark })
	return dark
}

// SetPrefersDark updates prefers-color-scheme in the page and its frames
// without resizing the viewport or reloading the document: the colors of
// the elements whose color scheme supports both follow it.
func (p *Page) SetPrefersDark(dark bool) {
	_ = p.Do(func(c *Context) {
		if p.prefersDark == dark {
			return
		}
		p.prefersDark = dark
		docs := append([]*Context{c}, p.frameContexts()...)
		for _, doc := range docs {
			if doc != nil && doc.doc != nil && !doc.disposed {
				doc.cssChanged()
			}
		}
		for _, doc := range docs {
			if doc != nil && doc.doc != nil && !doc.disposed {
				doc.evaluateMediaQueries()
			}
		}
	})
}

func (c *Context) evaluateMediaQueries() {
	if c.nativeIfMade == nil || c.disposed {
		return
	}
	if f, ok := assertFunction(jsGet(c.native(), "mqlEvaluate")); ok {
		_, _ = c.guard(func() (js.Value, error) { return f(js.Undefined) })
	}
}

// hasLocalFrames reports whether c has child frames whose viewports are
// not told by sizeFrames.
func (c *Context) hasLocalFrames() bool {
	for _, f := range c.fr.children {
		if f.ctx != nil && f.remote != f.ctx {
			return true
		}
	}
	return false
}

// viewportChanged records the viewport size a layout of c used. When it
// differs from the last one seen, a task runs what the rendering update
// runs for it: the resize event at the window, then media query lists'
// change events (HTML "update the rendering"). Child frames, whose
// viewports are their containers' size, are checked after every layout
// (those of another origin in the next frame: sizeFrames).
func (c *Context) viewportChanged(vw, vh float64) {
	v := [2]float64{vw, vh}
	switch {
	case !c.viewportKnown:
		c.viewportSeen, c.viewportKnown = v, true
	case c.viewportSeen != v:
		c.viewportSeen = v
		if c.page != nil {
			c.page.closePopup()
		}
		if c.imageView != nil {
			c.post(func() {
				if !c.disposed {
					c.updateImageStyle()
				}
			})
		}
		if !c.viewportQueued && c.page != nil {
			c.viewportQueued = true
			c.post(func() {
				c.viewportQueued = false
				if c.disposed || c.realmIfMade == nil || c.windowIfMade == nil {
					return
				}
				c.fireWindow("resize", false, false)
				c.evaluateMediaQueries()
				c.imgEnvironmentChanged()
			})
		}
	}
	if c.fr != nil && c.page != nil && !c.framesCheckQueued && c.hasLocalFrames() {
		c.framesCheckQueued = true
		c.post(func() {
			c.framesCheckQueued = false
			if c.disposed {
				return
			}
			for _, f := range c.childFrames() {
				if cc := f.ctx; cc != nil && !cc.disposed && cc.viewportKnown && f.remote != cc {
					w, h := cc.viewport()
					cc.viewportChanged(w, h)
				}
			}
		})
	}
}
