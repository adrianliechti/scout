package paint

import (
	"image"
	"math"
	"sort"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// SVGPart is an element of an SVG drawing with its geometry, as scripts and
// hit tests ask for it.
type SVGPart struct {
	// Laid tells whether it is laid out: it and what it is in are
	// displayed. Shown tells whether it is part of the picture too, not of
	// a <defs>, a <symbol> or the like.
	Laid, Shown bool
	// Matrix maps its space to the viewport of the outermost <svg>.
	Matrix layout.Xform

	b    *svgBuild // for what is in it
	n    *html.Node
	st   svgState // that its content inherits
	in   svgState // that it inherits
	ctm  svgMatrix
	node *svgNode
	text *svgTextLayout
	from int // its characters in text
	to   int
}

// svgHiddenContainers are the elements whose content only shows where it is
// referenced.
var svgHiddenContainers = map[string]bool{"defs": true, "symbol": true, "clipPath": true, "mask": true, "marker": true, "pattern": true}

// Part returns the geometry of an element of the SVG laid out at w×h CSS
// px, nil for one that is none of a drawing. It is to be asked again when
// the document or its styles change.
func (s *SVG) Part(n *html.Node, w, h float64) *SVGPart {
	s.prepare()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parts == nil || s.partsW != w || s.partsH != h {
		s.parts, s.partsW, s.partsH = map[*html.Node]*SVGPart{}, w, h
	}
	return s.part(n, 0)
}

// Shape returns the geometry of a shape that is Root itself, by its
// attributes.
func (s *SVG) Shape() *SVGPart { return s.Part(s.Root, 0, 0) }

func (s *SVG) part(n *html.Node, depth int) *SVGPart {
	if n == nil || n.Type != html.ElementNode || depth > 512 {
		return nil
	}
	if p, ok := s.parts[n]; ok {
		return p
	}
	var p *SVGPart
	if n == s.Root {
		b := &svgBuild{s: s, vw: s.partsW, vh: s.partsH, refs: map[*html.Node]bool{}, n: new(int), measure: true}
		p = &SVGPart{Laid: true, Shown: true, b: b, n: n, in: svgInitial(), ctm: svgIdentity}
		if s.Color != nil {
			p.in.color = s.Color(n)
		}
		p.st = p.in
		b.style(n, b.decls(n), &p.st)
		p.ctm = b.enter(n, s.partsW, s.partsH, false)
	} else if up := s.part(n.Parent, depth+1); up != nil {
		p = up.child(n)
	}
	if p != nil {
		p.Matrix = p.ctm.xform()
	}
	s.parts[n] = p
	return p
}

func (m svgMatrix) xform() layout.Xform {
	return layout.Xform{A: m[0], B: m[1], C: m[2], D: m[3], E: m[4], F: m[5]}
}

// child returns the part of a child n of p's element.
func (p *SVGPart) child(n *html.Node) *SVGPart {
	c := &SVGPart{Laid: p.Laid, Shown: p.Shown, b: p.b.child(), n: n, st: p.st, in: p.st, ctm: p.ctm}
	b := c.b
	*b.n = 0
	d := b.decls(n)
	hidden := d.value(n, "display") == "none"
	if hidden && n.Data != "g" { // (a <g>'s gradients and such work on)
		c.Laid = false
	}
	if hidden || svgHiddenContainers[n.Data] {
		c.Shown = false
	}
	switch n.Data {
	case "g", "a", "switch", "svg", "use", "path", "rect", "circle", "ellipse", "line", "polyline", "polygon", "image", "text",
		"tspan", "textPath", "foreignObject", "defs", "symbol", "clipPath", "mask", "marker", "pattern":
	default:
		c.Laid = false
	}
	if p.n.Data == "switch" && SVGSwitched(p.n) != n || !svgPasses(n) {
		c.Laid = false
	}
	b.style(n, d, &c.st)
	if n.Data == "tspan" || n.Data == "textPath" || p.text != nil {
		c.text = p.text
		if c.text == nil {
			c.Laid = false
			return c
		}
		if n.Data != "tspan" && n.Data != "textPath" && n.Data != "a" {
			c.Laid = false
		}
		for _, sp := range c.text.spans {
			if sp.n == n {
				c.from, c.to = sp.from, sp.to
				return c
			}
		}
		return c
	}
	if n.Data == "text" {
		if c.Laid {
			c.text = b.layText(n, c.st)
		}
		if c.text == nil {
			c.text = &svgTextLayout{}
		}
		c.to = len(c.text.chars)
	}
	if t := d.get("transform-box"); t != "" && t != "view-box" {
		c.ctm = c.ctm.mul(b.transform(c.build(), n, d))
	} else {
		c.ctm = c.ctm.mul(b.transform(nil, n, d))
	}
	if n.Data == "svg" {
		x, y, w, h := b.place(n, d, &c.st)
		c.ctm = c.ctm.mul(svgMatrix{1, 0, 0, 1, x, y}).mul(b.enter(n, w, h, false))
	}
	return c
}

// SVGSwitched returns the child a <switch> shows, nil for none.
func SVGSwitched(n *html.Node) *html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && svgPasses(c) {
			return c
		}
	}
	return nil
}

