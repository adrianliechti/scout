package office

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Charts are drawn from the values a document keeps with them, as SVG with
// real text.

type series struct {
	name   string
	cats   []string
	vals   []float64 // NaN: none
	xs     []float64 // of scatter charts
	size   []float64 // of bubbles
	fill   paint
	line   stroke
	noLine bool
	points map[int]paint
	labels *elem
	e      *elem
	format string
}

type plot struct {
	kind     string // barChart, lineChart...
	e        *elem
	series   []*series
	grouping string
	horiz    bool
	second   bool // on the secondary axis
}

type chartText struct {
	size  float64
	color string
	css   string
}

func cache(e *elem) (*elem, string) {
	for _, k := range e.children() {
		switch k.name {
		case "strCache", "numCache", "strLit", "numLit":
			return k, k.child("formatCode").textOr("")
		case "strRef", "numRef", "rich":
			return cache(k)
		case "multiLvlStrRef":
			return k.at("multiLvlStrCache/lvl"), ""
		}
	}
	return nil, ""
}

const maxPoints = 20_000

func pointsOf(e *elem) (out []string, format string) {
	c, format := cache(e)
	n := int(c.child("ptCount").num("val", 0))
	for _, p := range c.list("pt") {
		n = max(n, int(p.num("idx", 0))+1)
	}
	out = make([]string, min(max(0, n), maxPoints))
	for _, p := range c.list("pt") {
		if i := int(p.num("idx", -1)); i >= 0 && i < len(out) {
			out[i] = p.child("v").textOr("")
		}
	}
	return out, format
}

func floats(s []string) []float64 {
	out := make([]float64, len(s))
	for i, v := range s {
		out[i] = number(v, math.NaN())
	}
	return out
}

func richText(e *elem) string {
	var b strings.Builder
	for i, p := range e.list("p") {
		if i > 0 {
			b.WriteByte(' ')
		}
		for _, r := range p.kids {
			b.WriteString(r.child("t").textOr(""))
		}
	}
	return strings.TrimSpace(b.String())
}

func (d *canvas) chart(part string, w, h float64) []*html.Node {
	x := d.p().xml(part)
	c := x.child("chart")
	if c == nil || w < 1 || h < 1 {
		return nil
	}
	q := *d
	q.part = part
	pal := *d.pal
	if m := x.child("clrMapOvr"); m != nil {
		pal.remap = map[string]string{}
		for _, a := range m.attrs {
			pal.remap[a.name] = a.val
		}
	}
	q.pal = &pal
	g := &chartDraw{canvas: &q, w: w, h: h, root: x}
	return g.draw(c)
}

type chartDraw struct {
	*canvas
	w, h float64
	root *elem
	out  *html.Node
}

func (g *chartDraw) textLook(e *elem, size float64, ink rgba) chartText {
	t := chartText{size: pt(size), color: ink.css()}
	for _, s := range []*elem{g.root.child("txPr"), e.child("txPr"), e.at("tx/rich")} {
		for _, rp := range []*elem{s.at("p/pPr/defRPr"), s.at("p/r/rPr")} {
			if rp == nil {
				continue
			}
			if v := rp.num("sz", 0); v > 0 && (e == nil || s != g.root.child("txPr") || size == 10) {
				t.size = pt(v / 100)
			}
			if p, ok := g.paint(source{fillIn(rp), g.pal}); ok {
				t.color = p.color.css()
			}
			if v, ok := rp.get("b"); ok {
				t.css = strings.ReplaceAll(t.css, "font-weight:700;", "")
				if truth(v, false) {
					t.css += "font-weight:700;"
				}
			}
			if n := g.typeface(rp.child("latin").attr("typeface")); n != "" {
				t.css += "font-family:" + family(n) + ";"
			}
		}
	}
	return t
}

func (g *chartDraw) text(s string, x, y float64, t chartText, anchor string, rot float64) {
	if s == "" {
		return
	}
	n := svg("text", "x", f(x), "y", f(y), "font-size", f(t.size), "fill", t.color, "text-anchor", anchor, "style", strings.TrimSuffix(t.css, ";"))
	if rot != 0 {
		set(n, "transform", "rotate("+f(rot)+" "+f(x)+" "+f(y)+")")
	}
	n.AppendChild(text(s))
	g.out.AppendChild(n)
}

func (g *chartDraw) line(x1, y1, x2, y2 float64, attrs ...string) {
	g.out.AppendChild(svg("path", append([]string{"d", "M" + f(x1) + " " + f(y1) + "L" + f(x2) + " " + f(y2), "fill", "none"}, attrs...)...))
}

func (g *chartDraw) defs(p paint) {
	if p.defs != nil && p.defs.Parent == nil {
		n := svg("defs")
		n.AppendChild(p.defs)
		g.out.AppendChild(n)
	}
}

// width estimates how wide text is.
func (t chartText) width(s string) float64 {
	n := 0.0
	for _, r := range s {
		if r > 0x2e80 {
			n++
		} else {
			n += 0.53
		}
	}
	return n * t.size
}

