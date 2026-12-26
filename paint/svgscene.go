package paint

import (
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// svgNode is an element of an SVG drawing as it paints, with its styles
// and references resolved: it needs neither the document nor its styles.
type svgNode struct {
	src *html.Node
	m   svgMatrix // its space to its parent's

	kids []*svgNode
	view *frect // what the kids show in, if they are clipped (a viewport)

	path  *path
	look  svgLook
	marks []*svgNode

	img    image.Image
	imgBox frect
	pixel  bool // image-rendering: pixelated

	fx *svgFX

	// in is the box its paint servers fill, if that is not its own (the
	// parts of a text); box is its object bounding box, once asked for
	in     *frect
	box    frect
	hasBox int8 // 0: not known, 1: has one, -1: has none

	// hit is where the pointer hits it, text the characters of a <text>,
	// in a scene for hit tests
	hit  uint8
	text *svgTextLayout

	foreign bool // a <foreignObject>, whose content others paint
	over    bool // one of SVG.Over

	// base is where the baseline of a line of glyphs starts: it goes on a
	// whole pixel if it is level or upright
	base *[2]float64
}

// svgLook is how a shape is painted.
type svgLook struct {
	fill, stroke svgPaint
	evenOdd      bool
	line         strokeStyle
	fixed        bool // vector-effect: non-scaling-stroke
	order        uint8
	crisp        bool
}

// the values of paint-order: which of the fill (f), stroke (s) and markers
// (m) come first
const (
	orderFSM uint8 = iota
	orderFMS
	orderSFM
	orderSMF
	orderMFS
	orderMSF
)

// svgPaint is a resolved paint: none, a color, or a paint server with its
// opacity in the color's alpha.
type svgPaint struct {
	c    color.NRGBA
	grad *svgGradient
	tile *svgPattern
}

func (p svgPaint) none() bool { return p.c.A == 0 }

// svgFX are the effects of an element on its whole drawing.
type svgFX struct {
	opacity  float64
	blend    layout.BlendMode
	isolated bool
	clip     *svgClip
	masks    []*svgMask
	filters  []svgFilterOp
}

// svgClip is a clip path: a <clipPath>'s drawing or a basic shape.
type svgClip struct {
	inBox bool // clipPathUnits: objectBoundingBox
	kids  []*svgNode
	m     svgMatrix
	clip  *svgClip // that of the <clipPath> itself
	shape *layout.ClipShape
	zoom  float64 // of the shape's lengths
	ref   string  // the shape's reference box
	view  frect   // the viewport's
}

type svgMask struct {
	inBox, contentInBox bool
	rect                [4]float64
	alpha, linear       bool
	kids                []*svgNode
}

type svgGradient struct {
	radial bool
	inBox  bool
	m      svgMatrix
	spread uint8 // spreadPad...
	stops  []layout.GradientStop
	// x1, y1, x2, y2; or cx, cy, r, fx, fy, fr
	at [6]float64
}

const (
	spreadPad uint8 = iota
	spreadReflect
	spreadRepeat
)

type svgPattern struct {
	inBox, contentInBox bool
	rect                [4]float64
	m                   svgMatrix
	view                *[4]float64 // the viewBox
	aspect              string
	kids                []*svgNode
	open                bool // overflow: visible
}

// svgInk is the value of fill or stroke.
type svgInk struct {
	kind uint8
	c    color.NRGBA
	ref  string
	by   *svgBuild // whose document ref is in
	alt  *svgInk   // the fallback of a reference
}

const (
	inkNone uint8 = iota
	inkColor
	inkCurrent
	inkRef
	inkContextFill
	inkContextStroke
)

// svgState are the inherited properties.
type svgState struct {
	color              color.NRGBA
	fill, stroke       svgInk
	fillOp, strokeOp   float64
	line               strokeStyle
	evenOdd, clipOdd   bool
	hidden, crisp      bool
	pixel              bool
	order              uint8
	pointer            string    // pointer-events
	marks              [3]string // marker-start, -mid and -end
	marksBy            *svgBuild
	linear             bool // color-interpolation: linearRGB
	filterSRGB         bool // color-interpolation-filters: sRGB
	font               svgFont
	rtl                bool
	preserve           bool // white space
	ctxFill, ctxStroke *svgPaint
	ctxBox             *frect
}

func svgInitial() svgState {
	return svgState{color: color.NRGBA{A: 255}, fill: svgInk{kind: inkColor, c: color.NRGBA{A: 255}}, fillOp: 1, strokeOp: 1,
		line: strokeStyle{width: 1, miter: 4}, font: svgFont{size: 16, weight: 400}}
}

// svgBuild makes the scene of a document.
type svgBuild struct {
	s *SVG
	// Every referenced gradient, clip and pattern inherits from its
	// own ancestors. The root's declarations are common to all of them.
	rootDecls *svgDecls
	paths     map[string]*path
	// vw and vh are the size of the nearest viewport in user units, for
	// percentages and for the default size of a used <symbol>.
	vw, vh float64
	// used counts the <use>s being drawn: their content is a copy that
	// inherits from the <use>, not from where it is in the document.
	used int
	// clipping: the content of a <clipPath>, of which only the shape counts
	clipping bool
	// measure: for boxes only, which what doesn't paint has too
	measure bool
	hits    bool                // for hit tests
	refs    map[*html.Node]bool // the referenced elements being built (cycles)
	n       *int                // how many nodes were made
}

// svgMaxNodes bounds a scene: <use>s of <use>s grow exponentially.
const svgMaxNodes = 200_000

func (b *svgBuild) child() *svgBuild {
	c := *b
	return &c
}

// svgDecls are the declared properties of an element.
type svgDecls struct {
	kv []string // names and values
}

func (d *svgDecls) set(name, v string) {
	for i := 0; i < len(d.kv); i += 2 {
		if d.kv[i] == name {
			d.kv[i+1] = v
			return
		}
	}
	d.kv = append(d.kv, name, v)
}

func (d *svgDecls) get(name string) string {
	for i := 0; i < len(d.kv); i += 2 {
		if d.kv[i] == name {
			return d.kv[i+1]
		}
	}
	return ""
}

// svgPresentation are the properties a document's attributes set, when no
// style engine says what an element's styles are.
var svgPresentation = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range strings.Fields(`alignment-baseline baseline-shift clip-path clip-rule color color-interpolation
		color-interpolation-filters direction display dominant-baseline fill fill-opacity fill-rule filter flood-color
		flood-opacity font-family font-size font-style font-weight image-rendering isolation letter-spacing lighting-color marker
		marker-end marker-mid marker-start mask mask-type mix-blend-mode opacity overflow paint-order shape-rendering stop-color
		pointer-events stop-opacity stroke stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-miterlimit
		stroke-opacity stroke-width text-anchor text-decoration vector-effect visibility white-space word-spacing`) {
		m[p] = true
	}
	return m
}()

// decls returns the declared properties of an element, as Props says or of
// its attributes, the document's style rules and its style attribute.
func (b *svgBuild) decls(n *html.Node) *svgDecls {
	d := &svgDecls{}
	if b.s.Props != nil {
		b.s.Props(n, func(name, v string) { d.kv = append(d.kv, name, v) })
		return d
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && svgPresentation[a.Key] {
			d.set(a.Key, strings.TrimSpace(a.Val))
		}
	}
	add := func(decls string) {
		for decl := range strings.SplitSeq(decls, ";") {
			if k, v, ok := strings.Cut(decl, ":"); ok {
				v, _, _ = strings.Cut(v, "!important")
				d.set(strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v))
			}
		}
	}
	for _, rl := range b.s.rules {
		if rl.matches(n) {
			add(rl.decls)
		}
	}
	if s := svgAttr(n, "style"); s != "" {
		add(s)
	}
	if v := d.get("marker"); v != "" {
		for _, k := range [3]string{"marker-start", "marker-mid", "marker-end"} {
			if d.get(k) == "" {
				d.set(k, v)
			}
		}
	}
	if v := d.get("mask"); v != "" {
		d.set("mask-image", v)
	}
	return d
}

