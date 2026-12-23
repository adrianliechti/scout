package paint

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"math"
	"net/url"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// svgFilterOp is a function of a filter property: a CSS one, or an SVG
// <filter>.
type svgFilterOp struct {
	fn  layout.FilterOp
	def *svgFilter
}

type svgFilter struct {
	inBox, primsInBox bool
	rect              [4]float64
	prims             []svgPrim
	fill, stroke      svgPaint // FillPaint and StrokePaint
}

// svgPrim is a filter primitive (Filter Effects 1 §9).
type svgPrim struct {
	kind       string
	in         []string
	result     string
	sub        [4]float64
	has        [4]bool
	srgb       bool
	a, b       float64 // stdDeviation, dx and dy, radius, baseFrequency, scale
	k          [4]float64
	op         string
	color      color.NRGBA
	matrix     []float64
	funcs      [4]svgTransfer
	kids       []*svgNode
	img        image.Image
	aspect     string
	n          int // numOctaves; the order of a kernel
	n2         int
	seed       float64
	stitch     bool
	tx, ty     int
	keepAlpha  bool
	xc, yc     int
	light      svgLight
	surface    float64 // surfaceScale
	diffuse    float64 // diffuseConstant, specularConstant
	exponent   float64
	divisor    float64
	biasOrGain float64
}

type svgTransfer struct {
	kind                                       string
	table                                      []float64
	slope, intercept, amplitude, exponent, off float64
}

type svgLight struct {
	kind           string // feDistantLight, fePointLight, feSpotLight
	azimuth, elev  float64
	x, y, z        float64
	px, py, pz     float64
	exponent, cone float64
}

// filter resolves a filter property.
func (b *svgBuild) filter(n *html.Node, v string, st *svgState) []svgFilterOp {
	var out []svgFilterOp
	var fns []layout.FilterOp
	if b.s.Look != nil && !strings.HasPrefix(strings.ToLower(v), "url(") || strings.Contains(v, ") ") {
		if b.s.Look != nil {
			if l := b.s.Look(n); l != nil {
				z := styleZoom(l)
				for _, f := range l.Filter {
					if f.Ref != "" {
						continue
					}
					if f.Fn == "blur" {
						f.V /= z
					}
					f.Shadow.X, f.Shadow.Y, f.Shadow.Blur = f.Shadow.X/z, f.Shadow.Y/z, f.Shadow.Blur/z
					fns = append(fns, f)
				}
			}
		}
	}
	for v = strings.TrimSpace(v); v != ""; v = strings.TrimSpace(v) {
		if _, _, ok := b.url(v); ok {
			end := strings.IndexByte(v, ')')
			if f := b.filterDef(b.resource(v[:end+1], "filter"), n, st); f != nil {
				out = append(out, svgFilterOp{def: f})
			}
			v = v[end+1:]
			continue
		}
		// a function: the next of those Look gives
		i := strings.IndexByte(v, '(')
		if i < 0 {
			break
		}
		depth, end := 0, len(v)
		for j := i; j < len(v); j++ {
			if v[j] == '(' {
				depth++
			} else if v[j] == ')' {
				if depth--; depth == 0 {
					end = j + 1
					break
				}
			}
		}
		if len(fns) > 0 {
			out = append(out, svgFilterOp{fn: fns[0]})
			fns = fns[1:]
		} else if b.s.Look == nil {
			if f, ok := b.filterFunc(n, strings.ToLower(strings.TrimSpace(v[:i])), strings.TrimSuffix(v[i+1:end], ")"), st); ok {
				out = append(out, svgFilterOp{fn: f})
			}
		}
		v = v[end:]
	}
	return out
}

// filterFunc parses a filter function of a document without a style engine.
func (b *svgBuild) filterFunc(n *html.Node, name, args string, st *svgState) (layout.FilterOp, bool) {
	f := layout.FilterOp{Fn: name, V: 1}
	switch name {
	case "blur":
		v, ok := b.length(n, st, args, 0)
		f.V = v
		return f, ok && v >= 0 || strings.TrimSpace(args) == ""
	case "hue-rotate":
		v, ok := svgAngle(strings.TrimSpace(args))
		f.V = v
		return f, ok
	case "drop-shadow":
		f.Shadow.Color = st.color
		var at []float64
		for _, a := range svgList(args) {
			if v, ok := b.length(n, st, a, 0); ok {
				at = append(at, v)
			} else if c, ok := b.color(a, st.color); ok {
				f.Shadow.Color = c
			}
		}
		if len(at) < 2 {
			return f, false
		}
		f.Shadow.X, f.Shadow.Y = at[0], at[1]
		if len(at) > 2 {
			f.Shadow.Blur = at[2]
		}
		return f, true
	case "brightness", "contrast", "grayscale", "invert", "opacity", "saturate", "sepia":
		if strings.TrimSpace(args) != "" {
			v, ok := svgNumber(args)
			if name != "brightness" && name != "contrast" && name != "saturate" {
				v = min(v, 1)
			}
			f.V = v
			return f, ok && v >= 0
		}
		return f, true
	}
	return f, false
}

func (b *svgBuild) filterDef(e, target *html.Node, tst *svgState) *svgFilter {
	if e == nil {
		return nil
	}
	in, st, done, ok := b.at(e)
	if !ok {
		return nil
	}
	defer done()
	f := &svgFilter{inBox: svgAttr(e, "filterUnits") != "userSpaceOnUse", primsInBox: svgAttr(e, "primitiveUnits") == "objectBoundingBox"}
	f.fill, f.stroke = b.ink(tst.fill, tst, tst.fillOp), b.ink(tst.stroke, tst, tst.strokeOp)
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
		f.rect[i] = in.unit(e, &st, v, full, f.inBox)
	}
	for c := e.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || !strings.HasPrefix(c.Data, "fe") {
			continue
		}
		f.prims = append(f.prims, in.prim(c, st, f.primsInBox))
	}
	return f
}

