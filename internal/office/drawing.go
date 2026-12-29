package office

import (
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// canvas turns the DrawingML of a part into elements. Sizes are CSS pixels
// at 100%; u writes them in the unit the document scales by.
type canvas struct {
	doc  *Document
	part string
	pal  *palette
	u    func(px float64) string
	// what a shape's text starts from, below its own lists
	styles func(ph *elem) []*elem
	// contents of Word text boxes
	block  func(e *elem, w float64) []*html.Node
	tables *elem // PowerPoint's table styles
	fields func(typ, text string) string
}

func (d *canvas) p() *pack { return d.doc.pack }

func (d *canvas) box(x, y, w, h float64) string {
	return "position:absolute;left:" + d.u(x) + ";top:" + d.u(y) + ";width:" + d.u(w) + ";height:" + d.u(h) + ";"
}

// source is an element with properties, and the colors it is read with.
type source struct {
	e   *elem
	pal *palette
}

var fillNames = map[string]bool{"noFill": true, "solidFill": true, "gradFill": true, "blipFill": true, "pattFill": true, "grpFill": true}

func fillIn(e *elem) *elem {
	for _, k := range e.children() {
		if fillNames[k.name] {
			return k
		}
	}
	return nil
}

// styled returns the entry of a list of the theme's styles that a style
// reference names.
func (d *canvas) styled(ref *elem, list string) source {
	i := int(ref.num("idx", 0))
	if ref == nil || i <= 0 {
		return source{}
	}
	if list == "fillStyleLst" && i > 1000 {
		list, i = "bgFillStyleLst", i-1000
	}
	l := d.pal.theme.format.child(list).children()
	if i > len(l) {
		return source{}
	}
	pal := d.pal
	if c, ok := d.pal.first(ref); ok {
		pal = d.pal.with(c)
	}
	return source{l[i-1], pal}
}

// paint is a fill or a line's color: a CSS color or a reference to defs.
type paint struct {
	svg     string
	color   rgba
	defs    *html.Node
	picture *elem // a blipFill
}

func (d *canvas) paint(s source) (paint, bool) {
	if s.e == nil {
		return paint{}, false
	}
	switch s.e.name {
	case "solidFill":
		if c, ok := s.pal.first(s.e); ok {
			return paint{svg: c.css(), color: c}, true
		}
	case "pattFill":
		fg, _ := s.pal.first(s.e.child("fgClr"))
		bg, ok := s.pal.first(s.e.child("bgClr"))
		if !ok {
			bg = rgba{1, 1, 1, 1}
		}
		return d.pattern(s.e.attr("prst"), fg, bg), true
	case "gradFill":
		return d.gradient(s)
	case "blipFill":
		return paint{picture: s.e}, true
	}
	return paint{}, false
}

func (d *canvas) id() string {
	d.doc.ids++
	return "g" + strconv.Itoa(d.doc.ids)
}

func (d *canvas) pattern(name string, fg, bg rgba) paint {
	id := d.id()
	n := svg("pattern", "id", id, "width", "8", "height", "8", "patternUnits", "userSpaceOnUse")
	n.AppendChild(svg("rect", "width", "8", "height", "8", "fill", bg.css()))
	l := strings.ToLower(name)
	line := func(path string, w float64) {
		n.AppendChild(svg("path", "d", path, "stroke", fg.css(), "stroke-width", f(w), "fill", "none"))
	}
	w := 1.0
	if strings.HasPrefix(l, "dk") || strings.HasPrefix(l, "wd") {
		w = 2
	}
	up, down := "M-2 2L2 -2M0 8L8 0M6 10L10 6", "M-2 6L2 10M0 0L8 8M6 -2L10 2"
	switch {
	case strings.HasPrefix(l, "pct"):
		k := number(l[3:], 50) / 100
		c := mix(bg, fg, k)
		return paint{svg: c.css(), color: c}
	case strings.Contains(l, "cross") && !strings.Contains(l, "diag"), strings.Contains(l, "grid"):
		line("M0 4H8M4 0V8", w)
	case strings.Contains(l, "cross"), strings.Contains(l, "trellis"):
		line(up+down, w)
	case strings.Contains(l, "updiag"):
		line(up, w)
	case strings.Contains(l, "dndiag"):
		line(down, w)
	case strings.Contains(l, "horz"):
		line("M0 2H8M0 6H8", w)
	case strings.Contains(l, "vert"):
		line("M2 0V8M6 0V8", w)
	default:
		c := mix(bg, fg, 0.4)
		return paint{svg: c.css(), color: c}
	}
	return paint{svg: "url(#" + id + ")", color: mix(bg, fg, 0.3), defs: n}
}

func (d *canvas) gradient(s source) (paint, bool) {
	type stop struct {
		at float64
		c  rgba
	}
	var stops []stop
	for _, g := range s.e.child("gsLst").children() {
		if c, ok := s.pal.first(g); ok {
			stops = append(stops, stop{g.num("pos", 0) / 1000, c})
		}
	}
	if len(stops) == 0 {
		return paint{}, false
	}
	id := d.id()
	var n *html.Node
	if p := s.e.child("path"); p != nil {
		r := p.child("fillToRect")
		cx, cy := (r.num("l", 0)+100000-r.num("r", 0))/2000, (r.num("t", 0)+100000-r.num("b", 0))/2000
		n = svg("radialGradient", "id", id, "cx", f(cx)+"%", "cy", f(cy)+"%", "r", f(math.Hypot(50+math.Abs(cx-50), 50+math.Abs(cy-50)))+"%")
	} else {
		sin, cos := math.Sincos(s.e.child("lin").num("ang", 0) / 60000 * math.Pi / 180)
		k := 50 * (math.Abs(sin) + math.Abs(cos))
		n = svg("linearGradient", "id", id, "x1", f(50-k*cos)+"%", "y1", f(50-k*sin)+"%", "x2", f(50+k*cos)+"%", "y2", f(50+k*sin)+"%")
	}
	for _, g := range stops {
		c := g.c
		a := c.a
		c.a = 1
		st := svg("stop", "offset", f(g.at)+"%", "stop-color", c.css())
		if a < 1 {
			set(st, "stop-opacity", f(a))
		}
		n.AppendChild(st)
	}
	return paint{svg: "url(#" + id + ")", color: stops[len(stops)/2].c, defs: n}, true
}

// css returns a fill as a CSS background.
func (d *canvas) css(s source) string {
	if s.e != nil && s.e.name == "gradFill" && s.e.child("path") == nil {
		var stops []string
		for _, g := range s.e.child("gsLst").children() {
			if c, ok := s.pal.first(g); ok {
				stops = append(stops, c.css()+" "+f(g.num("pos", 0)/1000)+"%")
			}
		}
		if len(stops) > 1 {
			return "background:linear-gradient(" + f(s.e.child("lin").num("ang", 0)/60000+90) + "deg," + strings.Join(stops, ",") + ");"
		}
	}
	if p, ok := d.paint(s); ok && p.picture == nil {
		return "background:" + p.color.css() + ";"
	}
	return ""
}

// stroke is a line as SVG attributes.
type stroke struct {
	paint
	width float64
	attrs []string
	ln    *elem // with the line ends
}

func (d *canvas) stroke(chain []source) (stroke, bool) {
	var s stroke
	width, fill := 9525.0, source{}
	dash, limit, round := "", "", ""
	for _, l := range chain {
		if l.e == nil {
			continue
		}
		s.ln = l.e
		width = l.e.num("w", width)
		if k := fillIn(l.e); k != nil {
			fill = source{k, l.pal}
		}
		if k := l.e.child("prstDash"); k != nil {
			dash = k.val()
		}
		if l.e.child("miter") != nil {
			limit = "8"
		}
		if v := l.e.attr("cap"); v != "" {
			round = v
		}
	}
	p, ok := d.paint(fill)
	if !ok || p.svg == "" {
		return s, false
	}
	s.paint, s.width = p, max(emu(width), 0.5)
	s.attrs = []string{"stroke", p.svg, "stroke-width", f(s.width)}
	if limit == "" {
		s.attrs = append(s.attrs, "stroke-linejoin", "round")
	}
	switch round {
	case "rnd":
		s.attrs = append(s.attrs, "stroke-linecap", "round")
	case "sq":
		s.attrs = append(s.attrs, "stroke-linecap", "square")
	}
	if v := dashes(dash, s.width); v != "" {
		s.attrs = append(s.attrs, "stroke-dasharray", v)
	}
	return s, true
}

func dashes(name string, w float64) string {
	p := map[string][]float64{"dash": {4, 3}, "lgDash": {8, 3}, "dot": {1, 3}, "sysDot": {1, 1}, "sysDash": {3, 1}, "dashDot": {4, 3, 1, 3},
		"lgDashDot": {8, 3, 1, 3}, "lgDashDotDot": {8, 3, 1, 3, 1, 3}, "sysDashDot": {3, 1, 1, 1}, "sysDashDotDot": {3, 1, 1, 1, 1, 1}}[name]
	var out []string
	for _, v := range p {
		out = append(out, f(v*w))
	}
	return strings.Join(out, " ")
}

// look is what a shape's properties resolve to.
type look struct {
	fill source
	line []source
	fx   *elem
	fxp  *palette
}

func (d *canvas) look(props []*elem, style *elem) look {
	var l look
	if s := d.styled(style.child("fillRef"), "fillStyleLst"); s.e != nil {
		l.fill = s
	}
	if s := d.styled(style.child("lnRef"), "lnStyleLst"); s.e != nil {
		l.line = append(l.line, s)
	}
	if s := d.styled(style.child("effectRef"), "effectStyleLst"); s.e != nil {
		l.fx, l.fxp = s.e.child("effectLst"), s.pal
	}
	for _, e := range props {
		if k := fillIn(e); k != nil {
			l.fill = source{k, d.pal}
		}
		if k := e.child("ln"); k != nil {
			l.line = append(l.line, source{k, d.pal})
		}
		if k := e.child("effectLst"); k != nil {
			l.fx, l.fxp = k, d.pal
		}
	}
	return l
}

// shadow is an outer shadow as a CSS filter.
func (d *canvas) shadow(l look) string {
	s := l.fx.child("outerShdw")
	if s == nil {
		return ""
	}
	c, ok := l.fxp.first(s)
	if !ok {
		return ""
	}
	sin, cos := math.Sincos(s.num("dir", 0) / 60000 * math.Pi / 180)
	dist := emu(s.num("dist", 0))
	return "filter:drop-shadow(" + d.u(dist*cos) + " " + d.u(dist*sin) + " " + d.u(emu(s.num("blurRad", 0))/2) + " " + c.css() + ");"
}

// shape draws a geometry in its look, w by h.
func (d *canvas) shape(g *geometry, l look, w, h float64, flip string) []*html.Node {
	var out []*html.Node
	fill, hasFill := d.paint(l.fill)
	line, hasLine := d.stroke(l.line)
	if hasFill && fill.picture != nil {
		clip := ""
		if !g.rect && len(g.paths) > 0 {
			clip = polygon(g.paths[0].points, w, h)
		}
		if n := d.picture(fill.picture, d.pal, w, h, clip); n != nil {
			addStyle(n, "position:absolute;left:0;top:0;"+flip)
			out = append(out, n)
		}
		hasFill = false
	}
	if !hasFill && !hasLine {
		return out
	}
	s := svg("svg", "viewBox", "0 0 "+f(max(w, 1))+" "+f(max(h, 1)), "preserveAspectRatio", "none", "aria-hidden", "true",
		"style", "position:absolute;left:0;top:0;overflow:visible;width:"+d.u(max(w, 1))+";height:"+d.u(max(h, 1))+";"+flip+d.shadow(l))
	defs := svg("defs")
	for _, p := range []paint{fill, line.paint} {
		if p.defs != nil && p.defs.Parent == nil {
			if w < 0.5 || h < 0.5 {
				flatten(p.defs, max(w, 1), max(h, 1))
			}
			defs.AppendChild(p.defs)
		}
	}
	if defs.FirstChild != nil {
		s.AppendChild(defs)
	}
	for _, p := range g.paths {
		a := []string{"d", p.d.String(), "fill", "none"}
		if hasFill && !p.noFill {
			a[3] = fill.svg
			if p.shade != 0 {
				c := rgba{0, 0, 0, fill.color.a}
				if p.shade > 0 {
					c = rgba{1, 1, 1, fill.color.a}
				}
				a[3] = mix(fill.color, c, math.Abs(p.shade)).css()
			}
			if strings.Count(a[1], "M") > 1 {
				a = append(a, "fill-rule", "evenodd")
			}
		}
		if hasLine && !p.noStroke {
			a = append(a, line.attrs...)
		}
		s.AppendChild(svg("path", a...))
		if hasLine && !p.noStroke && line.ln != nil && len(p.points) > 1 && !strings.HasSuffix(a[1], "Z") {
			n := len(p.points)
			arrow(s, line, line.ln.child("headEnd"), p.points[0], p.points[1])
			arrow(s, line, line.ln.child("tailEnd"), p.points[n-1], p.points[n-2])
		}
	}
	return append(out, s)
}

// flatten gives a gradient the units of the drawing: a straight line has no
// box to take shares of.
func flatten(n *html.Node, w, h float64) {
	if n.Data != "linearGradient" {
		return
	}
	set(n, "gradientUnits", "userSpaceOnUse")
	for i, a := range n.Attr {
		size := w
		switch a.Key {
		case "y1", "y2":
			size = h
		case "x1", "x2":
		default:
			continue
		}
		n.Attr[i].Val = f(number(strings.TrimSuffix(a.Val, "%"), 0) / 100 * size)
	}
}

func polygon(pts []point, w, h float64) string {
	var b strings.Builder
	b.WriteString("clip-path:polygon(")
	for i, p := range pts {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(f(100*p.x/max(w, 1)) + "% " + f(100*p.y/max(h, 1)) + "%")
	}
	return b.String() + ");"
}

// arrow draws the end of a line at a, which comes from b.
func arrow(s *html.Node, l stroke, e *elem, a, b point) {
	typ := e.attr("type")
	if typ == "" || typ == "none" {
		return
	}
	size := func(k string) float64 { return map[string]float64{"sm": 2, "lg": 5}[e.attr(k)] }
	lw := max(l.width, 2)
	length, width := size("len"), size("w")
	if length == 0 {
		length = 3
	}
	if width == 0 {
		width = 3
	}
	length, width = length*lw, width*lw/2
	dx, dy := b.x-a.x, b.y-a.y
	n := math.Hypot(dx, dy)
	if n == 0 {
		return
	}
	dx, dy = dx/n, dy/n
	at := func(along, across float64) string {
		return f(a.x+dx*along-dy*across) + " " + f(a.y+dy*along+dx*across)
	}
	fill := l.color.css()
	switch typ {
	case "oval":
		s.AppendChild(svg("ellipse", "cx", f(a.x), "cy", f(a.y), "rx", f(length/2), "ry", f(width), "fill", fill))
		return
	case "diamond":
		s.AppendChild(svg("path", "d", "M"+at(-length/2, 0)+"L"+at(0, width)+"L"+at(length/2, 0)+"L"+at(0, -width)+"Z", "fill", fill))
		return
	case "arrow":
		s.AppendChild(svg("path", "d", "M"+at(length, width)+"L"+at(0, 0)+"L"+at(length, -width), "fill", "none", "stroke", fill, "stroke-width", f(l.width)))
		return
	case "stealth":
		s.AppendChild(svg("path", "d", "M"+at(0, 0)+"L"+at(length, width)+"L"+at(length*0.6, 0)+"L"+at(length, -width)+"Z", "fill", fill))
		return
	}
	s.AppendChild(svg("path", "d", "M"+at(0, 0)+"L"+at(length, width)+"L"+at(length, -width)+"Z", "fill", fill))
}

// picture returns a blipFill cut and stretched to w by h.
func (d *canvas) picture(fill *elem, pal *palette, w, h float64, clip string) *html.Node {
	blip := fill.child("blip")
	id := blip.attr("r:embed")
	// an SVG has its raster picture as a fallback
	if v := blip.find("svgBlip"); v != nil {
		if r, ok := d.p().relations(d.part)[v.attr("r:embed")]; ok && d.p().has(r.target) {
			id = v.attr("r:embed")
		}
	}
	src := d.doc.image(d.part, id)
	style := "overflow:hidden;width:" + d.u(w) + ";height:" + d.u(h) + ";" + clip
	if a := blip.child("alphaModFix"); a != nil {
		style += "opacity:" + f(a.num("amt", 1e5)/1e5) + ";"
	}
	if src == "" {
		if id == "" {
			return nil
		}
		return node("div", style+"box-sizing:border-box;border:1px solid #bbb;background:#f3f3f3;")
	}
	img := node("img", "")
	set(img, "src", src)
	set(img, "alt", "")
	if t := fill.child("tile"); t != nil {
		sx, sy := t.num("sx", 1e5)/1e5, t.num("sy", 1e5)/1e5
		if iw, ih := d.doc.imageSize(src); iw*sx >= 2 && ih*sy >= 2 {
			tw, th := iw*sx, ih*sy
			nx, ny := int(math.Ceil(w/tw)), int(math.Ceil(h/th))
			if nx*ny <= 400 {
				box := node("div", style)
				for i := range nx * ny {
					c := node("img", d.box(float64(i%nx)*tw, float64(i/nx)*th, tw, th))
					set(c, "src", src)
					set(c, "alt", "")
					box.AppendChild(c)
				}
				return box
			}
		}
	}
	// srcRect cuts the picture, fillRect moves its edges
	r, to := fill.child("srcRect"), fill.at("stretch/fillRect")
	l0, t0, r0, b0 := r.num("l", 0)/1e5, r.num("t", 0)/1e5, r.num("r", 0)/1e5, r.num("b", 0)/1e5
	fl, ft, fr, fb := to.num("l", 0)/1e5, to.num("t", 0)/1e5, to.num("r", 0)/1e5, to.num("b", 0)/1e5
	iw, ih := (1-fl-fr)/max(0.001, 1-l0-r0), (1-ft-fb)/max(0.001, 1-t0-b0)
	set(img, "style", "position:absolute;display:block;max-width:none;left:"+f(100*(fl-l0*iw))+"%;top:"+f(100*(ft-t0*ih))+"%;width:"+f(100*iw)+"%;height:"+f(100*ih)+"%")
	return node("div", "position:relative;"+style, img)
}

// frame is where an xfrm puts something.
type frame struct {
	x, y, w, h   float64
	rot          float64 // degrees
	flipH, flipV bool
}

func frameOf(x *elem) (frame, bool) {
	if x == nil || x.child("ext") == nil {
		return frame{}, false
	}
	return frame{emu(x.child("off").num("x", 0)), emu(x.child("off").num("y", 0)), emu(x.child("ext").num("cx", 0)), emu(x.child("ext").num("cy", 0)),
		x.num("rot", 0) / 60000, x.flag("flipH"), x.flag("flipV")}, true
}

func (d *canvas) place(fr frame) string {
	s := d.box(fr.x, fr.y, fr.w, fr.h)
	if fr.rot != 0 {
		s += "transform:rotate(" + f(fr.rot) + "deg);"
	}
	return s
}

func (fr frame) flip() string {
	if !fr.flipH && !fr.flipV {
		return ""
	}
	x, y := "1", "1"
	if fr.flipH {
		x = "-1"
	}
	if fr.flipV {
		y = "-1"
	}
	return "transform:scale(" + x + "," + y + ");"
}

// group maps the frames of a group's children to its own.
type group struct{ sx, sy, dx, dy float64 }

func (g group) apply(fr frame) frame {
	if g.sx == 0 {
		return fr
	}
	// a shape on its side is measured across the group
	if a := math.Mod(math.Abs(fr.rot), 180); a > 45 && a < 135 && math.Abs(g.sx-g.sy) > 1e-6 {
		cx, cy := fr.x+fr.w/2, fr.y+fr.h/2
		w, h := fr.w*g.sy, fr.h*g.sx
		cx, cy = cx*g.sx+g.dx, cy*g.sy+g.dy
		fr.x, fr.y, fr.w, fr.h = cx-w/2, cy-h/2, w, h
		return fr
	}
	fr.x, fr.y, fr.w, fr.h = fr.x*g.sx+g.dx, fr.y*g.sy+g.dy, fr.w*g.sx, fr.h*g.sy
	return fr
}

func groupOf(x *elem) (frame, group) {
	fr, _ := frameOf(x)
	c, e := x.child("chOff"), x.child("chExt")
	g := group{1, 1, 0, 0}
	if w := emu(e.num("cx", 0)); w > 0 {
		g.sx = fr.w / w
	}
	if h := emu(e.num("cy", 0)); h > 0 {
		g.sy = fr.h / h
	}
	g.dx, g.dy = -emu(c.num("x", 0))*g.sx, -emu(c.num("y", 0))*g.sy
	return fr, g
}

// link wraps what a shape or a run links to.
func (d *canvas) link(e *elem) string {
	id := e.attr("r:id")
	if id == "" {
		id = e.attr("id")
	}
	r, ok := d.p().relations(d.part)[id]
	if !ok {
		return ""
	}
	if r.external {
		return safeLink(r.target)
	}
	if d.doc.jump != nil {
		return d.doc.jump(r.target)
	}
	return ""
}

// textBody returns the text of a shape, in the rectangle r of it. lists
// are the list styles it inherits, from the most general one on; body its
// bodyPr elements likewise.
func (d *canvas) textBody(tx *elem, lists, body []*elem, style *elem, r [4]float64) *html.Node {
	attr := func(name, def string) string {
		for i := len(body) - 1; i >= 0; i-- {
			if v, ok := body[i].get(name); ok {
				return v
			}
		}
		return def
	}
	inset := func(name string, def float64) string { return d.u(emu(number(attr(name, ""), def))) }
	st := "position:absolute;box-sizing:border-box;display:flex;flex-direction:column;left:" + d.u(r[0]) + ";top:" + d.u(r[1]) + ";width:" + d.u(max(0, r[2]-r[0])) + ";height:" + d.u(max(0, r[3]-r[1])) +
		";padding:" + inset("tIns", 45720) + " " + inset("rIns", 91440) + " " + inset("bIns", 45720) + " " + inset("lIns", 91440) + ";"
	switch attr("anchor", "t") {
	case "ctr":
		st += "justify-content:center;"
	case "b":
		st += "justify-content:flex-end;"
	}
	scale, less := 1.0, 0.0
	for _, b := range body {
		for _, k := range b.children() {
			switch k.name {
			case "normAutofit":
				scale, less = k.num("fontScale", 1e5)/1e5, k.num("lnSpcReduction", 0)/1e5
			case "noAutofit", "spAutoFit":
				scale, less = 1, 0
			}
		}
	}
	switch attr("vert", "horz") {
	case "vert", "eaVert", "mongolianVert":
		st += "writing-mode:vertical-rl;"
	case "vert270":
		st += "writing-mode:sideways-lr;"
	case "wordArtVert", "wordArtVertRtl":
		st += "writing-mode:vertical-rl;text-orientation:upright;"
	}
	in := "min-width:0;"
	if attr("wrap", "square") == "none" {
		in += "white-space:pre;width:max-content;"
		switch d.align(tx.child("p"), lists) {
		case "ctr":
			in += "align-self:center;"
		case "r":
			in += "align-self:flex-end;"
		}
	} else {
		in += "white-space:pre-wrap;overflow-wrap:break-word;"
		if n := number(attr("numCol", ""), 1); n > 1 && n <= 16 {
			in += "columns:" + f(n) + ";column-fill:auto;height:100%;column-gap:" + inset("spcCol", 0) + ";"
		}
	}
	return node("div", st, node("div", in, d.paragraphs(tx, lists, style.child("fontRef"), scale, less)...))
}

func (d *canvas) align(p *elem, lists []*elem) string {
	a := ""
	for _, e := range d.levels(p, lists) {
		if v := e.attr("algn"); v != "" {
			a = v
		}
	}
	return a
}

// levels returns the paragraph properties that apply to p, the strongest
// last.
func (d *canvas) levels(p *elem, lists []*elem) []*elem {
	name := "lvl" + strconv.Itoa(int(p.child("pPr").num("lvl", 0))+1) + "pPr"
	var out []*elem
	for _, l := range lists {
		if e := l.child("defPPr"); e != nil {
			out = append(out, e)
		}
		if e := l.child(name); e != nil {
			out = append(out, e)
		}
	}
	if e := p.child("pPr"); e != nil {
		out = append(out, e)
	}
	return out
}

func last(chain []*elem, name string) *elem {
	for i := len(chain) - 1; i >= 0; i-- {
		if k := chain[i].child(name); k != nil {
			return k
		}
	}
	return nil
}

func lastAttr(chain []*elem, name string) (string, bool) {
	for i := len(chain) - 1; i >= 0; i-- {
		if v, ok := chain[i].get(name); ok {
			return v, true
		}
	}
	return "", false
}

func (d *canvas) typeface(s string) string {
	t := d.pal.theme
	switch s {
	case "+mj-lt":
		return t.major
	case "+mn-lt":
		return t.minor
	case "+mj-ea":
		return t.majorEA
	case "+mn-ea":
		return t.minorEA
	case "+mj-cs", "+mn-cs":
		return ""
	}
	return s
}

// runLook is what the run properties of a chain resolve to.
type runLook struct {
	css  string
	font string
	size float64 // px
	caps string
}

func (d *canvas) run(chain []*elem, base *rgba, scale float64) runLook {
	var l runLook
	num := func(name string, def float64) float64 {
		if v, ok := lastAttr(chain, name); ok {
			return number(v, def)
		}
		return def
	}
	l.size = pt(num("sz", 1800)/100) * scale
	l.font = d.typeface(last(chain, "latin").attr("typeface"))
	if l.font == "" {
		l.font = d.pal.theme.minor
	}
	size := l.size
	if v := num("baseline", 0); v != 0 {
		// (its lines keep the height of the text around it)
		size *= 2.0 / 3
		l.css += "position:relative;line-height:0;top:" + f(-v/1e5) + "em;"
	}
	l.css += "font-size:" + d.u(size) + ";font-family:" + family(l.font, d.typeface(last(chain, "ea").attr("typeface"))) + ";"
	flag := func(name string) bool { v, _ := lastAttr(chain, name); return truth(v, false) }
	if flag("b") {
		l.css += "font-weight:700;"
	}
	if flag("i") {
		l.css += "font-style:italic;"
	}
	var deco []string
	if v, _ := lastAttr(chain, "u"); v != "" && v != "none" {
		deco = append(deco, "underline")
		switch {
		case strings.HasPrefix(v, "dbl"):
			deco = append(deco, "double")
		case strings.HasPrefix(v, "wavy"):
			deco = append(deco, "wavy")
		case strings.HasPrefix(v, "dot"):
			deco = append(deco, "dotted")
		case strings.HasPrefix(v, "dash"):
			deco = append(deco, "dashed")
		}
	}
	if v, _ := lastAttr(chain, "strike"); v != "" && v != "noStrike" {
		deco = append([]string{"line-through"}, deco...)
	}
	if deco != nil {
		l.css += "text-decoration:" + strings.Join(deco, " ") + ";"
	}
	switch l.caps, _ = lastAttr(chain, "cap"); l.caps {
	case "all":
		l.css += "text-transform:uppercase;"
	case "small":
		l.css += "font-variant-caps:small-caps;"
	}
	if v := num("spc", 0); v != 0 {
		l.css += "letter-spacing:" + d.u(pt(v/100)*scale) + ";"
	}
	var fill *elem
	for i := len(chain) - 1; i >= 0 && fill == nil; i-- {
		fill = fillIn(chain[i])
	}
	switch {
	case fill != nil && fill.name == "gradFill":
		if bg := d.css(source{fill, d.pal}); strings.Contains(bg, "gradient") {
			l.css += bg + "background-clip:text;color:transparent;"
			break
		}
		fallthrough
	case fill != nil && fill.name != "noFill":
		if p, ok := d.paint(source{fill, d.pal}); ok && p.picture == nil {
			l.css += "color:" + p.color.css() + ";"
		}
	case fill != nil:
		l.css += "color:transparent;"
	case base != nil:
		l.css += "color:" + base.css() + ";"
	}
	if h := last(chain, "highlight"); h != nil {
		if c, ok := d.pal.first(h); ok {
			l.css += "background:" + c.css() + ";"
		}
	}
	return l
}

// lineHeight returns a line height.
func (d *canvas) lineHeight(e *elem, font string, less float64) string {
	if v := e.child("spcPts"); v != nil {
		return d.u(pt(v.num("val", 0) / 100)) // (autofit leaves it alone)
	}
	k := 1.0
	if v := e.child("spcPct"); v != nil {
		k = v.num("val", 1e5) / 1e5
	}
	return f(lineOf(font) * max(0.1, k-less))
}

func (d *canvas) paragraphs(tx *elem, lists []*elem, fontRef *elem, scale, less float64) []*html.Node {
	var base *rgba
	if c, ok := d.pal.first(fontRef); ok {
		base = &c
	}
	var out []*html.Node
	count := map[int]int{}
	kind := map[int]string{}
	for i, p := range tx.list("p") {
		chain := d.levels(p, lists)
		var runs []*elem
		for _, e := range chain {
			if k := e.child("defRPr"); k != nil {
				runs = append(runs, k)
			}
		}
		num := func(name string) float64 { v, _ := lastAttr(chain, name); return emu(number(v, 0)) }
		// the first run gives the paragraph its line height and its bullet
		// their size
		lead := runs
		empty := true
		for _, k := range p.kids {
			if k.name == "r" || k.name == "fld" {
				if rp := k.child("rPr"); rp != nil {
					lead = append(runs[:len(runs):len(runs)], rp)
				}
				empty = false
				break
			}
		}
		if e := p.child("endParaRPr"); empty && e != nil {
			lead = append(runs[:len(runs):len(runs)], e)
		}
		first := d.run(lead, base, scale)
		st := "margin:0;font-size:" + d.u(first.size) + ";line-height:" + d.lineHeight(last(chain, "lnSpc"), first.font, less) + ";"
		gap := func(name string) string {
			e := last(chain, name)
			if v := e.child("spcPts"); v != nil {
				return d.u(pt(v.num("val", 0)/100) * scale)
			}
			return d.u(e.child("spcPct").num("val", 0) / 1e5 * first.size * lineOf(first.font))
		}
		if i > 0 {
			st += "padding-top:" + gap("spcBef") + ";"
		}
		st += "padding-bottom:" + gap("spcAft") + ";"
		a, _ := lastAttr(chain, "algn")
		switch a {
		case "ctr":
			st += "text-align:center;"
		case "r":
			st += "text-align:right;"
		case "just", "dist":
			st += "text-align:justify;"
		}
		rtl, _ := lastAttr(chain, "rtl")
		side := "left"
		if truth(rtl, false) {
			st += "direction:rtl;"
			side = "right"
		}
		left, indent := num("marL"), num("indent")
		if left != 0 {
			st += "padding-" + side + ":" + d.u(max(0, left)) + ";"
		}
		bullet := d.bullet(chain, int(p.child("pPr").num("lvl", 0)), count, kind, empty)
		if indent != 0 {
			st += "text-indent:" + d.u(max(indent, -left)) + ";"
		}
		n := node("p", st)
		if bullet != nil {
			bs := "display:inline-block;text-indent:0;white-space:pre;" + bullet.css
			if indent < 0 {
				bs += "min-width:" + d.u(min(-indent, left)) + ";text-align:start;"
			}
			b := first
			if !strings.Contains(bullet.css, "color:") && strings.Contains(b.css, "color:") {
				bs += "color:" + cssValue(b.css, "color") + ";"
			}
			n.AppendChild(node("span", bs, text(bullet.text)))
		}
		var tabs []float64
		for _, t := range last(chain, "tabLst").children() {
			tabs = append(tabs, emu(t.num("pos", 0)))
		}
		if len(tabs) > 0 {
			addStyle(n, "tab-size:"+d.u(tabs[0]))
		} else {
			addStyle(n, "tab-size:"+d.u(96))
		}
		for _, k := range p.kids {
			switch k.name {
			case "r", "fld":
				l := d.run(append(runs[:len(runs):len(runs)], k.child("rPr")), base, scale)
				s := k.child("t").textOr("")
				if k.name == "fld" && d.fields != nil {
					s = d.fields(k.attr("type"), s)
				}
				if to, ok := symbol(l.font, s); ok {
					s = to
				} else if sym := last([]*elem{k.child("rPr")}, "sym"); sym != nil {
					if to, ok := symbol(sym.attr("typeface"), s); ok {
						s = to
					}
				}
				r := node("span", l.css, text(s))
				if h := k.at("rPr/hlinkClick"); h != nil {
					if u := d.link(h); u != "" {
						a := node("a", "color:inherit;text-decoration:underline;", r)
						// the color of the run only counts where the link says so
						own := h.find("hlinkClr").attr("val") == "tx" && fillIn(k.child("rPr")) != nil
						if c, ok := d.pal.scheme("hlink"); ok && !own {
							addStyle(r, "color:"+c.css())
						}
						set(a, "href", u)
						r = a
					}
				}
				n.AppendChild(r)
			case "br":
				n.AppendChild(node("br", ""))
			case "m:oMath", "m:oMathPara", "m":
				n.AppendChild(mathNode(k))
			}
		}
		if empty {
			n.AppendChild(node("br", ""))
		}
		out = append(out, n)
	}
	return out
}

func (e *elem) textOr(def string) string {
	if e == nil {
		return def
	}
	return e.text
}

func cssValue(css, name string) string {
	v := ""
	for d := range strings.SplitSeq(css, ";") {
		if k, x, ok := strings.Cut(d, ":"); ok && k == name {
			v = x
		}
	}
	return v
}

type bullet struct{ text, css string }

func (d *canvas) bullet(chain []*elem, lvl int, count map[int]int, kind map[int]string, empty bool) *bullet {
	var b *elem
	for i := len(chain) - 1; i >= 0 && b == nil; i-- {
		for _, k := range chain[i].kids {
			switch k.name {
			case "buNone", "buChar", "buAutoNum", "buBlip":
				b = k
			}
		}
	}
	for l := range count {
		if l > lvl {
			delete(count, l)
		}
	}
	if b == nil || b.name == "buNone" || empty {
		if !empty {
			delete(count, lvl)
		}
		return nil
	}
	out := &bullet{}
	face := last(chain, "buFont").attr("typeface")
	switch b.name {
	case "buBlip":
		out.text = "•"
	case "buChar":
		s, sym := symbol(face, b.attr("char"))
		out.text = s
		if face != "" && !sym {
			out.css += "font-family:" + family(d.typeface(face)) + ";"
		}
		delete(count, lvl)
	case "buAutoNum":
		typ := b.attr("type")
		if kind[lvl] != typ || count[lvl] == 0 {
			count[lvl] = int(b.num("startAt", 1)) - 1
		}
		kind[lvl] = typ
		count[lvl]++
		out.text = counter(count[lvl], typ)
		switch {
		case strings.HasSuffix(typ, "ParenBoth"):
			out.text = "(" + out.text + ")"
		case strings.HasSuffix(typ, "ParenR"):
			out.text += ")"
		case strings.HasSuffix(typ, "Period"):
			out.text += "."
		}
	}
	if s := last(chain, "buSzPct"); s != nil {
		out.css += "font-size:" + f(s.num("val", 1e5)/1e5) + "em;"
	}
	if c, ok := d.pal.first(last(chain, "buClr")); ok {
		out.css += "color:" + c.css() + ";"
	}
	return out
}

// table returns a DrawingML table.
func (d *canvas) table(t *elem, w float64) *html.Node {
	pr := t.child("tblPr")
	style := d.tableStyle(pr.child("tableStyleId").textOr(""))
	var cols []float64
	sum := 0.0
	group := node("colgroup", "")
	for _, c := range t.child("tblGrid").list("gridCol") {
		cols = append(cols, emu(c.num("w", 0)))
		sum += cols[len(cols)-1]
	}
	for _, c := range cols {
		group.AppendChild(node("col", "width:"+d.u(c)+";"))
	}
	body := node("tbody", "")
	rows := t.list("tr")
	for r, tr := range rows {
		row := node("tr", "height:"+d.u(emu(tr.num("h", 0)))+";")
		for c, tc := range tr.list("tc") {
			if tc.flag("hMerge") || tc.flag("vMerge") {
				continue
			}
			// the parts of the style that apply, the strongest last
			var parts []*elem
			add := func(on bool, name string) {
				if p := style.child(name); on && p != nil {
					parts = append(parts, p)
				}
			}
			add(true, "wholeTbl")
			head, foot := pr.flag("firstRow"), pr.flag("lastRow")
			i, j := r, c
			if head {
				i--
			}
			if pr.flag("firstCol") {
				j--
			}
			add(pr.flag("bandRow") && i >= 0 && i%2 == 0, "band1H")
			add(pr.flag("bandRow") && i >= 0 && i%2 == 1, "band2H")
			add(pr.flag("bandCol") && j >= 0 && j%2 == 0, "band1V")
			add(pr.flag("bandCol") && j >= 0 && j%2 == 1, "band2V")
			add(pr.flag("lastCol") && c == len(cols)-1, "lastCol")
			add(pr.flag("firstCol") && c == 0, "firstCol")
			add(foot && r == len(rows)-1, "lastRow")
			add(head && r == 0, "firstRow")
			cp := tc.child("tcPr")
			ins := func(n string, def float64) string { return d.u(emu(cp.num(n, def))) }
			st := "box-sizing:border-box;padding:" + ins("marT", 45720) + " " + ins("marR", 91440) + " " + ins("marB", 45720) + " " + ins("marL", 91440) + ";"
			st += "vertical-align:" + map[string]string{"ctr": "middle", "b": "bottom"}[cp.attr("anchor")] + ";"
			if cp.attr("anchor") == "" || cp.attr("anchor") == "t" {
				st = strings.Replace(st, "vertical-align:;", "vertical-align:top;", 1)
			}
			var fill source
			def := &elem{name: "defRPr"}
			var ink *elem
			for _, p := range parts {
				if k := fillIn(p.at("tcStyle/fill")); k != nil {
					fill = source{k, d.pal}
				} else if k := d.styled(p.at("tcStyle/fillRef"), "fillStyleLst"); k.e != nil {
					fill = k
				}
				tx := p.child("tcTxStyle")
				if v := tx.attr("b"); v == "on" {
					def.attrs = append(def.attrs, attr{"b", "1"})
				}
				if v := tx.attr("i"); v == "on" {
					def.attrs = append(def.attrs, attr{"i", "1"})
				}
				if tx != nil {
					if _, ok := d.pal.first(tx); ok {
						ink = tx
					}
				}
			}
			if k := fillIn(cp); k != nil {
				fill = source{k, d.pal}
			}
			st += d.css(fill)
			side := func(css, own, outer, inner string, edge bool) {
				ln := cp.child(own)
				var chain []source
				for _, p := range parts {
					n := inner
					if edge {
						n = outer
					}
					b := p.at("tcStyle/tcBdr/" + n)
					if k := b.child("ln"); k != nil {
						chain = append(chain, source{k, d.pal})
					} else if s := d.styled(b.child("lnRef"), "lnStyleLst"); s.e != nil {
						chain = append(chain, s)
					}
				}
				if ln != nil {
					chain = append(chain, source{ln, d.pal})
				}
				if s, ok := d.stroke(chain); ok {
					kind := "solid"
					if len(s.attrs) > 0 && strings.Contains(strings.Join(s.attrs, " "), "dasharray") {
						kind = "dashed"
					}
					st += "border-" + css + ":" + d.u(s.width) + " " + kind + " " + s.color.css() + ";"
				}
			}
			cs, rs := max(1, int(tc.num("gridSpan", 1))), max(1, int(tc.num("rowSpan", 1)))
			side("left", "lnL", "left", "insideV", c == 0)
			side("right", "lnR", "right", "insideV", c+cs >= len(cols))
			side("top", "lnT", "top", "insideH", r == 0)
			side("bottom", "lnB", "bottom", "insideH", r+rs >= len(rows))
			switch cp.attr("vert") {
			case "vert", "eaVert":
				st += "writing-mode:vertical-rl;"
			case "vert270":
				st += "writing-mode:sideways-lr;"
			}
			tx := tc.child("txBody")
			lists := append(d.styles(nil), &elem{name: "tbl", kids: []*elem{{name: "defPPr", kids: []*elem{def}}}}, tx.child("lstStyle"))
			cell := node("td", st+"white-space:pre-wrap;overflow-wrap:break-word;", d.paragraphs(tx, lists, ink, 1, 0)...)
			if cs > 1 {
				set(cell, "colspan", strconv.Itoa(min(cs, 1000)))
			}
			if rs > 1 {
				set(cell, "rowspan", strconv.Itoa(min(rs, 1000)))
			}
			row.AppendChild(cell)
		}
		body.AppendChild(row)
	}
	return node("table", "border-collapse:collapse;table-layout:fixed;width:"+d.u(max(sum, 1))+";", group, body)
}

// tableStyle returns a table style by its ID. Files leave out the default
// one (Medium Style 2, Accent 1) when they use no other.
func (d *canvas) tableStyle(id string) *elem {
	for _, s := range d.tables.children() {
		if s.attr("styleId") == id {
			return s
		}
	}
	if !strings.EqualFold(id, "{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}") {
		return nil
	}
	e := func(name string, attrs []attr, kids ...*elem) *elem {
		return &elem{name: name, attrs: attrs, kids: kids}
	}
	clr := func(name string, mods ...*elem) *elem {
		return e("schemeClr", []attr{{"val", name}}, mods...)
	}
	fill := func(mods ...*elem) *elem { return e("fill", nil, e("solidFill", nil, clr("accent1", mods...))) }
	tint := func(v string) *elem { return e("tint", []attr{{"val", v}}) }
	line := func(n, w string) *elem {
		return e(n, nil, e("ln", []attr{{"w", w}}, e("solidFill", nil, clr("lt1"))))
	}
	part := func(name, ink string, bold bool, f *elem, borders ...*elem) *elem {
		b := "off"
		if bold {
			b = "on"
		}
		return e(name, nil, e("tcTxStyle", []attr{{"b", b}}, clr(ink)), e("tcStyle", nil, e("tcBdr", nil, borders...), f))
	}
	return e("tblStyle", nil,
		part("wholeTbl", "dk1", false, fill(tint("20000")), line("left", "12700"), line("right", "12700"), line("top", "12700"), line("bottom", "12700"), line("insideH", "12700"), line("insideV", "12700")),
		e("band1H", nil, e("tcStyle", nil, fill(tint("40000")))), e("band1V", nil, e("tcStyle", nil, fill(tint("40000")))),
		part("lastCol", "lt1", true, fill()), part("firstCol", "lt1", true, fill()),
		part("lastRow", "lt1", true, fill(), line("top", "38100")), part("firstRow", "lt1", true, fill(), line("bottom", "38100")))
}

// graphic returns what a graphicFrame holds: a table, a chart or a
// diagram, w by h.
func (d *canvas) graphic(data *elem, w, h float64) []*html.Node {
	if t := data.child("tbl"); t != nil {
		return []*html.Node{d.table(t, w)}
	}
	rels := d.p().relations(d.part)
	if c := data.child("chart"); c != nil {
		if r, ok := rels[c.attr("r:id")]; ok {
			return d.chart(r.target, w, h)
		}
	}
	if ids := data.child("relIds"); ids != nil {
		// a diagram: the shapes PowerPoint laid out for it
		r, ok := rels[ids.attr("r:dm")]
		if !ok {
			return nil
		}
		part := ""
		if e := d.p().xml(r.target).find("dataModelExt"); e != nil {
			part = rels[e.attr("relId")].target
		}
		if part == "" {
			part = path.Join(path.Dir(r.target), strings.Replace(path.Base(r.target), "data", "drawing", 1))
		}
		if x := d.p().xml(part); x != nil {
			q := *d
			q.part = part
			return q.tree(x.child("spTree"), group{}, nil)
		}
	}
	return nil
}

// tree draws the shapes of a group or a slide. skip can take a shape out,
// and inherit finds what a placeholder is based on.
func (d *canvas) tree(t *elem, g group, inherit func(*elem) []*elem) []*html.Node {
	var out []*html.Node
	for _, e := range t.children() {
		var c *elem
		for _, k := range e.kids {
			if strings.HasPrefix(k.name, "nv") {
				c = k.child("cNvPr")
			}
		}
		if c.flag("hidden") {
			continue
		}
		var n *html.Node
		switch e.name {
		case "sp", "cxnSp", "wsp":
			n = d.sp(e, g, inherit)
		case "pic":
			n = d.pic(e, g, inherit)
		case "grpSp", "wgp":
			x := e.at("grpSpPr/xfrm")
			fr, in := groupOf(x)
			fr = g.apply(fr)
			if g.sx != 0 {
				in = group{in.sx * g.sx, in.sy * g.sy, in.dx * g.sx, in.dy * g.sy}
			}
			n = node("div", d.place(fr), node("div", "position:absolute;inset:0;"+fr.flip(), d.tree(e, in, inherit)...))
		case "graphicFrame":
			fr, ok := frameOf(e.child("xfrm"))
			if !ok && inherit != nil {
				for _, b := range inherit(e.at("nvGraphicFramePr/nvPr/ph")) {
					if f, has := frameOf(b.at("spPr/xfrm")); has {
						fr = f
					}
				}
			}
			fr = g.apply(fr)
			n = node("div", d.place(fr), d.graphic(e.at("graphic/graphicData"), fr.w, fr.h)...)
		}
		if n == nil {
			continue
		}
		if v := c.attr("descr"); v != "" && (e.name == "pic" || e.name == "graphicFrame" && n.FirstChild == nil) {
			if img := findTag(n, "img"); img != nil {
				for i := range img.Attr {
					if img.Attr[i].Key == "alt" {
						img.Attr[i].Val = clean(v)
					}
				}
			}
		}
		if u := d.link(c.child("hlinkClick")); u != "" {
			a := node("a", "position:absolute;inset:0;")
			set(a, "href", u)
			label := c.attr("descr")
			if label == "" {
				label = c.attr("name")
			}
			set(a, "aria-label", clean(label))
			n.AppendChild(a)
		}
		out = append(out, n)
	}
	return out
}

func findTag(n *html.Node, tag string) *html.Node {
	if n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if m := findTag(c, tag); m != nil {
			return m
		}
	}
	return nil
}

