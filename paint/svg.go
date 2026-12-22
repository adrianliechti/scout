package paint

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/vector"
	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

// A small SVG renderer for icons and logos: shapes and paths (all path
// commands, arcs included), groups, transforms, viewBox, <use> and
// <symbol>, fill and stroke with opacity, and simple <style> rules.
// Gradients paint with their first stop color; text, filters, masks and
// clipping are not rendered.

// SVG is an SVG document or inline <svg> element to render.
type SVG struct {
	Root *html.Node
	// W and H are the intrinsic size in CSS px (0: from the root's
	// width/height or viewBox, default 300×150).
	W, H float64
	// Prop returns the cascaded value of a presentation property of an
	// element ("" if none applies); nil reads the style attribute,
	// <style> rules and presentation attributes.
	Prop func(n *html.Node, name string) string
	// Color returns the color property of an element (currentColor);
	// nil: black.
	Color func(n *html.Node) color.NRGBA
	// ParseColor parses a CSS color value, current being currentColor;
	// nil (or a value it rejects) leaves the hex, rgb() and named colors
	// to the renderer's own parser.
	ParseColor func(v string, current color.NRGBA) (color.NRGBA, bool)
	// External resolves a <use> reference into another document
	// ("sprite.svg#icon") to the element and the document that holds it,
	// whose style rules then apply to it; nil, or a nil element, draws
	// nothing.
	External func(href string) (*html.Node, *SVG)
	// ByID resolves a local <use> reference ("#icon") that is not under
	// Root: an inline <svg> may use a symbol of another <svg> of its HTML
	// document (an icon sprite). nil: only Root's own elements.
	ByID func(id string) *html.Node
	// Raster, if not nil, renders the image in place of Root and the
	// callbacks: it returns renderings made before, for painters that run
	// while the page changes the document and its styles.
	Raster func(w, h int) *image.RGBA
	// Sig, if not 0, signs all that the image paints, with what the
	// callbacks answer: a Cache keeps the renderings of SVGs with the same
	// Sig as those of one. SigOf holds what Sig is made of, if that is
	// pointers, which must not mean something else while it is kept. An
	// image whose callbacks are nil needs none.
	Sig   uint64
	SigOf any

	once  sync.Once
	img   *image.RGBA
	prep  sync.Once
	rules []svgRule
	ids   map[string]*html.Node
}

// Locked returns an SVG of the same document whose callbacks hold mu, for
// painters that render it, or other images of its page, at once: the
// callbacks read the page's styles.
func (s *SVG) Locked(mu sync.Locker) *SVG {
	l := &SVG{Root: s.Root, W: s.W, H: s.H, ParseColor: s.ParseColor, Raster: s.Raster, Sig: s.Sig, SigOf: s.SigOf}
	if f := s.Prop; f != nil {
		l.Prop = func(n *html.Node, name string) string {
			mu.Lock()
			defer mu.Unlock()
			return f(n, name)
		}
	}
	if f := s.Color; f != nil {
		l.Color = func(n *html.Node) color.NRGBA {
			mu.Lock()
			defer mu.Unlock()
			return f(n)
		}
	}
	if f := s.External; f != nil {
		l.External = func(href string) (*html.Node, *SVG) {
			mu.Lock()
			defer mu.Unlock()
			return f(href)
		}
	}
	if f := s.ByID; f != nil {
		l.ByID = func(id string) *html.Node {
			mu.Lock()
			defer mu.Unlock()
			return f(id)
		}
	}
	return l
}

// prepare collects the style rules and element ids of the document.
func (s *SVG) prepare() {
	s.prep.Do(func() {
		if s.Prop == nil && s.rules == nil {
			s.rules = parseSVGStyles(s.Root)
		}
		if s.ids != nil {
			return
		}
		s.ids = map[string]*html.Node{}
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				if id := svgAttr(n, "id"); id != "" {
					if _, ok := s.ids[id]; !ok {
						s.ids[id] = n
					}
				}
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
		walk(s.Root)
	})
}

// Lookup returns the element with the given id ("" if none).
func (s *SVG) Lookup(id string) *html.Node {
	if s.Root == nil {
		return nil
	}
	s.prepare()
	return s.ids[id]
}

