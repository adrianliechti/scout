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

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/layout"
)

// An SVG document paints in two steps: its elements, styles and references
// make a scene (svgscene.go), whose nodes have all they need to paint at
// any size (svgpaint.go).

// SVG is an SVG document or inline <svg> element to render.
type SVG struct {
	Root *html.Node
	// W and H are the intrinsic size in CSS px (0: from the root's
	// width/height or viewBox, default 300×150).
	W, H float64
	// Props calls f with the SVG properties that apply to an element and
	// their cascaded values, each once, without those it inherits; nil
	// reads presentation attributes, <style> rules and style attributes.
	Props func(n *html.Node, f func(name, value string))
	// Look returns the style layout gives an element, for its font,
	// transform, clip-path shape, and filter functions; nil: none.
	Look func(n *html.Node) *layout.Style
	// Length resolves a CSS length of an element the renderer can't (in
	// rem, vw or calc()), a percentage being of full; nil: none.
	Length func(n *html.Node, v string, full float64) (float64, bool)
	// Image returns the image an <image> shows, nil for none yet; nil
	// decodes data URLs.
	Image func(n *html.Node, href string) image.Image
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
	// ByID resolves a local reference ("#icon") in the document Root is in:
	// an inline <svg> may use a symbol of another <svg> of its HTML
	// document (an icon sprite), and the first of two with an id counts.
	// nil: only Root's own elements.
	ByID func(id string) *html.Node
	// Laid tells whether an element ByID returned is laid out: a gradient,
	// pattern, clip path, mask or marker in what isn't displayed doesn't
	// work. nil: all are.
	Laid func(n *html.Node) bool
	// Foreign says that the content of <foreignObject>s is shown by others:
	// a <switch> may choose one. Over are those that something that follows
	// is painted over, in tree order (Slice).
	Foreign bool
	Over    []*html.Node
	// Overflow is the area an inline SVG can paint beyond its viewport,
	// including the viewport, in CSS px. Zero keeps the viewport clip.
	Overflow layout.Rect
	// Raster, if not nil, renders a slice of the image (0 if it has only
	// one) in place of Root and the callbacks: it returns renderings made
	// before, for painters that run while the page changes the document and
	// its styles.
	Raster func(slice, w, h int) *image.RGBA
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
	view  *html.Node // a <view> selected by the image URL's fragment

	mu             sync.Mutex
	built          *svgNode // the scene, at a viewport of builtW×builtH
	builtW, builtH float64
	back           color.NRGBA // the background of a document's root

	parts          map[*html.Node]*SVGPart // at a viewport of partsW×partsH
	partsW, partsH float64
	hits           bool // built is for hit tests

	slices   []*SVG // (Slice)
	of       *SVG   // the SVG it is a slice of
	measured *SVG   // source of the scene used to measure visible overflow
	slice    int
}