func (d *canvas) sp(e *elem, g group, inherit func(*elem) []*elem) *html.Node {
	var bases []*elem
	var ph *elem
	for _, k := range e.kids {
		if strings.HasPrefix(k.name, "nv") {
			ph = k.at("nvPr/ph")
		}
	}
	if ph != nil && inherit != nil {
		bases = inherit(ph)
	}
	var props, body, lists []*elem
	if d.styles != nil {
		lists = d.styles(ph)
	}
	var fr frame
	ok := false
	geo := e.child("spPr")
	for _, b := range append(bases, e) {
		s := b.child("spPr")
		props = append(props, s)
		if f, has := frameOf(s.child("xfrm")); has {
			fr, ok = f, true
		}
		if s.child("prstGeom") != nil || s.child("custGeom") != nil {
			geo = s
		}
		tx := b.child("txBody")
		body = append(body, tx.child("bodyPr"), b.child("bodyPr"))
		lists = append(lists, tx.child("lstStyle"))
	}
	if !ok {
		return nil
	}
	fr = g.apply(fr)
	gm := shapeOf(geo, fr.w, fr.h)
	l := d.look(props, e.child("style"))
	n := node("div", d.place(fr), d.shape(gm, l, fr.w, fr.h, fr.flip())...)
	r := gm.text
	if x, ok := frameOf(e.child("txXfrm")); ok {
		x = g.apply(x)
		r = [4]float64{x.x - fr.x, x.y - fr.y, x.x - fr.x + x.w, x.y - fr.y + x.h}
	}
	if tx := e.child("txBody"); tx != nil && hasText(tx) {
		t := d.textBody(tx, lists, body, e.child("style"), r)
		if fr.flipV {
			addStyle(t, "transform:rotate(180deg)")
		}
		n.AppendChild(t)
	} else if tx := e.at("txbx/txbxContent"); tx != nil && d.block != nil {
		b := e.child("bodyPr")
		in := func(k string, def float64) float64 { return emu(b.num(k, def)) }
		lr, tb := in("lIns", 91440), in("tIns", 45720)
		st := "position:absolute;box-sizing:border-box;display:flex;flex-direction:column;left:" + d.u(r[0]) + ";top:" + d.u(r[1]) + ";width:" + d.u(r[2]-r[0]) + ";height:" + d.u(r[3]-r[1]) +
			";padding:" + d.u(tb) + " " + d.u(in("rIns", 91440)) + " " + d.u(in("bIns", 45720)) + " " + d.u(lr) + ";"
		st += map[string]string{"ctr": "justify-content:center;", "b": "justify-content:flex-end;"}[b.attr("anchor")]
		if v := b.attr("vert"); v == "vert" || v == "eaVert" {
			st += "writing-mode:vertical-rl;"
		} else if v == "vert270" {
			st += "writing-mode:sideways-lr;"
		}
		if c, ok := d.pal.first(e.at("style/fontRef")); ok {
			st += "color:" + c.css() + ";"
		}
		n.AppendChild(node("div", st, node("div", "min-width:0;", d.block(tx, r[2]-r[0]-lr-in("rIns", 91440))...)))
	}
	if n.FirstChild == nil {
		return nil
	}
	return n
}