// ParseSVG parses an SVG document.
func ParseSVG(data []byte) *SVG {
	doc, err := htmlparse.Parse(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var root *html.Node
	var find func(n *html.Node)
	find = func(n *html.Node) {
		if root != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "svg" {
			root = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			find(c)
		}
	}
	find(doc)
	if root == nil {
		return nil
	}
	s := &SVG{Root: root}
	s.W, s.H = s.IntrinsicSize()
	return s
}

// IntrinsicSize returns the size of the root: its width and height
// attributes, else its viewBox, else 300×150.
func (s *SVG) IntrinsicSize() (float64, float64) {
	if s.W > 0 && s.H > 0 {
		return s.W, s.H
	}
	w, wok := svgLen(svgAttr(s.Root, "width"))
	h, hok := svgLen(svgAttr(s.Root, "height"))
	vb, vbok := svgViewBox(svgAttr(s.Root, "viewBox"))
	switch {
	case wok && hok:
	case wok && vbok && vb[2] > 0:
		h = w * vb[3] / vb[2]
	case hok && vbok && vb[3] > 0:
		w = h * vb[2] / vb[3]
	case vbok:
		w, h = vb[2], vb[3]
	default:
		w, h = 300, 150
	}
	if w <= 0 || h <= 0 {
		w, h = 300, 150
	}
	return w, h
}

// NaturalSize returns the natural width and height of the SVG as an image
// (0: none), which only its root's width and height attributes give, and
// its natural aspect ratio: theirs, else its viewBox's (0: none). Layout
// sizes an image without both from the ratio and its container, where
// IntrinsicSize gives a size to render at.
func (s *SVG) NaturalSize() (w, h, ratio float64) {
	w, _ = svgLen(svgAttr(s.Root, "width"))
	h, _ = svgLen(svgAttr(s.Root, "height"))
	w, h = math.Max(0, w), math.Max(0, h)
	if w > 0 && h > 0 {
		return w, h, w / h
	}
	if vb, ok := svgViewBox(svgAttr(s.Root, "viewBox")); ok {
		ratio = vb[2] / vb[3]
	}
	return w, h, ratio
}

// ColorModel, Bounds and At make an SVG an image.Image at its intrinsic
// size; Render renders it at any size.
func (s *SVG) ColorModel() color.Model { return color.RGBAModel }

func (s *SVG) Bounds() image.Rectangle {
	w, h := s.IntrinsicSize()
	return image.Rect(0, 0, max(1, int(math.Round(w))), max(1, int(math.Round(h))))
}

func (s *SVG) At(x, y int) color.Color {
	s.once.Do(func() {
		b := s.Bounds()
		s.img = s.Render(b.Dx(), b.Dy())
	})
	return s.img.At(x, y)
}

// Render renders the SVG into a w×h image.
func (s *SVG) Render(w, h int) *image.RGBA {
	if w <= 0 || h <= 0 || w*h > 8192*8192 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if s.Raster != nil {
		return s.Raster(w, h)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if s.Root == nil {
		return img
	}
	s.prepare()
	r := &svgRenderer{s: s, dst: img}
	// the root's viewport
	m := s.viewportTransform(s.Root, float64(w), float64(h))
	r.vw, r.vh = s.IntrinsicSize()
	if vb, ok := svgViewBox(svgAttr(s.Root, "viewBox")); ok && vb[2] > 0 && vb[3] > 0 {
		r.vw, r.vh = vb[2], vb[3]
	}
	st := svgState{fill: color.NRGBA{A: 255}, hasFill: true, fillOp: 1, strokeOp: 1, strokeW: 1, opacity: 1}
	if s.Color != nil {
		st.color = s.Color(s.Root)
	} else {
		st.color = color.NRGBA{A: 255}
	}
	// The root's own paint properties (fill on the <svg>, inherited by its
	// content); its opacity is the compositor's (CSS opacity of the box).
	st = r.style(s.Root, st)
	st.opacity = 1
	r.children(s.Root, m, st, 0)
	return img
}

// viewportTransform maps the viewBox of an svg or symbol onto w×h.
func (s *SVG) viewportTransform(n *html.Node, w, h float64) svgMatrix {
	vb, ok := svgViewBox(svgAttr(n, "viewBox"))
	if !ok || vb[2] <= 0 || vb[3] <= 0 {
		iw, ih := s.IntrinsicSize()
		if n != s.Root {
			return svgIdentity
		}
		return svgMatrix{w / iw, 0, 0, h / ih, 0, 0}
	}
	sx, sy := w/vb[2], h/vb[3]
	par := strings.Fields(svgAttr(n, "preserveAspectRatio"))
	align, slice := "xMidYMid", false
	if len(par) > 0 {
		align = par[0]
	}
	if len(par) > 1 && par[1] == "slice" {
		slice = true
	}
	if align != "none" {
		f := math.Min(sx, sy)
		if slice {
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

// svgMatrix is an affine transform [a c e; b d f].
type svgMatrix [6]float64

var svgIdentity = svgMatrix{1, 0, 0, 1, 0, 0}

func (m svgMatrix) mul(n svgMatrix) svgMatrix {
	return svgMatrix{
		m[0]*n[0] + m[2]*n[1], m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3], m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4], m[1]*n[4] + m[3]*n[5] + m[5],
	}
}

func (m svgMatrix) apply(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

func (m svgMatrix) scale() float64 { return math.Sqrt(math.Abs(m[0]*m[3] - m[1]*m[2])) }

type svgState struct {
	fill, stroke      color.NRGBA
	hasFill, hasStrk  bool
	fillOp, strokeOp  float64
	strokeW           float64
	opacity           float64
	color             color.NRGBA
	evenOdd           bool
	capRound, joinRnd bool
}

type svgRenderer struct {
	s   *SVG
	dst *image.RGBA
	z   vector.Rasterizer
	// vw and vh are the size of the nearest viewport in user units, for
	// percentages and for the default size of a used <symbol>.
	vw, vh float64
	// used counts the <use>s being drawn: their content is a copy that
	// inherits from the <use>, not from where it is in the document.
	used int
}

// lookup resolves the href of a <use>: an element of this document, or
// through External one of another, with a renderer that reads that
// document's style rules.
func (r *svgRenderer) lookup(href string) (*html.Node, *svgRenderer) {
	if id, ok := strings.CutPrefix(href, "#"); ok {
		if n := r.s.ids[id]; n != nil {
			return n, r
		}
		if r.s.ByID != nil {
			if n := r.s.ByID(id); n != nil {
				return n, r
			}
		}
		return nil, nil
	}
	if href == "" || r.s.External == nil {
		return nil, nil
	}
	n, doc := r.s.External(href)
	if n == nil || doc == nil {
		return nil, nil
	}
	doc.prepare()
	return n, &svgRenderer{s: doc, dst: r.dst, vw: r.vw, vh: r.vh}
}

func (r *svgRenderer) children(n *html.Node, m svgMatrix, st svgState, depth int) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			r.element(c, m, st, depth)
		}
	}
}

func (r *svgRenderer) prop(n *html.Node, name string) string {
	if r.s.Prop != nil {
		if v := r.s.Prop(n, name); v != "" {
			return v
		}
		return svgAttr(n, name)
	}
	// the style attribute, then style sheet rules, then the attribute
	if v := styleDecl(svgAttr(n, "style"), name); v != "" {
		return v
	}
	for i := len(r.s.rules) - 1; i >= 0; i-- {
		if rl := r.s.rules[i]; rl.matches(n) {
			if v := styleDecl(rl.decls, name); v != "" {
				return v
			}
		}
	}
	return svgAttr(n, name)
}

func (r *svgRenderer) element(n *html.Node, m svgMatrix, st svgState, depth int) {
	if depth > 32 {
		return
	}
	switch n.Data {
	case "defs", "symbol", "clipPath", "clippath", "mask", "linearGradient", "lineargradient", "radialGradient",
		"radialgradient", "pattern", "filter", "style", "script", "title", "desc", "metadata", "marker", "text",
		"foreignObject", "foreignobject":
		return
	}
	if strings.TrimSpace(r.prop(n, "display")) == "none" {
		return
	}
	st = r.style(n, st)
	if t := svgAttr(n, "transform"); t != "" {
		m = m.mul(parseTransform(t))
	}
	switch n.Data {
	case "g", "a", "switch":
		r.children(n, m, st, depth+1)
		return
	case "svg":
		x, _ := r.length(svgAttr(n, "x"), r.vw)
		y, _ := r.length(svgAttr(n, "y"), r.vh)
		w, wok := r.length(svgAttr(n, "width"), r.vw)
		h, hok := r.length(svgAttr(n, "height"), r.vh)
		if !wok {
			w = r.vw // auto: 100%
		}
		if !hok {
			h = r.vh
		}
		r.viewport(n, m.mul(svgMatrix{1, 0, 0, 1, x, y}), w, h, st, depth)
		return
	case "use":
		href := svgAttr(n, "href")
		if href == "" {
			href = attrNS(n, "xlink", "href")
		}
		ref, rr := r.lookup(href)
		if ref == nil || ref == n {
			return
		}
		x, _ := r.length(svgAttr(n, "x"), r.vw)
		y, _ := r.length(svgAttr(n, "y"), r.vh)
		um := m.mul(svgMatrix{1, 0, 0, 1, x, y})
		if ref.Data == "symbol" || ref.Data == "svg" {
			// The <use>'s width and height size the referenced viewport;
			// auto is the symbol's or svg's own, which is 100% unless an
			// <svg> sets its size.
			w, wok := r.length(svgAttr(n, "width"), r.vw)
			h, hok := r.length(svgAttr(n, "height"), r.vh)
			if !wok {
				if w, wok = rr.length(svgAttr(ref, "width"), r.vw); !wok {
					w = r.vw
				}
			}
			if !hok {
				if h, hok = rr.length(svgAttr(ref, "height"), r.vh); !hok {
					h = r.vh
				}
			}
			if ref.Data == "svg" {
				rx, _ := rr.length(svgAttr(ref, "x"), r.vw)
				ry, _ := rr.length(svgAttr(ref, "y"), r.vh)
				um = um.mul(svgMatrix{1, 0, 0, 1, rx, ry})
			}
			rr.vw, rr.vh = r.vw, r.vh
			rr.used++
			rr.viewport(ref, um, w, h, rr.style(ref, st), depth)
			rr.used--
			return
		}
		rr.used++
		rr.element(ref, um, st, depth+1)
		rr.used--
		return
	}
	var p svgPath
	switch n.Data {
	case "path":
		p = parsePathData(svgAttr(n, "d"))
	case "rect":
		x, _ := svgLen(svgAttr(n, "x"))
		y, _ := svgLen(svgAttr(n, "y"))
		w, _ := svgLen(svgAttr(n, "width"))
		h, _ := svgLen(svgAttr(n, "height"))
		if w <= 0 || h <= 0 {
			return
		}
		rx, rxok := svgLen(svgAttr(n, "rx"))
		ry, ryok := svgLen(svgAttr(n, "ry"))
		if rxok && !ryok {
			ry = rx
		} else if ryok && !rxok {
			rx = ry
		}
		rx, ry = math.Min(rx, w/2), math.Min(ry, h/2)
		p.roundRect(x, y, w, h, rx, ry)
	case "circle":
		cx, _ := svgLen(svgAttr(n, "cx"))
		cy, _ := svgLen(svgAttr(n, "cy"))
		rr, _ := svgLen(svgAttr(n, "r"))
		if rr <= 0 {
			return
		}
		p.ellipse(cx, cy, rr, rr)
	case "ellipse":
		cx, _ := svgLen(svgAttr(n, "cx"))
		cy, _ := svgLen(svgAttr(n, "cy"))
		rx, _ := svgLen(svgAttr(n, "rx"))
		ry, _ := svgLen(svgAttr(n, "ry"))
		if rx <= 0 || ry <= 0 {
			return
		}
		p.ellipse(cx, cy, rx, ry)
	case "line":
		x1, _ := svgLen(svgAttr(n, "x1"))
		y1, _ := svgLen(svgAttr(n, "y1"))
		x2, _ := svgLen(svgAttr(n, "x2"))
		y2, _ := svgLen(svgAttr(n, "y2"))
		p.moveTo(x1, y1)
		p.lineTo(x2, y2)
		st.hasFill = false
	case "polyline", "polygon":
		nums := svgNumbers(svgAttr(n, "points"))
		for i := 0; i+1 < len(nums); i += 2 {
			if i == 0 {
				p.moveTo(nums[i], nums[i+1])
			} else {
				p.lineTo(nums[i], nums[i+1])
			}
		}
		if n.Data == "polygon" {
			p.close()
		}
	case "image":
		return
	default:
		r.children(n, m, st, depth+1)
		return
	}
	if len(p.subs) == 0 {
		return
	}
	if st.hasFill && st.fill.A > 0 {
		c := st.fill
		c.A = uint8(math.Round(float64(c.A) * st.fillOp * st.opacity))
		r.fill(p.transform(m), c, st.evenOdd)
	}
	if st.hasStrk && st.stroke.A > 0 && st.strokeW > 0 {
		c := st.stroke
		c.A = uint8(math.Round(float64(c.A) * st.strokeOp * st.opacity))
		r.fill(p.transform(m).stroke(st.strokeW*m.scale(), st.capRound || st.joinRnd), c, false)
	}
}

// style applies an element's presentation properties to the inherited
// state.
func (r *svgRenderer) style(n *html.Node, st svgState) svgState {
	if r.s.Color != nil && r.used == 0 {
		st.color = r.s.Color(n)
	} else if v := r.prop(n, "color"); v != "" {
		if c, ok := r.parseColor(v, st.color); ok {
			st.color = c
		}
	}
	paintProp := func(name string, cur color.NRGBA, has bool) (color.NRGBA, bool) {
		v := strings.TrimSpace(r.prop(n, name))
		switch {
		case v == "" || v == "inherit":
			return cur, has
		case v == "none" || v == "transparent":
			return color.NRGBA{}, false
		case strings.HasPrefix(v, "url("):
			if c, ok := r.gradientColor(v); ok {
				return c, true
			}
			// a fallback color after the url
			if i := strings.IndexByte(v, ')'); i > 0 {
				if c, ok := r.parseColor(strings.TrimSpace(v[i+1:]), st.color); ok {
					return c, true
				}
			}
			return cur, has
		}
		if c, ok := r.parseColor(v, st.color); ok {
			return c, true
		}
		return cur, has
	}
	st.fill, st.hasFill = paintProp("fill", st.fill, st.hasFill)
	st.stroke, st.hasStrk = paintProp("stroke", st.stroke, st.hasStrk)
	num := func(name string, cur float64) float64 {
		v := strings.TrimSpace(r.prop(n, name))
		if v == "" || v == "inherit" {
			return cur
		}
		if strings.HasSuffix(v, "%") {
			if f, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64); err == nil {
				return f / 100
			}
		}
		if f, ok := svgLen(v); ok {
			return f
		}
		return cur
	}
	st.fillOp = math.Max(0, math.Min(1, num("fill-opacity", st.fillOp)))
	st.strokeOp = math.Max(0, math.Min(1, num("stroke-opacity", st.strokeOp)))
	st.strokeW = math.Max(0, num("stroke-width", st.strokeW))
	if op := num("opacity", 1); op < 1 {
		st.opacity *= math.Max(0, op)
	}
	if v := r.prop(n, "fill-rule"); v != "" {
		st.evenOdd = strings.TrimSpace(v) == "evenodd"
	}
	if v := r.prop(n, "stroke-linecap"); v != "" {
		st.capRound = strings.TrimSpace(v) == "round"
	}
	if v := r.prop(n, "stroke-linejoin"); v != "" {
		st.joinRnd = strings.TrimSpace(v) == "round"
	}
	if strings.TrimSpace(r.prop(n, "visibility")) == "hidden" {
		st.hasFill, st.hasStrk = false, false
	}
	return st
}