// value returns a declared value, or that of the attribute of its name.
func (d *svgDecls) value(n *html.Node, name string) string {
	if v := d.get(name); v != "" {
		return v
	}
	return svgAttr(n, name)
}

// scene returns the drawing at a viewport of w×h CSS px, in whose units its
// root's matrix places it.
func (s *SVG) scene(w, h float64) *svgNode {
	if s.of != nil {
		n := s.of.scene(w, h)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.built == nil || s.builtW != w || s.builtH != h {
			s.of.mu.Lock()
			defer s.of.mu.Unlock()
			at := 0
			if n = n.part(&at, s.slice); n == nil {
				n = &svgNode{src: s.Root, m: svgIdentity}
			}
			s.built, s.builtW, s.builtH = n, w, h
		}
		return s.built
	}
	s.prepare()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.built != nil && s.builtW == w && s.builtH == h {
		return s.built
	}
	b := &svgBuild{s: s, vw: w, vh: h, refs: map[*html.Node]bool{}, n: new(int)}
	st := svgInitial()
	if s.Color != nil {
		st.color = s.Color(s.Root)
	}
	b.hits = s.hits
	d := b.decls(s.Root)
	b.rootDecls = d
	// The root's own paint properties (fill on the <svg>, inherited by its
	// content); its effects are the compositor's (CSS opacity of the box).
	b.style(s.Root, d, &st)
	node := &svgNode{src: s.Root, m: svgIdentity}
	if s.Props == nil {
		// (an inline <svg>'s is painted with its box)
		s.back = color.NRGBA{}
		for _, name := range [2]string{"background-color", "background"} {
			for _, v := range svgList(d.get(name)) {
				if c, ok := b.color(v, st.color); ok {
					s.back = c
				}
			}
		}
	}
	node.m = b.enter(s.Root, w, h, s.Props == nil)
	node.kids = b.children(s.Root, st, 0)
	s.built, s.builtW, s.builtH = node, w, h
	return node
}

// enter makes the viewport of n, w×h user units, the nearest one, and
// returns its viewBox's matrix. image: n is the root of an image, which
// scales with it when it has no viewBox.
func (b *svgBuild) enter(n *html.Node, w, h float64, image bool) svgMatrix {
	b.vw, b.vh = w, h
	vb, ok := b.s.viewBox(n)
	aspect := svgAttr(n, "preserveAspectRatio")
	if b.s.view != nil && n == b.s.Root {
		if a := svgAttr(b.s.view, "preserveAspectRatio"); a != "" {
			aspect = a
		}
	}
	if !ok {
		if !image {
			return svgIdentity
		}
		iw, wok := svgLen(svgAttr(n, "width"))
		ih, hok := svgLen(svgAttr(n, "height"))
		if !wok || !hok || iw <= 0 || ih <= 0 {
			return svgIdentity
		}
		vb, aspect = [4]float64{0, 0, iw, ih}, "none"
	}
	b.vw, b.vh = vb[2], vb[3]
	return aspectMatrix(aspect, vb, w, h)
}

// aspectMatrix maps a viewBox onto w×h.
func aspectMatrix(aspect string, vb [4]float64, w, h float64) svgMatrix {
	sx, sy := w/vb[2], h/vb[3]
	par := strings.Fields(aspect)
	if len(par) > 0 && par[0] == "defer" {
		par = par[1:]
	}
	align := "xMidYMid"
	if len(par) > 0 && (par[0] == "none" || len(par[0]) == 8) {
		align = par[0]
	}
	if align != "none" {
		f := math.Min(sx, sy)
		if len(par) > 1 && par[1] == "slice" {
			f = math.Max(sx, sy)
		}
		sx, sy = f, f
	}
	tx, ty := -vb[0]*sx, -vb[1]*sy
	if strings.Contains(align, "xMid") {
		tx += (w - vb[2]*sx) / 2
	} else if strings.Contains(align, "xMax") {
		tx += w - vb[2]*sx
	}
	if strings.Contains(align, "YMid") {
		ty += (h - vb[3]*sy) / 2
	} else if strings.Contains(align, "YMax") {
		ty += h - vb[3]*sy
	}
	return svgMatrix{sx, 0, 0, sy, tx, ty}
}

func (b *svgBuild) children(n *html.Node, st svgState, depth int) []*svgNode {
	var out []*svgNode
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			if k := b.element(c, st, depth); k != nil {
				out = append(out, k)
			}
		}
	}
	return out
}

func (b *svgBuild) node(n *html.Node) *svgNode {
	*b.n++
	return &svgNode{src: n, m: svgIdentity}
}

// element makes the node of an element, nil if it draws nothing.
func (b *svgBuild) element(n *html.Node, st svgState, depth int) *svgNode {
	if depth > 64 || *b.n > svgMaxNodes {
		return nil
	}
	switch n.Data {
	case "g", "a", "switch", "svg", "use", "path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "image", "text":
	case "foreignObject":
		if !b.measure && !b.s.Foreign || b.used > 0 || b.clipping {
			return nil
		}
	default:
		return nil // (unknown elements and their content don't render)
	}
	if !svgPasses(n) {
		return nil
	}
	d := b.decls(n)
	if d.value(n, "display") == "none" {
		return nil
	}
	b.style(n, d, &st)
	out := b.node(n)
	if b.clipping && (n.Data == "g" || n.Data == "a" || n.Data == "svg" || n.Data == "switch" || n.Data == "image") {
		return nil
	}
	switch n.Data {
	case "g", "a":
		out.kids = b.children(n, st, depth+1)
	case "switch":
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && svgPasses(c) && (c.Data != "foreignObject" || b.s.Foreign) {
				if k := b.element(c, st, depth+1); k != nil {
					out.kids = []*svgNode{k}
				}
				break
			}
		}
	case "svg":
		x, y, w, h := b.place(n, d, &st)
		if !b.viewport(out, n, d, x, y, w, h, st, depth) {
			return nil
		}
	case "use":
		if !b.use(out, n, d, st, depth) {
			if !b.measure {
				return nil
			}
			out.hasBox = -1
		}
	case "image":
		if b.measure || b.hits {
			b.rect(out, n, d, &st)
			out.hit = st.hit(false)
		} else if !b.image(out, n, d, st) {
			return nil
		}
	case "foreignObject":
		b.rect(out, n, d, &st)
		out.foreign, out.over = true, slices.Contains(b.s.Over, n)
	case "text":
		if !b.text(out, n, st) {
			return nil
		}
	default:
		pa := b.shape(n, d, &st)
		if b.measure {
			if out.path = pa; pa == nil {
				b.empty(out, n, d, &st)
			}
			break
		}
		if pa == nil {
			return nil
		}
		out.path = pa
		b.look(out, n, d, &st)
	}
	if !b.measure {
		b.effects(out, n, d, &st)
	}
	if b.hits && !b.clipping && st.pointer == "bounding-box" {
		out.hit = hitBox
	}
	out.m = b.transform(out, n, d)
	return out
}