func (b *svgBuild) prim(n *html.Node, st svgState, inBox bool) svgPrim {
	d := b.decls(n)
	b.style(n, d, &st)
	num := func(e *html.Node, name string, def float64) float64 {
		if l := svgNumbers(svgAttr(e, name)); len(l) > 0 {
			return l[0]
		}
		return def
	}
	two := func(name string, def float64) (float64, float64) {
		l := svgNumbers(svgAttr(n, name))
		switch len(l) {
		case 0:
			return def, def
		case 1:
			return l[0], l[0]
		}
		return l[0], l[1]
	}
	col := func(prop string, def color.NRGBA) color.NRGBA {
		c := def
		if v := d.get(prop); v != "" {
			if p, ok := b.color(v, st.color); ok {
				c = p
			}
		}
		if strings.HasPrefix(prop, "flood") {
			if o, ok := svgNumber(d.get("flood-opacity")); ok {
				c.A = uint8(math.Round(float64(c.A) * min(max(o, 0), 1)))
			}
		}
		return c
	}
	p := svgPrim{kind: n.Data, result: svgAttr(n, "result"), srgb: st.filterSRGB}
	for i, name := range [4]string{"x", "y", "width", "height"} {
		full := b.vw
		if i%2 == 1 {
			full = b.vh
		}
		if v, ok := attr(n, name); ok {
			p.sub[i], p.has[i] = b.unit(n, &st, v, full, inBox), true
		}
	}
	in := func(name string) { p.in = append(p.in, strings.TrimSpace(svgAttr(n, name))) }
	switch n.Data {
	case "feGaussianBlur":
		in("in")
		p.a, p.b = two("stdDeviation", 0)
	case "feOffset":
		in("in")
		p.a, p.b = num(n, "dx", 0), num(n, "dy", 0)
	case "feDropShadow":
		in("in")
		p.a, p.b = two("stdDeviation", 2)
		p.k[0], p.k[1] = num(n, "dx", 2), num(n, "dy", 2)
		p.color = col("flood-color", color.NRGBA{A: 255})
	case "feFlood":
		p.color = col("flood-color", color.NRGBA{A: 255})
	case "feMerge":
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.Data == "feMergeNode" {
				p.in = append(p.in, strings.TrimSpace(svgAttr(c, "in")))
			}
		}
	case "feBlend":
		in("in")
		in("in2")
		p.op = svgAttr(n, "mode")
	case "feComposite":
		in("in")
		in("in2")
		p.op = svgAttr(n, "operator")
		for i, k := range [4]string{"k1", "k2", "k3", "k4"} {
			p.k[i] = num(n, k, 0)
		}
	case "feColorMatrix":
		in("in")
		p.op, p.matrix = svgAttr(n, "type"), svgNumbers(svgAttr(n, "values"))
	case "feComponentTransfer":
		in("in")
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || len(c.Data) != 7 || !strings.HasPrefix(c.Data, "feFunc") {
				continue
			}
			i := strings.IndexByte("RGBA", c.Data[6])
			if i < 0 {
				continue
			}
			p.funcs[i] = svgTransfer{kind: svgAttr(c, "type"), table: svgNumbers(svgAttr(c, "tableValues")), slope: num(c, "slope", 1),
				intercept: num(c, "intercept", 0), amplitude: num(c, "amplitude", 1), exponent: num(c, "exponent", 1), off: num(c, "offset", 0)}
		}
	case "feMorphology":
		in("in")
		p.op = svgAttr(n, "operator")
		p.a, p.b = two("radius", 0)
	case "feTile":
		in("in")
	case "feImage":
		href := svgHref(n)
		p.aspect = svgAttr(n, "preserveAspectRatio")
		if id, ok := strings.CutPrefix(href, "#"); ok {
			if e := b.byID(id); e != nil && !b.refs[e] {
				if eb, est, done, ok := b.at(e.Parent); ok {
					b.refs[e] = true
					if k := eb.element(e, est, 1); k != nil {
						p.kids = []*svgNode{k}
					}
					delete(b.refs, e)
					done()
				}
			}
		} else if b.s.Image != nil {
			p.img = b.s.Image(n, href)
		} else {
			p.img = dataImage(href)
		}
	case "feTurbulence":
		p.a, p.b = two("baseFrequency", 0)
		p.n = int(num(n, "numOctaves", 1))
		p.seed = num(n, "seed", 0)
		p.stitch = svgAttr(n, "stitchTiles") == "stitch"
		p.op = svgAttr(n, "type")
	case "feDisplacementMap":
		in("in")
		in("in2")
		p.a = num(n, "scale", 0)
		channel := func(name string) int { return max(0, strings.Index("RGBA", svgAttr(n, name))) }
		p.xc, p.yc = 3, 3
		if svgAttr(n, "xChannelSelector") != "" {
			p.xc = channel("xChannelSelector")
		}
		if svgAttr(n, "yChannelSelector") != "" {
			p.yc = channel("yChannelSelector")
		}
	case "feConvolveMatrix":
		in("in")
		a, c := two("order", 3)
		p.n, p.n2 = int(a), int(c)
		p.matrix = svgNumbers(svgAttr(n, "kernelMatrix"))
		sum := 0.0
		for _, v := range p.matrix {
			sum += v
		}
		if sum == 0 {
			sum = 1
		}
		if p.divisor = num(n, "divisor", sum); p.divisor == 0 {
			p.divisor = sum
		}
		p.biasOrGain = num(n, "bias", 0)
		p.tx, p.ty = int(num(n, "targetX", float64(p.n/2))), int(num(n, "targetY", float64(p.n2/2)))
		p.op = svgAttr(n, "edgeMode")
		p.keepAlpha = svgAttr(n, "preserveAlpha") == "true"
	case "feDiffuseLighting", "feSpecularLighting":
		in("in")
		p.color = col("lighting-color", color.NRGBA{255, 255, 255, 255})
		p.surface = num(n, "surfaceScale", 1)
		if p.diffuse = num(n, "diffuseConstant", 1); n.Data == "feSpecularLighting" {
			p.diffuse = num(n, "specularConstant", 1)
		}
		p.exponent = min(max(num(n, "specularExponent", 1), 1), 128)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && strings.HasSuffix(c.Data, "Light") {
				p.light = svgLight{kind: c.Data, azimuth: num(c, "azimuth", 0), elev: num(c, "elevation", 0),
					x: num(c, "x", 0), y: num(c, "y", 0), z: num(c, "z", 0),
					px: num(c, "pointsAtX", 0), py: num(c, "pointsAtY", 0), pz: num(c, "pointsAtZ", 0),
					exponent: num(c, "specularExponent", 1), cone: num(c, "limitingConeAngle", 0)}
				break
			}
		}
	}
	return p
}