// gradientColor returns the first stop color of a referenced gradient.
func (r *svgRenderer) gradientColor(v string) (color.NRGBA, bool) {
	i, j := strings.IndexByte(v, '#'), strings.IndexByte(v, ')')
	if i < 0 || j < i {
		return color.NRGBA{}, false
	}
	id := strings.Trim(v[i+1:j], `"' `)
	g := r.s.ids[id]
	for depth := 0; g != nil && depth < 4; depth++ {
		for c := g.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.Data == "stop" {
				sc := r.prop(c, "stop-color")
				if sc == "" {
					sc = "black"
				}
				col, ok := r.parseColor(sc, color.NRGBA{A: 255})
				if !ok {
					return color.NRGBA{}, false
				}
				if op, ok := svgLen(r.prop(c, "stop-opacity")); ok {
					col.A = uint8(math.Round(float64(col.A) * math.Max(0, math.Min(1, op))))
				}
				return col, true
			}
		}
		href := svgAttr(g, "href")
		if href == "" {
			href = attrNS(g, "xlink", "href")
		}
		if !strings.HasPrefix(href, "#") {
			break
		}
		g = r.s.ids[href[1:]]
	}
	return color.NRGBA{}, false
}

// fill rasterizes a path (pixel coordinates) in a color.
func (r *svgRenderer) fill(p svgPath, c color.NRGBA, evenOdd bool) {
	if c.A == 0 || len(p.subs) == 0 {
		return
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, sp := range p.subs {
		for _, pt := range sp.pts {
			minX, minY = math.Min(minX, pt[0]), math.Min(minY, pt[1])
			maxX, maxY = math.Max(maxX, pt[0]), math.Max(maxY, pt[1])
		}
	}
	b := image.Rect(int(math.Floor(minX)), int(math.Floor(minY)), int(math.Ceil(maxX)), int(math.Ceil(maxY))).Intersect(r.dst.Bounds())
	if b.Empty() {
		return
	}
	if evenOdd && len(p.subs) > 1 {
		// even-odd: rasterize each subpath alone and xor the coverage
		acc := image.NewAlpha(b)
		for _, sp := range p.subs {
			m := image.NewAlpha(b)
			r.raster(svgPath{subs: []svgSub{sp}}, b, m)
			for i := range acc.Pix {
				a, x := int(acc.Pix[i]), int(m.Pix[i])
				acc.Pix[i] = uint8(a + x - 2*a*x/255)
			}
		}
		draw.DrawMask(r.dst, b, image.NewUniform(c), image.Point{}, acc, b.Min, draw.Over)
		return
	}
	m := image.NewAlpha(b)
	r.raster(p, b, m)
	draw.DrawMask(r.dst, b, image.NewUniform(c), image.Point{}, m, b.Min, draw.Over)
}

func (r *svgRenderer) raster(p svgPath, b image.Rectangle, m *image.Alpha) {
	z := &r.z
	z.Reset(b.Dx(), b.Dy())
	ox, oy := float64(b.Min.X), float64(b.Min.Y)
	for _, sp := range p.subs {
		if len(sp.pts) < 2 {
			continue
		}
		z.MoveTo(float32(sp.pts[0][0]-ox), float32(sp.pts[0][1]-oy))
		for _, pt := range sp.pts[1:] {
			z.LineTo(float32(pt[0]-ox), float32(pt[1]-oy))
		}
		z.ClosePath()
	}
	z.DrawOp = draw.Src
	z.Draw(m, b, image.Opaque, image.Point{})
}

// svgPath is a path flattened into polylines (user or pixel units).
type svgPath struct{ subs []svgSub }

type svgSub struct {
	pts    [][2]float64
	closed bool
}

func (p *svgPath) cur() *svgSub {
	if len(p.subs) == 0 {
		p.subs = append(p.subs, svgSub{pts: [][2]float64{{0, 0}}})
	}
	return &p.subs[len(p.subs)-1]
}

func (p *svgPath) moveTo(x, y float64) {
	p.subs = append(p.subs, svgSub{pts: [][2]float64{{x, y}}})
}

func (p *svgPath) lineTo(x, y float64) {
	s := p.cur()
	s.pts = append(s.pts, [2]float64{x, y})
}

func (p *svgPath) close() {
	s := p.cur()
	s.closed = true
	start := s.pts[0]
	// a new subpath continues from the start point
	p.subs = append(p.subs, svgSub{pts: [][2]float64{start}})
}

func (p *svgPath) pen() (float64, float64) {
	s := p.cur()
	pt := s.pts[len(s.pts)-1]
	return pt[0], pt[1]
}

const svgSteps = 12

func (p *svgPath) cubicTo(x1, y1, x2, y2, x, y float64) {
	x0, y0 := p.pen()
	for i := 1; i <= svgSteps; i++ {
		t := float64(i) / svgSteps
		u := 1 - t
		p.lineTo(u*u*u*x0+3*u*u*t*x1+3*u*t*t*x2+t*t*t*x, u*u*u*y0+3*u*u*t*y1+3*u*t*t*y2+t*t*t*y)
	}
}

func (p *svgPath) quadTo(x1, y1, x, y float64) {
	x0, y0 := p.pen()
	for i := 1; i <= svgSteps; i++ {
		t := float64(i) / svgSteps
		u := 1 - t
		p.lineTo(u*u*x0+2*u*t*x1+t*t*x, u*u*y0+2*u*t*y1+t*t*y)
	}
}

// arcTo adds an elliptical arc (SVG endpoint parameterization).
func (p *svgPath) arcTo(rx, ry, rot float64, large, sweep bool, x, y float64) {
	x0, y0 := p.pen()
	if rx == 0 || ry == 0 || x0 == x && y0 == y {
		p.lineTo(x, y)
		return
	}
	rx, ry = math.Abs(rx), math.Abs(ry)
	phi := rot * math.Pi / 180
	cos, sin := math.Cos(phi), math.Sin(phi)
	dx, dy := (x0-x)/2, (y0-y)/2
	x1 := cos*dx + sin*dy
	y1 := -sin*dx + cos*dy
	lambda := x1*x1/(rx*rx) + y1*y1/(ry*ry)
	if lambda > 1 {
		s := math.Sqrt(lambda)
		rx, ry = rx*s, ry*s
	}
	num := rx*rx*ry*ry - rx*rx*y1*y1 - ry*ry*x1*x1
	den := rx*rx*y1*y1 + ry*ry*x1*x1
	coef := 0.0
	if den != 0 && num > 0 {
		coef = math.Sqrt(num / den)
	}
	if large == sweep {
		coef = -coef
	}
	cxp, cyp := coef*rx*y1/ry, -coef*ry*x1/rx
	cx := cos*cxp - sin*cyp + (x0+x)/2
	cy := sin*cxp + cos*cyp + (y0+y)/2
	ang := func(ux, uy, vx, vy float64) float64 {
		a := math.Atan2(ux*vy-uy*vx, ux*vx+uy*vy)
		return a
	}
	t1 := ang(1, 0, (x1-cxp)/rx, (y1-cyp)/ry)
	dt := ang((x1-cxp)/rx, (y1-cyp)/ry, (-x1-cxp)/rx, (-y1-cyp)/ry)
	if !sweep && dt > 0 {
		dt -= 2 * math.Pi
	} else if sweep && dt < 0 {
		dt += 2 * math.Pi
	}
	steps := int(math.Ceil(math.Abs(dt) / (math.Pi / 16)))
	steps = max(steps, 2)
	for i := 1; i <= steps; i++ {
		t := t1 + dt*float64(i)/float64(steps)
		ex, ey := rx*math.Cos(t), ry*math.Sin(t)
		p.lineTo(cos*ex-sin*ey+cx, sin*ex+cos*ey+cy)
	}
}

func (p *svgPath) ellipse(cx, cy, rx, ry float64) {
	const n = 48
	for i := 0; i <= n; i++ {
		a := 2 * math.Pi * float64(i) / n
		x, y := cx+rx*math.Cos(a), cy+ry*math.Sin(a)
		if i == 0 {
			p.moveTo(x, y)
		} else {
			p.lineTo(x, y)
		}
	}
	p.close()
}

func (p *svgPath) roundRect(x, y, w, h, rx, ry float64) {
	if rx <= 0 || ry <= 0 {
		p.moveTo(x, y)
		p.lineTo(x+w, y)
		p.lineTo(x+w, y+h)
		p.lineTo(x, y+h)
		p.close()
		return
	}
	p.moveTo(x+rx, y)
	p.lineTo(x+w-rx, y)
	p.arcTo(rx, ry, 0, false, true, x+w, y+ry)
	p.lineTo(x+w, y+h-ry)
	p.arcTo(rx, ry, 0, false, true, x+w-rx, y+h)
	p.lineTo(x+rx, y+h)
	p.arcTo(rx, ry, 0, false, true, x, y+h-ry)
	p.lineTo(x, y+ry)
	p.arcTo(rx, ry, 0, false, true, x+rx, y)
	p.close()
}

func (p svgPath) transform(m svgMatrix) svgPath {
	out := svgPath{subs: make([]svgSub, 0, len(p.subs))}
	for _, s := range p.subs {
		if len(s.pts) < 2 {
			continue
		}
		ns := svgSub{pts: make([][2]float64, len(s.pts)), closed: s.closed}
		for i, pt := range s.pts {
			x, y := m.apply(pt[0], pt[1])
			ns.pts[i] = [2]float64{x, y}
		}
		out.subs = append(out.subs, ns)
	}
	return out
}

// stroke returns the outline of a path's stroke of width w: a quad per
// segment and a disc (round joins and caps) or square per vertex, all
// wound the same way so that they unite.
func (p svgPath) stroke(w float64, round bool) svgPath {
	var out svgPath
	hw := w / 2
	add := func(pts [][2]float64) {
		// make every polygon wind the same way
		area := 0.0
		for i := range pts {
			j := (i + 1) % len(pts)
			area += pts[i][0]*pts[j][1] - pts[j][0]*pts[i][1]
		}
		if area < 0 {
			for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
				pts[i], pts[j] = pts[j], pts[i]
			}
		}
		out.subs = append(out.subs, svgSub{pts: pts, closed: true})
	}
	disc := func(x, y float64) {
		n := 12
		if hw > 4 {
			n = 24
		}
		pts := make([][2]float64, n)
		for i := range pts {
			a := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = [2]float64{x + hw*math.Cos(a), y + hw*math.Sin(a)}
		}
		add(pts)
	}
	for _, s := range p.subs {
		pts := s.pts
		if s.closed && len(pts) > 1 {
			pts = append(pts[:len(pts):len(pts)], pts[0])
		}
		for i := 0; i+1 < len(pts); i++ {
			x0, y0, x1, y1 := pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1]
			dx, dy := x1-x0, y1-y0
			l := math.Hypot(dx, dy)
			if l == 0 {
				continue
			}
			nx, ny := -dy/l*hw, dx/l*hw
			add([][2]float64{{x0 + nx, y0 + ny}, {x1 + nx, y1 + ny}, {x1 - nx, y1 - ny}, {x0 - nx, y0 - ny}})
			// joins
			if i+1 < len(pts)-1 || s.closed {
				if round || hw < 1.5 {
					disc(x1, y1)
				} else {
					// a miter-ish join: the next segment's start square
					disc(x1, y1)
				}
			}
		}
		if round && !s.closed && len(pts) > 0 {
			disc(pts[0][0], pts[0][1])
			disc(pts[len(pts)-1][0], pts[len(pts)-1][1])
		}
	}
	return out
}