// svgPasses tells whether the conditions of an element hold (systemLanguage
// and requiredExtensions).
func svgPasses(n *html.Node) bool {
	for _, a := range n.Attr {
		switch a.Key {
		case "systemLanguage":
			ok := false
			for l := range strings.SplitSeq(a.Val, ",") {
				l = strings.ToLower(strings.TrimSpace(l))
				ok = ok || l == "en" || l == "en-us" // (en-US or a prefix of it)
			}
			if !ok {
				return false
			}
		case "requiredExtensions":
			for e := range strings.FieldsSeq(a.Val) {
				if e != "http://www.w3.org/1999/xhtml" && e != "http://www.w3.org/1998/Math/MathML" {
					return false
				}
			}
		}
	}
	return true
}

// place returns where an <svg> in another puts its viewport.
func (b *svgBuild) place(n *html.Node, d *svgDecls, st *svgState) (x, y, w, h float64) {
	x, _ = b.length(n, st, d.value(n, "x"), b.vw)
	y, _ = b.length(n, st, d.value(n, "y"), b.vh)
	w, wok := b.length(n, st, d.value(n, "width"), b.vw)
	h, hok := b.length(n, st, d.value(n, "height"), b.vh)
	if !wok {
		w = b.vw // auto: 100%
	}
	if !hok {
		h = b.vh
	}
	return x, y, w, h
}

// rect gives out the box its x, y, width and height give an element, for
// measures.
func (b *svgBuild) rect(out *svgNode, n *html.Node, d *svgDecls, st *svgState) {
	x, _ := b.length(n, st, d.value(n, "x"), b.vw)
	y, _ := b.length(n, st, d.value(n, "y"), b.vh)
	w, _ := b.length(n, st, d.value(n, "width"), b.vw)
	h, _ := b.length(n, st, d.value(n, "height"), b.vh)
	w, h = max(w, 0), max(h, 0)
	out.box, out.hasBox = frect{x, y, x + w, y + h}, 1
	if w == 0 || h == 0 {
		out.hasBox = -1
	}
}

// empty gives out the box of a shape without a path: it has a place, but
// doesn't count for what it is in.
func (b *svgBuild) empty(out *svgNode, n *html.Node, d *svgDecls, st *svgState) {
	switch n.Data {
	case "rect":
		b.rect(out, n, d, st)
		if r := out.box; r.w() > 0 || r.h() > 0 { // (one it has a length by)
			var p pen
			p.svgRect(r.x0, r.y0, r.w(), r.h(), 0, 0)
			out.path = &p.path
		}
	case "circle", "ellipse":
		x, _ := b.length(n, st, d.value(n, "cx"), b.vw)
		y, _ := b.length(n, st, d.value(n, "cy"), b.vh)
		var rx, ry float64
		if n.Data == "ellipse" {
			rx, _ = b.length(n, st, d.value(n, "rx"), b.vw)
			ry, _ = b.length(n, st, d.value(n, "ry"), b.vh)
			rx, ry = max(rx, 0), max(ry, 0)
		}
		out.box, out.hasBox = frect{x - rx, y - ry, x + rx, y + ry}, -1
	}
}

// viewport gives out the content of an <svg> or <symbol> as a viewport of
// w×h user units at (x, y).
func (b *svgBuild) viewport(out *svgNode, n *html.Node, d *svgDecls, x, y, w, h float64, st svgState, depth int) bool {
	if (!(w > 0) || !(h > 0)) && !b.measure {
		return false
	}
	in := b.child()
	vb := in.enter(n, w, h, false)
	k := b.node(n)
	k.m = svgMatrix{1, 0, 0, 1, x, y}.mul(vb)
	k.kids = in.children(n, st, depth+1)
	out.kids = []*svgNode{k}
	if o := d.value(n, "overflow"); o != "visible" && o != "auto" {
		out.view = &frect{x, y, x + w, y + h}
	}
	return true
}

// use gives out the content of the element a <use> references.
func (b *svgBuild) use(out *svgNode, n *html.Node, d *svgDecls, st svgState, depth int) bool {
	ref, rb := b.lookup(svgHref(n))
	x, _ := b.length(n, &st, d.value(n, "x"), b.vw)
	y, _ := b.length(n, &st, d.value(n, "y"), b.vh)
	if b.measure { // (an empty one is where it puts its content)
		out.box = frect{x, y, x, y}
	}
	if ref == nil || b.refs[ref] || containsElement(ref, n) {
		return false
	}
	b.refs[ref] = true
	defer delete(b.refs, ref)
	in := rb.child()
	in.used++
	in.hits = b.hits
	in.vw, in.vh, in.clipping, in.measure, in.refs, in.n = b.vw, b.vh, b.clipping, b.measure, b.refs, b.n
	k := b.node(n)
	k.m = svgMatrix{1, 0, 0, 1, x, y}
	if ref.Data != "symbol" && ref.Data != "svg" {
		if b.clipping && ref.Data == "use" {
			return false
		}
		e := in.element(ref, st, depth+1)
		if e == nil {
			return false
		}
		k.kids = []*svgNode{e}
		out.kids = []*svgNode{k}
		return true
	}
	if b.clipping || !svgPasses(ref) {
		return false
	}
	rd := in.decls(ref)
	if ref.Data == "svg" && rd.value(ref, "display") == "none" {
		return false
	}
	in.style(ref, rd, &st)
	// The <use>'s width and height size the referenced viewport; auto is
	// the symbol's or svg's own, which is 100% unless an <svg> sets its
	// size.
	size := func(name string, full float64) float64 {
		if v, ok := b.length(n, &st, d.value(n, name), full); ok {
			return v
		}
		if v, ok := in.length(ref, &st, rd.value(ref, name), full); ok {
			return v
		}
		return full
	}
	w, h := size("width", b.vw), size("height", b.vh)
	rx, _ := in.length(ref, &st, rd.value(ref, "x"), b.vw)
	ry, _ := in.length(ref, &st, rd.value(ref, "y"), b.vh)
	e := b.node(ref)
	if !in.viewport(e, ref, rd, rx, ry, w, h, st, depth+1) {
		return false
	}
	in.effects(e, ref, rd, &st)
	e.m = in.transform(e, ref, rd)
	k.kids = []*svgNode{e}
	out.kids = []*svgNode{k}
	return true
}

func containsElement(p, n *html.Node) bool {
	for ; n != nil; n = n.Parent {
		if n == p {
			return true
		}
	}
	return false
}

func svgHref(n *html.Node) string {
	if h := svgAttr(n, "href"); h != "" {
		return strings.TrimSpace(h)
	}
	return strings.TrimSpace(attrNS(n, "xlink", "href"))
}

// lookup resolves the href of a <use>: an element of this document, or
// through External one of another, with the builder that reads that
// document's style rules.
func (b *svgBuild) lookup(href string) (*html.Node, *svgBuild) {
	if id, ok := strings.CutPrefix(href, "#"); ok {
		return b.byID(id), b
	}
	if href == "" || b.s.External == nil {
		return nil, nil
	}
	n, doc := b.s.External(href)
	if n == nil || doc == nil {
		return nil, nil
	}
	doc.prepare()
	o := b.child()
	o.s, o.rootDecls = doc, nil
	return n, o
}

func (b *svgBuild) byID(id string) *html.Node {
	if n := b.s.ids[id]; n != nil {
		return n
	}
	if b.s.ByID != nil {
		return b.s.ByID(id)
	}
	return nil
}

