package browser

// CSS colors and images.

import (
	"math"
	"strconv"
	"strings"
)

type cssRGBA struct {
	r, g, b, a float64 // 0-255, alpha 0-1
}

var cssNamedColors = map[string]uint32{
	"aliceblue": 0xf0f8ff, "antiquewhite": 0xfaebd7, "aqua": 0x00ffff, "aquamarine": 0x7fffd4, "azure": 0xf0ffff,
	"beige": 0xf5f5dc, "bisque": 0xffe4c4, "black": 0x000000, "blanchedalmond": 0xffebcd, "blue": 0x0000ff,
	"blueviolet": 0x8a2be2, "brown": 0xa52a2a, "burlywood": 0xdeb887, "cadetblue": 0x5f9ea0, "chartreuse": 0x7fff00,
	"chocolate": 0xd2691e, "coral": 0xff7f50, "cornflowerblue": 0x6495ed, "cornsilk": 0xfff8dc, "crimson": 0xdc143c,
	"cyan": 0x00ffff, "darkblue": 0x00008b, "darkcyan": 0x008b8b, "darkgoldenrod": 0xb8860b, "darkgray": 0xa9a9a9,
	"darkgreen": 0x006400, "darkgrey": 0xa9a9a9, "darkkhaki": 0xbdb76b, "darkmagenta": 0x8b008b,
	"darkolivegreen": 0x556b2f, "darkorange": 0xff8c00, "darkorchid": 0x9932cc, "darkred": 0x8b0000,
	"darksalmon": 0xe9967a, "darkseagreen": 0x8fbc8f, "darkslateblue": 0x483d8b, "darkslategray": 0x2f4f4f,
	"darkslategrey": 0x2f4f4f, "darkturquoise": 0x00ced1, "darkviolet": 0x9400d3, "deeppink": 0xff1493,
	"deepskyblue": 0x00bfff, "dimgray": 0x696969, "dimgrey": 0x696969, "dodgerblue": 0x1e90ff,
	"firebrick": 0xb22222, "floralwhite": 0xfffaf0, "forestgreen": 0x228b22, "fuchsia": 0xff00ff,
	"gainsboro": 0xdcdcdc, "ghostwhite": 0xf8f8ff, "gold": 0xffd700, "goldenrod": 0xdaa520, "gray": 0x808080,
	"green": 0x008000, "greenyellow": 0xadff2f, "grey": 0x808080, "honeydew": 0xf0fff0, "hotpink": 0xff69b4,
	"indianred": 0xcd5c5c, "indigo": 0x4b0082, "ivory": 0xfffff0, "khaki": 0xf0e68c, "lavender": 0xe6e6fa,
	"lavenderblush": 0xfff0f5, "lawngreen": 0x7cfc00, "lemonchiffon": 0xfffacd, "lightblue": 0xadd8e6,
	"lightcoral": 0xf08080, "lightcyan": 0xe0ffff, "lightgoldenrodyellow": 0xfafad2, "lightgray": 0xd3d3d3,
	"lightgreen": 0x90ee90, "lightgrey": 0xd3d3d3, "lightpink": 0xffb6c1, "lightsalmon": 0xffa07a,
	"lightseagreen": 0x20b2aa, "lightskyblue": 0x87cefa, "lightslategray": 0x778899, "lightslategrey": 0x778899,
	"lightsteelblue": 0xb0c4de, "lightyellow": 0xffffe0, "lime": 0x00ff00, "limegreen": 0x32cd32, "linen": 0xfaf0e6,
	"magenta": 0xff00ff, "maroon": 0x800000, "mediumaquamarine": 0x66cdaa, "mediumblue": 0x0000cd,
	"mediumorchid": 0xba55d3, "mediumpurple": 0x9370db, "mediumseagreen": 0x3cb371, "mediumslateblue": 0x7b68ee,
	"mediumspringgreen": 0x00fa9a, "mediumturquoise": 0x48d1cc, "mediumvioletred": 0xc71585,
	"midnightblue": 0x191970, "mintcream": 0xf5fffa, "mistyrose": 0xffe4e1, "moccasin": 0xffe4b5,
	"navajowhite": 0xffdead, "navy": 0x000080, "oldlace": 0xfdf5e6, "olive": 0x808000, "olivedrab": 0x6b8e23,
	"orange": 0xffa500, "orangered": 0xff4500, "orchid": 0xda70d6, "palegoldenrod": 0xeee8aa, "palegreen": 0x98fb98,
	"paleturquoise": 0xafeeee, "palevioletred": 0xdb7093, "papayawhip": 0xffefd5, "peachpuff": 0xffdab9,
	"peru": 0xcd853f, "pink": 0xffc0cb, "plum": 0xdda0dd, "powderblue": 0xb0e0e6, "purple": 0x800080,
	"rebeccapurple": 0x663399, "red": 0xff0000, "rosybrown": 0xbc8f8f, "royalblue": 0x4169e1,
	"saddlebrown": 0x8b4513, "salmon": 0xfa8072, "sandybrown": 0xf4a460, "seagreen": 0x2e8b57,
	"seashell": 0xfff5ee, "sienna": 0xa0522d, "silver": 0xc0c0c0, "skyblue": 0x87ceeb, "slateblue": 0x6a5acd,
	"slategray": 0x708090, "slategrey": 0x708090, "snow": 0xfffafa, "springgreen": 0x00ff7f, "steelblue": 0x4682b4,
	"tan": 0xd2b48c, "teal": 0x008080, "thistle": 0xd8bfd8, "tomato": 0xff6347, "turquoise": 0x40e0d0,
	"violet": 0xee82ee, "wheat": 0xf5deb3, "white": 0xffffff, "whitesmoke": 0xf5f5f5, "yellow": 0xffff00,
	"yellowgreen": 0x9acd32,
}