// parsePathData parses SVG path data.
func parsePathData(d string) svgPath {
	var p svgPath
	toks := pathTokens(d)
	var cmd byte
	var cx, cy, sx, sy float64 // current point, subpath start
	var lcx, lcy float64       // last control point
	var lastCmd byte
	i := 0
	num := func() (float64, bool) {
		if i >= len(toks) || toks[i].cmd != 0 {
			return 0, false
		}
		i++
		return toks[i-1].num, true
	}
	flag := func() (bool, bool) {
		v, ok := num()
		return v != 0, ok
	}
	for i < len(toks) {
		if toks[i].cmd != 0 {
			cmd = toks[i].cmd
			i++
			if cmd == 'Z' || cmd == 'z' {
				p.close()
				cx, cy = sx, sy
				lastCmd = cmd
				continue
			}
		} else if cmd == 0 {
			i++
			continue
		}
		rel := cmd >= 'a'
		ox, oy := 0.0, 0.0
		if rel {
			ox, oy = cx, cy
		}
		switch cmd | 0x20 {
		case 'm':
			x, ok1 := num()
			y, ok2 := num()
			if !ok1 || !ok2 {
				return p
			}
			cx, cy = ox+x, oy+y
			sx, sy = cx, cy
			p.moveTo(cx, cy)
			// further pairs are line-tos
			if rel {
				cmd = 'l'
			} else {
				cmd = 'L'
			}
		case 'l':
			x, ok1 := num()
			y, ok2 := num()
			if !ok1 || !ok2 {
				return p
			}
			cx, cy = ox+x, oy+y
			p.lineTo(cx, cy)
		case 'h':
			x, ok := num()
			if !ok {
				return p
			}
			cx = ox + x
			p.lineTo(cx, cy)
		case 'v':
			y, ok := num()
			if !ok {
				return p
			}
			cy = oy + y
			p.lineTo(cx, cy)
		case 'c':
			var v [6]float64
			for k := range v {
				f, ok := num()
				if !ok {
					return p
				}
				v[k] = f
			}
			p.cubicTo(ox+v[0], oy+v[1], ox+v[2], oy+v[3], ox+v[4], oy+v[5])
			lcx, lcy = ox+v[2], oy+v[3]
			cx, cy = ox+v[4], oy+v[5]
		case 's':
			var v [4]float64
			for k := range v {
				f, ok := num()
				if !ok {
					return p
				}
				v[k] = f
			}
			x1, y1 := cx, cy
			if lastCmd|0x20 == 'c' || lastCmd|0x20 == 's' {
				x1, y1 = 2*cx-lcx, 2*cy-lcy
			}
			p.cubicTo(x1, y1, ox+v[0], oy+v[1], ox+v[2], oy+v[3])
			lcx, lcy = ox+v[0], oy+v[1]
			cx, cy = ox+v[2], oy+v[3]
		case 'q':
			var v [4]float64
			for k := range v {
				f, ok := num()
				if !ok {
					return p
				}
				v[k] = f
			}
			p.quadTo(ox+v[0], oy+v[1], ox+v[2], oy+v[3])
			lcx, lcy = ox+v[0], oy+v[1]
			cx, cy = ox+v[2], oy+v[3]
		case 't':
			x, ok1 := num()
			y, ok2 := num()
			if !ok1 || !ok2 {
				return p
			}
			x1, y1 := cx, cy
			if lastCmd|0x20 == 'q' || lastCmd|0x20 == 't' {
				x1, y1 = 2*cx-lcx, 2*cy-lcy
			}
			p.quadTo(x1, y1, ox+x, oy+y)
			lcx, lcy = x1, y1
			cx, cy = ox+x, oy+y
		case 'a':
			rx, ok1 := num()
			ry, ok2 := num()
			rot, ok3 := num()
			large, ok4 := flag()
			sweep, ok5 := flag()
			x, ok6 := num()
			y, ok7 := num()
			if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) {
				return p
			}
			p.arcTo(rx, ry, rot, large, sweep, ox+x, oy+y)
			cx, cy = ox+x, oy+y
		default:
			return p
		}
		lastCmd = cmd
	}
	return p
}