func (g *chartDraw) read(c *elem) []*plot {
	var plots []*plot
	area := c.child("plotArea")
	// the axes on the right belong to the second pair
	second := map[string]bool{}
	n := 0
	for _, k := range area.children() {
		if k.name == "valAx" {
			if n++; n > 1 && (k.child("crosses").val() == "max" || k.child("axPos").val() == "r") {
				second[k.child("axId").val()] = true
			}
		}
	}
	idx := 0
	for _, k := range area.children() {
		if !strings.HasSuffix(k.name, "Chart") {
			continue
		}
		p := &plot{kind: strings.TrimSuffix(k.name, "3DChart"), e: k, grouping: k.child("grouping").val(), horiz: k.child("barDir").val() == "bar"}
		if p.kind == k.name {
			p.kind = strings.TrimSuffix(k.name, "Chart")
		}
		for _, a := range k.list("axId") {
			p.second = p.second || second[a.val()]
		}
		vary := k.child("varyColors").on() && len(k.list("ser")) == 1 || p.kind == "pie" || p.kind == "doughnut" || p.kind == "ofPie"
		for _, s := range k.list("ser") {
			v := &series{e: s, points: map[int]paint{}, labels: s.child("dLbls")}
			if v.labels == nil {
				v.labels = k.child("dLbls")
			}
			names, _ := pointsOf(s.child("tx"))
			v.name = strings.Join(names, " ")
			if t := s.at("tx/v"); t != nil {
				v.name = t.text
			}
			cat := s.child("cat")
			if cat == nil {
				cat = s.child("xVal")
			}
			var cf string
			v.cats, cf = pointsOf(cat)
			v.xs = floats(v.cats)
			if cf != "" && cf != "General" {
				for i, x := range v.xs {
					if !math.IsNaN(x) {
						v.cats[i], _ = formatNumber(x, cf, false)
					}
				}
			}
			val := s.child("val")
			if val == nil {
				val = s.child("yVal")
			}
			vs, vf := pointsOf(val)
			v.vals, v.format = floats(vs), vf
			bs, _ := pointsOf(s.child("bubbleSize"))
			v.size = floats(bs)
			accent := func(i int) paint {
				c, _ := g.pal.scheme("accent" + strconv.Itoa(i%6+1))
				if k := i / 6; k > 0 {
					c = mix(c, rgba{a: 1}, min(0.6, 0.25*float64(k)))
				}
				return paint{svg: c.css(), color: c}
			}
			v.fill = accent(int(s.child("idx").num("val", float64(idx))))
			pr := s.child("spPr")
			if f := fillIn(pr); f != nil && f.name != "blipFill" {
				if f.name == "noFill" {
					v.fill = paint{svg: "none"}
				} else if q, ok := g.paint(source{f, g.pal}); ok {
					v.fill = q
				}
			}
			if ln := pr.child("ln"); ln != nil {
				var ok bool
				if v.line, ok = g.stroke([]source{{ln, g.pal}}); !ok {
					v.noLine = fillIn(ln) != nil
				}
			}
			if vary {
				for i := range v.vals {
					v.points[i] = accent(i)
				}
			}
			for _, dp := range s.list("dPt") {
				if q, ok := g.paint(source{fillIn(dp.child("spPr")), g.pal}); ok && q.picture == nil {
					v.points[int(dp.child("idx").num("val", 0))] = q
				}
			}
			p.series = append(p.series, v)
			idx++
		}
		plots = append(plots, p)
	}
	return plots
}

type axis struct {
	e        *elem
	min, max float64
	step     float64
	format   string
	log      bool
	hidden   bool
	reversed bool
}

func nice(v float64) float64 {
	e := math.Pow(10, math.Floor(math.Log10(v)))
	switch m := v / e; {
	case m <= 1:
		return e
	case m <= 2:
		return 2 * e
	case m <= 5:
		return 5 * e
	}
	return 10 * e
}

func (g *chartDraw) axis(e *elem, lo, hi float64, percent bool, room float64) axis {
	a := axis{e: e, format: e.child("numFmt").attr("formatCode"), hidden: e.child("delete").on(), reversed: e.at("scaling/orientation").val() == "maxMin"}
	if math.IsInf(lo, 1) {
		lo, hi = 0, 1
	}
	if percent {
		lo, hi = min(0, lo), 1
		if a.format == "" || a.format == "General" {
			a.format = "0%"
		}
	}
	if lo > 0 && (hi-lo) > hi/6 || lo > 0 && hi == lo {
		lo = 0
	}
	if hi < 0 {
		hi = 0
	}
	if hi <= lo {
		hi = lo + 1
	}
	sc := e.child("scaling")
	fixedLo, fixedHi := sc.child("min"), sc.child("max")
	lo, hi = fixedLo.num("val", lo), fixedHi.num("val", hi)
	a.step = nice((hi - lo) / max(2, min(10, room/34)))
	if v := e.child("majorUnit").num("val", 0); v > 0 && (hi-lo)/v < 200 {
		a.step = v
	}
	a.min, a.max = lo, hi
	if fixedLo == nil {
		a.min = math.Floor(lo/a.step+1e-9) * a.step
		if lo < 0 && !percent && lo-a.min < a.step*0.05 {
			a.min -= a.step
		}
	}
	if fixedHi == nil {
		a.max = math.Ceil(hi/a.step-1e-9) * a.step
		if !percent && hi > 0 && a.max-hi < (hi-a.min)*0.05 {
			a.max += a.step
		}
	}
	if a.max <= a.min {
		a.max = a.min + 1
	}
	return a
}

func (a axis) at(v float64) float64 {
	t := (v - a.min) / (a.max - a.min)
	if a.reversed {
		t = 1 - t
	}
	return t
}