// cssColorFunctions are the functional notations a <color> can take.
var cssColorFunctions = map[string]bool{
	"rgb": true, "rgba": true, "hsl": true, "hsla": true, "hwb": true, "lab": true, "lch": true, "oklab": true,
	"oklch": true, "color": true, "color-mix": true, "light-dark": true, "contrast-color": true, "device-cmyk": true,
}

var cssSystemColors = map[string]uint32{
	"canvas": 0xffffff, "canvastext": 0x000000, "linktext": 0x0000ee, "visitedtext": 0x551a8b,
	"activetext": 0xff0000, "buttonface": 0xefefef, "buttontext": 0x000000, "buttonborder": 0x767676,
	"field": 0xffffff, "fieldtext": 0x000000, "highlight": 0xb5d5ff, "highlighttext": 0x000000,
	"selecteditem": 0x0078d7, "selecteditemtext": 0xffffff, "mark": 0xffff00, "marktext": 0x000000,
	"graytext": 0x6d6d6d, "accentcolor": 0x0075ff, "accentcolortext": 0xffffff,
	"activeborder": 0xffffff, "activecaption": 0xcccccc, "appworkspace": 0xffffff, "background": 0x6363ce,
	"buttonhighlight": 0xdddddd, "buttonshadow": 0x888888, "captiontext": 0x000000, "inactiveborder": 0xffffff,
	"inactivecaption": 0xffffff, "inactivecaptiontext": 0x808080, "infobackground": 0xfbfcc5,
	"infotext": 0x000000, "menu": 0xf7f7f7, "menutext": 0x000000, "scrollbar": 0xffffff,
	"threeddarkshadow": 0x666666, "threedface": 0xc0c0c0, "threedhighlight": 0xdddddd,
	"threedlightshadow": 0xc0c0c0, "threedshadow": 0x888888, "window": 0xffffff, "windowframe": 0xcccccc,
	"windowtext": 0x000000, "-webkit-link": 0x0000ee, "-webkit-activelink": 0xff0000,
}