type pathTok struct {
	cmd byte
	num float64
}

// pathTokens splits path data into commands and numbers ("1.5.5" is two
// numbers; the flags of an arc are one character each, so they may be
// written without separators: "a1 1 0 001.03 1.71").
func pathTokens(d string) []pathTok {
	var out []pathTok
	i := 0
	arc, arg := false, 0 // in an arc command, at its arg-th number
	for i < len(d) {
		ch := d[i]
		switch {
		case ch == ' ' || ch == ',' || ch == '\t' || ch == '\n' || ch == '\r':
			i++
		case strings.IndexByte("MmLlHhVvCcSsQqTtAaZz", ch) >= 0:
			out = append(out, pathTok{cmd: ch})
			arc, arg = ch == 'a' || ch == 'A', 0
			i++
		case arc && (arg%7 == 3 || arg%7 == 4) && (ch == '0' || ch == '1'):
			out = append(out, pathTok{num: float64(ch - '0')})
			arg++
			i++
		default:
			j := i
			if j < len(d) && (d[j] == '+' || d[j] == '-') {
				j++
			}
			dot, digits := false, false
			for j < len(d) {
				c := d[j]
				if c >= '0' && c <= '9' {
					digits = true
					j++
				} else if c == '.' && !dot {
					dot = true
					j++
				} else {
					break
				}
			}
			if j < len(d) && (d[j] == 'e' || d[j] == 'E') && digits {
				k := j + 1
				if k < len(d) && (d[k] == '+' || d[k] == '-') {
					k++
				}
				if k < len(d) && d[k] >= '0' && d[k] <= '9' {
					j = k
					for j < len(d) && d[j] >= '0' && d[j] <= '9' {
						j++
					}
				}
			}
			if !digits {
				i++
				continue
			}
			f, err := strconv.ParseFloat(d[i:j], 64)
			if err == nil {
				out = append(out, pathTok{num: f})
				arg++
			}
			i = j
		}
	}
	return out
}

