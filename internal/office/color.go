package office

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type rgba struct{ r, g, b, a float64 } // 0 to 1

func hexColor(s string) (rgba, bool) {
	s = strings.TrimPrefix(s, "#")
	if len(s) == 8 {
		s = s[2:] // Excel's ARGB, whose alpha it ignores
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil || len(s) != 6 {
		return rgba{}, false
	}
	return rgba{float64(v>>16) / 255, float64(v>>8&255) / 255, float64(v&255) / 255, 1}, true
}

func (c rgba) css() string {
	b := func(v float64) int { return int(math.Round(255 * min(1, max(0, v)))) }
	if c.a < 1 {
		return fmt.Sprintf("rgba(%d,%d,%d,%.3g)", b(c.r), b(c.g), b(c.b), max(0, c.a))
	}
	return fmt.Sprintf("#%02x%02x%02x", b(c.r), b(c.g), b(c.b))
}

func (c rgba) luminance() float64 { return 0.299*c.r + 0.587*c.g + 0.114*c.b }

func mix(a, b rgba, t float64) rgba {
	return rgba{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t, a.a + (b.a-a.a)*t}
}

func (c rgba) hsl() (h, s, l float64) {
	hi, lo := max(c.r, c.g, c.b), min(c.r, c.g, c.b)
	l = (hi + lo) / 2
	d := hi - lo
	if d == 0 {
		return 0, 0, l
	}
	if s = d / (hi + lo); l > 0.5 {
		s = d / (2 - hi - lo)
	}
	switch hi {
	case c.r:
		h = math.Mod((c.g-c.b)/d+6, 6)
	case c.g:
		h = (c.b-c.r)/d + 2
	default:
		h = (c.r-c.g)/d + 4
	}
	return h / 6, s, l
}

func fromHSL(h, s, l, a float64) rgba {
	h, s, l = h-math.Floor(h), min(1, max(0, s)), min(1, max(0, l))
	f := func(n float64) float64 {
		k := math.Mod(n+h*12, 12)
		return l - s*min(l, 1-l)*max(-1, min(k-3, 9-k, 1))
	}
	return rgba{f(0), f(8), f(4), a}
}

func linear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func gamma(v float64) float64 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// theme is a theme part: its colors, fonts and the styles shapes refer to
// by number.
type theme struct {
	colors       map[string]rgba
	major, minor string
	majorEA      string
	minorEA      string
	format       *elem
}

func (p *pack) theme(part string) *theme {
	t := &theme{colors: map[string]rgba{}, major: "Calibri Light", minor: "Calibri"}
	for k, v := range map[string]string{"dk1": "000000", "lt1": "ffffff", "dk2": "44546a", "lt2": "e7e6e6", "accent1": "4472c4", "accent2": "ed7d31",
		"accent3": "a5a5a5", "accent4": "ffc000", "accent5": "5b9bd5", "accent6": "70ad47", "hlink": "0563c1", "folHlink": "954f72"} {
		t.colors[k], _ = hexColor(v)
	}
	x := p.xml(part).child("themeElements")
	for _, e := range x.child("clrScheme").children() {
		if len(e.kids) > 0 {
			if c, ok := (*palette)(nil).color(e.kids[0]); ok {
				t.colors[e.name] = c
			}
		}
	}
	font := func(p string, to *string) {
		if v := x.at("fontScheme/" + p).attr("typeface"); v != "" {
			*to = v
		}
	}
	font("majorFont/latin", &t.major)
	font("minorFont/latin", &t.minor)
	font("majorFont/ea", &t.majorEA)
	font("minorFont/ea", &t.minorEA)
	t.format = x.child("fmtScheme")
	return t
}

// palette resolves colors: the theme's, through the color map of a slide
// master or a chart, with the color a style reference stands for.
type palette struct {
	theme *theme
	remap map[string]string
	ph    *rgba
}

func (p *palette) with(ph rgba) *palette {
	q := *p
	q.ph = &ph
	return &q
}

func (p *palette) scheme(name string) (rgba, bool) {
	if p == nil {
		return rgba{}, false
	}
	if name == "phClr" {
		if p.ph == nil {
			return rgba{}, false
		}
		return *p.ph, true
	}
	if to := p.remap[name]; to != "" {
		name = to
	}
	switch name {
	case "tx1", "text1", "dark1":
		name = "dk1"
	case "bg1", "background1", "light1":
		name = "lt1"
	case "tx2", "text2", "dark2":
		name = "dk2"
	case "bg2", "background2", "light2":
		name = "lt2"
	case "hyperlink":
		name = "hlink"
	case "followedHyperlink":
		name = "folHlink"
	}
	c, ok := p.theme.colors[name]
	return c, ok
}

var presetColors = map[string]string{"black": "000000", "white": "ffffff", "red": "ff0000", "green": "008000", "blue": "0000ff", "yellow": "ffff00",
	"cyan": "00ffff", "magenta": "ff00ff", "gray": "808080", "grey": "808080", "ltGray": "d3d3d3", "lightGray": "d3d3d3", "dkGray": "a9a9a9", "darkGray": "a9a9a9",
	"orange": "ffa500", "purple": "800080", "brown": "a52a2a", "pink": "ffc0cb", "navy": "000080", "teal": "008080", "lime": "00ff00", "maroon": "800000",
	"olive": "808000", "silver": "c0c0c0", "gold": "ffd700", "dkBlue": "00008b", "darkBlue": "00008b", "dkRed": "8b0000", "darkRed": "8b0000",
	"dkGreen": "006400", "darkGreen": "006400", "ltBlue": "add8e6", "lightBlue": "add8e6", "steelBlue": "4682b4", "tomato": "ff6347"}

// color resolves an element such as <a:srgbClr> with its transforms.
func (p *palette) color(e *elem) (rgba, bool) {
	var c rgba
	ok := false
	if e == nil {
		return c, false
	}
	switch e.name {
	case "srgbClr":
		c, ok = hexColor(e.val())
	case "schemeClr":
		c, ok = p.scheme(e.val())
	case "sysClr":
		if c, ok = hexColor(e.attr("lastClr")); !ok {
			c, ok = rgba{a: 1}, true
			if strings.HasPrefix(e.val(), "window") && e.val() != "windowText" {
				c = rgba{1, 1, 1, 1}
			}
		}
	case "prstClr":
		c, ok = hexColor(presetColors[e.val()])
	case "scrgbClr":
		c, ok = rgba{gamma(e.num("r", 0) / 1e5), gamma(e.num("g", 0) / 1e5), gamma(e.num("b", 0) / 1e5), 1}, true
	case "hslClr":
		c, ok = fromHSL(e.num("hue", 0)/21600000, e.num("sat", 0)/1e5, e.num("lum", 0)/1e5, 1), true
	}
	if !ok {
		return c, false
	}
	for _, t := range e.kids {
		v := t.num("val", 100000) / 1e5
		h, s, l := c.hsl()
		switch t.name {
		case "alpha":
			c.a = v
		case "alphaMod":
			c.a *= v
		case "alphaOff":
			c.a += v
		case "lumMod":
			c = fromHSL(h, s, l*v, c.a)
		case "lumOff":
			c = fromHSL(h, s, l+v, c.a)
		case "lum":
			c = fromHSL(h, s, v, c.a)
		case "satMod":
			c = fromHSL(h, s*v, l, c.a)
		case "satOff":
			c = fromHSL(h, s+v, l, c.a)
		case "sat":
			c = fromHSL(h, v, l, c.a)
		case "hueMod":
			c = fromHSL(h*v, s, l, c.a)
		case "hueOff":
			c = fromHSL(h+t.num("val", 0)/21600000, s, l, c.a)
		case "shade": // towards black, in linear light
			c = rgba{gamma(linear(c.r) * v), gamma(linear(c.g) * v), gamma(linear(c.b) * v), c.a}
		case "tint":
			c = rgba{gamma(linear(c.r)*v + 1 - v), gamma(linear(c.g)*v + 1 - v), gamma(linear(c.b)*v + 1 - v), c.a}
		case "gray":
			g := c.luminance()
			c = rgba{g, g, g, c.a}
		case "inv":
			c = rgba{1 - c.r, 1 - c.g, 1 - c.b, c.a}
		case "comp":
			c = fromHSL(h+0.5, s, l, c.a)
		}
	}
	return c, true
}

// first resolves the color an element such as <a:solidFill> contains.
func (p *palette) first(e *elem) (rgba, bool) {
	for _, k := range e.children() {
		if c, ok := p.color(k); ok {
			return c, true
		}
	}
	return rgba{}, false
}