// build returns the scene of the element, for its boxes.
func (p *SVGPart) build() *svgNode {
	if p.node != nil {
		return p.node
	}
	b := p.b
	*b.n = 0
	switch {
	case svgHiddenContainers[p.n.Data], p.n.Data == "g", p.n.Data == "svg":
		// (an <svg>'s space is that of its content)
		p.node = b.node(p.n)
		p.node.kids = b.children(p.n, p.st, 1)
	default:
		if p.node = b.element(p.n, p.in, 0); p.node == nil {
			p.node = &svgNode{src: p.n, m: svgIdentity, hasBox: -1}
		}
	}
	return p.node
}

// Box returns its object bounding box, in its space.
func (p *SVGPart) Box() layout.Rect {
	if !p.Laid || p.n.Data == "foreignObject" && !p.Shown {
		return layout.Rect{}
	}
	var r frect
	if p.text != nil {
		r, _ = p.text.box(p.from, p.to)
	} else if b, ok := p.build().bounds(); ok || p.n.Data != "use" && p.n.Data != "rect" {
		// A zero-size rect has no object bounds, even when its path
		// still has a length along one axis.
		r = b
	}
	return layout.Rect{X: r.x0, Y: r.y0, W: r.w(), H: r.h()}
}

// Viewport returns the size of the nearest viewport, in its units.
func (p *SVGPart) Viewport() (w, h float64) { return p.b.vw, p.b.vh }

// Bounds returns its bounding box mapped to the viewport of the outermost
// <svg>.
func (p *SVGPart) Bounds() layout.Rect {
	b := p.Box()
	m := p.ctm
	if p.n.Data == "use" && b == (layout.Rect{}) && p.Laid {
		b.X, b.Y = p.node.box.x0, p.node.box.y0
	}
	r := m.box(frect{b.X, b.Y, b.X + b.W, b.Y + b.H})
	return layout.Rect{X: r.x0, Y: r.y0, W: r.w(), H: r.h()}
}

// SVGChar is a character of a text, or a cluster of more: where its
// baseline starts, in the text's space, how far it goes on, its rotation in
// degrees, and how far its cell reaches above and below the baseline. One
// beyond the path it is on is hidden, at no place; one of right-to-left
// text ends where its baseline starts.
type SVGChar struct {
	Hidden, Back                          bool
	Units                                 int // UTF-16 code units
	X, Y, Advance, Angle, Ascent, Descent float64
}

// Chars returns the characters of a text content element.
func (p *SVGPart) Chars() []SVGChar {
	if !p.Laid || p.text == nil {
		return nil
	}
	var out []SVGChar
	for _, c := range p.text.chars[p.from:p.to] {
		if c.joined && len(out) > 0 {
			out[len(out)-1].Units += c.units
			continue
		}
		if c.hidden {
			out = append(out, SVGChar{Units: c.units, Advance: c.natural, Hidden: true})
			continue
		}
		m := p.text.spans[c.span].metrics()
		out = append(out, SVGChar{Units: c.units, Back: c.level&1 != 0, X: c.x, Y: c.y, Advance: c.natural, Angle: c.angle * 180 / math.Pi, Ascent: m.Ascent, Descent: m.Descent})
	}
	return out
}