// dataImage decodes the image of a data URL, nil for others.
func dataImage(href string) image.Image {
	rest, ok := strings.CutPrefix(href, "data:")
	if !ok {
		return nil
	}
	head, body, ok := strings.Cut(rest, ",")
	if !ok || len(body) > 32<<20 {
		return nil
	}
	var data []byte
	if strings.HasSuffix(strings.TrimSpace(head), ";base64") {
		if s, err := url.PathUnescape(body); err == nil {
			body = s
		}
		body = strings.Map(func(r rune) rune {
			if r <= ' ' {
				return -1
			}
			return r
		}, body)
		var err error
		if data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(body, "=")); err != nil {
			return nil
		}
	} else if s, err := url.PathUnescape(body); err == nil {
		data = []byte(s)
	}
	if strings.HasPrefix(head, "image/svg") || bytes.Contains(data[:min(len(data), 512)], []byte("<svg")) {
		if s := ParseSVG(data); s != nil {
			return s
		}
		return nil
	}
	cfg, err := DecodeConfig(data)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 50_000_000/cfg.Height {
		return nil
	}
	im, err := Decode(data)
	if err != nil {
		return nil
	}
	return im
}

// region returns the pixels a filter applies in, false for none.
func (f *svgFilter) region(n *svgNode, m svgMatrix) (user frect, px frect, ok bool) {
	r := frect{f.rect[0], f.rect[1], f.rect[0] + f.rect[2], f.rect[1] + f.rect[3]}
	if f.inBox {
		b, has := n.bounds()
		if !has {
			return r, r, false
		}
		r = ofBox(b).box(r)
	}
	if !(r.w() > 0) || !(r.h() > 0) {
		return r, r, false
	}
	return r, m.box(r), true
}

// filterExtent returns where the filters of n paint, whose content paints
// in ext.
func (p *svgPainter) filterExtent(n *svgNode, m svgMatrix, ext frect) (frect, bool) {
	k := m.scale()
	lin := layout.Xform{A: m[0], B: m[1], C: m[2], D: m[3]}
	for _, op := range n.fx.filters {
		if op.def != nil {
			_, r, ok := op.def.region(n, m)
			if !ok {
				return ext, false
			}
			ext = r
			continue
		}
		d := float64(opReach(op.fn, k, lin))
		ext = frect{ext.x0 - d, ext.y0 - d, ext.x1 + d, ext.y1 + d}
	}
	return ext, !ext.empty()
}

// filtered returns the content of n through its filters, in area; nil:
// nothing.
func (p *svgPainter) filtered(n *svgNode, m svgMatrix, area image.Rectangle) *image.RGBA {
	k := m.scale()
	lin := layout.Xform{A: m[0], B: m[1], C: m[2], D: m[3]}
	// what of the content the area shows, back through the filters
	need := make([]image.Rectangle, len(n.fx.filters)+1)
	need[len(n.fx.filters)] = area
	r := area
	for i := len(n.fx.filters) - 1; i >= 0; i-- {
		op := n.fx.filters[i]
		if op.def != nil {
			r = r.Inset(-op.def.reach(n, m))
			_, px, ok := op.def.region(n, m)
			if !ok {
				return nil
			}
			r = r.Intersect(px.out())
		} else {
			r = r.Inset(-opReach(op.fn, k, lin))
		}
		need[i] = r
	}
	if r.Empty() || r.Dx()*r.Dy() > maxRaster {
		return nil
	}
	l := image.NewRGBA(r)
	p.content(l, n, m, 1)
	for i, op := range n.fx.filters {
		if op.def != nil {
			if l = p.applyFilter(op.def, l, n, m); l == nil {
				return nil
			}
		} else {
			applyFilters(l, []layout.FilterOp{op.fn}, k, lin, false)
		}
		if to := need[i+1]; to != l.Rect {
			c := image.NewRGBA(to)
			copyRect(c, l, to.Intersect(l.Rect))
			l = c
		}
	}
	return l
}

// reach returns how many pixels away a filter's result at a pixel depends
// on its source.
func (f *svgFilter) reach(n *svgNode, m svgMatrix) int {
	sx, sy := f.scales(n, m)
	d := 0.0
	for _, p := range f.prims {
		switch p.kind {
		case "feGaussianBlur":
			d += float64(max(blurReach(p.a*sx), blurReach(p.b*sy)))
		case "feOffset":
			d += max(math.Abs(p.a*sx), math.Abs(p.b*sy)) + 1
		case "feDropShadow":
			d += float64(max(blurReach(p.a*sx), blurReach(p.b*sy))) + max(math.Abs(p.k[0]*sx), math.Abs(p.k[1]*sy)) + 1
		case "feMorphology":
			d += max(p.a*sx, p.b*sy) + 1
		case "feDisplacementMap":
			d += math.Abs(p.a)*max(sx, sy)/2 + 1
		case "feConvolveMatrix":
			d += float64(max(p.n, p.n2))
		case "feDiffuseLighting", "feSpecularLighting":
			d++
		case "feTile":
			d += 1 << 16
		}
	}
	return int(min(d, 1<<16))
}