func (a axis) label(v float64) string {
	if a.e.child("tickLblPos").val() == "none" {
		return ""
	}
	if math.Abs(v) < a.step*1e-9 {
		v = 0
	}
	if a.format == "" || a.format == "General" {
		return general(v)
	}
	s, _ := formatNumber(v, a.format, false)
	return s
}

func (g *chartDraw) draw(c *elem) []*html.Node {
	d := g.canvas
	var out []*html.Node
	props := d.look([]*elem{g.root.child("spPr")}, nil)
	shape := presetShape("rect", nil, g.w, g.h)
	out = append(out, d.shape(shape, props, g.w, g.h, "")...)
	s := svg("svg", "viewBox", "0 0 "+f(g.w)+" "+f(g.h), "role", "img", "style",
		"position:absolute;left:0;top:0;width:"+d.u(g.w)+";height:"+d.u(g.h)+";font-family:"+family(d.pal.theme.minor))
	g.out = s
	plots := g.read(c)
	ink := rgba{0.35, 0.35, 0.35, 1}
	if bg, ok := d.paint(props.fill); ok && bg.color.luminance() < 0.4 {
		ink = rgba{0.9, 0.9, 0.9, 1}
	}
	l, t, r, b := 10.0, 10.0, g.w-10, g.h-8

	title := richText(c.at("title/tx/rich"))
	if title == "" {
		names, _ := pointsOf(c.at("title/tx"))
		title = strings.Join(names, " ")
	}
	if title == "" && (c.child("title") != nil || c.child("autoTitleDeleted") != nil && !c.child("autoTitleDeleted").on()) && len(plots) == 1 && len(plots[0].series) == 1 {
		title = plots[0].series[0].name
	}
	if title != "" {
		look := g.textLook(c.child("title"), 14, ink)
		g.text(title, g.w/2, t+look.size, look, "middle", 0)
		if !c.at("title/overlay").on() {
			t += look.size * 1.7
		}
		set(s, "aria-label", clean(title))
	}
	// a pie has an entry for each of its points
	type entry struct {
		name string
		p    paint
		line bool
	}
	var entries []entry
	for _, p := range plots {
		for _, v := range p.series {
			if p.kind == "pie" || p.kind == "doughnut" {
				for i, c := range v.cats {
					entries = append(entries, entry{c, v.points[i], false})
				}
				break
			}
			q := v.fill
			line := p.kind == "line" || p.kind == "scatter" || p.kind == "radar"
			if line && v.line.svg != "" {
				q = v.line.paint
			}
			entries = append(entries, entry{v.name, q, line})
		}
	}
	if lg := c.child("legend"); lg != nil && len(entries) > 0 && len(entries) <= 60 {
		drop := map[int]bool{}
		for _, e := range lg.list("legendEntry") {
			if e.child("delete").on() {
				drop[int(e.child("idx").num("val", -1))] = true
			}
		}
		look := g.textLook(lg, 10, ink)
		lh := look.size * 1.6
		var widths []float64
		total, widest := 0.0, 0.0
		var kept []entry
		for i, e := range entries {
			if drop[i] {
				continue
			}
			w := look.width(e.name) + look.size*2.2
			kept, widths = append(kept, e), append(widths, w)
			total += w
			widest = max(widest, w)
		}
		key := func(e entry, x, y float64) {
			g.defs(e.p)
			k := look.size * 0.7
			if e.line {
				g.line(x, y-k/2, x+look.size*1.3, y-k/2, "stroke", e.p.svg, "stroke-width", "2.5")
			} else {
				g.out.AppendChild(svg("rect", "x", f(x), "y", f(y-k), "width", f(k), "height", f(k), "fill", e.p.svg))
			}
			g.text(e.name, x+look.size*1.5, y, look, "start", 0)
		}
		switch pos := lg.child("legendPos").val(); pos {
		case "t", "b":
			rows := [][]int{nil}
			w := 0.0
			for i := range kept {
				if w+widths[i] > r-l && w > 0 {
					rows, w = append(rows, nil), 0
				}
				w += widths[i]
				rows[len(rows)-1] = append(rows[len(rows)-1], i)
			}
			y := b - lh*float64(len(rows)) + look.size
			if pos == "t" {
				y = t + look.size
				t += lh * float64(len(rows))
			} else {
				b -= lh * float64(len(rows))
			}
			for _, row := range rows {
				w := 0.0
				for _, i := range row {
					w += widths[i]
				}
				x := (g.w - w) / 2
				for _, i := range row {
					key(kept[i], x, y)
					x += widths[i]
				}
				y += lh
			}
		default:
			x := r - min(widest, g.w*0.4)
			if pos == "l" {
				x = l
				l += widest
			} else {
				r = x - 8
			}
			y := (t+b)/2 - lh*float64(len(kept))/2 + look.size
			for i := range kept {
				key(kept[i], x, y)
				y += lh
			}
		}
	}
	if len(plots) == 0 {
		return append(out, s)
	}
	switch plots[0].kind {
	case "pie", "doughnut", "ofPie":
		g.pie(plots[0], l, t, r, b, ink)
	case "radar":
		g.radar(plots[0], l, t, r, b, ink)
	default:
		g.axes(c.child("plotArea"), plots, l, t, r, b, ink)
	}
	return append(out, s)
}