// laid tells whether the resource n is laid out: it works then only.
func (b *svgBuild) laid(n *html.Node) bool { return b.s.Laid == nil || b.s.Laid(n) }

// url returns the element a url(#id) value references, of one of the tags,
// and what follows it.
func (b *svgBuild) url(v string) (id, rest string, ok bool) {
	if len(v) < 5 || !strings.EqualFold(v[:4], "url(") {
		return "", "", false
	}
	v = strings.TrimSpace(v[4:])
	end := -1
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		q := strings.IndexByte(v[1:], v[0])
		if q < 0 {
			return "", "", false
		}
		id = v[1 : q+1]
		end = strings.IndexByte(v[q+2:], ')')
		if end >= 0 {
			end += q + 2
		}
	} else if end = strings.IndexByte(v, ')'); end >= 0 {
		id = v[:end]
	}
	if end < 0 {
		return "", "", false
	}
	rest = strings.TrimSpace(v[end+1:])
	i := strings.IndexByte(id, '#')
	if i < 0 {
		return "", rest, true
	}
	return strings.TrimSpace(id[i+1:]), rest, true
}

// resource resolves a url(#id) value to an element of a tag.
func (b *svgBuild) resource(v string, tags ...string) *html.Node {
	id, _, ok := b.url(v)
	if !ok || id == "" {
		return nil
	}
	n := b.byID(id)
	if n == nil || tags[0] != "filter" && !b.laid(n) {
		return nil
	}
	for _, t := range tags {
		if n.Data == t {
			return n
		}
	}
	return nil
}

// at returns a builder and the state for the content of a resource n: it
// inherits from where it is in the document. done ends its use, ok is false
// within itself.
func (b *svgBuild) at(n *html.Node) (in *svgBuild, st svgState, done func(), ok bool) {
	if b.refs[n] || *b.n > svgMaxNodes {
		return nil, st, nil, false
	}
	b.refs[n] = true
	in = b.child()
	in.used, in.clipping = 0, false
	var few [8]*html.Node
	chain := few[:0]
	for p := n; p != nil && p.Type == html.ElementNode && p.Namespace == n.Namespace; p = p.Parent {
		chain = append(chain, p)
		if p == b.s.Root {
			break
		}
	}
	st = svgInitial()
	if b.s.Color != nil {
		st.color = b.s.Color(chain[len(chain)-1])
	}
	for i := len(chain) - 1; i >= 0; i-- {
		e := chain[i]
		d := b.rootDecls
		if e != b.s.Root || d == nil {
			d = in.decls(e)
		}
		in.style(e, d, &st)
	}
	return in, st, func() { delete(b.refs, n) }, true
}

// shape returns the path of a basic shape, nil if it has none.
func (b *svgBuild) shape(n *html.Node, d *svgDecls, st *svgState) *path {
	x := func(name string) float64 { v, _ := b.length(n, st, d.value(n, name), b.vw); return v }
	y := func(name string) float64 { v, _ := b.length(n, st, d.value(n, name), b.vh); return v }
	var p pen
	switch n.Data {
	case "path":
		v := d.get("d")
		if s, ok := strings.CutPrefix(v, "path("); ok {
			v = strings.Trim(strings.TrimSuffix(strings.TrimSpace(s), ")"), `"' `)
		} else if v != "none" {
			v = svgAttr(n, "d")
		}
		// Identical path data can share geometry within a scene. Paint,
		// clipping and transforms belong to each individual node.
		if pa := b.paths[v]; pa != nil {
			return pa
		}
		pa := parsePathData(v)
		if len(pa.ops) == 0 {
			return nil
		}
		// Single-path icons don't need a table.
		if *b.n > 1 && len(b.paths) < 128 {
			if b.paths == nil {
				b.paths = make(map[string]*path)
			}
			b.paths[v] = &pa
		}
		return &pa
	case "rect":
		w, h := x("width"), y("height")
		if !(w > 0) || !(h > 0) {
			return nil
		}
		rx, rxok := b.length(n, st, d.value(n, "rx"), b.vw)
		ry, ryok := b.length(n, st, d.value(n, "ry"), b.vh)
		rxok, ryok = rxok && rx >= 0, ryok && ry >= 0
		if !rxok {
			rx = 0
			if ryok {
				rx = ry
			}
		}
		if !ryok {
			ry = 0
			if rxok {
				ry = rx
			}
		}
		p.svgRect(x("x"), y("y"), w, h, math.Min(rx, w/2), math.Min(ry, h/2))
	case "circle":
		r, _ := b.length(n, st, d.value(n, "r"), b.diagonal())
		if !(r > 0) {
			return nil
		}
		p.svgEllipse(x("cx"), y("cy"), r, r)
	case "ellipse":
		rx, rxok := b.length(n, st, d.value(n, "rx"), b.vw)
		ry, ryok := b.length(n, st, d.value(n, "ry"), b.vh)
		if !rxok {
			rx = ry
		}
		if !ryok {
			ry = rx
		}
		if !(rx > 0) || !(ry > 0) {
			return nil
		}
		p.svgEllipse(x("cx"), y("cy"), rx, ry)
	case "line":
		p.move(x("x1"), y("y1"))
		p.line(x("x2"), y("y2"))
	case "polyline", "polygon":
		nums := svgNumbers(svgAttr(n, "points"))
		for i := 0; i+1 < len(nums); i += 2 {
			if i == 0 {
				p.move(nums[i], nums[i+1])
			} else {
				p.line(nums[i], nums[i+1])
			}
		}
		if n.Data == "polygon" {
			p.end()
		}
		if len(p.ops) == 0 {
			return nil
		}
	}
	return &p.path
}

func (b *svgBuild) diagonal() float64 { return math.Hypot(b.vw, b.vh) / math.Sqrt2 }

// look resolves how the shape of out is painted.
func (b *svgBuild) look(out *svgNode, n *html.Node, d *svgDecls, st *svgState) {
	l := &out.look
	if b.hits && !b.clipping {
		out.hit = st.hit(n.Data != "line")
		l.evenOdd, l.line, l.fixed = st.evenOdd, st.line, d.get("vector-effect") == "non-scaling-stroke"
		return
	}
	if b.clipping {
		if !st.hidden {
			l.fill.c = color.NRGBA{A: 255}
		}
		l.evenOdd, l.crisp = st.clipOdd, st.crisp
		return
	}
	l.evenOdd, l.order, l.crisp = st.evenOdd, st.order, st.crisp
	l.fixed = d.get("vector-effect") == "non-scaling-stroke"
	l.line = st.line
	if !st.hidden {
		if n.Data != "line" {
			l.fill = b.ink(st.fill, st, st.fillOp)
		}
		if st.line.width > 0 {
			l.stroke = b.ink(st.stroke, st, st.strokeOp)
		}
	}
	if len(l.line.dash) > 0 && out.path != nil {
		if v, ok := svgNumber(svgAttr(n, "pathLength")); ok && v >= 0 {
			k := 0.0
			if v > 0 {
				k = out.path.lines(svgIdentity, b.diagonal()/1e4, 0).length() / v
			}
			dash := make([]float64, len(l.line.dash))
			for i, v := range l.line.dash {
				dash[i] = v * k
			}
			l.line.dash = dash
			l.line.offset *= k
		}
	}
	if st.marks != [3]string{} && !st.hidden {
		switch n.Data {
		case "path", "line", "polyline", "polygon":
			b.markers(out, st)
		}
	}
}