// parseTransform parses an SVG transform list.
func parseTransform(t string) svgMatrix {
	m := svgIdentity
	for t = strings.TrimSpace(t); t != ""; t = strings.TrimSpace(t) {
		open := strings.IndexByte(t, '(')
		cl := strings.IndexByte(t, ')')
		if open < 0 || cl < open {
			break
		}
		name := strings.TrimSpace(strings.Trim(t[:open], ", "))
		args := svgNumbers(t[open+1 : cl])
		t = t[cl+1:]
		arg := func(i int, def float64) float64 {
			if i < len(args) {
				return args[i]
			}
			return def
		}
		switch name {
		case "matrix":
			if len(args) == 6 {
				m = m.mul(svgMatrix{args[0], args[1], args[2], args[3], args[4], args[5]})
			}
		case "translate":
			m = m.mul(svgMatrix{1, 0, 0, 1, arg(0, 0), arg(1, 0)})
		case "scale":
			sx := arg(0, 1)
			m = m.mul(svgMatrix{sx, 0, 0, arg(1, sx), 0, 0})
		case "rotate":
			a := arg(0, 0) * math.Pi / 180
			cx, cy := arg(1, 0), arg(2, 0)
			c, s := math.Cos(a), math.Sin(a)
			m = m.mul(svgMatrix{1, 0, 0, 1, cx, cy}).mul(svgMatrix{c, s, -s, c, 0, 0}).mul(svgMatrix{1, 0, 0, 1, -cx, -cy})
		case "skewX":
			m = m.mul(svgMatrix{1, 0, math.Tan(arg(0, 0) * math.Pi / 180), 1, 0, 0})
		case "skewY":
			m = m.mul(svgMatrix{1, math.Tan(arg(0, 0) * math.Pi / 180), 0, 1, 0, 0})
		}
	}
	return m
}