func (g *chartDraw) label(v *series, i int, percent float64) string {
	e := v.labels
	for _, k := range e.list("dLbl") {
		if int(k.child("idx").num("val", -1)) == i {
			if k.child("delete").on() {
				return ""
			}
			if s := richText(k.at("tx/rich")); s != "" {
				return s
			}
			e = k
		}
	}
	if e == nil || e.child("delete").on() {
		return ""
	}
	var parts []string
	if e.child("showSerName") != nil && e.child("showSerName").on() {
		parts = append(parts, v.name)
	}
	if e.child("showCatName") != nil && e.child("showCatName").on() && i < len(v.cats) {
		parts = append(parts, v.cats[i])
	}
	if e.child("showVal") != nil && e.child("showVal").on() {
		format := e.child("numFmt").attr("formatCode")
		if format == "" || format == "General" {
			format = v.format
		}
		if format == "" || format == "General" {
			parts = append(parts, general(v.vals[i]))
		} else {
			s, _ := formatNumber(v.vals[i], format, false)
			parts = append(parts, s)
		}
	}
	if e.child("showPercent") != nil && e.child("showPercent").on() && percent >= 0 {
		format := e.child("numFmt").attr("formatCode")
		if !strings.Contains(format, "%") {
			format = "0%"
		}
		s, _ := formatNumber(percent, format, false)
		parts = append(parts, s)
	}
	return strings.Join(parts, "; ")
}

func (g *chartDraw) pie(p *plot, l, t, r, b float64, ink rgba) {
	cx, cy, rad := (l+r)/2, (t+b)/2, max(1, min(r-l, b-t)/2-4)
	hole := 0.0
	if p.kind == "doughnut" {
		hole = p.e.child("holeSize").num("val", 50) / 100
	}
	n := len(p.series)
	outside := false
	if hole == 0 {
		n = min(n, 1)
		if n > 0 {
			pos := p.series[0].labels.child("dLblPos").val()
			outside = g.label(p.series[0], 0, 0) != "" && (pos == "outEnd" || pos == "" || pos == "bestFit")
		}
		if outside {
			rad *= 0.8
		}
	}
	for k, v := range p.series[:n] {
		r1 := rad * (hole + (1-hole)*float64(k+1)/float64(n))
		r0 := rad * (hole + (1-hole)*float64(k)/float64(n))
		if hole == 0 {
			r0 = 0
		}
		sum := 0.0
		for _, x := range v.vals {
			if x > 0 {
				sum += x
			}
		}
		if sum == 0 {
			continue
		}
		a := (p.e.child("firstSliceAng").num("val", 0) - 90) * math.Pi / 180
		edge := "#fff"
		if v.line.svg != "" {
			edge = v.line.svg
		} else if v.noLine {
			edge = "none"
		}
		look := g.textLook(v.labels, 10, ink)
		type tag struct {
			s    string
			x, y float64
		}
		var tags []tag
		for i, x := range v.vals {
			if !(x > 0) {
				continue
			}
			s := 2 * math.Pi * x / sum
			q := v.points[i]
			g.defs(q)
			at := func(r, a float64) string { return f(cx+r*math.Cos(a)) + " " + f(cy+r*math.Sin(a)) }
			mid := a + s/2
			big := "0"
			if s > math.Pi {
				big = "1"
			}
			var path string
			if s > 2*math.Pi-1e-6 {
				path = "M" + at(r1, a) + "A" + f(r1) + " " + f(r1) + " 0 1 1 " + at(r1, a+math.Pi) + "A" + f(r1) + " " + f(r1) + " 0 1 1 " + at(r1, a) + "Z"
				if r0 > 0 {
					path += "M" + at(r0, a) + "A" + f(r0) + " " + f(r0) + " 0 1 0 " + at(r0, a+math.Pi) + "A" + f(r0) + " " + f(r0) + " 0 1 0 " + at(r0, a) + "Z"
				}
			} else {
				path = "M" + at(r1, a) + "A" + f(r1) + " " + f(r1) + " 0 " + big + " 1 " + at(r1, a+s)
				if r0 > 0 {
					path += "L" + at(r0, a+s) + "A" + f(r0) + " " + f(r0) + " 0 " + big + " 0 " + at(r0, a) + "Z"
				} else {
					path += "L" + f(cx) + " " + f(cy) + "Z"
				}
			}
			g.out.AppendChild(svg("path", "d", path, "fill", q.svg, "stroke", edge, "stroke-width", "1"))
			if s := g.label(v, i, x/sum); s != "" {
				at := r0 + (r1-r0)*0.6
				if outside {
					at = r1 + look.size*0.8 + look.width(s)/2*math.Abs(math.Cos(mid))
				}
				tags = append(tags, tag{s, cx + at*math.Cos(mid), cy + at*math.Sin(mid) + look.size/3})
			}
			a += s
		}
		for _, x := range tags {
			g.text(x.s, x.x, x.y, look, "middle", 0)
		}
	}
}