// ink resolves a fill or stroke at an opacity.
func (b *svgBuild) ink(k svgInk, st *svgState, opacity float64) svgPaint {
	fade := func(c color.NRGBA) color.NRGBA {
		c.A = uint8(math.Round(float64(c.A) * opacity))
		return c
	}
	switch k.kind {
	case inkColor:
		return svgPaint{c: fade(k.c)}
	case inkCurrent:
		return svgPaint{c: fade(st.color)}
	case inkContextFill, inkContextStroke:
		p := st.ctxFill
		if k.kind == inkContextStroke {
			p = st.ctxStroke
		}
		if p != nil {
			q := *p
			q.c = fade(q.c)
			return q
		}
	case inkRef:
		if n := k.by.byID(k.ref); n != nil && k.by.laid(n) {
			switch n.Data {
			case "linearGradient", "radialGradient":
				g, solid, ok := k.by.gradient(n)
				switch {
				case !ok:
					return svgPaint{}
				case g == nil:
					return svgPaint{c: fade(solid)}
				}
				return svgPaint{c: fade(color.NRGBA{A: 255}), grad: g}
			case "pattern":
				if t := k.by.pattern(n); t != nil {
					return svgPaint{c: fade(color.NRGBA{A: 255}), tile: t}
				}
				return svgPaint{}
			}
		}
		if k.alt != nil {
			return b.ink(*k.alt, st, opacity)
		}
	}
	return svgPaint{}
}

// hrefs calls f with n and the elements of a tag its href chain names.
func (b *svgBuild) hrefs(n *html.Node, tags string, f func(n *html.Node)) {
	for i := 0; n != nil && i < 16; i++ {
		f(n)
		id, ok := strings.CutPrefix(svgHref(n), "#")
		if !ok {
			return
		}
		if n = b.byID(id); n != nil && !strings.Contains(tags, n.Data) {
			return
		}
	}
}

// gradient resolves a gradient, or the color it fills with; ok is false
// for one without stops.
func (b *svgBuild) gradient(n *html.Node) (g *svgGradient, solid color.NRGBA, ok bool) {
	g = &svgGradient{radial: n.Data == "radialGradient", inBox: true, m: svgIdentity}
	attrs := map[string]string{}
	var stops *html.Node
	b.hrefs(n, "linearGradient radialGradient", func(e *html.Node) {
		for _, k := range [...]string{"gradientUnits", "gradientTransform", "spreadMethod", "x1", "y1", "x2", "y2", "cx", "cy", "r", "fx", "fy", "fr"} {
			if len(k) <= 2 && (k[0] == 'x' || k[0] == 'y') != (e.Data == "linearGradient") {
				continue
			}
			if _, has := attrs[k]; !has {
				if v, is := attr(e, k); is {
					attrs[k] = strings.TrimSpace(v)
				}
			}
		}
		if stops == nil {
			for c := e.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data == "stop" {
					stops = e
					break
				}
			}
		}
	})
	if stops == nil {
		return nil, solid, false
	}
	in, st, done, ok := b.at(stops)
	if !ok {
		return nil, solid, false
	}
	defer done()
	last := 0.0
	for c := stops.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "stop" {
			continue
		}
		cst := st
		d := in.decls(c)
		in.style(c, d, &cst)
		col := color.NRGBA{A: 255}
		if v := d.get("stop-color"); v != "" {
			if p, ok := in.color(v, cst.color); ok {
				col = p
			}
		}
		if v := d.get("stop-opacity"); v != "" {
			if o, ok := svgNumber(v); ok {
				col.A = uint8(math.Round(float64(col.A) * min(max(o, 0), 1)))
			}
		}
		at, _ := svgNumber(svgAttr(c, "offset"))
		last = max(last, min(max(at, 0), 1))
		g.stops = append(g.stops, layout.GradientStop{Color: col, Pos: last})
	}
	if len(g.stops) == 1 {
		return nil, g.stops[0].Color, true
	}
	g.inBox = attrs["gradientUnits"] != "userSpaceOnUse"
	g.m = parseTransform(attrs["gradientTransform"])
	switch attrs["spreadMethod"] {
	case "reflect":
		g.spread = spreadReflect
	case "repeat":
		g.spread = spreadRepeat
	}
	coord := func(name, def string, full float64) float64 {
		v, has := attrs[name]
		if !has || v == "" {
			v = def
		}
		return in.unit(stops, &st, v, full, g.inBox)
	}
	end := g.stops[len(g.stops)-1].Color
	if !g.radial {
		g.at = [6]float64{coord("x1", "0%", b.vw), coord("y1", "0%", b.vh), coord("x2", "100%", b.vw), coord("y2", "0%", b.vh)}
		if g.at[0] == g.at[2] && g.at[1] == g.at[3] {
			return nil, end, true
		}
		return g, solid, true
	}
	cx, cy, r := coord("cx", "50%", b.vw), coord("cy", "50%", b.vh), coord("r", "50%", b.diagonal())
	fx, fy := cx, cy
	if v := attrs["fx"]; v != "" {
		fx = coord("fx", "", b.vw)
	}
	if v := attrs["fy"]; v != "" {
		fy = coord("fy", "", b.vh)
	}
	g.at = [6]float64{cx, cy, r, fx, fy, coord("fr", "0%", b.diagonal())}
	if r == 0 {
		return nil, end, true
	}
	return g, solid, true
}

// unit resolves a coordinate of a resource: in user space, or (inBox) as a
// fraction of the bounding box.
func (b *svgBuild) unit(n *html.Node, st *svgState, v string, full float64, inBox bool) float64 {
	if inBox {
		full = 1
	}
	f, _ := b.length(n, st, v, full)
	return f
}

// pattern resolves a pattern, nil if it draws nothing.
func (b *svgBuild) pattern(n *html.Node) *svgPattern {
	attrs := map[string]string{}
	var content *html.Node
	b.hrefs(n, "pattern", func(e *html.Node) {
		for _, k := range [...]string{"patternUnits", "patternContentUnits", "patternTransform", "x", "y", "width", "height", "viewBox", "preserveAspectRatio"} {
			if _, has := attrs[k]; !has {
				if v, is := attr(e, k); is {
					attrs[k] = strings.TrimSpace(v)
				}
			}
		}
		if content == nil {
			for c := e.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode {
					content = e
					break
				}
			}
		}
	})
	if content == nil {
		return nil
	}
	in, st, done, ok := b.at(content)
	if !ok {
		return nil
	}
	defer done()
	t := &svgPattern{inBox: attrs["patternUnits"] != "userSpaceOnUse", contentInBox: attrs["patternContentUnits"] == "objectBoundingBox",
		m: parseTransform(attrs["patternTransform"]), aspect: attrs["preserveAspectRatio"]}
	for i, k := range [4]string{"x", "y", "width", "height"} {
		full := b.vw
		if i%2 == 1 {
			full = b.vh
		}
		t.rect[i] = in.unit(content, &st, attrs[k], full, t.inBox)
	}
	if !(t.rect[2] > 0) || !(t.rect[3] > 0) {
		return nil
	}
	if vb, ok := svgViewBox(attrs["viewBox"]); ok {
		t.view = &vb
		in.vw, in.vh = vb[2], vb[3]
	}
	t.open = in.decls(n).value(n, "overflow") == "visible"
	t.kids = in.children(content, st, 1)
	return t
}