// scales returns the pixels per unit of the primitives' lengths.
func (f *svgFilter) scales(n *svgNode, m svgMatrix) (x, y float64) {
	x, y = m.scales()
	if f.primsInBox {
		b, _ := n.bounds()
		x, y = x*b.w(), y*b.h()
	}
	return x, y
}

// svgPicture is a result of a filter: an image, in linear light or not,
// and its subregion in user space.
type svgPicture struct {
	img    *image.RGBA
	linear bool
	sub    frect
}

// as returns the picture's pixels in linear light, or in sRGB.
func (q *svgPicture) as(linear bool) *image.RGBA {
	if q.linear == linear {
		return q.img
	}
	out := image.NewRGBA(q.img.Rect)
	copy(out.Pix, q.img.Pix)
	relight(out, linear)
	return out
}

// relight converts premultiplied sRGB pixels to linear light, or back.
func relight(img *image.RGBA, linear bool) {
	t := lightTables()
	for i := 0; i+4 <= len(img.Pix); i += 4 {
		q := img.Pix[i : i+4 : i+4]
		a := uint32(q[3])
		switch a {
		case 0:
		case 255:
			lut := &t[boolInt(linear)]
			q[0], q[1], q[2] = lut[q[0]], lut[q[1]], lut[q[2]]
		default:
			lut := &t[boolInt(linear)]
			for j := range 3 {
				q[j] = uint8(div255(uint32(lut[min((uint32(q[j])*255+a/2)/a, 255)]) * a))
			}
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// lightTables maps linear light to sRGB, and sRGB to linear light.
var lightTables = sync.OnceValue(func() (t [2][256]uint8) {
	for i := range 256 {
		v := float64(i) / 255
		t[1][i] = uint8(math.Round(linearOf(v) * 255))
		s := v * 12.92
		if v > .0031308 {
			s = 1.055*math.Pow(v, 1/2.4) - .055
		}
		t[0][i] = uint8(math.Round(s * 255))
	}
	return t
})

// applyFilter returns what an SVG filter makes of src, n's content.
func (p *svgPainter) applyFilter(f *svgFilter, src *image.RGBA, n *svgNode, m svgMatrix) *image.RGBA {
	region, _, ok := f.region(n, m)
	if !ok || len(f.prims) == 0 {
		return nil
	}
	box, _ := n.bounds()
	sx, sy := f.scales(n, m)
	source := &svgPicture{img: src, sub: region}
	results := map[string]*svgPicture{"SourceGraphic": source}
	last := source
	input := func(name string) *svgPicture {
		if name == "" {
			return last
		}
		if q := results[name]; q != nil {
			return q
		}
		var img *image.RGBA
		switch name {
		case "SourceAlpha":
			img = image.NewRGBA(src.Rect)
			for i := 3; i < len(src.Pix); i += 4 {
				img.Pix[i] = src.Pix[i]
			}
		case "BackgroundImage", "BackgroundAlpha":
			img = image.NewRGBA(src.Rect)
		case "FillPaint", "StrokePaint":
			img = image.NewRGBA(src.Rect)
			paint := f.fill
			if name == "StrokePaint" {
				paint = f.stroke
			}
			if !paint.none() {
				r := src.Rect
				whole := lines{subs: []line{{closed: true, pts: [][2]float64{{float64(r.Min.X), float64(r.Min.Y)}, {float64(r.Max.X), float64(r.Min.Y)},
					{float64(r.Max.X), float64(r.Max.Y)}, {float64(r.Min.X), float64(r.Max.Y)}}}}}
				p.fill(img, whole, false, paint, n, m, 1)
			}
		default:
			return last // (a result there is none of)
		}
		q := &svgPicture{img: img, sub: region}
		results[name] = q
		return q
	}
	for i := range f.prims {
		pr := &f.prims[i]
		linear := !pr.srgb
		var ins []*svgPicture
		for _, name := range pr.in {
			ins = append(ins, input(name))
		}
		// the subregion: that of its inputs, or the filter's
		sub := region
		if pr.kind != "feTile" && len(ins) > 0 {
			sub = ins[0].sub
			for _, q := range ins[1:] {
				sub = sub.union(q.sub)
			}
		}
		if pr.has != [4]bool{} {
			s := pr.sub
			if f.primsInBox {
				s = [4]float64{box.x0 + s[0]*box.w(), box.y0 + s[1]*box.h(), s[2] * box.w(), s[3] * box.h()}
			}
			w, h := sub.w(), sub.h()
			if pr.has[0] {
				sub.x0 = s[0]
			}
			if pr.has[1] {
				sub.y0 = s[1]
			}
			if pr.has[2] {
				w = s[2]
			}
			if pr.has[3] {
				h = s[3]
			}
			sub.x1, sub.y1 = sub.x0+w, sub.y0+h
		}
		out := image.NewRGBA(src.Rect)
		img := func(i int) *image.RGBA { return ins[i].as(linear) }
		tone := func(c color.NRGBA) color.RGBA {
			if linear {
				t := lightTables()
				c.R, c.G, c.B = t[1][c.R], t[1][c.G], t[1][c.B]
			}
			return premulRound(c)
		}
		switch pr.kind {
		case "feGaussianBlur":
			copy(out.Pix, img(0).Pix)
			if pr.a >= 0 && pr.b >= 0 {
				blurXY(out, pr.a*sx, pr.b*sy)
			}
		case "feOffset":
			dx, dy := m.vector(pr.a*sx/max(m.sx(), 1e-9), pr.b*sy/max(m.sy(), 1e-9))
			shift(out, img(0), dx, dy)
		case "feDropShadow":
			s := img(0)
			dx, dy := m.vector(pr.k[0]*sx/max(m.sx(), 1e-9), pr.k[1]*sy/max(m.sy(), 1e-9))
			shift(out, s, dx, dy)
			c := tone(pr.color)
			for i := 0; i+4 <= len(out.Pix); i += 4 {
				q := out.Pix[i : i+4 : i+4]
				a := uint32(q[3])
				q[0], q[1], q[2], q[3] = uint8(div255(uint32(c.R)*a)), uint8(div255(uint32(c.G)*a)), uint8(div255(uint32(c.B)*a)), uint8(div255(uint32(c.A)*a))
			}
			blurXY(out, pr.a*sx, pr.b*sy)
			composite(out, out.Rect, s, 1, nil, layout.BlendNormal)
		case "feFlood":
			c := tone(pr.color)
			for i := 0; i+4 <= len(out.Pix); i += 4 {
				out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = c.R, c.G, c.B, c.A
			}
		case "feMerge":
			for i := range ins {
				composite(out, out.Rect, img(i), 1, nil, layout.BlendNormal)
			}
		case "feBlend":
			copy(out.Pix, img(1).Pix)
			composite(out, out.Rect, img(0), 1, nil, layout.ParseBlendMode(pr.op))
		case "feComposite":
			compose(out, img(0), img(1), pr)
		case "feColorMatrix":
			colorMatrix(out, img(0), pr)
		case "feComponentTransfer":
			transferComponents(out, img(0), pr)
		case "feMorphology":
			morphology(out, img(0), int(math.Round(pr.a*sx)), int(math.Round(pr.b*sy)), pr.op == "dilate", pr.a < 0 || pr.b < 0 || pr.a == 0 && pr.b == 0)
		case "feTile":
			tile(out, img(0), m.box(ins[0].sub))
		case "feImage":
			p.filterImage(out, pr, sub, m)
			if linear {
				relight(out, true)
			}
		case "feTurbulence":
			turbulence(out, pr, m, sub)
		case "feDisplacementMap":
			// (the map's colors are those of the filter's color space)
			displace(out, img(0), img(1), pr, sx, sy)
		case "feConvolveMatrix":
			convolve(out, img(0), pr)
		case "feDiffuseLighting", "feSpecularLighting":
			lighting(out, img(0), pr, m, tone(pr.color))
		default:
			copy(out.Pix, src.Pix)
			linear = false
		}
		keep(out, m.box(sub).snap())
		last = &svgPicture{img: out, linear: linear, sub: sub}
		if pr.result != "" {
			results[pr.result] = last
		}
	}
	return last.as(false)
}

func (m svgMatrix) sx() float64 { return math.Hypot(m[0], m[1]) }
func (m svgMatrix) sy() float64 { return math.Hypot(m[2], m[3]) }

// vector maps a displacement.
func (m svgMatrix) vector(x, y float64) (float64, float64) { return m[0]*x + m[2]*y, m[1]*x + m[3]*y }

// keep clears what is outside r.
func keep(img *image.RGBA, r image.Rectangle) {
	b := img.Rect
	r = r.Intersect(b)
	if r == b {
		return
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[(y-b.Min.Y)*img.Stride:][:4*b.Dx()]
		if y < r.Min.Y || y >= r.Max.Y || r.Empty() {
			clear(row)
			continue
		}
		clear(row[:4*(r.Min.X-b.Min.X)])
		clear(row[4*(r.Max.X-b.Min.X):])
	}
}

// shift draws src moved by whole pixels.
func shift(dst, src *image.RGBA, dx, dy float64) {
	d := image.Pt(int(math.Round(dx)), int(math.Round(dy)))
	r := src.Rect.Add(d).Intersect(dst.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(dst.Pix[dst.PixOffset(r.Min.X, y):][:4*r.Dx()], src.Pix[src.PixOffset(r.Min.X-d.X, y-d.Y):])
	}
}

func blurXY(img *image.RGBA, sx, sy float64) {
	b := img.Rect
	blurRows(img.Pix, img.Stride, b.Dx(), b.Dy(), 4, sx, false)
	blurColumns(img.Pix, img.Stride, b.Dx(), b.Dy(), 4, sy, false)
	fixPremul(img.Pix)
}

func compose(out, a, b *image.RGBA, pr *svgPrim) {
	for i := 0; i+4 <= len(out.Pix); i += 4 {
		s, d, q := a.Pix[i:i+4:i+4], b.Pix[i:i+4:i+4], out.Pix[i:i+4:i+4]
		sa, da := uint32(s[3]), uint32(d[3])
		var fa, fb uint32 // of the source and the other
		switch pr.op {
		case "in":
			fa = da
		case "out":
			fa = 255 - da
		case "atop":
			fa, fb = da, 255-sa
		case "xor":
			fa, fb = 255-da, 255-sa
		case "lighter":
			fa, fb = 255, 255
		case "arithmetic":
			for j := range q {
				x, y := float64(s[j])/255, float64(d[j])/255
				q[j] = uint8(min(max((pr.k[0]*x*y+pr.k[1]*x+pr.k[2]*y+pr.k[3])*255+.5, 0), 255))
			}
			for j := range 3 {
				q[j] = min(q[j], q[3])
			}
			continue
		default:
			fa, fb = 255, 255-sa
		}
		for j := range q {
			q[j] = uint8(min(div255(uint32(s[j])*fa)+div255(uint32(d[j])*fb), 255))
		}
	}
}

// eachColor maps the colors of an image, not premultiplied, 0 to 1.
func eachColor(out, in *image.RGBA, f func(c *[4]float64)) {
	var last, res [4]uint8
	known := false
	for i := 0; i+4 <= len(out.Pix); i += 4 {
		s := [4]uint8(in.Pix[i : i+4])
		if !known || s != last {
			var c [4]float64
			if s[3] > 0 {
				k := 1 / float64(s[3])
				c = [4]float64{float64(s[0]) * k, float64(s[1]) * k, float64(s[2]) * k, float64(s[3]) / 255}
			}
			f(&c)
			a := min(max(c[3], 0), 1)
			for j := range 3 {
				res[j] = uint8(min(max(c[j], 0), 1)*a*255 + .5)
			}
			res[3] = uint8(a*255 + .5)
			last, known = s, true
		}
		copy(out.Pix[i:i+4], res[:])
	}
}

func colorMatrix(out, in *image.RGBA, pr *svgPrim) {
	m := []float64{1, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0}
	switch pr.op {
	case "saturate":
		s := 1.0
		if len(pr.matrix) > 0 {
			s = pr.matrix[0]
		}
		copy(m, []float64{.213 + .787*s, .715 - .715*s, .072 - .072*s, 0, 0, .213 - .213*s, .715 + .285*s, .072 - .072*s, 0, 0,
			.213 - .213*s, .715 - .715*s, .072 + .928*s, 0, 0})
	case "hueRotate":
		a := 0.0
		if len(pr.matrix) > 0 {
			a = pr.matrix[0]
		}
		s, c := math.Sincos(a * math.Pi / 180)
		copy(m, []float64{.213 + c*.787 - s*.213, .715 - c*.715 - s*.715, .072 - c*.072 + s*.928, 0, 0,
			.213 - c*.213 + s*.143, .715 + c*.285 + s*.140, .072 - c*.072 - s*.283, 0, 0,
			.213 - c*.213 - s*.787, .715 - c*.715 + s*.715, .072 + c*.928 + s*.072, 0, 0})
	case "luminanceToAlpha":
		m = make([]float64, 20)
		m[15], m[16], m[17] = .2125, .7154, .0721
	default:
		if len(pr.matrix) == 20 {
			m = pr.matrix
		}
	}
	eachColor(out, in, func(c *[4]float64) {
		v := *c
		for i := range c {
			r := m[5*i : 5*i+5 : 5*i+5]
			c[i] = r[0]*v[0] + r[1]*v[1] + r[2]*v[2] + r[3]*v[3] + r[4]
		}
	})
}

func transferComponents(out, in *image.RGBA, pr *svgPrim) {
	eachColor(out, in, func(c *[4]float64) {
		for i := range c {
			f := &pr.funcs[i]
			v := c[i]
			switch f.kind {
			case "table":
				if n := len(f.table) - 1; n >= 0 {
					k := min(int(v*float64(n)), n)
					a, b := f.table[k], f.table[min(k+1, n)]
					v = a + (v*float64(n)-float64(k))*(b-a)
				}
			case "discrete":
				if n := len(f.table); n > 0 {
					v = f.table[min(int(v*float64(n)), n-1)]
				}
			case "linear":
				v = v*f.slope + f.intercept
			case "gamma":
				v = f.amplitude*math.Pow(v, f.exponent) + f.off
			}
			c[i] = min(max(v, 0), 1)
		}
	})
}

// morphology erodes or dilates an image by a radius in each direction.
func morphology(out, in *image.RGBA, rx, ry int, dilate, none bool) {
	if none || rx < 0 || ry < 0 {
		if none {
			copy(out.Pix, in.Pix)
		}
		return
	}
	w, h := in.Rect.Dx(), in.Rect.Dy()
	pass := func(dst, src []uint8, n, step, lines, next, r int) {
		for l := range lines {
			for i := range n {
				o := l*next + i*step
				for j := range 4 {
					v := src[o+j]
					for k := max(0, i-r); k <= min(n-1, i+r); k++ {
						if s := src[l*next+k*step+j]; dilate && s > v || !dilate && s < v {
							v = s
						}
					}
					if !dilate && (i-r < 0 || i+r >= n) {
						v = 0
					}
					dst[o+j] = v
				}
			}
		}
	}
	rx, ry = min(rx, 256), min(ry, 256)
	tmp := make([]uint8, len(in.Pix))
	pass(tmp, in.Pix, w, 4, h, in.Stride, rx)
	pass(out.Pix, tmp, h, in.Stride, w, 4, ry)
}

// tile repeats what is in r of an image.
func tile(out, in *image.RGBA, r frect) {
	t := r.snap()
	if t.Empty() {
		return
	}
	mod := func(v, n int) int {
		if v %= n; v < 0 {
			v += n
		}
		return v
	}
	b := out.Rect
	for y := b.Min.Y; y < b.Max.Y; y++ {
		sy := t.Min.Y + mod(y-t.Min.Y, t.Dy())
		for x := b.Min.X; x < b.Max.X; x++ {
			sx := t.Min.X + mod(x-t.Min.X, t.Dx())
			if q := image.Pt(sx, sy); q.In(in.Rect) {
				copy(out.Pix[out.PixOffset(x, y):][:4], in.Pix[in.PixOffset(sx, sy):][:4])
			}
		}
	}
}

// filterImage paints what an feImage shows.
func (p *svgPainter) filterImage(out *image.RGBA, pr *svgPrim, sub frect, m svgMatrix) {
	switch {
	case len(pr.kids) > 0:
		m = m.mul(svgMatrix{1, 0, 0, 1, sub.x0, sub.y0}) // (as Blink)
		for _, k := range pr.kids {
			p.node(out, k, m)
		}
	case pr.img != nil:
		iw, ih := float64(pr.img.Bounds().Dx()), float64(pr.img.Bounds().Dy())
		if sv, ok := pr.img.(*SVG); ok {
			iw, ih = sv.IntrinsicSize()
		}
		a := aspectMatrix(pr.aspect, [4]float64{0, 0, iw, ih}, sub.w(), sub.h())
		n := &svgNode{m: svgIdentity, img: pr.img, imgBox: frect{sub.x0 + a[4], sub.y0 + a[5], sub.x0 + a[4] + iw*a[0], sub.y0 + a[5] + ih*a[3]}}
		p.node(out, n, m)
	}
}

func displace(out, in, by *image.RGBA, pr *svgPrim, sx, sy float64) {
	b := out.Rect
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := out.PixOffset(x, y)
			d := by.Pix[i : i+4 : i+4]
			at := func(c int) float64 {
				if c == 3 {
					return float64(d[3]) / 255
				}
				if d[3] == 0 {
					return 0
				}
				return float64(d[c]) / float64(d[3])
			}
			q := image.Pt(x+int(math.Round(pr.a*sx*(at(pr.xc)-.5))), y+int(math.Round(pr.a*sy*(at(pr.yc)-.5))))
			if q.In(b) {
				copy(out.Pix[i:i+4], in.Pix[in.PixOffset(q.X, q.Y):][:4])
			}
		}
	}
}

func convolve(out, in *image.RGBA, pr *svgPrim) {
	nx, ny := pr.n, pr.n2
	if nx < 1 || ny < 1 || nx > 64 || ny > 64 || len(pr.matrix) != nx*ny || pr.tx < 0 || pr.tx >= nx || pr.ty < 0 || pr.ty >= ny {
		copy(out.Pix, in.Pix)
		return
	}
	w, h := in.Rect.Dx(), in.Rect.Dy()
	at := func(x, y int) []uint8 {
		switch pr.op {
		case "none":
			if x < 0 || y < 0 || x >= w || y >= h {
				return nil
			}
		case "wrap":
			x, y = ((x%w)+w)%w, ((y%h)+h)%h
		default:
			x, y = min(max(x, 0), w-1), min(max(y, 0), h-1)
		}
		i := y*in.Stride + 4*x
		return in.Pix[i : i+4 : i+4]
	}
	for y := range h {
		for x := range w {
			var c [4]float64
			for j := range ny {
				for i := range nx {
					// (the kernel is applied turned by 180 degrees)
					k := pr.matrix[(ny-1-j)*nx+nx-1-i]
					s := at(x-pr.tx+i, y-pr.ty+j)
					if s == nil || k == 0 {
						continue
					}
					if pr.keepAlpha {
						if s[3] > 0 {
							for v := range 3 {
								c[v] += k * float64(s[v]) / float64(s[3])
							}
						}
						continue
					}
					for v := range c {
						c[v] += k * float64(s[v]) / 255
					}
				}
			}
			q := out.Pix[y*out.Stride+4*x:][:4]
			a := c[3]/pr.divisor + pr.biasOrGain
			if pr.keepAlpha {
				a = float64(at(x, y)[3]) / 255
			}
			a = min(max(a, 0), 1)
			for v := range 3 {
				u := c[v]/pr.divisor + pr.biasOrGain
				if pr.keepAlpha {
					u = min(max(u, 0), 1) * a
				} else {
					u = min(max(u, 0), a)
				}
				q[v] = uint8(u*255 + .5)
			}
			q[3] = uint8(a*255 + .5)
		}
	}
}

// lighting lights the alpha channel of an image as a bump map (Filter
// Effects 1 §9.12, 9.21).
func lighting(out, in *image.RGBA, pr *svgPrim, m svgMatrix, c color.RGBA) {
	b := in.Rect
	w, h := b.Dx(), b.Dy()
	alpha := func(x, y int) float64 {
		return float64(in.Pix[y*in.Stride+4*x+3])
	}
	k := m.scale()
	l := pr.light
	lx, ly := m.apply(l.x, l.y)
	px, py := m.apply(l.px, l.py)
	lz, pz := l.z*k, l.pz*k
	sin, cos := math.Sincos(l.azimuth * math.Pi / 180)
	esin, ecos := math.Sincos(l.elev * math.Pi / 180)
	norm := func(x, y, z float64) (float64, float64, float64) {
		if d := math.Sqrt(x*x + y*y + z*z); d > 0 {
			return x / d, y / d, z / d
		}
		return 0, 0, 0
	}
	ax, ay, az := norm(px-lx, py-ly, pz-lz)
	cone := -2.0
	if l.cone != 0 {
		cone = math.Cos(math.Abs(l.cone) * math.Pi / 180)
	}
	for y := range h {
		for x := range w {
			// the surface's normal, by a Sobel filter that leaves out what is
			// beyond the edges
			x0, x1, y0, y1 := max(x-1, 0), min(x+1, w-1), max(y-1, 0), min(y+1, h-1)
			var gx, gy, wx, wy float64
			for j := y0; j <= y1; j++ {
				k := 1.0
				if j == y {
					k = 2
				}
				gx, wx = gx+k*(alpha(x1, j)-alpha(x0, j)), wx+k
			}
			for i := x0; i <= x1; i++ {
				k := 1.0
				if i == x {
					k = 2
				}
				gy, wy = gy+k*(alpha(i, y1)-alpha(i, y0)), wy+k
			}
			gx, gy = 2*gx/wx/float64(max(x1-x0, 1)), 2*gy/wy/float64(max(y1-y0, 1))
			nx, ny, nz := norm(-pr.surface*gx/255*k, -pr.surface*gy/255*k, 1)
			z := pr.surface * alpha(x, y) / 255 * k
			var vx, vy, vz float64
			power := 1.0
			switch l.kind {
			case "fePointLight", "feSpotLight":
				vx, vy, vz = norm(lx-float64(b.Min.X+x), ly-float64(b.Min.Y+y), lz-z)
				if l.kind == "feSpotLight" {
					d := -(vx*ax + vy*ay + vz*az)
					if d <= 0 || d < cone {
						power = 0
					} else {
						power = math.Pow(d, l.exponent)
					}
				}
			default:
				vx, vy, vz = cos*ecos, sin*ecos, esin
			}
			q := out.Pix[y*out.Stride+4*x:][:4]
			if pr.kind == "feDiffuseLighting" {
				v := max(0, pr.diffuse*(nx*vx+ny*vy+nz*vz)) * power
				q[0] = uint8(min(v*float64(c.R)+.5, 255))
				q[1] = uint8(min(v*float64(c.G)+.5, 255))
				q[2] = uint8(min(v*float64(c.B)+.5, 255))
				q[3] = 255
				continue
			}
			hx, hy, hz := norm(vx, vy, vz+1)
			v := pr.diffuse * math.Pow(max(0, nx*hx+ny*hy+nz*hz), pr.exponent) * power
			r, g, bl := min(v*float64(c.R), 255), min(v*float64(c.G), 255), min(v*float64(c.B), 255)
			q[0], q[1], q[2], q[3] = uint8(r+.5), uint8(g+.5), uint8(bl+.5), uint8(max(r, g, bl)+.5)
		}
	}
}

// turbulence fills an image with Perlin noise (Filter Effects 1 §9.22).
func turbulence(out *image.RGBA, pr *svgPrim, m svgMatrix, sub frect) {
	inv, ok := m.inverse()
	if !ok || pr.a < 0 || pr.b < 0 || pr.n < 1 {
		return
	}
	t := newNoise(int64(math.Trunc(pr.seed + math.Copysign(.5, pr.seed))))
	fx, fy := pr.a, pr.b
	var wrap [4]int
	if pr.stitch {
		fit := func(f, size float64) float64 {
			if f == 0 || size <= 0 {
				return f
			}
			lo, hi := math.Floor(size*f)/size, math.Ceil(size*f)/size
			if lo > 0 && f/lo < hi/f {
				return lo
			}
			return hi
		}
		fx, fy = fit(fx, sub.w()), fit(fy, sub.h())
		w, h := int(sub.w()*fx+.5), int(sub.h()*fy+.5)
		wrap = [4]int{w, h, int(sub.x0*fx) + 4096 + w, int(sub.y0*fy) + 4096 + h}
	}
	b := out.Rect
	fractal := pr.op == "fractalNoise"
	octaves := min(pr.n, 9)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			ux, uy := inv.apply(float64(x)+.5, float64(y)+.5)
			var c [4]float64
			for ch := range c {
				vx, vy, ratio, w := ux*fx, uy*fy, 1.0, wrap
				sum := 0.0
				for range octaves {
					v := t.at(ch, vx, vy, pr.stitch, w)
					if !fractal {
						v = math.Abs(v)
					}
					sum += v / ratio
					vx, vy, ratio = vx*2, vy*2, ratio*2
					w[0], w[1], w[2], w[3] = w[0]*2, w[1]*2, w[2]*2-4096, w[3]*2-4096
				}
				if fractal {
					sum = (sum + 1) / 2
				}
				c[ch] = min(max(sum, 0), 1)
			}
			q := out.Pix[out.PixOffset(x, y):][:4]
			for j := range 3 {
				q[j] = uint8(c[j]*c[3]*255 + .5)
			}
			q[3] = uint8(c[3]*255 + .5)
		}
	}
}