func cssHexColor(s string) (cssRGBA, bool) {
	hex := func(b byte) (float64, bool) {
		switch {
		case b >= '0' && b <= '9':
			return float64(b - '0'), true
		case b >= 'a' && b <= 'f':
			return float64(b-'a') + 10, true
		case b >= 'A' && b <= 'F':
			return float64(b-'A') + 10, true
		}
		return 0, false
	}
	var d []float64
	for i := 0; i < len(s); i++ {
		x, ok := hex(s[i])
		if !ok {
			return cssRGBA{}, false
		}
		d = append(d, x)
	}
	switch len(d) {
	case 3, 4:
		c := cssRGBA{r: d[0] * 17, g: d[1] * 17, b: d[2] * 17, a: 1}
		if len(d) == 4 {
			c.a = d[3] * 17 / 255
		}
		return c, true
	case 6, 8:
		c := cssRGBA{r: d[0]*16 + d[1], g: d[2]*16 + d[3], b: d[4]*16 + d[5], a: 1}
		if len(d) == 8 {
			c.a = (d[6]*16 + d[7]) / 255
		}
		return c, true
	}
	return cssRGBA{}, false
}

// cssParseColor parses a color value into RGBA. keyword is set for
// currentcolor and other keywords that compute specially.
func cssParseColor(v *cssValue) (c cssRGBA, keyword string, ok bool) {
	switch {
	case v.isToken(tkHash):
		c, ok = cssHexColor(v.tok.value)
		return c, "", ok
	case v.isToken(tkIdent):
		k := strings.ToLower(v.tok.value)
		if k == "currentcolor" {
			return cssRGBA{}, k, true
		}
		if k == "transparent" {
			return cssRGBA{}, "", true
		}
		if x, found := cssNamedColors[k]; found {
			return cssRGBA{r: float64(x >> 16), g: float64(x >> 8 & 0xff), b: float64(x & 0xff), a: 1}, "", true
		}
		if x, found := cssSystemColors[k]; found {
			return cssRGBA{r: float64(x >> 16), g: float64(x >> 8 & 0xff), b: float64(x & 0xff), a: 1}, "", true
		}
		return cssRGBA{}, "", false
	case v.fn:
		if cssModernColorFunction(v) {
			// currentcolor inside reads as black here; computed values
			// resolve it (cssColorComputed)
			var p cssColorParser
			mc, ok := p.modern(v)
			if !ok {
				return cssRGBA{}, "", false
			}
			return mc.rgba(), "", true
		}
		name := strings.ToLower(v.tok.value)
		switch name {
		case "rgb", "rgba":
			return cssParseRGBFn(v.children)
		case "hsl", "hsla":
			return cssParseHSLFn(v.children)
		case "hwb":
			return cssParseHWBFn(v.children)
		case "light-dark":
			parts := cssSplitCommas(v.children)
			if len(parts) != 2 {
				return cssRGBA{}, "", false
			}
			p := cssTrimWS(parts[0])
			if len(p) != 1 {
				return cssRGBA{}, "", false
			}
			return cssParseColor(&p[0])
		}
	}
	return cssRGBA{}, "", false
}

// cssColorArgs splits a color function's arguments: legacy comma syntax or
// modern space syntax with an optional `/ alpha`.
func cssColorArgs(children []cssValue) (args []cssValue, alpha *cssValue, legacy bool, ok bool) {
	vals := cssTrimWS(children)
	commas := cssSplitCommas(vals)
	if len(commas) > 1 {
		if len(commas) != 3 && len(commas) != 4 {
			return nil, nil, false, false
		}
		for i, p := range commas {
			p = cssTrimWS(p)
			if len(p) != 1 {
				return nil, nil, false, false
			}
			if i == 3 {
				a := p[0]
				alpha = &a
			} else {
				args = append(args, p[0])
			}
		}
		return args, alpha, true, true
	}
	for i := 0; i < len(vals); i++ {
		v := vals[i]
		if v.isWS() {
			continue
		}
		if v.isDelim("/") {
			rest := cssTrimWS(vals[i+1:])
			if len(rest) != 1 {
				return nil, nil, false, false
			}
			a := rest[0]
			alpha = &a
			break
		}
		args = append(args, v)
	}
	if len(args) != 3 {
		return nil, nil, false, false
	}
	return args, alpha, false, true
}

func cssColorNumber(v *cssValue) (float64, string, bool) {
	switch {
	case v.isToken(tkNumber):
		return v.tok.num, "", true
	case v.isToken(tkPercentage):
		return v.tok.num, "%", true
	case v.isIdent("none"):
		return 0, "none", true
	case v.isToken(tkDimension):
		u := strings.ToLower(v.tok.value)
		if cssAngleUnits[u] {
			return v.tok.num, u, true
		}
	case v.fn:
		if c, ok := cssParseCalc(v); ok && c.opaque == "" && len(c.terms) == 1 {
			for u, x := range c.terms {
				return x, u, true
			}
		}
	}
	return 0, "", false
}