// effects resolves the effects on the drawing of out.
func (b *svgBuild) effects(out *svgNode, n *html.Node, d *svgDecls, st *svgState) {
	fx := svgFX{opacity: 1}
	some := false
	if b.clipping {
		if v := d.get("clip-path"); v != "" && v != "none" {
			if fx.clip = b.clipPath(n, v); fx.clip != nil {
				out.fx = &fx
			}
		}
		return
	}
	if v := d.get("opacity"); v != "" {
		if o, ok := svgNumber(v); ok && o < 1 {
			fx.opacity, some = max(0, o), true
		}
	}
	if b.hits { // (the opacity is for Foreigns)
		if v := d.get("clip-path"); v != "" && v != "none" {
			fx.clip = b.clipPath(n, v)
		}
		if some || fx.clip != nil {
			out.fx = &fx
		}
		return
	}
	if v := d.get("mix-blend-mode"); v != "" && v != "normal" {
		fx.blend, some = layout.ParseBlendMode(strings.ToLower(v)), true
	}
	if d.get("isolation") == "isolate" {
		fx.isolated, some = true, true
	}
	if v := d.get("clip-path"); v != "" && v != "none" {
		if fx.clip = b.clipPath(n, v); fx.clip != nil {
			some = true
		}
	}
	if v := d.get("mask-image"); v != "" && v != "none" {
		if k := b.mask(v); k != nil {
			fx.masks, some = append(fx.masks, k), true
		}
	}
	if v := d.get("filter"); v != "" && v != "none" {
		if fx.filters = b.filter(n, v, st); len(fx.filters) > 0 {
			some = true
		}
	}
	if some {
		out.fx = &fx
	}
}

// clipPath resolves a clip-path; nil for none.
func (b *svgBuild) clipPath(n *html.Node, v string) *svgClip {
	view := frect{0, 0, b.vw, b.vh}
	if _, _, ok := b.url(v); !ok {
		if b.s.Look == nil {
			return nil
		}
		l := b.s.Look(n)
		if l == nil || l.ClipShape == nil {
			return nil
		}
		ref := "border-box"
		for _, w := range strings.Fields(v) {
			if strings.HasSuffix(w, "-box") {
				ref = w
			}
		}
		return &svgClip{shape: l.ClipShape, zoom: styleZoom(l), ref: ref, view: view}
	}
	e := b.resource(v, "clipPath")
	if e == nil {
		return nil
	}
	in, st, done, ok := b.at(e)
	if !ok {
		return nil
	}
	defer done()
	in.clipping = true
	d := in.decls(e)
	c := &svgClip{inBox: svgAttr(e, "clipPathUnits") == "objectBoundingBox", m: in.transform(nil, e, d), kids: in.children(e, st, 1)}
	if v := d.get("clip-path"); v != "" && v != "none" {
		c.clip = in.clipPath(e, v)
	}
	return c
}

// mask resolves a mask-image that references a <mask>; nil for none.
func (b *svgBuild) mask(v string) *svgMask {
	e := b.resource(v, "mask")
	if e == nil {
		return nil
	}
	in, st, done, ok := b.at(e)
	if !ok {
		return nil
	}
	defer done()
	d := in.decls(e)
	k := &svgMask{inBox: svgAttr(e, "maskUnits") != "userSpaceOnUse", contentInBox: svgAttr(e, "maskContentUnits") == "objectBoundingBox",
		alpha: d.value(e, "mask-type") == "alpha", linear: st.linear}
	def := [4]string{"-10%", "-10%", "120%", "120%"}
	for i, name := range [4]string{"x", "y", "width", "height"} {
		full := b.vw
		if i%2 == 1 {
			full = b.vh
		}
		v := svgAttr(e, name)
		if v == "" {
			v = def[i]
		}
		k.rect[i] = in.unit(e, &st, v, full, k.inBox)
	}
	k.kids = in.children(e, st, 1)
	return k // (a mask of its own doesn't count, as in Blink)
}

// transform returns the matrix of an element: of its transform property,
// about its origin, or its attribute.
func (b *svgBuild) transform(out *svgNode, n *html.Node, d *svgDecls) svgMatrix {
	css := false
	for _, p := range [...]string{"transform", "translate", "rotate", "scale", "offset-path"} {
		if v := d.get(p); v != "" && (v != "none" || p == "transform") {
			css = true // (transform: none too: the attribute doesn't count)
		}
	}
	origin := d.get("transform-origin")
	if css && b.s.Look != nil {
		l := b.s.Look(n)
		if l == nil || l.Transform == nil {
			return svgIdentity
		}
		t, z := l.Transform, styleZoom(l)
		box := frect{0, 0, b.vw, b.vh}
		if v := d.get("transform-box"); v == "fill-box" || v == "content-box" {
			box = frect{}
			if out != nil {
				box, _ = out.bounds()
			}
		} else if v == "stroke-box" || v == "border-box" {
			box = frect{}
			if out != nil {
				box, _ = out.strokeBounds()
			}
		}
		m := svgMatrix{t.A, t.B, t.C, t.D, t.E/z + t.PctX*box.w() + t.PctYX*box.h(), t.F/z + t.PctXY*box.w() + t.PctY*box.h()}
		var ox, oy float64
		if origin != "" && t.Origin == ([2]layout.Length{}) {
			ox, oy = box.x0+box.w()/2, box.y0+box.h()/2
		} else if origin != "" {
			ox = t.Origin[0].Or(box.w()*z, box.w()*z/2)/z + box.x0
			oy = t.Origin[1].Or(box.h()*z, box.h()*z/2)/z + box.y0
		} else {
			ox, oy = box.x0, box.y0
		}
		return svgMatrix{1, 0, 0, 1, ox, oy}.mul(m).mul(svgMatrix{1, 0, 0, 1, -ox, -oy})
	}
	name := "transform"
	if n.Data == "linearGradient" || n.Data == "radialGradient" {
		name = "gradientTransform"
	}
	m := svgIdentity
	if s := d.get("transform"); b.s.Look == nil && s != "" {
		m = cssTransform(s)
	} else {
		m = parseTransform(svgAttr(n, name))
	}
	if m == svgIdentity {
		return m
	}
	if origin == "" {
		origin = svgAttr(n, "transform-origin")
	}
	if f := strings.Fields(origin); len(f) > 0 {
		part := func(i int, full float64) float64 {
			if i >= len(f) {
				return full / 2
			}
			switch f[i] {
			case "left", "top":
				return 0
			case "center":
				return full / 2
			case "right", "bottom":
				return full
			}
			v, _ := b.length(n, nil, f[i], full)
			return v
		}
		box := frect{0, 0, b.vw, b.vh}
		if t := d.get("transform-box"); out != nil && (t == "fill-box" || t == "content-box") {
			box, _ = out.bounds()
		}
		ox, oy := box.x0+part(0, box.w()), box.y0+part(1, box.h())
		m = svgMatrix{1, 0, 0, 1, ox, oy}.mul(m).mul(svgMatrix{1, 0, 0, 1, -ox, -oy})
	}
	return m
}

func styleZoom(st *layout.Style) float64 {
	if st == nil || st.Zoom == 0 {
		return 1
	}
	return st.Zoom
}