func (g *chartDraw) radar(p *plot, l, t, r, b float64, ink rgba) {
	cx, cy, rad := (l+r)/2, (t+b)/2, max(1, min(r-l, b-t)/2-20)
	n, hi := 0, 0.0
	for _, v := range p.series {
		n = max(n, len(v.vals))
		for _, x := range v.vals {
			if !math.IsNaN(x) {
				hi = max(hi, x)
			}
		}
	}
	if n < 3 || n > 200 {
		return
	}
	a := g.axis(nil, 0, hi, false, rad)
	at := func(i int, k float64) (float64, float64) {
		sin, cos := math.Sincos(2*math.Pi*float64(i)/float64(n) - math.Pi/2)
		return cx + rad*k*cos, cy + rad*k*sin
	}
	ring := func(k func(i int) float64) string {
		var s strings.Builder
		for i := range n {
			x, y := at(i, k(i))
			s.WriteString("L" + f(x) + " " + f(y))
		}
		return "M" + s.String()[1:] + "Z"
	}
	for v := a.min + a.step; v <= a.max+a.step/2; v += a.step {
		g.out.AppendChild(svg("path", "d", ring(func(int) float64 { return a.at(v) }), "fill", "none", "stroke", "#d9d9d9"))
	}
	look := g.textLook(nil, 10, ink)
	for i, c := range p.series[0].cats {
		if i < n {
			x, y := at(i, 1+look.size/rad)
			g.text(c, x, y+look.size/3, look, "middle", 0)
		}
	}
	for _, v := range p.series {
		d := ring(func(i int) float64 {
			if i < len(v.vals) && !math.IsNaN(v.vals[i]) {
				return a.at(v.vals[i])
			}
			return 0
		})
		s := svg("path", "d", d, "fill", "none", "stroke", v.fill.color.css(), "stroke-width", "2.5")
		if p.e.child("radarStyle").val() == "filled" {
			set(s, "fill-opacity", "0.6")
			s.Attr[1].Val = v.fill.color.css()
		}
		g.out.AppendChild(s)
	}
}