func hasText(tx *elem) bool {
	for _, p := range tx.list("p") {
		for _, k := range p.kids {
			if k.name != "pPr" && k.name != "endParaRPr" {
				return true
			}
		}
	}
	return false
}

func (d *canvas) pic(e *elem, g group, inherit func(*elem) []*elem) *html.Node {
	fr, ok := frameOf(e.at("spPr/xfrm"))
	var from []*elem
	if ph := e.at("nvPicPr/nvPr/ph"); ph != nil && inherit != nil {
		from = inherit(ph)
	}
	own := ok
	for _, b := range from { // (the closest comes last)
		if f, has := frameOf(b.at("spPr/xfrm")); has && !own {
			fr, ok = f, true
		}
	}
	if !ok {
		return nil
	}
	fr = g.apply(fr)
	return node("div", d.place(fr), d.picIn(e, fr, from...)...)
}

// picIn draws a picture. Its shape and look can come from the placeholders
// it fills.
func (d *canvas) picIn(e *elem, fr frame, from ...*elem) []*html.Node {
	var shape *elem
	var props []*elem
	for _, b := range append(slices.Clip(from), e) {
		p := b.child("spPr")
		props = append(props, p)
		if shape == nil || p.child("prstGeom") != nil || p.child("custGeom") != nil {
			shape = p
		}
	}
	gm := shapeOf(shape, fr.w, fr.h)
	l := d.look(props, e.child("style"))
	back := l
	back.line = nil
	out := d.shape(gm, back, fr.w, fr.h, fr.flip())
	clip := ""
	if !gm.rect && len(gm.paths) > 0 {
		clip = polygon(gm.paths[0].points, fr.w, fr.h)
	}
	if n := d.picture(e.child("blipFill"), d.pal, fr.w, fr.h, clip); n != nil {
		addStyle(n, "position:absolute;left:0;top:0;"+fr.flip()+d.shadow(l))
		out = append(out, n)
	}
	l.fill, l.fx = source{}, nil
	return append(out, d.shape(gm, l, fr.w, fr.h, fr.flip())...)
}