// outline returns the path of a shape, nil if it has none.
func (p *SVGPart) outline() *path { return p.build().path }

// Length returns the length of a shape's path, false if it is empty.
func (p *SVGPart) Length() (float64, bool) {
	pa := p.outline()
	if pa == nil {
		return 0, false
	}
	return pa.measure().length(), true
}

// PointAt returns the point at a distance along a shape's path, false if
// it is empty.
func (p *SVGPart) PointAt(d float64) (x, y float64, ok bool) {
	pa := p.outline()
	if pa == nil {
		return 0, 0, false
	}
	x, y, _ = pa.measure().at(d)
	return x, y, true
}

// InFill and InStroke tell whether a point of its space is in what filling
// or stroking a shape covers, painted or not.
func (p *SVGPart) InFill(x, y float64) bool {
	if !p.Laid {
		return false
	}
	pa := p.outline()
	r, _ := p.node.bounds()
	return pa != nil && pa.fills(x, y, r, p.st.evenOdd)
}

func (p *SVGPart) InStroke(x, y float64) bool {
	if !p.Laid {
		return false
	}
	pa := p.outline()
	r, _ := p.node.bounds()
	return pa != nil && pa.strokes(x, y, r, p.st.line)
}

// fills tells whether a point is in the area the path, in the box r,
// encloses.
func (pa *path) fills(x, y float64, r frect, evenOdd bool) bool {
	if x < r.x0 || x > r.x1 || y < r.y0 || y > r.y1 {
		return false
	}
	return pa.lines(svgIdentity, max(r.w(), r.h())/1e4, 0).around(x, y, evenOdd)
}

// strokes tells whether a point is in a stroke of the path in the box r.
func (pa *path) strokes(x, y float64, r frect, l strokeStyle) bool {
	if !(l.width > 0) {
		return false
	}
	far := l.width / 2 * max(1.5, l.miter)
	if x < r.x0-far || x > r.x1+far || y < r.y0-far || y > r.y1+far {
		return false
	}
	l.scale = 1
	ls := pa.lines(svgIdentity, max(r.w(), r.h(), l.width)/1e4, l.turn()).stroked(l)
	return ls.around(x, y, false)
}

// around tells whether the closed lines go around a point. As in Skia, one
// on an edge is inside too, but for edges that cancel each other out.
func (p lines) around(x, y float64, evenOdd bool) bool {
	wind := 0
	var through [][2]float64 // the directions of the edges it is on
	for _, s := range p.subs {
		if len(s.pts) < 2 {
			continue
		}
		a := s.pts[len(s.pts)-1]
		for _, b := range s.pts {
			side := (b[0]-a[0])*(y-a[1]) - (x-a[0])*(b[1]-a[1])
			if side == 0 && min(a[0], b[0]) <= x && x <= max(a[0], b[0]) && min(a[1], b[1]) <= y && y <= max(a[1], b[1]) && a != b {
				if b != [2]float64{x, y} { // (else it is on the next one)
					through = append(through, [2]float64{b[0] - a[0], b[1] - a[1]})
				}
				a = b
				continue
			}
			if a[1] <= y {
				if b[1] > y && side > 0 {
					wind++
				}
			} else if b[1] <= y && side < 0 {
				wind--
			}
			a = b
		}
	}
	if wind != 0 && !evenOdd || wind&1 != 0 {
		return true
	}
	if len(through) < 2 || len(through)&1 != 0 || evenOdd {
		return len(through)&1 != 0
	}
	for i := 0; i < len(through); i++ {
		for j := i + 1; j < len(through); j++ {
			if u, v := through[i], through[j]; u[0]*v[1] == u[1]*v[0] && u[0]*v[0]+u[1]*v[1] <= 0 {
				through = append(through[:j], through[j+1:]...)
				through = append(through[:i], through[i+1:]...)
				i--
				break
			}
		}
	}
	return len(through) > 0
}