// image gives out the image of an <image>.
func (b *svgBuild) image(out *svgNode, n *html.Node, d *svgDecls, st svgState) bool {
	if st.hidden {
		return false
	}
	href := svgHref(n)
	var im image.Image
	if b.s.Image != nil {
		im = b.s.Image(n, href)
	} else {
		im = dataImage(href)
	}
	if im == nil {
		return false
	}
	iw, ih := float64(im.Bounds().Dx()), float64(im.Bounds().Dy())
	ratio := iw / ih
	sv, _ := im.(*SVG)
	if sv != nil {
		if iw, ih, ratio = sv.NaturalSize(); ratio == 0 {
			iw, ih = 0, 0
		} else if iw == 0 && ih == 0 {
			iw, ih = sv.IntrinsicSize()
		} else if iw == 0 {
			iw = ih * ratio
		} else if ih == 0 {
			ih = iw / ratio
		}
	}
	x, _ := b.length(n, &st, d.value(n, "x"), b.vw)
	y, _ := b.length(n, &st, d.value(n, "y"), b.vh)
	w, wok := b.length(n, &st, d.value(n, "width"), b.vw)
	h, hok := b.length(n, &st, d.value(n, "height"), b.vh)
	switch {
	case !wok && !hok:
		w, h = iw, ih
	case !wok:
		w = h * ratio
	case !hok && ratio > 0:
		h = w / ratio
	}
	if !(w > 0) || !(h > 0) {
		return false
	}
	if iw <= 0 || ih <= 0 {
		iw, ih = w, h // (an SVG of any size)
	}
	m := aspectMatrix(svgAttr(n, "preserveAspectRatio"), [4]float64{0, 0, iw, ih}, w, h)
	r := frect{x + m[4], y + m[5], x + m[4] + iw*m[0], y + m[5] + ih*m[3]}
	k := b.node(n)
	k.img, k.imgBox, k.pixel = im, r, st.pixel
	out.kids = []*svgNode{k}
	out.box, out.hasBox = frect{x, y, x + w, y + h}, 1
	if o := d.value(n, "overflow"); o != "visible" {
		out.view = &out.box
	}
	return true
}

// markers gives a shape its markers, at the vertices of its path.
func (b *svgBuild) markers(out *svgNode, st *svgState) {
	var defs [3]*html.Node
	some := false
	for i, v := range st.marks {
		if v != "" && v != "none" {
			defs[i] = st.marksBy.resource(v, "marker")
			some = some || defs[i] != nil
		}
	}
	if !some {
		return
	}
	at := vertices(out.path)
	for i, v := range at {
		var e *html.Node
		angle, start := v.angle(), false
		switch i {
		case 0:
			e, start = defs[0], true
			if m := st.marksBy.marker(e, v, angle, start, out, st); m != nil {
				out.marks = append(out.marks, m)
			}
			if len(at) > 1 {
				continue
			}
			e = defs[2]
		case len(at) - 1:
			e = defs[2]
		default:
			e = defs[1]
		}
		if m := st.marksBy.marker(e, v, angle, false, out, st); m != nil {
			out.marks = append(out.marks, m)
		}
	}
}

// marker makes the node of a marker at a vertex.
func (b *svgBuild) marker(e *html.Node, v vertex, angle float64, start bool, shape *svgNode, by *svgState) *svgNode {
	if e == nil {
		return nil
	}
	in, st, done, ok := b.at(e)
	if !ok {
		return nil
	}
	defer done()
	d := in.decls(e)
	size := func(name string, full float64) float64 {
		s := svgAttr(e, name)
		if s == "" {
			return 3
		}
		f, _ := in.length(e, &st, s, full)
		return f
	}
	w, h := size("markerWidth", b.vw), size("markerHeight", b.vh)
	if !(w > 0) || !(h > 0) {
		return nil
	}
	st.ctxFill, st.ctxStroke = &shape.look.fill, &shape.look.stroke
	if r, ok := shape.bounds(); ok {
		st.ctxBox = &r
	}
	vb := in.enter(e, w, h, false)
	ref := func(name string, full float64, words [2]string) float64 {
		s := strings.TrimSpace(svgAttr(e, name))
		switch s {
		case words[0]:
			return 0
		case "center":
			return full / 2
		case words[1]:
			return full
		}
		f, _ := in.length(e, &st, s, full)
		return f
	}
	rx, ry := vb.apply(ref("refX", in.vw, [2]string{"left", "right"}), ref("refY", in.vh, [2]string{"top", "bottom"}))
	switch o := strings.TrimSpace(svgAttr(e, "orient")); o {
	case "auto":
	case "auto-start-reverse":
		if start {
			angle += math.Pi
		}
	default:
		f, _ := svgAngle(o)
		angle = f * math.Pi / 180
	}
	k := 1.0
	if svgAttr(e, "markerUnits") != "userSpaceOnUse" {
		k = by.line.width
	}
	sin, cos := math.Sincos(angle)
	out := b.node(e)
	out.m = svgMatrix{1, 0, 0, 1, v.x, v.y}.mul(svgMatrix{cos * k, sin * k, -sin * k, cos * k, 0, 0}).mul(svgMatrix{1, 0, 0, 1, -rx, -ry})
	c := b.node(e)
	c.m = vb
	c.kids = in.children(e, st, 1)
	out.kids = []*svgNode{c}
	if o := d.value(e, "overflow"); o != "visible" && o != "auto" {
		out.view = &frect{0, 0, w, h}
	}
	return out
}

// vertex is a place of a path where markers go, with the directions in
// which the path comes to it and leaves it.
type vertex struct {
	x, y    float64
	in, out [2]float64
}

// angle returns the direction of the path at the vertex: the bisector of
// those it comes and leaves in.
func (v vertex) angle() float64 {
	a, b := v.in, v.out
	switch {
	case a == [2]float64{}:
		a = b
	case b == [2]float64{}:
		b = a
	}
	x, y := math.Atan2(a[1], a[0]), math.Atan2(b[1], b[0])
	if math.Abs(x-y) > math.Pi {
		x += 2 * math.Pi
	}
	return (x + y) / 2
}

// vertices returns the vertices of a path.
func vertices(pa *path) []vertex {
	var out []vertex
	var x, y float64
	first := -1 // the vertex the subpath starts at
	leave := func(d [2]float64) {
		if len(out) > 0 {
			out[len(out)-1].out = d
		}
	}
	dir := func(pts ...[2]float64) [2]float64 {
		for _, p := range pts[1:] {
			if p != pts[0] {
				return [2]float64{p[0] - pts[0][0], p[1] - pts[0][1]}
			}
		}
		return [2]float64{}
	}
	neg := func(d [2]float64) [2]float64 { return [2]float64{-d[0], -d[1]} }
	for i, op := range pa.ops {
		p0 := [2]float64{x, y}
		n := [5]int{1, 1, 2, 3, 0}[op.kind]
		switch op.kind {
		case 0:
			if i > 0 && pa.ops[i-1].kind == 4 && op.p[0] == [2]float64{x, y} {
				// (the pen goes on where it closed)
				first = len(out) - 1
				continue
			}
			out = append(out, vertex{x: op.p[0][0], y: op.p[0][1]})
			first = len(out) - 1
		case 4:
			if first < 0 {
				continue
			}
			s := [2]float64{out[first].x, out[first].y}
			d := dir(p0, s)
			leave(d)
			v := vertex{x: s[0], y: s[1], in: d, out: out[first].out}
			if d == ([2]float64{}) {
				v.in = out[len(out)-1].in
			}
			out[first].in = v.in
			out = append(out, v)
			x, y = s[0], s[1]
			continue
		default:
			pts := append([][2]float64{p0}, op.p[:n]...)
			leave(dir(pts...))
			end := op.p[n-1]
			back := [][2]float64{end}
			for k := n - 2; k >= 0; k-- {
				back = append(back, op.p[k])
			}
			out = append(out, vertex{x: end[0], y: end[1], in: neg(dir(append(back, p0)...))})
		}
		x, y = op.p[n-1][0], op.p[n-1][1]
	}
	return out
}