func cssAlphaValue(v *cssValue) (float64, bool) {
	if v == nil {
		return 1, true
	}
	n, u, ok := cssColorNumber(v)
	if !ok {
		return 0, false
	}
	switch u {
	case "":
	case "%":
		n /= 100
	case "none":
		n = 0
	default:
		return 0, false
	}
	return math.Max(0, math.Min(1, n)), true
}

func cssParseRGBFn(children []cssValue) (cssRGBA, string, bool) {
	args, alpha, legacy, ok := cssColorArgs(children)
	if !ok {
		return cssRGBA{}, "", false
	}
	var ch [3]float64
	unit0 := ""
	for i, a := range args {
		n, u, ok := cssColorNumber(&a)
		if !ok || u != "" && u != "%" && u != "none" {
			return cssRGBA{}, "", false
		}
		if legacy {
			if u == "none" {
				return cssRGBA{}, "", false
			}
			if i == 0 {
				unit0 = u
			} else if u != unit0 {
				return cssRGBA{}, "", false
			}
		}
		if u == "%" {
			n = n * 255 / 100
		}
		ch[i] = math.Max(0, math.Min(255, n))
	}
	a, ok := cssAlphaValue(alpha)
	if !ok {
		return cssRGBA{}, "", false
	}
	return cssRGBA{r: ch[0], g: ch[1], b: ch[2], a: a}, "", true
}

func cssHue(v *cssValue) (float64, bool) {
	n, u, ok := cssColorNumber(v)
	if !ok {
		return 0, false
	}
	switch u {
	case "", "deg":
	case "rad":
		n = n * 180 / math.Pi
	case "grad":
		n = n * 0.9
	case "turn":
		n *= 360
	case "none":
		n = 0
	default:
		return 0, false
	}
	n = math.Mod(n, 360)
	if n < 0 {
		n += 360
	}
	return n, true
}

func cssPct(v *cssValue, legacy bool) (float64, bool) {
	n, u, ok := cssColorNumber(v)
	if !ok {
		return 0, false
	}
	switch u {
	case "%":
	case "":
		if legacy {
			return 0, false
		}
	case "none":
		n = 0
	default:
		return 0, false
	}
	return math.Max(0, math.Min(100, n)) / 100, true
}

func cssHSLToRGB(h, s, l float64) (float64, float64, float64) {
	f := func(n float64) float64 {
		k := math.Mod(n+h/30, 12)
		a := s * math.Min(l, 1-l)
		return l - a*math.Max(-1, math.Min(k-3, math.Min(9-k, 1)))
	}
	return f(0) * 255, f(8) * 255, f(4) * 255
}

func cssParseHSLFn(children []cssValue) (cssRGBA, string, bool) {
	args, alpha, legacy, ok := cssColorArgs(children)
	if !ok {
		return cssRGBA{}, "", false
	}
	h, ok1 := cssHue(&args[0])
	s, ok2 := cssPct(&args[1], legacy)
	l, ok3 := cssPct(&args[2], legacy)
	a, ok4 := cssAlphaValue(alpha)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return cssRGBA{}, "", false
	}
	r, g, b := cssHSLToRGB(h, s, l)
	return cssRGBA{r: r, g: g, b: b, a: a}, "", true
}

func cssParseHWBFn(children []cssValue) (cssRGBA, string, bool) {
	args, alpha, legacy, ok := cssColorArgs(children)
	if !ok || legacy {
		return cssRGBA{}, "", false
	}
	h, ok1 := cssHue(&args[0])
	w, ok2 := cssPct(&args[1], false)
	bl, ok3 := cssPct(&args[2], false)
	a, ok4 := cssAlphaValue(alpha)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return cssRGBA{}, "", false
	}
	if w+bl >= 1 {
		g := w / (w + bl) * 255
		return cssRGBA{r: g, g: g, b: g, a: a}, "", true
	}
	r, g, b := cssHSLToRGB(h, 1, 0.5)
	conv := func(x float64) float64 { return x*(1-w-bl) + w*255 }
	return cssRGBA{r: conv(r), g: conv(g), b: conv(b), a: a}, "", true
}