// Locked returns an SVG of the same document whose callbacks hold mu, for
// painters that render it, or other images of its page, at once: the
// callbacks read the page's styles.
func (s *SVG) Locked(mu sync.Locker) *SVG {
	l := &SVG{Root: s.Root, W: s.W, H: s.H, view: s.view, ParseColor: s.ParseColor, Foreign: s.Foreign, Over: s.Over, Overflow: s.Overflow, Raster: s.Raster, Sig: s.Sig, SigOf: s.SigOf}
	if s.of == nil && s.Props != nil && s.Overflow != (layout.Rect{}) {
		l.measured = s
	}
	if f := s.Props; f != nil {
		l.Props = func(n *html.Node, g func(name, value string)) {
			mu.Lock()
			defer mu.Unlock()
			f(n, g)
		}
	}
	if f := s.Look; f != nil {
		l.Look = func(n *html.Node) *layout.Style {
			mu.Lock()
			defer mu.Unlock()
			return f(n)
		}
	}
	if f := s.Length; f != nil {
		l.Length = func(n *html.Node, v string, full float64) (float64, bool) {
			mu.Lock()
			defer mu.Unlock()
			return f(n, v, full)
		}
	}
	if f := s.Image; f != nil {
		l.Image = func(n *html.Node, href string) image.Image {
			mu.Lock()
			defer mu.Unlock()
			return f(n, href)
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
	if f := s.Laid; f != nil {
		l.Laid = func(n *html.Node) bool {
			mu.Lock()
			defer mu.Unlock()
			return f(n)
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
		if s.Props == nil && s.rules == nil {
			s.rules = parseSVGStyles(s.Root)
		}
		if s.ids != nil {
			return
		}
		s.ids = map[string]*html.Node{}
		if s.ByID != nil {
			return // (which knows those of Root too)
		}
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
	return ParseSVGView(data, "")
}

// ParseSVGView parses an SVG image with the decoded fragment of its URL.
// A <view> selects a viewport on the drawing. The whole document still
// paints, including elements outside the <view> and the root's styles.
func ParseSVGView(data []byte, fragment string) *SVG {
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
	if fragment != "" {
		if v := s.Lookup(fragment); v != nil && v.Namespace == "svg" && v.Data == "view" {
			s.view = v
		}
	}
	s.W, s.H = s.IntrinsicSize()
	return s
}

// A view overrides only the root viewport. Nested SVGs keep their own.
func (s *SVG) viewBox(n *html.Node) ([4]float64, bool) {
	if s.view != nil && n == s.Root {
		if vb, ok := svgViewBox(svgAttr(s.view, "viewBox")); ok {
			return vb, true
		}
	}
	return svgViewBox(svgAttr(n, "viewBox"))
}

func (s *SVG) preserveAspectRatio(n *html.Node) string {
	if s.view != nil && n == s.Root {
		if a := svgAttr(s.view, "preserveAspectRatio"); a != "" {
			return a
		}
	}
	return svgAttr(n, "preserveAspectRatio")
}

// IntrinsicSize returns the size of the root: its width and height
// attributes, else its viewBox, else 300×150.
func (s *SVG) IntrinsicSize() (float64, float64) {
	if s.W > 0 && s.H > 0 {
		return s.W, s.H
	}
	w, wok := svgLen(svgAttr(s.Root, "width"))
	h, hok := svgLen(svgAttr(s.Root, "height"))
	vb, vbok := s.viewBox(s.Root)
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
	if vb, ok := s.viewBox(s.Root); ok {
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

// ShowOverflow measures an inline SVG before sharing it with painters.
// Keep the viewport as the reference for viewBox and percentage lengths.
func (s *SVG) ShowOverflow(x, y bool) {
	s.Overflow = layout.Rect{}
	if !x && !y || s.W <= 0 || s.H <= 0 {
		return
	}
	p := svgPainter{px: 1}
	r, ok := p.extent(s.scene(s.W, s.H), svgIdentity)
	if !ok {
		return
	}
	if !x {
		r.x0, r.x1 = 0, s.W
	}
	if !y {
		r.y0, r.y1 = 0, s.H
	}
	view := frect{0, 0, s.W, s.H}
	if r = r.union(view); r != view {
		s.Overflow = layout.Rect{X: r.x0, Y: r.y0, W: r.w(), H: r.h()}
	}
}

func (s *SVG) paintRect(view layout.Rect) layout.Rect {
	if s.Overflow == (layout.Rect{}) {
		return view
	}
	x, y := view.W/s.W, view.H/s.H
	r := s.Overflow
	return layout.Rect{X: view.X + x*r.X, Y: view.Y + y*r.Y, W: x * r.W, H: y * r.H}
}

// RasterBounds returns the image bounds relative to the viewport origin,
// including visible overflow. Don't let a faraway path force a huge bitmap.
func (s *SVG) RasterBounds(w, h int) image.Rectangle {
	if s.Overflow != (layout.Rect{}) {
		r := s.paintRect(layout.Rect{W: float64(w), H: float64(h)})
		b := frect{r.X, r.Y, r.X + r.W, r.Y + r.H}.out()
		if !b.Empty() && b.Dx() <= maxRaster/b.Dy() {
			return b
		}
	}
	return image.Rect(0, 0, w, h)
}

// Render renders the SVG at a w×h viewport. A standalone SVG fits its view
// to the destination. An inline SVG already has a CSS viewport.
func (s *SVG) Render(w, h int) *image.RGBA {
	if s.Root != nil && s.Props == nil {
		return s.RenderAt(w, h, float64(w), float64(h))
	}
	iw, ih := s.IntrinsicSize()
	return s.RenderAt(w, h, iw, ih)
}

// RenderAt renders the SVG laid out at cssW×cssH CSS px at a w×h viewport.
// Visible overflow extends the raster without moving the origin.
func (s *SVG) RenderAt(w, h int, cssW, cssH float64) *image.RGBA {
	if w <= 0 || h <= 0 || w > maxRaster/h {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if s.Raster != nil {
		return s.Raster(s.slice, w, h)
	}
	img := image.NewRGBA(s.RasterBounds(w, h))
	s.renderInto(img, w, h, cssW, cssH)
	return img
}

// renderInto draws a w×h viewport into a cleared raster. Visible overflow
// can extend the raster in any direction without changing the scale.
func (s *SVG) renderInto(img *image.RGBA, w, h int, cssW, cssH float64) {
	if s.Root == nil || !(cssW > 0) || !(cssH > 0) {
		return
	}
	// A scene already built for overflow needs no callbacks. Paint
	// it under its owner's lock since painting records bounding boxes.
	var n *svgNode
	if m := s.measured; m != nil {
		m.mu.Lock()
		if m.built != nil && m.builtW == cssW && m.builtH == cssH && !m.hits {
			n = m.built
			defer m.mu.Unlock()
		} else {
			m.mu.Unlock()
		}
	}
	if n == nil {
		n = s.scene(cssW, cssH)
		of := s
		if s.of != nil {
			of = s.of
		}
		of.mu.Lock()
		defer of.mu.Unlock()
	}
	if s.back.A > 0 {
		draw.Draw(img, img.Rect, image.NewUniform(s.back), image.Point{}, draw.Src)
	}
	kx, ky := float64(w)/cssW, float64(h)/cssH
	p := svgPainters.Get().(*svgPainter)
	p.px = math.Sqrt(kx * ky)
	p.node(img, n, svgMatrix{kx, 0, 0, ky, 0, 0})
	if cap(p.z.acc) <= repaintLimit {
		svgPainters.Put(p) // (not after a panic: its buffers are to be clear)
	}
}

// svgPainters are those that are done, for their buffers.
var svgPainters = sync.Pool{New: func() any { return new(svgPainter) }}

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

// parseTransform parses an SVG transform list: the identity if it isn't
// valid.
func parseTransform(t string) svgMatrix {
	m, _ := ParseSVGTransform(t)
	return m
}

// ParseSVGTransform returns the matrix (a, b, c, d, e, f) of an SVG
// transform list, the identity and false if it isn't valid.
func ParseSVGTransform(t string) (m [6]float64, ok bool) {
	const spaces = " \t\n\r\f"
	out := svgIdentity
	for t = strings.Trim(t, spaces); t != ""; {
		name, rest, _ := strings.Cut(t, "(")
		list, rest, closed := strings.Cut(rest, ")")
		args, valid := svgNumberList(list)
		if !closed || !valid {
			return svgIdentity, false
		}
		n := len(args)
		arg := func(i int, def float64) float64 {
			if i < n {
				return args[i]
			}
			return def
		}
		switch name = strings.TrimRight(name, spaces); {
		case name == "matrix" && n == 6:
			out = out.mul(svgMatrix(args))
		case name == "translate" && (n == 1 || n == 2):
			out = out.mul(svgMatrix{1, 0, 0, 1, args[0], arg(1, 0)})
		case name == "scale" && (n == 1 || n == 2):
			out = out.mul(svgMatrix{args[0], 0, 0, arg(1, args[0]), 0, 0})
		case name == "rotate" && (n == 1 || n == 3):
			s, c := math.Sincos(args[0] * math.Pi / 180)
			cx, cy := arg(1, 0), arg(2, 0)
			out = out.mul(svgMatrix{1, 0, 0, 1, cx, cy}).mul(svgMatrix{c, s, -s, c, 0, 0}).mul(svgMatrix{1, 0, 0, 1, -cx, -cy})
		case name == "skewX" && n == 1:
			out = out.mul(svgMatrix{1, 0, math.Tan(args[0] * math.Pi / 180), 1, 0, 0})
		case name == "skewY" && n == 1:
			out = out.mul(svgMatrix{1, math.Tan(args[0] * math.Pi / 180), 0, 1, 0, 0})
		default:
			return svgIdentity, false
		}
		t = strings.TrimLeft(rest, spaces)
		if next, comma := strings.CutPrefix(t, ","); comma {
			if t = strings.TrimLeft(next, spaces); t == "" {
				return svgIdentity, false
			}
		}
	}
	return out, true
}

// cssAngle returns an angle in degrees, without its unit; other values as
// they are.
func cssAngle(a string) string {
	units := [...]struct {
		name string
		deg  float64
	}{{"deg", 1}, {"turn", 360}, {"grad", .9}, {"rad", 180 / math.Pi}}
	for _, u := range units {
		if v, ok := strings.CutSuffix(a, u.name); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return strconv.FormatFloat(f*u.deg, 'g', -1, 64)
			}
		}
	}
	return a
}

// cssTransform parses the transform property of an SVG file's own style
// sheet: 2D functions, with lengths in px.
func cssTransform(t string) svgMatrix {
	m := svgIdentity
	for t = strings.TrimSpace(t); t != ""; t = strings.TrimSpace(t) {
		name, rest, ok := strings.Cut(t, "(")
		list, rest, closed := strings.Cut(rest, ")")
		if !ok || !closed {
			return svgIdentity // (none)
		}
		t = rest
		args := strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' })
		for i, a := range args {
			args[i] = cssAngle(strings.TrimSuffix(a, "px"))
		}
		name = strings.ToLower(name)
		switch arg := strings.Join(args, " "); name {
		case "translatex":
			name, list = "translate", arg
		case "translatey":
			name, list = "translate", "0 "+arg
		case "scalex":
			name, list = "scale", arg+" 1"
		case "scaley":
			name, list = "scale", "1 "+arg
		case "rotatez":
			name, list = "rotate", arg
		case "skewx":
			name, list = "skewX", arg
		case "skewy":
			name, list = "skewY", arg
		default:
			list = arg
		}
		f, ok := ParseSVGTransform(name + "(" + list + ")")
		if !ok {
			return svgIdentity
		}
		m = m.mul(f)
	}
	return m
}

// svgNumberList parses numbers with white space, a comma or nothing between
// them, false if there is something else.
func svgNumberList(s string) (out []float64, ok bool) {
	const spaces = " \t\n\r\f"
	for s = strings.Trim(s, spaces); s != ""; {
		end := numberEnd(s, 0)
		f, err := strconv.ParseFloat(s[:end], 64)
		if err != nil {
			return nil, false
		}
		out = append(out, f)
		s = strings.TrimLeft(s[end:], spaces)
		if next, comma := strings.CutPrefix(s, ","); comma && next != "" {
			s = strings.TrimLeft(next, spaces)
		}
	}
	return out, true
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