// style applies an element's inherited properties to the state.
func (b *svgBuild) style(n *html.Node, d *svgDecls, st *svgState) {
	if v := d.get("color"); v == "" {
	} else if b.s.Color != nil && b.used == 0 {
		st.color = b.s.Color(n)
	} else if c, ok := b.color(v, st.color); ok {
		st.color = c
	}
	b.fontStyle(n, d, st) // (first: other lengths are in em)
	num := func(v string, cur *float64) {
		if f, ok := svgNumber(v); ok {
			*cur = min(max(f, 0), 1)
		}
	}
	for i := 0; i < len(d.kv); i += 2 {
		v := d.kv[i+1]
		if v == "inherit" || v == "" {
			continue
		}
		switch d.kv[i] {
		case "fill":
			b.inkOf(v, st.color, &st.fill)
		case "stroke":
			b.inkOf(v, st.color, &st.stroke)
		case "fill-opacity":
			num(v, &st.fillOp)
		case "stroke-opacity":
			num(v, &st.strokeOp)
		case "stroke-width":
			if f, ok := b.length(n, st, v, b.diagonal()); ok && f >= 0 {
				st.line.width = f
			}
		case "stroke-dashoffset":
			if f, ok := b.length(n, st, v, b.diagonal()); ok {
				st.line.offset = f
			}
		case "stroke-miterlimit":
			if f, ok := svgNumber(v); ok && f >= 1 {
				st.line.miter = f
			}
		case "stroke-linecap":
			st.line.cap = map[string]uint8{"round": capRound, "square": capSquare}[v]
		case "stroke-linejoin":
			st.line.join = map[string]uint8{"round": joinRound, "bevel": joinBevel}[v]
		case "stroke-dasharray":
			st.line.dash = nil
			if v == "none" {
				break
			}
			for _, f := range svgList(v) {
				l, ok := b.length(n, st, f, b.diagonal())
				if !ok || l < 0 {
					st.line.dash = nil
					break
				}
				st.line.dash = append(st.line.dash, l)
			}
		case "fill-rule":
			st.evenOdd = v == "evenodd"
		case "clip-rule":
			st.clipOdd = v == "evenodd"
		case "visibility":
			st.hidden = v == "hidden" || v == "collapse"
		case "pointer-events":
			st.pointer = v
		case "shape-rendering":
			st.crisp = v == "crispedges" || v == "crispEdges" || v == "optimizeSpeed" || v == "optimizespeed"
		case "image-rendering":
			st.pixel = v == "pixelated" || v == "crisp-edges" || v == "-webkit-optimize-contrast"
		case "color-interpolation":
			st.linear = strings.EqualFold(v, "linearRGB")
		case "color-interpolation-filters":
			st.filterSRGB = strings.EqualFold(v, "sRGB")
		case "paint-order":
			st.order = paintOrder(v)
		case "marker-start":
			st.marks[0], st.marksBy = v, b
		case "marker-mid":
			st.marks[1], st.marksBy = v, b
		case "marker-end":
			st.marks[2], st.marksBy = v, b
		}
	}
}

func paintOrder(v string) uint8 {
	var s []byte
	for _, w := range strings.Fields(v) {
		switch w {
		case "fill", "stroke", "markers":
			s = append(s, w[0])
		}
	}
	for _, c := range []byte("fsm") {
		if !strings.Contains(string(s), string(c)) {
			s = append(s, c)
		}
	}
	return map[string]uint8{"fsm": orderFSM, "fms": orderFMS, "sfm": orderSFM, "smf": orderSMF, "mfs": orderMFS, "msf": orderMSF}[string(s)]
}

// svgList splits a list at commas and white space, outside parentheses.
func svgList(v string) []string {
	depth := 0
	return strings.FieldsFunc(v, func(r rune) bool {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',', ' ', '\n', '\t', '\r':
			return depth == 0
		}
		return false
	})
}

// inkOf parses the value of fill or stroke; an invalid one changes nothing.
func (b *svgBuild) inkOf(v string, current color.NRGBA, k *svgInk) {
	switch strings.ToLower(v) {
	case "none":
		*k = svgInk{}
		return
	case "currentcolor":
		*k = svgInk{kind: inkCurrent}
		return
	case "context-fill":
		*k = svgInk{kind: inkContextFill}
		return
	case "context-stroke":
		*k = svgInk{kind: inkContextStroke}
		return
	}
	if id, rest, ok := b.url(v); ok {
		ref := svgInk{kind: inkRef, ref: id, by: b}
		if rest != "" {
			ref.alt = &svgInk{}
			b.inkOf(rest, current, ref.alt)
		}
		*k = ref
		return
	}
	if b.measure || b.hits { // (any color will do)
		*k = svgInk{kind: inkColor, c: color.NRGBA{A: 255}}
	} else if c, ok := b.color(v, current); ok {
		*k = svgInk{kind: inkColor, c: c}
	}
}

// color parses a color with the SVG's ParseColor, else parseSVGColor.
func (b *svgBuild) color(v string, current color.NRGBA) (color.NRGBA, bool) {
	if b.s.ParseColor != nil {
		if c, ok := b.s.ParseColor(v, current); ok {
			return c, true
		}
	}
	return parseSVGColor(v, current)
}

// length resolves a length in user units, a percentage of full.
func (b *svgBuild) length(n *html.Node, st *svgState, v string, full float64) (float64, bool) {
	v = strings.TrimSpace(v)
	j := numberEnd(v, 0)
	if j > 0 {
		f, err := strconv.ParseFloat(v[:j], 64)
		if err != nil {
			return 0, false
		}
		k := 0.0
		switch strings.ToLower(v[j:]) {
		case "", "px":
			k = 1
		case "%":
			k = full / 100
		case "em":
			if k = 16; st != nil {
				k = st.font.size
			}
		case "ex":
			if k = 8; st != nil {
				k = st.font.xHeight()
			}
		case "pt":
			k = 4.0 / 3
		case "pc":
			k = 16
		case "mm":
			k = 96 / 25.4
		case "cm":
			k = 96 / 2.54
		case "q":
			k = 96 / 101.6
		case "in":
			k = 96
		}
		if k != 0 || full == 0 {
			return f * k, true
		}
	}
	if v != "" && v != "auto" && v != "none" && b.s.Length != nil {
		return b.s.Length(n, v, full)
	}
	if strings.HasSuffix(v, "rem") && j == len(v)-3 {
		f, err := strconv.ParseFloat(v[:j], 64)
		return f * 16, err == nil
	}
	return 0, false
}

// svgNumber parses a number or a percentage, as a fraction.
func svgNumber(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	k := 1.0
	if p, ok := strings.CutSuffix(v, "%"); ok {
		v, k = p, .01
	}
	if v == "" || numberEnd(v, 0) != len(v) {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f * k, err == nil
}

// svgAngle parses an angle, in degrees.
func svgAngle(v string) (float64, bool) {
	j := numberEnd(v, 0)
	if j == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(v[:j], 64)
	switch v[j:] {
	case "", "deg":
	case "rad":
		f *= 180 / math.Pi
	case "grad":
		f *= .9
	case "turn":
		f *= 360
	default:
		return 0, false
	}
	return f, err == nil
}