func svgNumbers(s string) []float64 {
	var out []float64
	for _, t := range pathTokens(s) {
		if t.cmd == 0 {
			out = append(out, t.num)
		}
	}
	return out
}

func svgAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func attrNS(n *html.Node, ns, key string) string {
	for _, a := range n.Attr {
		if a.Key == key && (a.Namespace == ns || a.Namespace == "http://www.w3.org/1999/xlink") {
			return a.Val
		}
		if a.Namespace == "" && a.Key == ns+":"+key {
			return a.Val
		}
	}
	return ""
}

// viewport renders the children of an <svg> or <symbol> as a new viewport
// of w×h user units at m, mapping its viewBox (with preserveAspectRatio)
// onto it.
func (r *svgRenderer) viewport(n *html.Node, m svgMatrix, w, h float64, st svgState, depth int) {
	if w <= 0 || h <= 0 {
		return
	}
	inner := m.mul(r.s.viewportTransform(n, w, h))
	vw, vh := r.vw, r.vh
	r.vw, r.vh = w, h
	if vb, ok := svgViewBox(svgAttr(n, "viewBox")); ok && vb[2] > 0 && vb[3] > 0 {
		r.vw, r.vh = vb[2], vb[3]
	}
	r.children(n, inner, st, depth+1)
	r.vw, r.vh = vw, vh
}

// length parses a length in user units, a percentage of ref.
func (r *svgRenderer) length(s string, ref float64) (float64, bool) {
	if p, ok := strings.CutSuffix(strings.TrimSpace(s), "%"); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f * ref / 100, true
	}
	return svgLen(s)
}