// pathMeasure is a path cut into pieces of known length. As Skia does it,
// a curve counts with the length it has, but a round corner or an ellipse
// as lines between points that halving its quarters gives, until these
// stray less than half a unit from them.
type pathMeasure struct {
	start  [2]float64
	curves []pathCurve
	parts  []pathPiece
	ends   []int // of the contours, in parts
}

type pathCurve struct {
	kind uint8 // of its pathOp, or curveRound
	p    [4][2]float64
}

// curveRound is a quarter of an ellipse, from p[0] to p[2], its corner p[1].
const curveRound = 5

type pathPiece struct {
	curve int
	t     float64 // where in the curve it ends
	d     float64 // and at which length of the contour
}

func (pa *path) measure() *pathMeasure {
	m := &pathMeasure{}
	var at, first [2]float64
	d := 0.0
	part := func(t, l float64) {
		if d+l > d {
			d += l
			m.parts = append(m.parts, pathPiece{len(m.curves) - 1, t, d})
		}
	}
	add := func(kind uint8, p [4][2]float64) {
		m.curves = append(m.curves, pathCurve{kind, p})
		c := &m.curves[len(m.curves)-1]
		switch kind {
		case 1:
			part(1, math.Hypot(p[1][0]-p[0][0], p[1][1]-p[0][1]))
		case curveRound:
			var cut func(a, b [2]float64, t0, t1 float64)
			cut = func(a, b [2]float64, t0, t1 float64) {
				t := (t0 + t1) / 2
				x, y, _ := c.at(t)
				if t1-t0 > 1.0/(1<<20) && max(math.Abs(x-(a[0]+b[0])/2), math.Abs(y-(a[1]+b[1])/2)) > .5 {
					cut(a, [2]float64{x, y}, t0, t)
					cut([2]float64{x, y}, b, t, t1)
					return
				}
				part(t1, math.Hypot(b[0]-a[0], b[1]-a[1]))
			}
			cut(p[0], p[2], 0, 1)
		default:
			const n = 16
			for i := range n {
				part(float64(i+1)/n, c.length(float64(i)/n, float64(i+1)/n))
			}
		}
	}
	end := func() {
		if n := len(m.parts); n > 0 && (len(m.ends) == 0 || m.ends[len(m.ends)-1] != n) {
			m.ends = append(m.ends, n)
		}
		d = 0
	}
	for i, op := range pa.ops {
		switch op.kind {
		case 0:
			end()
			at, first = op.p[0], op.p[0]
			if i == 0 {
				m.start = at
			}
		case 1, 2, 3:
			p := [4][2]float64{at, op.p[0], op.p[1], op.p[2]}
			if at = p[op.kind]; op.kind == 3 && pa.round {
				c := [2]float64{p[0][0] + (p[1][0]-p[0][0])/kappa, p[0][1] + (p[1][1]-p[0][1])/kappa}
				add(curveRound, [4][2]float64{p[0], c, p[3]})
			} else {
				add(op.kind, p)
			}
		case 4:
			add(1, [4][2]float64{at, first})
			at = first
			end()
		}
	}
	end()
	return m
}

// length returns how long a curve is between two parameters (by Gauss'
// quadrature).
func (c *pathCurve) length(t0, t1 float64) (l float64) {
	mid, half := (t0+t1)/2, (t1-t0)/2
	for _, g := range [5][2]float64{{0, 128.0 / 225}, {.5384693101056831, .4786286704993665}, {-.5384693101056831, .4786286704993665},
		{.906179845938664, .23692688505618908}, {-.906179845938664, .23692688505618908}} {
		dx, dy := c.speed(mid + half*g[0])
		l += g[1] * math.Hypot(dx, dy)
	}
	return l * half
}

// speed returns the derivative of a quadratic or cubic curve.
func (c *pathCurve) speed(t float64) (dx, dy float64) {
	u := 1 - t
	w := [4]float64{-2 * u, 2 * (u - t), 2 * t}
	if c.kind == 3 {
		w = [4]float64{-3 * u * u, 3 * (u*u - 2*u*t), 3 * (2*u*t - t*t), 3 * t * t}
	}
	for i := range w {
		dx, dy = dx+w[i]*c.p[i][0], dy+w[i]*c.p[i][1]
	}
	return dx, dy
}