// mathNode writes an equation with fractions, scripts, roots and matrices
// as inline boxes.
func mathNode(e *elem) *html.Node {
	n := node("span", `font-family:"Cambria Math","STIX Two Math","Times New Roman",serif;white-space:nowrap;`)
	set(n, "role", "math")
	if e.name == "m:oMathPara" {
		n.Data = "div"
		addStyle(n, "text-align:center")
	}
	mathIn(n, e)
	return n
}

func mathIn(n *html.Node, e *elem) {
	part := func(name, style string) *html.Node {
		s := node("span", style)
		mathIn(s, e.child(name))
		return s
	}
	for _, k := range e.children() {
		e = k
		chr := func(name, def string) string {
			for _, c := range k.kids {
				if c.name == k.name+"Pr" {
					if v := c.child("m:" + name); v != nil {
						if len(v.attrs) > 0 {
							return v.attrs[0].val
						}
						return ""
					}
				}
			}
			return def
		}
		switch k.name {
		case "m:r":
			s := k.child("m:t").textOr("")
			st := "font-style:italic;"
			if v := k.at("m:rPr/m:sty"); v != nil && len(v.attrs) > 0 && v.attrs[0].val == "p" || strings.IndexFunc(s, func(r rune) bool { return r >= 'A' && r <= 'z' || r >= 'α' && r <= 'ω' }) < 0 {
				st = ""
			}
			n.AppendChild(node("span", st, text(s)))
		case "m:f":
			n.AppendChild(node("span", "display:inline-flex;flex-direction:column;vertical-align:middle;text-align:center;margin:0 .15em;line-height:1.15;",
				part("m:num", "border-bottom:.06em solid;padding:0 .2em;"), part("m:den", "padding:0 .2em;")))
		case "m:sSup":
			mathIn(n, k.child("m:e"))
			n.AppendChild(part("m:sup", "font-size:.7em;vertical-align:.6em;line-height:0;"))
		case "m:sSub":
			mathIn(n, k.child("m:e"))
			n.AppendChild(part("m:sub", "font-size:.7em;vertical-align:-.3em;line-height:0;"))
		case "m:sSubSup":
			mathIn(n, k.child("m:e"))
			n.AppendChild(node("span", "display:inline-flex;flex-direction:column;vertical-align:middle;font-size:.7em;line-height:1.1;", part("m:sup", ""), part("m:sub", "")))
		case "m:rad":
			n.AppendChild(part("m:deg", "font-size:.6em;vertical-align:.7em;line-height:0;margin-right:-.4em;"))
			n.AppendChild(node("span", "", text("√")))
			n.AppendChild(part("m:e", "border-top:.06em solid;padding:0 .1em;"))
		case "m:nary":
			n.AppendChild(node("span", "display:inline-flex;flex-direction:column;vertical-align:middle;text-align:center;line-height:1;margin:0 .1em;",
				part("m:sup", "font-size:.6em;"), node("span", "font-size:1.4em;", text(chr("chr", "∫"))), part("m:sub", "font-size:.6em;")))
			mathIn(n, k.child("m:e"))
		case "m:d":
			n.AppendChild(text(chr("begChr", "(")))
			for i, x := range k.list("m:e") {
				if i > 0 {
					n.AppendChild(text(chr("sepChr", "|")))
				}
				mathIn(n, x)
			}
			n.AppendChild(text(chr("endChr", ")")))
		case "m:func":
			mathIn(n, k.child("m:fName"))
			n.AppendChild(text("\u2009"))
			mathIn(n, k.child("m:e"))
		case "m:acc":
			n.AppendChild(node("span", "position:relative;display:inline-block;", part("m:e", ""),
				node("span", "position:absolute;left:0;right:0;top:-.35em;text-align:center;line-height:1;", text(strings.TrimSpace(accent(chr("chr", "^")))))))
		case "m:bar":
			n.AppendChild(part("m:e", "border-top:.06em solid;"))
		case "m:m":
			t := node("span", "display:inline-table;vertical-align:middle;text-align:center;border-spacing:.4em 0;")
			for _, r := range k.list("m:mr") {
				tr := node("span", "display:table-row;")
				for _, c := range r.list("m:e") {
					td := node("span", "display:table-cell;")
					mathIn(td, c)
					tr.AppendChild(td)
				}
				t.AppendChild(tr)
			}
			n.AppendChild(t)
		case "m:limLow", "m:limUpp":
			st := "display:inline-flex;flex-direction:column;vertical-align:middle;text-align:center;line-height:1.1;"
			a, b := part("m:e", ""), part("m:lim", "font-size:.7em;")
			if k.name == "m:limUpp" {
				a, b = b, a
			}
			n.AppendChild(node("span", st, a, b))
		case "r":
			if t := k.child("t"); t != nil {
				n.AppendChild(text(t.text))
			}
		default:
			if !strings.HasSuffix(k.name, "Pr") {
				mathIn(n, k)
			}
		}
	}
}

func accent(s string) string {
	switch s {
	case "\u0302":
		return "^"
	case "\u0303":
		return "~"
	case "\u0304", "\u0305":
		return "¯"
	case "\u0307":
		return "˙"
	case "\u0308":
		return "¨"
	case "\u20d7":
		return "→"
	}
	return s
}