func (g *chartDraw) axes(area *elem, plots []*plot, l, t, r, b float64, ink rgba) {
	horiz := plots[0].horiz
	scatter := plots[0].kind == "scatter" || plots[0].kind == "bubble"
	// the axes: values (one or two of them) and categories
	var valE [2]*elem
	var catE *elem
	used := map[string]int{}
	for _, p := range plots {
		for _, a := range p.e.list("axId") {
			k := 0
			if p.second {
				k = 1
			}
			used[a.val()] = k
		}
	}
	for _, k := range area.children() {
		switch k.name {
		case "valAx":
			i := used[k.child("axId").val()]
			if pos := k.child("axPos").val(); scatter && (pos == "b" || pos == "t") && catE == nil {
				catE = k
			} else if valE[i] == nil {
				valE[i] = k
			}
		case "catAx", "dateAx":
			if catE == nil {
				catE = k
			}
		}
	}
	if valE[0] == nil {
		valE[0] = valE[1]
	}
	n := 0
	var cats []string
	lo, hi := [2]float64{math.Inf(1), math.Inf(1)}, [2]float64{math.Inf(-1), math.Inf(-1)}
	xlo, xhi := math.Inf(1), math.Inf(-1)
	percent := [2]bool{}
	for _, p := range plots {
		k := 0
		if p.second {
			k = 1
		}
		stacked := strings.Contains(strings.ToLower(p.grouping), "stacked")
		percent[k] = percent[k] || p.grouping == "percentStacked"
		var up, down []float64
		for _, v := range p.series {
			n = max(n, len(v.vals), len(v.cats))
			if len(v.cats) > len(cats) {
				cats = v.cats
			}
			for i, x := range v.vals {
				if math.IsNaN(x) {
					continue
				}
				if stacked {
					for len(up) <= i {
						up, down = append(up, 0), append(down, 0)
					}
					if x >= 0 {
						up[i] += x
						x = up[i]
					} else {
						down[i] += x
						x = down[i]
					}
				}
				lo[k], hi[k] = min(lo[k], x), max(hi[k], x)
			}
			for _, x := range v.xs {
				if !math.IsNaN(x) {
					xlo, xhi = min(xlo, x), max(xhi, x)
				}
			}
		}
		if p.kind == "bar" || p.kind == "area" || stacked {
			lo[k], hi[k] = min(lo[k], 0), max(hi[k], 0)
		}
		if percent[k] {
			hi[k] = 1
			if lo[k] < 0 {
				lo[k] = -1
			}
		}
	}
	if n == 0 {
		return
	}
	if scatter && math.IsInf(xlo, 1) {
		xlo, xhi = 1, float64(n)
	}
	valLook := g.textLook(valE[0], 10, ink)
	catLook := g.textLook(catE, 10, ink)
	titleOf := func(e *elem) (string, chartText) {
		return richText(e.at("title/tx/rich")), g.textLook(e.child("title"), 10, ink)
	}
	valTitle, vt := titleOf(valE[0])
	catTitle, ct := titleOf(catE)
	if horiz {
		if valTitle != "" {
			g.text(valTitle, (l+r)/2, b, vt, "middle", 0)
			b -= vt.size * 1.6
		}
		if catTitle != "" {
			g.text(catTitle, l+ct.size, (t+b)/2, ct, "middle", -90)
			l += ct.size * 1.6
		}
	} else {
		if valTitle != "" {
			g.text(valTitle, l+vt.size, (t+b)/2, vt, "middle", -90)
			l += vt.size * 1.6
		}
		if catTitle != "" {
			g.text(catTitle, (l+r)/2, b, ct, "middle", 0)
			b -= ct.size * 1.6
		}
	}
	room := b - t
	if horiz {
		room = (r - l) / 2
	}
	var val [2]axis
	for k := range val {
		if valE[k] != nil || k == 0 {
			val[k] = g.axis(valE[k], lo[k], hi[k], percent[k], room)
		}
	}
	wide := func(a axis) float64 {
		w := 0.0
		if !a.hidden && (a.max-a.min)/a.step < 500 {
			for v := a.min; v <= a.max+a.step/2; v += a.step {
				w = max(w, valLook.width(a.label(v)))
			}
		}
		return w
	}
	catHidden := catE.child("delete").on() || catE.child("tickLblPos").val() == "none"
	catW := 0.0
	for _, c := range cats {
		catW = max(catW, catLook.width(c))
	}
	var xa axis
	tilt := false
	switch {
	case horiz:
		if !catHidden {
			l += min(catW, (r-l)*0.4) + 8
		}
		if !val[0].hidden {
			b -= valLook.size * 1.6
		}
	default:
		if !val[0].hidden {
			l += min(wide(val[0]), (r-l)*0.6) + 8
		}
		if valE[1] != nil && !val[1].hidden && val[1].max > val[1].min {
			r -= min(wide(val[1]), (r-l)*0.6) + 8
		}
		if !catHidden {
			if !scatter && n > 0 && catW > (r-l)/float64(n)*float64(max(1, n/20)) && catW < (b-t)*0.6 && !strings.Contains(strings.Join(cats, ""), " ") {
				tilt = true
				b -= catW*0.72 + catLook.size
			} else {
				b -= catLook.size * 1.7
			}
		}
	}
	if r-l < 4 || b-t < 4 {
		return
	}
	if scatter {
		xa = g.axis(catE, xlo, xhi, false, (r-l)/2)
	}
	// positions along the value axis and the category axis
	valAt := func(a axis, v float64) float64 {
		k := a.at(max(a.min, min(a.max, v)))
		if horiz {
			return l + k*(r-l)
		}
		return b - k*(b-t)
	}
	between := !scatter
	for _, p := range plots {
		if p.kind != "bar" && valE[0].child("crossBetween").val() == "midCat" {
			between = false
		}
	}
	for _, p := range plots {
		if p.kind == "bar" {
			between = true
		}
	}
	back := catE.at("scaling/orientation").val() == "maxMin"
	catAt := func(i float64) float64 {
		k := (i + 0.5) / float64(n)
		if !between {
			k = i / float64(max(1, n-1))
		}
		if back != horiz {
			k = 1 - k
		}
		if horiz {
			return t + k*(b-t)
		}
		return l + k*(r-l)
	}
	grid := func(e *elem) ([]string, bool) {
		if e == nil {
			return nil, false
		}
		if s, ok := g.stroke([]source{{e.at("spPr/ln"), g.pal}}); ok {
			return s.attrs, true
		}
		return []string{"stroke", "#d9d9d9"}, fillIn(e.at("spPr/ln")).textOr("x") == "x" || fillIn(e.at("spPr/ln")) == nil
	}
	if p, ok := g.paint(source{fillIn(area.child("spPr")), g.pal}); ok && p.svg != "" {
		g.defs(p)
		g.out.AppendChild(svg("rect", "x", f(l), "y", f(t), "width", f(r-l), "height", f(b-t), "fill", p.svg))
	}
	for k, a := range val {
		if a.step == 0 || (a.max-a.min)/a.step > 500 || k == 1 && (horiz || valE[1] == nil || valE[1] == valE[0]) {
			continue
		}
		look, show := grid(a.e.child("majorGridlines"))
		for v := a.min; v <= a.max+a.step/2; v += a.step {
			p := valAt(a, v)
			if show && k == 0 {
				if horiz {
					g.line(p, t, p, b, look...)
				} else {
					g.line(l, p, r, p, look...)
				}
			}
			if a.hidden {
				continue
			}
			switch {
			case horiz:
				g.text(a.label(v), p, b+valLook.size*1.4, valLook, "middle", 0)
			case k == 1:
				g.text(a.label(v), r+6, p+valLook.size/3, valLook, "start", 0)
			default:
				g.text(a.label(v), l-6, p+valLook.size/3, valLook, "end", 0)
			}
		}
	}
	if scatter && (xa.max-xa.min)/xa.step < 500 {
		look, show := grid(catE.child("majorGridlines"))
		for v := xa.min; v <= xa.max+xa.step/2; v += xa.step {
			p := l + xa.at(v)*(r-l)
			if show {
				g.line(p, t, p, b, look...)
			}
			if !catHidden {
				g.text(xa.label(v), p, b+catLook.size*1.4, catLook, "middle", 0)
			}
		}
	}
	zero := valAt(val[0], 0)

	// the plots: areas below bars below lines
	group := func(k string) {
		for _, p := range plots {
			if p.kind != k {
				continue
			}
			a := val[0]
			if p.second && valE[1] != nil {
				a = val[1]
			}
			stacked := strings.Contains(strings.ToLower(p.grouping), "stacked")
			totals := make([]float64, n)
			if p.grouping == "percentStacked" {
				for _, v := range p.series {
					for i, x := range v.vals {
						if !math.IsNaN(x) {
							totals[i] += math.Abs(x)
						}
					}
				}
			}
			up, down := make([]float64, n), make([]float64, n)
			// a value's part of its stack
			span := func(v *series, i int) (from, to float64, ok bool) {
				if i >= len(v.vals) || math.IsNaN(v.vals[i]) {
					return 0, 0, false
				}
				x := v.vals[i]
				if totals[i] > 0 {
					x /= totals[i]
				}
				if !stacked {
					return 0, x, true
				}
				if x >= 0 {
					from = up[i]
					up[i] += x
					return from, up[i], true
				}
				from = down[i]
				down[i] += x
				return from, down[i], true
			}
			switch k {
			case "bar":
				g.bars(p, a, n, stacked, horiz, span, valAt, catAt, ink, (b-t)/float64(n), (r-l)/float64(n))
			case "area":
				for _, v := range p.series {
					var top, bottom []string
					for i := range n {
						from, to, ok := span(v, i)
						if !ok {
							from, to = up[i], up[i]
						}
						top = append(top, f(catAt(float64(i)))+" "+f(valAt(a, to)))
						bottom = append([]string{f(catAt(float64(i))) + " " + f(valAt(a, from))}, bottom...)
					}
					g.defs(v.fill)
					g.out.AppendChild(svg("path", append([]string{"d", "M" + strings.Join(append(top, bottom...), "L") + "Z", "fill", v.fill.svg}, v.line.attrs...)...))
				}
			default:
				for _, v := range p.series {
					g.curve(p, v, n, scatter, func(i int) (float64, float64, bool) {
						_, to, ok := span(v, i)
						if !ok {
							return 0, 0, false
						}
						if !scatter {
							return catAt(float64(i)), valAt(a, to), true
						}
						x := float64(i + 1)
						if i < len(v.xs) && !math.IsNaN(v.xs[i]) {
							x = v.xs[i]
						}
						return l + xa.at(x)*(r-l), valAt(a, to), true
					}, ink)
				}
			}
		}
	}
	for _, k := range []string{"area", "surface", "bar", "stock", "line", "scatter", "bubble"} {
		group(k)
	}
	if !catE.child("delete").on() {
		attrs := []string{"stroke", "#bfbfbf"}
		if s, ok := g.stroke([]source{{catE.at("spPr/ln"), g.pal}}); ok {
			attrs = s.attrs
		} else if x := fillIn(catE.at("spPr/ln")); x != nil {
			attrs = nil
		}
		if attrs != nil {
			if horiz {
				g.line(zero, t, zero, b, attrs...)
			} else {
				g.line(l, zero, r, zero, attrs...)
			}
		}
	}
	if s, ok := g.stroke([]source{{valE[0].at("spPr/ln"), g.pal}}); ok && !val[0].hidden && fillIn(valE[0].at("spPr/ln")) != nil {
		if horiz {
			g.line(l, b, r, b, s.attrs...)
		} else {
			g.line(l, t, l, b, s.attrs...)
		}
	}
	if catHidden || scatter {
		return
	}
	each := 1
	if horiz {
		each = max(1, int(math.Ceil(float64(n)*catLook.size*1.1/(b-t))))
	} else if tilt {
		each = max(1, int(math.Ceil(float64(n)*catLook.size*1.2/(r-l))))
	} else {
		each = max(1, int(math.Ceil(float64(n)*min(catW, catLook.size*6)*0.9/(r-l))))
	}
	for i := 0; i < len(cats); i += each {
		c := cats[i]
		p := catAt(float64(i))
		switch {
		case horiz:
			g.text(c, l-6, p+catLook.size/3, catLook, "end", 0)
		case tilt:
			g.text(c, p+catLook.size/3, b+catLook.size, catLook, "end", -45)
		default:
			// long names go to a second line
			w := (r - l) / float64(n) * float64(each)
			if words := strings.Fields(c); catLook.width(c) > w && len(words) > 1 {
				line, y := "", b+catLook.size*1.4
				for j, s := range words {
					if line != "" && catLook.width(line+" "+s) > w {
						g.text(line, p, y, catLook, "middle", 0)
						line, y = "", y+catLook.size*1.1
					}
					line = strings.TrimSpace(line + " " + s)
					if j == len(words)-1 {
						g.text(line, p, y, catLook, "middle", 0)
					}
				}
				continue
			}
			g.text(c, p, b+catLook.size*1.4, catLook, "middle", 0)
		}
	}
}

