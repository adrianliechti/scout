package office

import (
	"math"
	"strconv"
	"strings"
)

// Shapes are paths whose points are formulas of the shape's size and its
// adjustments (ECMA-376 Part 1, §20.1.9). Custom geometries come with
// their formulas; presets has those of the shapes documents name.

type guides map[string]float64

func newGuides(w, h float64) guides {
	ss, ls := min(w, h), max(w, h)
	g := guides{"l": 0, "t": 0, "r": w, "b": h, "w": w, "h": h, "hc": w / 2, "vc": h / 2, "ss": ss, "ls": ls,
		"cd2": 10800000, "cd4": 5400000, "cd8": 2700000, "3cd4": 16200000, "3cd8": 8100000, "5cd8": 13500000, "7cd8": 18900000}
	for _, d := range []float64{2, 3, 4, 5, 6, 8, 10, 12, 16, 32} {
		s := strconv.Itoa(int(d))
		g["wd"+s], g["hd"+s], g["ssd"+s] = w/d, h/d, ss/d
	}
	return g
}

func (g guides) val(s string) float64 {
	if v, ok := g[s]; ok {
		return v
	}
	return number(s, 0)
}

func (g guides) eval(fmla string) float64 {
	p := strings.Fields(fmla)
	if len(p) == 0 {
		return 0
	}
	a := func(i int) float64 {
		if i < len(p) {
			return g.val(p[i])
		}
		return 0
	}
	rad := func(v float64) float64 { return v / 60000 * math.Pi / 180 }
	v := 0.0
	switch p[0] {
	case "val":
		v = a(1)
	case "*/":
		v = a(1) * a(2) / a(3)
	case "+-":
		v = a(1) + a(2) - a(3)
	case "+/":
		v = (a(1) + a(2)) / a(3)
	case "?:":
		if v = a(3); a(1) > 0 {
			v = a(2)
		}
	case "abs":
		v = math.Abs(a(1))
	case "min":
		v = min(a(1), a(2))
	case "max":
		v = max(a(1), a(2))
	case "pin":
		v = max(a(1), min(a(2), a(3)))
	case "sqrt":
		v = math.Sqrt(max(0, a(1)))
	case "mod":
		v = math.Sqrt(a(1)*a(1) + a(2)*a(2) + a(3)*a(3))
	case "sin":
		v = a(1) * math.Sin(rad(a(2)))
	case "cos":
		v = a(1) * math.Cos(rad(a(2)))
	case "tan":
		v = a(1) * math.Tan(rad(a(2)))
	case "at2":
		v = math.Atan2(a(2), a(1)) * 180 / math.Pi * 60000
	case "cat2":
		v = a(1) * math.Cos(math.Atan2(a(3), a(2)))
	case "sat2":
		v = a(1) * math.Sin(math.Atan2(a(3), a(2)))
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

type point struct{ x, y float64 }

// shapePath is a part of a shape, as an SVG path and as points along it
// (for cutting pictures and placing arrowheads).
type shapePath struct {
	d        strings.Builder
	points   []point
	noFill   bool
	noStroke bool
	shade    float64 // how much darker (or lighter) than the fill
	cur      point
	start    point
}

func (p *shapePath) emit(op byte, v ...float64) {
	p.d.WriteByte(op)
	for i, x := range v {
		if i > 0 {
			p.d.WriteByte(' ')
		}
		p.d.WriteString(f(x))
	}
}

func (p *shapePath) move(x, y float64) {
	p.emit('M', x, y)
	p.cur = point{x, y}
	p.start = p.cur
	p.points = append(p.points, p.cur)
}

func (p *shapePath) line(x, y float64) {
	p.emit('L', x, y)
	p.cur = point{x, y}
	p.points = append(p.points, p.cur)
}

func (p *shapePath) cubic(x1, y1, x2, y2, x, y float64) {
	p.emit('C', x1, y1, x2, y2, x, y)
	a := p.cur
	for i := 1; i <= 8; i++ {
		t := float64(i) / 8
		u := 1 - t
		p.points = append(p.points, point{u*u*u*a.x + 3*u*u*t*x1 + 3*u*t*t*x2 + t*t*t*x, u*u*u*a.y + 3*u*u*t*y1 + 3*u*t*t*y2 + t*t*t*y})
	}
	p.cur = point{x, y}
}

func (p *shapePath) quad(x1, y1, x, y float64) {
	a := p.cur
	p.cubic(a.x+2*(x1-a.x)/3, a.y+2*(y1-a.y)/3, x+2*(x1-x)/3, y+2*(y1-y)/3, x, y)
}

// arc draws an arc of an ellipse from the current point on. Its angles are
// those of the circle the ellipse is made of by stretching.
func (p *shapePath) arc(rx, ry, start, sweep float64) {
	rad := func(v float64) float64 { return v / 60000 * math.Pi / 180 }
	a, s := rad(start), rad(max(-21600000, min(21600000, sweep)))
	if rx > 0 && ry > 0 {
		// (the angle in the file is that of the point as seen)
		skew := func(t float64) float64 {
			sin, cos := math.Sincos(t)
			return math.Atan2(rx*sin, ry*cos)
		}
		b := skew(a + s)
		a0 := skew(a)
		if math.Abs(s) < 2*math.Pi-1e-6 {
			for s > 0 && b <= a0+1e-9 {
				b += 2 * math.Pi
			}
			for s < 0 && b >= a0-1e-9 {
				b -= 2 * math.Pi
			}
			a, s = a0, b-a0
		} else {
			a = a0
		}
	}
	c := point{p.cur.x - rx*math.Cos(a), p.cur.y - ry*math.Sin(a)}
	n := int(math.Ceil(math.Abs(s) / (math.Pi / 2)))
	for i := range n {
		t0, t1 := a+s*float64(i)/float64(n), a+s*float64(i+1)/float64(n)
		k := 4.0 / 3 * math.Tan((t1-t0)/4)
		s0, c0 := math.Sincos(t0)
		s1, c1 := math.Sincos(t1)
		p.cubic(c.x+rx*(c0-k*s0), c.y+ry*(s0+k*c0), c.x+rx*(c1+k*s1), c.y+ry*(s1-k*c1), c.x+rx*c1, c.y+ry*s1)
	}
}

func (p *shapePath) close() {
	p.d.WriteByte('Z')
	p.cur = p.start
	p.points = append(p.points, p.start)
}

// geometry is a shape of a size: its paths, and where its text goes.
type geometry struct {
	paths []*shapePath
	text  [4]float64 // left, top, right, bottom
	rect  bool       // a plain rectangle
}

// shapeOf returns the geometry an element with a prstGeom or custGeom has.
func shapeOf(spPr *elem, w, h float64) *geometry {
	if c := spPr.child("custGeom"); c != nil {
		return customShape(c, w, h)
	}
	g := spPr.child("prstGeom")
	return presetShape(g.attr("prst"), g.child("avLst"), w, h)
}

func customShape(c *elem, w, h float64) *geometry {
	out := &geometry{text: [4]float64{0, 0, w, h}}
	// guides and plain numbers are EMUs, and paths can have units of theirs
	const unit = 9525
	g := newGuides(w*unit, h*unit)
	for _, l := range []string{"avLst", "gdLst"} {
		for _, e := range c.child(l).children() {
			g[e.attr("name")] = g.eval(e.attr("fmla"))
		}
	}
	if r := c.child("rect"); r != nil {
		out.text = [4]float64{emu(g.val(r.attr("l"))), emu(g.val(r.attr("t"))), emu(g.val(r.attr("r"))), emu(g.val(r.attr("b")))}
	}
	for _, e := range c.child("pathLst").children() {
		p := &shapePath{noFill: e.attr("fill") == "none", noStroke: !truth(e.attr("stroke"), true)}
		p.shade = shades[e.attr("fill")]
		sx, sy := 1.0/unit, 1.0/unit
		if v := e.num("w", 0); v > 0 {
			sx = w / v
		}
		if v := e.num("h", 0); v > 0 {
			sy = h / v
		}
		for _, op := range e.kids {
			var v []float64
			for _, q := range op.list("pt") {
				v = append(v, g.val(q.attr("x"))*sx, g.val(q.attr("y"))*sy)
			}
			switch {
			case op.name == "moveTo" && len(v) >= 2:
				p.move(v[0], v[1])
			case op.name == "lnTo" && len(v) >= 2:
				p.line(v[0], v[1])
			case op.name == "cubicBezTo" && len(v) >= 6:
				p.cubic(v[0], v[1], v[2], v[3], v[4], v[5])
			case op.name == "quadBezTo" && len(v) >= 4:
				p.quad(v[0], v[1], v[2], v[3])
			case op.name == "arcTo":
				p.arc(g.val(op.attr("wR"))*sx, g.val(op.attr("hR"))*sy, g.val(op.attr("stAng")), g.val(op.attr("swAng")))
			case op.name == "close":
				p.close()
			}
		}
		out.paths = append(out.paths, p)
	}
	return out
}

var shades = map[string]float64{"darken": -0.4, "darkenLess": -0.2, "lighten": 0.4, "lightenLess": 0.2}

// preset is a shape in short: adjustments ("adj=16667"), guides, and paths
// of M, L, C, A (radii, start, sweep) and Z. A path can start with
// "nofill", "nostroke" or a shade. rect is where text goes.
type preset struct{ adj, gd, path, rect string }

const corner = "a=pin 0 adj 50000;x=*/ ss a 100000;x2=+- r 0 x;y2=+- b 0 x;i=*/ x 29289 100000;ir=+- r 0 i;ib=+- b 0 i"

var presets = map[string]preset{
	"line":                       {path: "nofill M l t L r b"},
	"straightConnector1":         {path: "nofill M l t L r b"},
	"bentConnector2":             {path: "nofill M l t L r t L r b"},
	"bentConnector3":             {"adj1=50000", "x=*/ w adj1 100000", "nofill M l t L x t L x b L r b", ""},
	"bentConnector4":             {"adj1=50000;adj2=50000", "x=*/ w adj1 100000;y=*/ h adj2 100000", "nofill M l t L x t L x y L r y L r b", ""},
	"bentConnector5":             {"adj1=50000;adj2=50000;adj3=50000", "x=*/ w adj1 100000;y=*/ h adj2 100000;z=*/ w adj3 100000", "nofill M l t L x t L x y L z y L z b L r b", ""},
	"curvedConnector2":           {path: "nofill M l t C wd2 t r hd2 r b"},
	"curvedConnector3":           {"adj1=50000", "x2=*/ w adj1 100000;x1=+/ l x2 2;x3=+/ r x2 2;y3=*/ h 3 4", "nofill M l t C x1 t x2 hd4 x2 vc C x2 y3 x3 b r b", ""},
	"roundRect":                  {"adj=16667", corner, "M l x A x x cd2 cd4 L x2 t A x x 3cd4 cd4 L r y2 A x x 0 cd4 L x b A x x cd4 cd4 Z", "i i ir ib"},
	"round1Rect":                 {"adj=16667", corner, "M l t L x2 t A x x 3cd4 cd4 L r b L l b Z", "l t ir b"},
	"round2SameRect":             {"adj1=16667;adj2=0", "a=pin 0 adj1 50000;x=*/ ss a 100000;c=pin 0 adj2 50000;z=*/ ss c 100000;x2=+- r 0 x;y2=+- b 0 z;z2=+- r 0 z;i=*/ x 29289 100000;ir=+- r 0 i", "M l x A x x cd2 cd4 L x2 t A x x 3cd4 cd4 L r y2 A z z 0 cd4 L z b A z z cd4 cd4 Z", "i i ir b"},
	"round2DiagRect":             {"adj1=16667;adj2=0", "a=pin 0 adj1 50000;x=*/ ss a 100000;c=pin 0 adj2 50000;z=*/ ss c 100000;zr=+- r 0 z;yb=+- b 0 x;xr=+- r 0 x;zb=+- b 0 z;i=*/ x 29289 100000;ir=+- r 0 i;ib=+- b 0 i", "M l x A x x cd2 cd4 L zr t A z z 3cd4 cd4 L r yb A x x 0 cd4 L z b A z z cd4 cd4 Z", "i i ir ib"},
	"snip1Rect":                  {"adj=16667", corner, "M l t L x2 t L r x L r b L l b Z", ""},
	"snip2SameRect":              {"adj1=16667;adj2=0", "a=pin 0 adj1 50000;x=*/ ss a 100000;x2=+- r 0 x", "M x t L x2 t L r x L r b L l b L l x Z", ""},
	"snip2DiagRect":              {"adj1=0;adj2=16667", "a=pin 0 adj2 50000;x=*/ ss a 100000;x2=+- r 0 x;y2=+- b 0 x", "M l t L x2 t L r x L r b L x b L l y2 Z", ""},
	"plaque":                     {"adj=16667", corner, "M l x A x x cd4 -5400000 L x2 t A x x cd2 -5400000 L r y2 A x x 3cd4 -5400000 L x b A x x 0 -5400000 Z", "i i ir ib"},
	"ellipse":                    {"", "i=*/ w 14645 100000;j=*/ h 14645 100000;ir=+- r 0 i;ib=+- b 0 j", "M l vc A wd2 hd2 cd2 21600000 Z", "i j ir ib"},
	"triangle":                   {"adj=50000", "x=*/ w adj 100000;x1=*/ x 1 2;x3=+- x1 wd2 0", "M l b L x t L r b Z", "x1 vc x3 b"},
	"rtTriangle":                 {"", "x=*/ w 1 12;y=*/ h 7 12;x2=*/ w 7 12;y2=*/ h 11 12", "M l b L l t L r b Z", "x y x2 y2"},
	"diamond":                    {"", "x=*/ w 3 4;y=*/ h 3 4", "M l vc L hc t L r vc L hc b Z", "wd4 hd4 x y"},
	"parallelogram":              {"adj=25000", "x=*/ ss adj 100000;x2=+- r 0 x;i=*/ x 1 2;ir=+- r 0 i", "M l b L x t L r t L x2 b Z", "i t ir b"},
	"trapezoid":                  {"adj=25000", "x=*/ ss adj 100000;x2=+- r 0 x;i=*/ x 2 3;ir=+- r 0 i", "M l b L x t L x2 t L r b Z", "i t ir b"},
	"pentagon":                   {"", "x1=*/ w 19098 100000;x2=*/ w 80902 100000;y=*/ h 38197 100000", "M l y L hc t L r y L x2 b L x1 b Z", "x1 y x2 b"},
	"hexagon":                    {"adj=25000;vf=115470", "x=*/ ss adj 100000;x2=+- r 0 x;i=*/ x 1 2;ir=+- r 0 i", "M l vc L x t L x2 t L r vc L x2 b L x b Z", "i hd8 ir b"},
	"heptagon":                   {"", "x1=*/ w 9903 100000;x2=*/ w 90097 100000;y1=*/ h 19806 100000;y2=*/ h 64310 100000;x3=*/ w 27748 100000;x4=*/ w 72252 100000", "M l y2 L x1 y1 L hc t L x2 y1 L r y2 L x4 b L x3 b Z", "x1 y1 x2 y2"},
	"octagon":                    {"adj=29289", corner, "M l x L x t L x2 t L r x L r y2 L x2 b L x b L l y2 Z", "i i ir ib"},
	"homePlate":                  {"adj=50000", "d=*/ ss adj 100000;x=+- r 0 d;ir=+/ x r 2", "M l t L x t L r vc L x b L l b Z", "l t ir b"},
	"chevron":                    {"adj=50000", "d=*/ ss adj 100000;x=+- r 0 d", "M l t L x t L r vc L x b L l b L d vc Z", "d t x b"},
	"plus":                       {"adj=25000", corner, "M l x L x x L x t L x2 t L x2 x L r x L r y2 L x2 y2 L x2 b L x b L x y2 L l y2 Z", "l x r y2"},
	"rightArrow":                 {"adj1=50000;adj2=50000", "d=*/ ss adj2 100000;x=+- r 0 d;k=*/ h adj1 200000;y1=+- vc 0 k;y2=+- vc k 0;e=*/ y1 d hd2;ir=+- x e 0", "M l y1 L x y1 L x t L r vc L x b L x y2 L l y2 Z", "l y1 ir y2"},
	"leftArrow":                  {"adj1=50000;adj2=50000", "x=*/ ss adj2 100000;k=*/ h adj1 200000;y1=+- vc 0 k;y2=+- vc k 0;e=*/ y1 x hd2;i=+- x 0 e", "M r y1 L x y1 L x t L l vc L x b L x y2 L r y2 Z", "i y1 r y2"},
	"upArrow":                    {"adj1=50000;adj2=50000", "y=*/ ss adj2 100000;k=*/ w adj1 200000;x1=+- hc 0 k;x2=+- hc k 0", "M x1 b L x1 y L l y L hc t L r y L x2 y L x2 b Z", "x1 y x2 b"},
	"downArrow":                  {"adj1=50000;adj2=50000", "d=*/ ss adj2 100000;y=+- b 0 d;k=*/ w adj1 200000;x1=+- hc 0 k;x2=+- hc k 0", "M x1 t L x1 y L l y L hc b L r y L x2 y L x2 t Z", "x1 t x2 y"},
	"leftRightArrow":             {"adj1=50000;adj2=50000", "x=*/ ss adj2 100000;x2=+- r 0 x;k=*/ h adj1 200000;y1=+- vc 0 k;y2=+- vc k 0", "M l vc L x t L x y1 L x2 y1 L x2 t L r vc L x2 b L x2 y2 L x y2 L x b Z", "x y1 x2 y2"},
	"upDownArrow":                {"adj1=50000;adj2=50000", "y=*/ ss adj2 100000;y2=+- b 0 y;k=*/ w adj1 200000;x1=+- hc 0 k;x2=+- hc k 0", "M hc t L r y L x2 y L x2 y2 L r y2 L hc b L l y2 L x1 y2 L x1 y L l y Z", "x1 y x2 y2"},
	"notchedRightArrow":          {"adj1=50000;adj2=50000", "d=*/ ss adj2 100000;x=+- r 0 d;k=*/ h adj1 200000;y1=+- vc 0 k;y2=+- vc k 0;n=*/ k d hd2", "M l y1 L x y1 L x t L r vc L x b L x y2 L l y2 L n vc Z", "n y1 x y2"},
	"bentUpArrow":                {"adj1=25000;adj2=25000;adj3=25000", "d=*/ ss adj2 100000;k=*/ ss adj1 100000;y=*/ ss adj3 100000;c=+- r 0 d;j=*/ k 1 2;x1=+- c 0 j;x2=+- c j 0;x0=+- c 0 d;y2=+- b 0 k", "M l y2 L x1 y2 L x1 y L x0 y L c t L r y L x2 y L x2 b L l b Z", "l y2 x2 b"},
	"can":                        {"adj=25000", "d=*/ ss adj 200000;y=+- b 0 d;y2=+- d d 0", "nostroke M l d A wd2 d cd2 -10800000 L r y A wd2 d 0 cd2 Z|lighten nostroke M l d A wd2 d cd2 21600000 Z|nofill M r d A wd2 d 0 cd2 A wd2 d cd2 cd2 L r y A wd2 d 0 cd2 L l d", "l y2 r y"},
	"cube":                       {"adj=25000", "y=*/ ss adj 100000;x=+- r 0 y;y2=+- b 0 y", "nostroke M l y L x y L x b L l b Z|darkenLess nostroke M x y L r t L r y2 L x b Z|lightenLess nostroke M l y L y t L r t L x y Z|nofill M l y L y t L r t L r y2 L x b L l b Z M l y L x y L r t M x y L x b", "l y x b"},
	"donut":                      {"adj=25000", "d=*/ ss adj 100000;p=+- wd2 0 d;q=+- hd2 0 d", "M l vc A wd2 hd2 cd2 21600000 Z M d vc A p q cd2 -21600000 Z", ""},
	"noSmoking":                  {"adj=18750", "d=*/ ss adj 100000;p=+- wd2 0 d;q=+- hd2 0 d", "M l vc A wd2 hd2 cd2 21600000 Z M d vc A p q cd2 -21600000 Z", ""},
	"frame":                      {"adj1=12500", "d=*/ ss adj1 100000;x=+- r 0 d;y=+- b 0 d", "M l t L r t L r b L l b Z M d d L d y L x y L x d Z", "d d x y"},
	"halfFrame":                  {"adj1=33333;adj2=33333", "y=*/ ss adj1 100000;x=*/ ss adj2 100000;g=*/ y w h;x2=+- r 0 g;k=*/ x h w;y2=+- b 0 k", "M l t L r t L x2 y L x y L x y2 L l b Z", ""},
	"corner":                     {"adj1=50000;adj2=50000", "d=*/ ss adj1 100000;x=*/ ss adj2 100000;y=+- b 0 d", "M l t L x t L x y L r y L r b L l b Z", "l y r b"},
	"foldedCorner":               {"adj=16667", "d=*/ ss adj 100000;k=*/ d 1 5;x=+- r 0 d;y=+- b 0 d;x1=+- x k 0;y1=+- y k 0", "nostroke M l t L r t L r y L x b L l b Z|darkenLess nostroke M x b L x1 y1 L r y Z|nofill M x b L x1 y1 L r y L x b L l b L l t L r t L r y", "l t r y"},
	"heart":                      {"", "x1=*/ w 49 48;x2=*/ w 10 48;x3=+- hc x1 0;x4=+- hc x2 0;x5=+- hc 0 x2;x6=+- hc 0 x1;y=*/ h -1 3", "M hc hd4 C x4 y x3 hd4 hc b C x6 hd4 x5 y hc hd4 Z", ""},
	"teardrop":                   {"", "", "M l vc A wd2 hd2 cd2 cd4 L r t L r vc A wd2 hd2 0 cd4 A wd2 hd2 cd4 cd4 Z", ""},
	"moon":                       {"adj=50000", "x=*/ w adj 100000;k=+- w 0 x", "M r b A w hd2 cd4 cd2 C x hd8 x hd8 x vc C x b x b r b Z", ""},
	"lightningBolt":              {"", "", "", ""},
	"arc":                        {"adj1=16200000;adj2=0", "s=+- adj2 0 adj1;s1=+- s 21600000 0;sw=?: s s s1;u=cos wd2 adj1;v=sin hd2 adj1;x=+- hc u 0;y=+- vc v 0", "nostroke M x y A wd2 hd2 adj1 sw L hc vc Z|nofill M x y A wd2 hd2 adj1 sw", ""},
	"pie":                        {"adj1=0;adj2=16200000", "s=+- adj2 0 adj1;s1=+- s 21600000 0;sw=?: s s s1;u=cos wd2 adj1;v=sin hd2 adj1;x=+- hc u 0;y=+- vc v 0", "M x y A wd2 hd2 adj1 sw L hc vc Z", ""},
	"chord":                      {"adj1=2700000;adj2=16200000", "s=+- adj2 0 adj1;s1=+- s 21600000 0;sw=?: s s s1;u=cos wd2 adj1;v=sin hd2 adj1;x=+- hc u 0;y=+- vc v 0", "M x y A wd2 hd2 adj1 sw Z", ""},
	"blockArc":                   {"adj1=10800000;adj2=0;adj3=25000", "s=+- adj2 0 adj1;s1=+- s 21600000 0;sw=?: s s s1;bw=*/ sw -1 1;d=*/ ss adj3 100000;p=+- wd2 0 d;q=+- hd2 0 d;u=cos wd2 adj1;v=sin hd2 adj1;x=+- hc u 0;y=+- vc v 0;u2=cos p adj2;v2=sin q adj2;x2=+- hc u2 0;y2=+- vc v2 0", "M x y A wd2 hd2 adj1 sw L x2 y2 A p q adj2 bw Z", ""},
	"leftBracket":                {"adj=8333", "y=*/ ss adj 100000;y2=+- b 0 y", "nostroke M r b A w y cd4 cd4 L l y A w y cd2 cd4 Z|nofill M r b A w y cd4 cd4 L l y A w y cd2 cd4", ""},
	"rightBracket":               {"adj=8333", "y=*/ ss adj 100000;y2=+- b 0 y", "nostroke M l t A w y 3cd4 cd4 L r y2 A w y 0 cd4 Z|nofill M l t A w y 3cd4 cd4 L r y2 A w y 0 cd4", ""},
	"bracketPair":                {"adj=16667", corner, "nofill M x b A x x cd4 cd4 L l x A x x cd2 cd4 M x2 t A x x 3cd4 cd4 L r y2 A x x 0 cd4", "i i ir ib"},
	"leftBrace":                  {"adj1=8333;adj2=50000", "k=*/ ss adj1 100000;m=*/ h adj2 100000;y1=+- m 0 k;y2=+- m k 0;y4=+- b 0 k", "nofill M r b A wd2 k cd4 cd4 L hc y2 A wd2 k 0 -5400000 A wd2 k cd4 -5400000 L hc k A wd2 k cd2 cd4", ""},
	"rightBrace":                 {"adj1=8333;adj2=50000", "k=*/ ss adj1 100000;m=*/ h adj2 100000;y1=+- m 0 k;y4=+- b 0 k", "nofill M l t A wd2 k 3cd4 cd4 L hc y1 A wd2 k cd2 -5400000 A wd2 k 3cd4 -5400000 L hc y4 A wd2 k 0 cd4", ""},
	"wedgeRectCallout":           {"adj1=-20833;adj2=62500", "dx=*/ w adj1 100000;dy=*/ h adj2 100000;x=+- hc dx 0;y=+- vc dy 0;a=*/ w 1 6;b1=*/ w 5 12;c=*/ w 7 12;d=*/ w 5 6;s=?: dx c a;e=?: dx d b1;up=*/ dy -1 1;yt=?: up y t;yb=?: dy y b;xt=?: up x s;xb=?: dy x s", "M l t L s t L xt yt L e t L r t L r b L e b L xb yb L s b L l b Z", ""},
	"wedgeRoundRectCallout":      {"adj1=-20833;adj2=62500;adj3=16667", "q=*/ ss adj3 100000;qr=+- r 0 q;qb=+- b 0 q;dx=*/ w adj1 100000;dy=*/ h adj2 100000;x=+- hc dx 0;y=+- vc dy 0;a=*/ w 1 6;b1=*/ w 5 12;c=*/ w 7 12;d=*/ w 5 6;s=?: dx c a;e=?: dx d b1;up=*/ dy -1 1;yt=?: up y t;yb=?: dy y b;xt=?: up x s;xb=?: dy x s", "M l q A q q cd2 cd4 L s t L xt yt L e t L qr t A q q 3cd4 cd4 L r qb A q q 0 cd4 L e b L xb yb L s b L q b A q q cd4 cd4 Z", ""},
	"wedgeEllipseCallout":        {"adj1=-20833;adj2=62500", "dx=*/ w adj1 100000;dy=*/ h adj2 100000;x=+- hc dx 0;y=+- vc dy 0;sx=*/ dx h 1;sy=*/ dy w 1;an=at2 sx sy;s=+- an 660000 0;u=cos wd2 s;v=sin hd2 s;x1=+- hc u 0;y1=+- vc v 0", "M x y L x1 y1 A wd2 hd2 s 20280000 Z", ""},
	"mathPlus":                   {"adj1=23520", "k=*/ ss adj1 200000;x0=*/ w 13255 100000;y0=*/ h 13255 100000;x9=+- r 0 x0;y9=+- b 0 y0;x1=+- hc 0 k;x2=+- hc k 0;y1=+- vc 0 k;y2=+- vc k 0", "M x0 y1 L x1 y1 L x1 y0 L x2 y0 L x2 y1 L x9 y1 L x9 y2 L x2 y2 L x2 y9 L x1 y9 L x1 y2 L x0 y2 Z", ""},
	"mathMinus":                  {"adj1=23520", "k=*/ h adj1 200000;x0=*/ w 13255 100000;x9=+- r 0 x0;y1=+- vc 0 k;y2=+- vc k 0", "M x0 y1 L x9 y1 L x9 y2 L x0 y2 Z", ""},
	"mathEqual":                  {"adj1=23520;adj2=11760", "k=*/ h adj1 100000;g=*/ h adj2 200000;x0=*/ w 13255 100000;x9=+- r 0 x0;y2=+- vc 0 g;y1=+- y2 0 k;y3=+- vc g 0;y4=+- y3 k 0", "M x0 y1 L x9 y1 L x9 y2 L x0 y2 Z M x0 y3 L x9 y3 L x9 y4 L x0 y4 Z", ""},
	"mathMultiply":               {"adj1=23520", "k=*/ ss adj1 141421;x1=*/ w 20 100;x2=*/ w 80 100;y1=*/ h 20 100;y2=*/ h 80 100;a=+- x1 k 0;c=+- x2 0 k;d=+- y1 k 0;e=+- y2 0 k;m=+- vc 0 k;n=+- vc k 0;p=+- hc 0 k;q=+- hc k 0", "M x1 d L a y1 L hc m L c y1 L x2 d L q vc L x2 e L c y2 L hc n L a y2 L x1 e L p vc Z", ""},
	"flowChartProcess":           {path: "M l t L r t L r b L l b Z"},
	"flowChartAlternateProcess":  {"adj=16667", corner, "M l x A x x cd2 cd4 L x2 t A x x 3cd4 cd4 L r y2 A x x 0 cd4 L x b A x x cd4 cd4 Z", "i i ir ib"},
	"flowChartDecision":          {"", "x=*/ w 3 4;y=*/ h 3 4", "M l vc L hc t L r vc L hc b Z", "wd4 hd4 x y"},
	"flowChartInputOutput":       {"", "x=*/ w 1 5;x2=*/ w 4 5", "M l b L x t L r t L x2 b Z", "x t x2 b"},
	"flowChartPredefinedProcess": {"", "x2=*/ w 7 8", "nostroke M l t L r t L r b L l b Z|nofill M wd8 t L wd8 b M x2 t L x2 b M l t L r t L r b L l b Z", "wd8 t x2 b"},
	"flowChartInternalStorage":   {"", "", "nostroke M l t L r t L r b L l b Z|nofill M wd8 t L wd8 b M l hd8 L r hd8 M l t L r t L r b L l b Z", "wd8 hd8 r b"},
	"flowChartDocument":          {"", "y=*/ h 17322 21600;y1=*/ h 23922 21600;y2=*/ h 20172 21600", "M l t L r t L r y C hc y hc y1 l y2 Z", "l t r y"},
	"flowChartTerminator":        {"", "x=*/ w 3475 21600;x2=+- r 0 x;i=*/ w 1018 21600;ir=+- r 0 i;j=*/ h 3163 21600;jb=+- b 0 j", "M x t L x2 t A x hd2 3cd4 cd2 L x b A x hd2 cd4 cd2 Z", "i j ir jb"},
	"flowChartPreparation":       {"", "x=*/ w 1 5;x2=*/ w 4 5", "M l vc L x t L x2 t L r vc L x2 b L x b Z", "x t x2 b"},
	"flowChartManualInput":       {"", "y=*/ h 1 5", "M l y L r t L r b L l b Z", "l y r b"},
	"flowChartManualOperation":   {"", "x=*/ w 1 5;x2=*/ w 4 5", "M l t L r t L x2 b L x b Z", "x t x2 b"},
	"flowChartConnector":         {"", "i=*/ w 14645 100000;j=*/ h 14645 100000;ir=+- r 0 i;ib=+- b 0 j", "M l vc A wd2 hd2 cd2 21600000 Z", "i j ir ib"},
	"flowChartOffpageConnector":  {"", "y=*/ h 4 5", "M l t L r t L r y L hc b L l y Z", "l t r y"},
	"flowChartDelay":             {path: "M l t L hc t A wd2 hd2 3cd4 cd2 L l b Z"},
	"flowChartMerge":             {path: "M l t L r t L hc b Z"},
	"flowChartExtract":           {path: "M l b L hc t L r b Z"},
	"flowChartMagneticDisk":      {"", "y=*/ h 5 6;d=*/ h 1 6;y2=*/ h 1 3", "nostroke M l d A wd2 d cd2 cd2 L r y A wd2 d 0 cd2 Z|nofill M r d A wd2 d 0 cd2 A wd2 d cd2 cd2 L r y A wd2 d 0 cd2 L l d", "l y2 r y"},
	"cloud":                      {"", "", "", ""},
}

// Shapes in fixed proportions, as points of a 100 x 100 square.
var outlines = map[string]string{
	"lightningBolt": "M39.2 0L59.5 28.1L51.2 32.3L76.6 55.8L68.3 59.6L100 100L46.2 69L56.8 63.6L23.6 45.9L36.8 39.1L0 18Z",
	"cloud":         "M9 33C8 20 21 11 32 17C37 6 48 6 53 12C58 3 68 3 71 9C80 1 90 9 89 20C98 24 99 36 95 42C102 54 98 68 87 70C86 84 76 89 67 84C62 99 43 101 38 90C29 95 18 92 14 82C4 83 0 72 5 65C-1 58 0 36 9 33Z",
}

func presetShape(name string, av *elem, w, h float64) *geometry {
	out := &geometry{text: [4]float64{0, 0, w, h}}
	if d := outlines[name]; d != "" {
		p := &shapePath{}
		p.scaled(d, w/100, h/100)
		out.paths = []*shapePath{p}
		out.text = [4]float64{w * 0.14, h * 0.17, w * 0.8, h * 0.8}
		return out
	}
	if s, ok := strings.CutPrefix(name, "star"); ok {
		if n, _ := strconv.Atoi(s); n >= 4 && n <= 32 {
			out.paths = []*shapePath{star(n, av, w, h)}
			out.text = [4]float64{w * 0.25, h * 0.25, w * 0.75, h * 0.75}
			return out
		}
	}
	d, ok := presets[name]
	if !ok {
		out.rect = true
		d = preset{path: "M l t L r t L r b L l b Z"}
	}
	g := newGuides(w, h)
	for a := range strings.SplitSeq(d.adj, ";") {
		if k, v, ok := strings.Cut(a, "="); ok {
			g[k] = number(v, 0)
		}
	}
	for _, e := range av.children() {
		k := e.attr("name")
		if _, ok := g[k]; !ok && k == "adj1" {
			k = "adj"
		}
		g[k] = g.eval(e.attr("fmla"))
	}
	for a := range strings.SplitSeq(d.gd, ";") {
		if k, v, ok := strings.Cut(a, "="); ok {
			g[k] = g.eval(v)
		}
	}
	if r := strings.Fields(d.rect); len(r) == 4 {
		for i := range r {
			out.text[i] = g.val(r[i])
		}
	}
	for s := range strings.SplitSeq(d.path, "|") {
		p := &shapePath{}
		t := strings.Fields(s)
		num := func(i int) float64 {
			if i < len(t) {
				return g.val(t[i])
			}
			return 0
		}
		for i := 0; i < len(t); {
			switch t[i] {
			case "nofill":
				p.noFill = true
			case "nostroke":
				p.noStroke = true
			case "M":
				p.move(num(i+1), num(i+2))
				i += 2
			case "L":
				p.line(num(i+1), num(i+2))
				i += 2
			case "C":
				p.cubic(num(i+1), num(i+2), num(i+3), num(i+4), num(i+5), num(i+6))
				i += 6
			case "A":
				p.arc(num(i+1), num(i+2), num(i+3), num(i+4))
				i += 4
			case "Z":
				p.close()
			default:
				p.shade = shades[t[i]]
			}
			i++
		}
		out.paths = append(out.paths, p)
	}
	return out
}

func (p *shapePath) scaled(d string, sx, sy float64) {
	d = strings.NewReplacer("M", " M ", "L", " L ", "C", " C ", "Z", " Z ").Replace(d)
	t := strings.Fields(d)
	n := func(i int) float64 { return number(t[i], 0) }
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case "M":
			p.move(n(i+1)*sx, n(i+2)*sy)
			i += 2
		case "L":
			p.line(n(i+1)*sx, n(i+2)*sy)
			i += 2
		case "C":
			p.cubic(n(i+1)*sx, n(i+2)*sy, n(i+3)*sx, n(i+4)*sy, n(i+5)*sx, n(i+6)*sy)
			i += 6
		case "Z":
			p.close()
		}
	}
}

// star has n points whose inner corners are as deep as its adjustment says.
func star(n int, av *elem, w, h float64) *shapePath {
	depth := map[int]float64{4: 12500, 5: 19098, 6: 28868, 7: 34601, 8: 37500, 10: 42533}[n]
	if depth == 0 {
		depth = 37500
	}
	for _, e := range av.children() {
		if a := e.attr("name"); a == "adj" || a == "adj1" {
			depth = newGuides(w, h).eval(e.attr("fmla"))
		}
	}
	p := &shapePath{}
	cy, ry := h/2, h/2
	rx := w / 2
	if n == 5 {
		cy, ry, rx = h*0.55279, h*0.55279, w*0.52573
	}
	for i := range 2 * n {
		sin, cos := math.Sincos(math.Pi*float64(i)/float64(n) - math.Pi/2)
		k := 1.0
		if i%2 == 1 {
			k = max(0, min(1, depth/50000))
		}
		x, y := w/2+rx*k*cos, cy+ry*k*sin
		if i == 0 {
			p.move(x, y)
		} else {
			p.line(x, y)
		}
	}
	p.close()
	return p
}