func (m *pathMeasure) length() (sum float64) {
	for _, e := range m.ends {
		sum += m.parts[e-1].d
	}
	return sum
}

// at returns the point at a distance along the path, its ends beyond it,
// and the direction there.
func (m *pathMeasure) at(d float64) (x, y, angle float64) {
	if len(m.ends) == 0 {
		return m.start[0], m.start[1], 0
	}
	d = max(d, 0)
	from := 0
	for i, e := range m.ends {
		full := m.parts[e-1].d
		if d > full && i < len(m.ends)-1 {
			d -= full
			from = e
			continue
		}
		d = min(d, full)
		parts := m.parts[from:e]
		k := min(sort.Search(len(parts), func(i int) bool { return parts[i].d >= d }), len(parts)-1)
		t0, d0 := 0.0, 0.0
		if k > 0 {
			if d0 = parts[k-1].d; parts[k-1].curve == parts[k].curve {
				t0 = parts[k-1].t
			}
		}
		c, t := &m.curves[parts[k].curve], t0
		if l := parts[k].d - d0; l > 0 {
			t += (parts[k].t - t0) * (d - d0) / l
			if c.kind == 2 || c.kind == 3 {
				for range 3 { // (Newton's method)
					if dx, dy := c.speed(t); dx != 0 || dy != 0 {
						t = min(max(t+(d-d0-c.length(t0, t))/math.Hypot(dx, dy), t0), parts[k].t)
					}
				}
			}
		}
		return c.at(t)
	}
	return
}

// at returns the point at a parameter, and the direction there.
func (c *pathCurve) at(t float64) (x, y, angle float64) {
	p, u := &c.p, 1-t
	var w [4]float64
	var dx, dy float64
	switch c.kind {
	case 1:
		w = [4]float64{u, t}
		dx, dy = p[1][0]-p[0][0], p[1][1]-p[0][1]
	case curveRound:
		k := math.Sqrt2 * u * t
		s := u*u + k + t*t
		w = [4]float64{u * u / s, k / s, t * t / s}
		x0, y0 := p[1][0]-p[0][0], p[1][1]-p[0][1]
		x1, y1 := p[2][0]-p[1][0], p[2][1]-p[1][1]
		a, b := u*(u+math.Sqrt2*t), t*(t+math.Sqrt2*u)
		dx, dy = x0*a+x1*b, y0*a+y1*b
	default:
		w = [4]float64{u * u, 2 * u * t, t * t}
		if c.kind == 3 {
			w = [4]float64{u * u * u, 3 * u * u * t, 3 * u * t * t, t * t * t}
		}
		if dx, dy = c.speed(t); math.Hypot(dx, dy) < 1e-9 { // (a control point on an end)
			if t < .5 {
				dx, dy = p[2][0]-p[0][0], p[2][1]-p[0][1]
			} else {
				dx, dy = p[c.kind][0]-p[c.kind-2][0], p[c.kind][1]-p[c.kind-2][1]
			}
		}
	}
	for i := range w {
		x, y = x+w[i]*p[i][0], y+w[i]*p[i][1]
	}
	return x, y, math.Atan2(dy, dx)
}

// where the pointer hits a node
const (
	hitFill uint8 = 1 << iota
	hitStroke
	hitBox
)

// painted tells whether an ink is one: a reference to nothing is none.
func (k *svgInk) painted() bool {
	if k.kind == inkRef {
		if n := k.by.byID(k.ref); n != nil && k.by.laid(n) {
			switch n.Data {
			case "linearGradient", "radialGradient", "pattern":
				return true
			}
		}
		return k.alt != nil && k.alt.painted()
	}
	return k.kind != inkNone
}