func (g *chartDraw) bars(p *plot, a axis, n int, stacked, horiz bool, span func(*series, int) (float64, float64, bool), valAt func(axis, float64) float64, catAt func(float64) float64, ink rgba, hy, hx float64) {
	slot := hx
	if horiz {
		slot = hy
	}
	gap, over := p.e.child("gapWidth").num("val", 150)/100, p.e.child("overlap").num("val", 0)/100
	m := float64(len(p.series))
	if stacked {
		m, over = 1, 0
	}
	bar := slot / (m - over*(m-1) + gap)
	for k, v := range p.series {
		look := g.textLook(v.labels, 10, ink)
		g.defs(v.fill)
		for i := range n {
			from, to, ok := span(v, i)
			if !ok {
				continue
			}
			j := float64(k)
			if stacked {
				j = 0
			}
			start := catAt(float64(i)) - slot/2 + bar*gap/2 + j*bar*(1-over)
			if horiz {
				start = catAt(float64(i)) + slot/2 - bar*gap/2 - j*bar*(1-over) - bar
			}
			p0, p1 := valAt(a, from), valAt(a, to)
			lo, hi := min(p0, p1), max(p0, p1)
			q := v.fill
			if c, ok := v.points[i]; ok {
				q = c
				g.defs(q)
			}
			attrs := []string{"x", f(start), "y", f(lo), "width", f(bar), "height", f(hi - lo)}
			if horiz {
				attrs = []string{"x", f(lo), "y", f(start), "width", f(hi - lo), "height", f(bar)}
			}
			g.out.AppendChild(svg("rect", append(append(attrs, "fill", q.svg), v.line.attrs...)...))
			s := g.label(v, i, -1)
			if s == "" {
				continue
			}
			pos := v.labels.child("dLblPos").val()
			inside := stacked || pos == "ctr" || pos == "inEnd" || pos == "inBase"
			mid := start + bar/2
			switch {
			case horiz && inside:
				g.text(s, (lo+hi)/2, mid+look.size/3, look, "middle", 0)
			case horiz && to < from:
				g.text(s, lo-4, mid+look.size/3, look, "end", 0)
			case horiz:
				g.text(s, hi+4, mid+look.size/3, look, "start", 0)
			case inside && pos == "inEnd":
				g.text(s, mid, lo+look.size*1.2, look, "middle", 0)
			case inside:
				g.text(s, mid, (lo+hi)/2+look.size/3, look, "middle", 0)
			case to < from:
				g.text(s, mid, hi+look.size*1.1, look, "middle", 0)
			default:
				g.text(s, mid, lo-4, look, "middle", 0)
			}
		}
	}
}