// String serializes as rgb()/rgba() the way browsers do.
func (c cssRGBA) String() string {
	r := strconv.Itoa(int(math.Round(c.r)))
	g := strconv.Itoa(int(math.Round(c.g)))
	b := strconv.Itoa(int(math.Round(c.b)))
	if c.a >= 1 {
		return "rgb(" + r + ", " + g + ", " + b + ")"
	}
	return "rgba(" + r + ", " + g + ", " + b + ", " + cssAlphaString(c.a) + ")"
}

// cssAlphaString rounds alpha like Chrome: to the shortest of 2 or 3 decimals
// that round-trips through a byte.
func cssAlphaString(a float64) string {
	b := math.Round(a * 255)
	two := math.Round(b/255*100) / 100
	if math.Round(two*255) == b {
		return cssNumberString(two)
	}
	return cssNumberString(math.Round(b/255*1000) / 1000)
}

// cssColorSpecified validates a color and returns its specified value.
func cssColorSpecified(v *cssValue) (string, bool) {
	if cssModernColorFunction(v) {
		return cssModernColorSpecified(v)
	}
	c, _, ok := cssParseColor(v)
	if !ok {
		return "", false
	}
	if v.isToken(tkIdent) {
		k := strings.ToLower(v.tok.value)
		return k, true
	}
	if v.fn && strings.EqualFold(v.tok.value, "light-dark") {
		return cssSerializeValues([]cssValue{*v}), true
	}
	return c.String(), true
}

// cssColorComputed returns the computed value of a color; currentcolor
// resolves to cur.
func cssColorComputed(s, cur string) string {
	if len(s)+len(cur) > cssMemoKeyMax {
		return cssColorCompute(s, cur)
	}
	return cssColorMemo.get([2]string{s, cur}, func(k [2]string) string { return cssColorCompute(k[0], k[1]) })
}

var cssColorMemo cssMemo[[2]string, string]

func cssColorCompute(s, cur string) string {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return s
	}
	if cssModernColorFunction(&vals[0]) {
		if out, ok := cssModernColorComputed(&vals[0], cur); ok {
			return out
		}
		return s
	}
	if v := &vals[0]; v.fn && strings.EqualFold(v.tok.value, "light-dark") {
		// the light color (color-scheme is always light)
		if parts := cssSplitCommas(v.children); len(parts) == 2 {
			if first := cssTrimWS(parts[0]); len(first) == 1 {
				if _, _, ok := cssParseColor(v); ok {
					return cssColorCompute(cssSerializeValues(first), cur)
				}
			}
		}
		return s
	}
	c, kw, ok := cssParseColor(&vals[0])
	if !ok {
		return s
	}
	if kw == "currentcolor" {
		return cur
	}
	if vals[0].isIdent("transparent") {
		return "rgba(0, 0, 0, 0)"
	}
	return c.String()
}

// ---------------------------------------------------------------------------
// Images

func cssNormalizeImage(v *cssValue) (string, bool) {
	if v.isToken(tkURL) {
		return "url(" + cssQuoteString(v.tok.value) + ")", true
	}
	if v.fn {
		name := strings.ToLower(v.tok.value)
		if name == "url" || name == "src" {
			args := cssTrimWS(v.children)
			if len(args) == 1 && args[0].isToken(tkString) {
				return "url(" + cssQuoteString(args[0].tok.value) + ")", true
			}
			return "", false
		}
		if cssIsImageFunction(name) {
			return cssSerializeValues([]cssValue{*v}), true
		}
	}
	return "", false
}

func cssNormalizeImageList(vals []cssValue) (string, bool) {
	var out []string
	for _, part := range cssSplitCommas(vals) {
		part = cssTrimWS(part)
		if len(part) != 1 {
			return "", false
		}
		if part[0].isIdent("none") {
			out = append(out, "none")
			continue
		}
		s, ok := cssNormalizeImage(&part[0])
		if !ok {
			return "", false
		}
		out = append(out, s)
	}
	return strings.Join(out, ", "), true
}

func cssParseFloat(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}