// noise are the tables of the noise function.
type noise struct {
	lattice [514]int
	grad    [4][514][2]float64
}

func newNoise(seed int64) *noise {
	const size, m, a, q, r = 256, 2147483647, 16807, 127773, 2836
	if seed <= 0 {
		seed = -(seed % (m - 1)) + 1
	}
	if seed > m-1 {
		seed = m - 1
	}
	next := func() int64 {
		if seed = a*(seed%q) - r*(seed/q); seed <= 0 {
			seed += m
		}
		return seed
	}
	t := &noise{}
	for k := range 4 {
		for i := range size {
			t.lattice[i] = i
			g := &t.grad[k][i]
			for j := range 2 {
				g[j] = float64(next()%(2*size)-size) / size
			}
			if s := math.Hypot(g[0], g[1]); s > 0 {
				g[0], g[1] = g[0]/s, g[1]/s
			}
		}
	}
	for i := size - 1; i > 0; i-- {
		j := next() % size
		t.lattice[i], t.lattice[j] = t.lattice[j], t.lattice[i]
	}
	for i := range size + 2 {
		t.lattice[size+i] = t.lattice[i]
		for k := range 4 {
			t.grad[k][size+i] = t.grad[k][i]
		}
	}
	return t
}

func (t *noise) at(ch int, x, y float64, stitch bool, w [4]int) float64 {
	tx, ty := x+4096, y+4096
	bx0, by0 := int(tx), int(ty)
	bx1, by1 := bx0+1, by0+1
	rx0, ry0 := tx-math.Floor(tx), ty-math.Floor(ty)
	rx1, ry1 := rx0-1, ry0-1
	if stitch {
		if bx0 >= w[2] {
			bx0 -= w[0]
		}
		if bx1 >= w[2] {
			bx1 -= w[0]
		}
		if by0 >= w[3] {
			by0 -= w[1]
		}
		if by1 >= w[3] {
			by1 -= w[1]
		}
	}
	i, j := t.lattice[bx0&255], t.lattice[bx1&255]
	b00, b10, b01, b11 := t.lattice[i+by0&255], t.lattice[j+by0&255], t.lattice[i+by1&255], t.lattice[j+by1&255]
	curve := func(v float64) float64 { return v * v * (3 - 2*v) }
	sx, sy := curve(rx0), curve(ry0)
	g := &t.grad[ch]
	lerp := func(t, a, b float64) float64 { return a + t*(b-a) }
	a := lerp(sx, rx0*g[b00][0]+ry0*g[b00][1], rx1*g[b10][0]+ry0*g[b10][1])
	b := lerp(sx, rx0*g[b01][0]+ry1*g[b01][1], rx1*g[b11][0]+ry1*g[b11][1])
	return lerp(sy, a, b)
}