func (g *chartDraw) curve(p *plot, v *series, n int, scatter bool, at func(int) (float64, float64, bool), ink rgba) {
	color := v.fill
	if v.line.svg != "" {
		color = v.line.paint
	}
	smooth := v.e.child("smooth") != nil && v.e.child("smooth").on()
	var path strings.Builder
	type mark struct {
		i int
		p point
	}
	var marks []mark
	var pts []point
	flush := func() {
		if len(pts) > 1 {
			path.WriteString("M" + f(pts[0].x) + " " + f(pts[0].y))
			for i := 1; i < len(pts); i++ {
				if !smooth {
					path.WriteString("L" + f(pts[i].x) + " " + f(pts[i].y))
					continue
				}
				a, b := pts[max(0, i-2)], pts[i-1]
				c, d := pts[i], pts[min(len(pts)-1, i+1)]
				path.WriteString("C" + f(b.x+(c.x-a.x)/6) + " " + f(b.y+(c.y-a.y)/6) + " " + f(c.x-(d.x-b.x)/6) + " " + f(c.y-(d.y-b.y)/6) + " " + f(c.x) + " " + f(c.y))
			}
		}
		pts = nil
	}
	for i := range n {
		x, y, ok := at(i)
		if !ok {
			flush()
			continue
		}
		pts = append(pts, point{x, y})
		marks = append(marks, mark{i, point{x, y}})
	}
	flush()
	bubble := p.kind == "bubble"
	lines := !v.noLine && !bubble && !(scatter && v.line.svg == "" && p.e.child("scatterStyle").val() == "marker")
	if lines && path.Len() > 0 {
		attrs := []string{"d", path.String(), "fill", "none", "stroke", color.svg, "stroke-width", "3", "stroke-linejoin", "round", "stroke-linecap", "round"}
		if v.line.svg != "" {
			g.defs(v.line.paint)
			attrs = append([]string{"d", path.String(), "fill", "none"}, v.line.attrs...)
		}
		g.out.AppendChild(svg("path", attrs...))
	}
	mk := v.e.child("marker")
	sym := mk.child("symbol").val()
	show := bubble || sym != "none" && (mk != nil || scatter || p.e.child("marker") != nil && p.e.child("marker").on() && len(marks) < 60)
	fill := color.color.css()
	if q, ok := g.paint(source{fillIn(mk.child("spPr")), g.pal}); ok {
		fill = q.color.css()
	}
	size := pt(mk.child("size").num("val", 5)) / 2
	look := g.textLook(v.labels, 10, ink)
	big := 0.0
	for _, s := range v.size {
		if !math.IsNaN(s) {
			big = max(big, s)
		}
	}
	for _, m := range marks {
		x, y := m.p.x, m.p.y
		if show {
			switch s := size; {
			case bubble:
				if m.i < len(v.size) && v.size[m.i] > 0 {
					s = math.Sqrt(v.size[m.i]/big) * min(g.w, g.h) / 8
				}
				g.out.AppendChild(svg("circle", "cx", f(x), "cy", f(y), "r", f(s), "fill", v.fill.svg, "fill-opacity", "0.75"))
			case sym == "square":
				g.out.AppendChild(svg("rect", "x", f(x-s), "y", f(y-s), "width", f(2*s), "height", f(2*s), "fill", fill))
			case sym == "diamond":
				g.out.AppendChild(svg("path", "d", "M"+f(x-s)+" "+f(y)+"L"+f(x)+" "+f(y-s)+"L"+f(x+s)+" "+f(y)+"L"+f(x)+" "+f(y+s)+"Z", "fill", fill))
			case sym == "triangle":
				g.out.AppendChild(svg("path", "d", "M"+f(x-s)+" "+f(y+s)+"L"+f(x)+" "+f(y-s)+"L"+f(x+s)+" "+f(y+s)+"Z", "fill", fill))
			default:
				g.out.AppendChild(svg("circle", "cx", f(x), "cy", f(y), "r", f(s), "fill", fill))
			}
		}
		if s := g.label(v, m.i, -1); s != "" {
			g.text(s, x, y-size-4, look, "middle", 0)
		}
	}
}