// svgLen parses a length in user units (px; em as 16px; % unsupported).
func svgLen(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	mul := 1.0
	for _, u := range []struct {
		suf string
		f   float64
	}{{"px", 1}, {"pt", 4.0 / 3}, {"em", 16}, {"rem", 16}, {"mm", 96 / 25.4}, {"cm", 96 / 2.54}, {"in", 96}} {
		if strings.HasSuffix(s, u.suf) {
			s, mul = strings.TrimSuffix(s, u.suf), u.f
			break
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f * mul, true
}

func svgViewBox(s string) ([4]float64, bool) {
	n := svgNumbers(s)
	if len(n) != 4 || n[2] <= 0 || n[3] <= 0 {
		return [4]float64{}, false
	}
	return [4]float64{n[0], n[1], n[2], n[3]}, true
}

// parseColor parses a color with the SVG's ParseColor, else parseSVGColor.
func (r *svgRenderer) parseColor(v string, current color.NRGBA) (color.NRGBA, bool) {
	if r.s.ParseColor != nil {
		if c, ok := r.s.ParseColor(v, current); ok {
			return c, true
		}
	}
	return parseSVGColor(v, current)
}

// parseSVGColor parses a color: #rgb, #rrggbb(aa), rgb()/rgba(), named,
// currentColor.
func parseSVGColor(v string, current color.NRGBA) (color.NRGBA, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if i := strings.Index(v, "!important"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	switch v {
	case "currentcolor":
		return current, true
	case "transparent":
		return color.NRGBA{}, true
	}
	if strings.HasPrefix(v, "#") {
		h := v[1:]
		if len(h) == 3 || len(h) == 4 {
			var b strings.Builder
			for _, c := range h {
				b.WriteRune(c)
				b.WriteRune(c)
			}
			h = b.String()
		}
		if len(h) != 6 && len(h) != 8 {
			return color.NRGBA{}, false
		}
		x, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return color.NRGBA{}, false
		}
		if len(h) == 6 {
			return color.NRGBA{uint8(x >> 16), uint8(x >> 8), uint8(x), 255}, true
		}
		return color.NRGBA{uint8(x >> 24), uint8(x >> 16), uint8(x >> 8), uint8(x)}, true
	}
	if strings.HasPrefix(v, "rgb") {
		i, j := strings.IndexByte(v, '('), strings.LastIndexByte(v, ')')
		if i < 0 || j < i {
			return color.NRGBA{}, false
		}
		parts := strings.FieldsFunc(v[i+1:j], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
		if len(parts) < 3 {
			return color.NRGBA{}, false
		}
		var c [4]float64
		c[3] = 1
		for k := 0; k < len(parts) && k < 4; k++ {
			p := parts[k]
			pct := strings.HasSuffix(p, "%")
			f, err := strconv.ParseFloat(strings.TrimSuffix(p, "%"), 64)
			if err != nil {
				return color.NRGBA{}, false
			}
			if k < 3 && pct {
				f = f * 255 / 100
			}
			if k == 3 && pct {
				f /= 100
			}
			c[k] = f
		}
		cl := func(f float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Round(f)))) }
		return color.NRGBA{cl(c[0]), cl(c[1]), cl(c[2]), cl(c[3] * 255)}, true
	}
	if rgb, ok := svgNamedColors[v]; ok {
		return color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255}, true
	}
	return color.NRGBA{}, false
}

var svgNamedColors = map[string]uint32{
	"black": 0x000000, "white": 0xffffff, "red": 0xff0000, "green": 0x008000, "blue": 0x0000ff, "yellow": 0xffff00,
	"gray": 0x808080, "grey": 0x808080, "silver": 0xc0c0c0, "maroon": 0x800000, "purple": 0x800080, "fuchsia": 0xff00ff,
	"lime": 0x00ff00, "olive": 0x808000, "navy": 0x000080, "teal": 0x008080, "aqua": 0x00ffff, "orange": 0xffa500,
	"darkgray": 0xa9a9a9, "darkgrey": 0xa9a9a9, "lightgray": 0xd3d3d3, "lightgrey": 0xd3d3d3, "dimgray": 0x696969,
	"whitesmoke": 0xf5f5f5, "gainsboro": 0xdcdcdc, "darkred": 0x8b0000, "darkblue": 0x00008b, "darkgreen": 0x006400,
	"cornflowerblue": 0x6495ed, "steelblue": 0x4682b4, "royalblue": 0x4169e1, "dodgerblue": 0x1e90ff, "crimson": 0xdc143c,
	"gold": 0xffd700, "pink": 0xffc0cb, "brown": 0xa52a2a, "tomato": 0xff6347, "coral": 0xff7f50, "skyblue": 0x87ceeb,
}

// svgRule is a simple style sheet rule: selectors of a tag, .class or
// #id (one compound, no combinators).
type svgRule struct {
	sels  []string
	decls string
}

func (r svgRule) matches(n *html.Node) bool {
	for _, s := range r.sels {
		if svgSimpleMatch(n, s) {
			return true
		}
	}
	return false
}

func svgSimpleMatch(n *html.Node, sel string) bool {
	if sel == "" || strings.ContainsAny(sel, " >+~[:") {
		return false
	}
	// split into tag, #id and .class parts
	i := 0
	for i < len(sel) && sel[i] != '.' && sel[i] != '#' {
		i++
	}
	if tag := sel[:i]; tag != "" && tag != "*" && !strings.EqualFold(tag, n.Data) {
		return false
	}
	rest := sel[i:]
	for rest != "" {
		kind := rest[0]
		j := 1
		for j < len(rest) && rest[j] != '.' && rest[j] != '#' {
			j++
		}
		name := rest[1:j]
		rest = rest[j:]
		switch kind {
		case '#':
			if svgAttr(n, "id") != name {
				return false
			}
		case '.':
			found := false
			for _, c := range strings.Fields(svgAttr(n, "class")) {
				if c == name {
					found = true
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

func parseSVGStyles(root *html.Node) []svgRule {
	var rules []svgRule
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && (n.Data == "style" || n.DataAtom == atom.Style) {
			var sb strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					sb.WriteString(c.Data)
				}
			}
			css := sb.String()
			for {
				if k := strings.Index(css, "/*"); k >= 0 {
					if e := strings.Index(css[k+2:], "*/"); e >= 0 {
						css = css[:k] + css[k+2+e+2:]
						continue
					}
				}
				break
			}
			for css != "" {
				open := strings.IndexByte(css, '{')
				cl := strings.IndexByte(css, '}')
				if open < 0 || cl < open {
					break
				}
				var sels []string
				for _, s := range strings.Split(css[:open], ",") {
					sels = append(sels, strings.TrimSpace(s))
				}
				rules = append(rules, svgRule{sels: sels, decls: css[open+1 : cl]})
				css = css[cl+1:]
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return rules
}

// styleDecl returns the value of a property in a declaration list.
func styleDecl(decls, name string) string {
	val := ""
	for _, d := range strings.Split(decls, ";") {
		k, v, ok := strings.Cut(d, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), name) {
			val = strings.TrimSpace(v)
		}
	}
	return val
}