// hit returns where the pointer hits a shape or an image: as pointer-events
// says and what is painted.
func (st *svgState) hit(filled bool) (h uint8) {
	fill, stroke := !filled || st.fill.painted(), st.stroke.painted()
	switch st.pointer {
	case "none", "bounding-box":
		return 0
	case "all":
		return hitFill | hitStroke
	case "fill":
		return hitFill
	case "stroke":
		return hitStroke
	case "painted":
	case "visible":
		fill, stroke = true, true
	case "visiblefill", "visibleFill":
		fill, stroke = true, false
	case "visiblestroke", "visibleStroke":
		fill, stroke = false, true
	}
	if st.hidden && st.pointer != "painted" {
		return 0
	}
	if fill {
		h |= hitFill
	}
	if stroke {
		h |= hitStroke
	}
	return h
}

// HitTest returns the elements at a point of the SVG laid out at w×h CSS
// px, the topmost first, or only that. (An SVG is for hit tests or
// painting.)
func (s *SVG) HitTest(x, y, w, h float64, first bool) []*html.Node {
	of := s
	if s.of != nil {
		of = s.of
	}
	of.hits = true
	n := s.scene(w, h)
	of.mu.Lock()
	defer of.mu.Unlock()
	t := svgHits{first: first}
	t.node(n, svgIdentity, x, y, nil)
	return t.out
}

type svgHits struct {
	first bool
	out   []*html.Node
}

// add adds n, or the <use> it is a copy for, and tells whether that is all.
func (t *svgHits) add(n, use *html.Node) bool {
	if use != nil {
		n = use
	}
	for _, o := range t.out {
		if o == n {
			return false
		}
	}
	t.out = append(t.out, n)
	return t.first
}

// node adds what is at a point of the space of n's parent, which m maps to
// the viewport.
func (t *svgHits) node(n *svgNode, m svgMatrix, x, y float64, use *html.Node) bool {
	inv, ok := n.m.inverse()
	if !ok {
		return false
	}
	x, y = inv.apply(x, y)
	m = m.mul(n.m)
	if v := n.view; v != nil && !v.has(x, y) {
		return false
	}
	if n.fx != nil && n.fx.clip != nil {
		var p svgPainter
		area := image.Rect(0, 0, 1, 1)
		if a := p.clipMask(n.fx.clip, n, svgMatrix{16, 0, 0, 16, .5 - x*16, .5 - y*16}, area); a.Pix[0] < 100 {
			return false
		}
	}
	in := use
	if in == nil && n.src != nil && n.src.Data == "use" {
		in = n.src
	}
	for i := len(n.kids) - 1; i >= 0; i-- {
		if t.node(n.kids[i], m, x, y, in) {
			return true
		}
	}
	if n.text != nil {
		return n.text.hit(t, x, y, use)
	}
	if n.hit == 0 {
		return false
	}
	r, _ := n.bounds()
	switch {
	case n.hit == hitBox, n.path == nil:
		ok = r.has(x, y)
	case n.hit&hitFill != 0 && n.path.fills(x, y, r, n.look.evenOdd):
	case n.hit&hitStroke != 0 && n.look.fixed: // (as wide in the viewport)
		pa := n.path.mapped(m.apply)
		x, y = m.apply(x, y)
		ok = pa.strokes(x, y, m.box(r), n.look.line)
	default:
		ok = n.hit&hitStroke != 0 && n.path.strokes(x, y, r, n.look.line)
	}
	return ok && t.add(n.src, use)
}

func (r frect) has(x, y float64) bool { return x >= r.x0 && x <= r.x1 && y >= r.y0 && y <= r.y1 }

// hit adds the elements of the text whose characters are at a point.
func (l *svgTextLayout) hit(t *svgHits, x, y float64, use *html.Node) bool {
	for i := len(l.chars) - 1; i >= 0; i-- {
		c := &l.chars[i]
		if sp := &l.spans[c.span]; l.cellHas(c, x, y) && sp.st.hit(true) != 0 && t.add(sp.n, use) {
			return true
		}
	}
	return false
}

func (l *svgTextLayout) cellHas(c *svgChar, x, y float64) bool {
	if c.hidden || c.joined {
		return false
	}
	sin, cos := math.Sincos(c.angle)
	dx, dy := x-c.x, y-c.y
	u, v := cos*dx+sin*dy, -sin*dx+cos*dy
	if u < 0 || u >= c.adv {
		return false
	}
	m := l.spans[c.span].metrics()
	return v >= -m.Ascent && v < m.Descent
}
