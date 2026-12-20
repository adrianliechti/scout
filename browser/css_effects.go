package browser

import "strings"

// filter, backdrop-filter (Filter Effects 1 §12) and clip-path (CSS
// Masking 1 §6.1) values, validated and serialized as Chrome serializes
// them.

// cssFilterAmounts are the filter functions of an amount (a number or a
// percentage, 1 by default); those clamped to 1 map at most to the
// identity's opposite.
var cssFilterAmounts = map[string]bool{"invert": true, "grayscale": true, "sepia": true, "opacity": true,
	"brightness": false, "contrast": false, "saturate": false}

// cssFilterArgs returns the arguments of a filter function, without
// whitespace.
func cssFilterArgs(f *cssValue) []cssValue {
	var args []cssValue
	for _, a := range f.children {
		if !a.isWS() {
			args = append(args, a)
		}
	}
	return args
}

// cssNormalizeFilter validates a filter value and returns its specified
// value: the functions in lower case, an amount above 100% of invert,
// grayscale, sepia and opacity clamped (grayscale(2) is grayscale(1)),
// hue-rotate(0) in degrees and a drop shadow's color first. Negative
// amounts and blurs are invalid.
func cssNormalizeFilter(vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	var out []string
	for i := range vals {
		v := &vals[i]
		switch {
		case v.isWS():
			continue
		case v.isToken(tkURL) || v.fn && strings.EqualFold(v.tok.value, "url"):
			out = append(out, cssSerializeValues([]cssValue{*v}))
			continue
		case !v.fn:
			return "", false
		}
		name := strings.ToLower(v.tok.value)
		args := cssFilterArgs(v)
		if len(args) == 0 && name != "drop-shadow" {
			if _, ok := cssFilterAmounts[name]; !ok && name != "hue-rotate" && name != "blur" {
				return "", false
			}
			out = append(out, name+"()")
			continue
		}
		var arg string
		switch clamp, amount := cssFilterAmounts[name]; {
		case amount:
			if len(args) != 1 {
				return "", false
			}
			a := &args[0]
			switch {
			case a.isToken(tkNumber) && a.tok.num >= 0:
				arg = cssNumberString(a.tok.num)
				if clamp && a.tok.num > 1 {
					arg = "1"
				}
			case a.isToken(tkPercentage) && a.tok.num >= 0:
				arg = cssNumberString(a.tok.num) + "%"
				if clamp && a.tok.num > 100 {
					arg = "100%"
				}
			case a.fn:
				c, ok := cssParseCalc(a)
				if k := c.kindOr(ok); k != "number" && k != "percentage" {
					return "", false
				}
				arg = c.String()
			default:
				return "", false
			}
		case name == "hue-rotate":
			if len(args) != 1 {
				return "", false
			}
			a := &args[0]
			switch {
			case a.isToken(tkNumber) && a.tok.num == 0:
				arg = "0deg"
			case a.isToken(tkDimension) && cssAngleUnits[strings.ToLower(a.tok.value)]:
				arg = cssNumberString(a.tok.num) + strings.ToLower(a.tok.value)
			case a.fn:
				c, ok := cssParseCalc(a)
				if c.kindOr(ok) != "angle" {
					return "", false
				}
				arg = c.String()
			default:
				return "", false
			}
		case name == "blur":
			if len(args) != 1 {
				return "", false
			}
			s, ok := cssFilterLength(&args[0], true)
			if !ok {
				return "", false
			}
			arg = s
		case name == "drop-shadow":
			// [<color>? && <length>{2,3}]: the color before or after
			// the lengths
			var color string
			var lens []string
			after := false
			for k := range args {
				a := &args[k]
				if cssIsColorToken(a) {
					if color != "" || len(lens) == 1 {
						return "", false
					}
					s, ok := cssColorSpecified(a)
					if !ok {
						return "", false
					}
					color, after = s, len(lens) > 0
					continue
				}
				s, ok := cssFilterLength(a, len(lens) == 2)
				if !ok || after {
					return "", false
				}
				lens = append(lens, s)
			}
			if len(lens) < 2 || len(lens) > 3 {
				return "", false
			}
			if color != "" {
				lens = append([]string{color}, lens...)
			}
			arg = strings.Join(lens, " ")
		default:
			return "", false
		}
		out = append(out, name+"("+arg+")")
	}
	if len(out) == 0 {
		return "", false
	}
	return strings.Join(out, " "), true
}

// kindOr is the kind of a calculation parsed (ok), else "invalid".
func (c *cssCalc) kindOr(ok bool) string {
	if !ok || c == nil {
		return "invalid"
	}
	return c.kind()
}

// cssFilterLength validates a filter's length (no percentages; nonNeg: a
// blur radius) and returns its specified value.
func cssFilterLength(v *cssValue, nonNeg bool) (string, bool) {
	if v.fn {
		c, ok := cssParseCalc(v)
		if c.kindOr(ok) != "length" {
			return "", false
		}
		return c.String(), true
	}
	return cssLengthValue(v, false, nonNeg, false)
}

// cssComputeFilter returns the computed value of a filter: amounts as
// numbers (grayscale(50%) is grayscale(0.5)), defaults filled in, lengths
// in px, angles in degrees, a drop shadow's color resolved (currentcolor
// too) and its blur given.
func (c *Context) cssComputeFilter(es *cssElemStyle, spec string) string {
	if spec == "none" || spec == "" {
		return spec
	}
	fs := c.cssFontSize(es)
	px := func(v *cssValue) string {
		if v.fn {
			if cl, ok := cssParseCalc(v); ok {
				if n, ok := cl.eval(func(x float64, u string) (float64, bool) {
					return c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}, fs, -1)
				}); ok {
					return cssPx(cssClampCalcPx(n))
				}
			}
			return cssSerializeValues([]cssValue{*v})
		}
		n, ok := c.cssLengthPx(es, v, fs, -1)
		if !ok {
			return cssSerializeValues([]cssValue{*v})
		}
		return cssPx(n)
	}
	var out []string
	for _, v := range cssParseComponents(spec) {
		if v.isWS() {
			continue
		}
		if !v.fn || strings.EqualFold(v.tok.value, "url") {
			out = append(out, cssSerializeValues([]cssValue{v}))
			continue
		}
		name := strings.ToLower(v.tok.value)
		args := cssFilterArgs(&v)
		arg := ""
		switch _, amount := cssFilterAmounts[name]; {
		case amount:
			n := 1.0
			if len(args) == 1 {
				a := &args[0]
				switch {
				case a.isToken(tkNumber):
					n = a.tok.num
				case a.isToken(tkPercentage):
					n = a.tok.num / 100
				case a.fn:
					if cl, ok := cssParseCalc(a); ok && cl.opaque == "" {
						n = cl.terms[""] + cl.terms["%"]/100
					}
				}
			}
			arg = cssNumberString(n)
		case name == "hue-rotate":
			d := 0.0
			if len(args) == 1 {
				d, _ = cssAngleDeg(&args[0])
			}
			arg = cssNumberString(d) + "deg"
		case name == "blur":
			arg = "0px"
			if len(args) == 1 {
				arg = px(&args[0])
			}
		case name == "drop-shadow":
			color := c.cssGet(es, "color")
			lens := make([]string, 0, 3)
			for k := range args {
				a := &args[k]
				if cssIsColorToken(a) {
					if !a.isIdent("currentcolor") {
						color = c.cssColorIn(es, cssSerializeValues([]cssValue{*a}), c.cssGet(es, "color"))
					}
					continue
				}
				lens = append(lens, px(a))
			}
			for len(lens) < 3 {
				lens = append(lens, "0px")
			}
			arg = color + " " + strings.Join(lens, " ")
		default:
			arg = cssSerializeValues(cssTrimWS(v.children))
		}
		out = append(out, name+"("+arg+")")
	}
	return strings.Join(out, " ")
}

// cssShapeBoxes are the clip-path reference boxes.
var cssShapeBoxes = map[string]bool{"border-box": true, "padding-box": true, "content-box": true, "margin-box": true,
	"fill-box": true, "stroke-box": true, "view-box": true}

// cssNormalizeClipPath validates a clip-path value and returns its
// specified (or computed) value as Chrome serializes it: the shape before
// the box, zero lengths in px, default radii and fill rules left out,
// inset() radii in their shortest form, positions of two values (computed:
// as percentages or lengths), and computed xywh() and rect() as the
// inset() they are.
func cssNormalizeClipPath(vals []cssValue, computed bool) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	var shape, box string
	for i := range vals {
		v := &vals[i]
		switch {
		case v.isWS():
		case v.isToken(tkURL) || v.fn && strings.EqualFold(v.tok.value, "url"):
			if len(cssTrimWS(vals)) != 1 {
				return "", false
			}
			return cssSerializeValues([]cssValue{*v}), true
		case v.isToken(tkIdent) && box == "" && cssShapeBoxes[strings.ToLower(v.tok.value)]:
			box = strings.ToLower(v.tok.value)
		case v.fn && shape == "":
			s, ok := cssNormalizeBasicShape(v, computed)
			if !ok {
				return "", false
			}
			shape = s
		default:
			return "", false
		}
	}
	switch {
	case shape == "":
		return box, box != ""
	case box == "":
		return shape, true
	}
	return shape + " " + box, true
}

// cssShapeLength serializes a length-percentage of a shape.
func cssShapeLength(v *cssValue, nonNeg bool) (string, bool) {
	if v.fn {
		c, ok := cssParseCalc(v)
		switch c.kindOr(ok) {
		case "length", "percentage", "length-percentage":
			return c.String(), true
		}
		return "", false
	}
	return cssLengthValue(v, true, nonNeg, false)
}

// cssNormalizeBasicShape serializes a basic shape function.
func cssNormalizeBasicShape(f *cssValue, computed bool) (string, bool) {
	name := strings.ToLower(f.tok.value)
	args := cssFilterArgs(f)
	cut := func(kw string) ([]cssValue, []cssValue, bool) {
		for i := range args {
			if args[i].isIdent(kw) {
				return args[:i], args[i+1:], true
			}
		}
		return args, nil, false
	}
	lengths := func(vals []cssValue, nonNeg bool) ([]string, bool) {
		var out []string
		for i := range vals {
			s, ok := cssShapeLength(&vals[i], nonNeg)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	switch name {
	case "circle", "ellipse":
		radii, at, hasAt := cut("at")
		n := 1
		if name == "ellipse" {
			n = 2
		}
		if len(radii) != 0 && len(radii) != n || hasAt && len(at) == 0 {
			return "", false
		}
		var parts []string
		def := true
		for i := range radii {
			r := &radii[i]
			if r.isToken(tkIdent) {
				k := strings.ToLower(r.tok.value)
				switch k {
				case "closest-side", "farthest-side", "closest-corner", "farthest-corner":
				default:
					return "", false
				}
				def = def && k == "closest-side"
				parts = append(parts, k)
				continue
			}
			s, ok := cssShapeLength(r, true)
			if !ok {
				return "", false
			}
			def = false
			parts = append(parts, s)
		}
		if def {
			parts = nil // closest-side, the default
		}
		if hasAt {
			pos, ok := cssShapePosition(at, computed)
			if !ok {
				return "", false
			}
			parts = append(parts, "at "+pos)
		}
		return name + "(" + strings.Join(parts, " ") + ")", true
	case "inset", "xywh", "rect":
		vals, round, hasRound := cut("round")
		var l []string
		for i := range vals {
			if name == "rect" && vals[i].isIdent("auto") {
				l = append(l, "auto")
				continue
			}
			s, ok := cssShapeLength(&vals[i], name == "xywh" && i >= 2)
			if !ok {
				return "", false
			}
			l = append(l, s)
		}
		switch {
		case name == "inset" && (len(l) < 1 || len(l) > 4), name != "inset" && len(l) != 4:
			return "", false
		}
		r := ""
		if hasRound {
			s, ok := cssShapeRadii(round)
			if !ok {
				return "", false
			}
			r = " round " + s
		}
		if name == "inset" {
			return "inset(" + strings.Join(cssShortestSides(l), " ") + r + ")", true
		}
		if !computed {
			return name + "(" + strings.Join(l, " ") + r + ")", true
		}
		// the inset() they compute to: the far sides from the boxes' far
		// edges
		sub := func(from string, xs ...string) string {
			c, ok := cssParseCalc(&cssParseComponents("calc(" + from + " - " + strings.Join(xs, " - ") + ")")[0])
			if !ok {
				return from
			}
			return c.String()
		}
		edge := func(s, auto string) string {
			if s == "auto" {
				return auto
			}
			return s
		}
		var in [4]string
		if name == "xywh" {
			in = [4]string{l[1], sub("100%", l[0], l[2]), sub("100%", l[1], l[3]), l[0]}
		} else {
			in = [4]string{edge(l[0], "0%"), sub("100%", edge(l[1], "100%")), sub("100%", edge(l[2], "100%")), edge(l[3], "0%")}
		}
		for i, s := range in {
			if v := cssParseComponents(s); len(v) == 1 && v[0].fn {
				if c, ok := cssParseCalc(&v[0]); ok && c.opaque == "" && len(c.terms) == 1 {
					for u, x := range c.terms {
						in[i] = calcValueString(x, u)
					}
				}
			}
		}
		return "inset(" + strings.Join(cssShortestSides(in[:]), " ") + r + ")", true
	case "polygon", "path":
		parts := cssSplitCommas(f.children)
		if len(parts) == 0 {
			return "", false
		}
		rule := ""
		if p := cssTrimWS(parts[0]); len(p) == 1 && (p[0].isIdent("evenodd") || p[0].isIdent("nonzero")) {
			if p[0].isIdent("evenodd") {
				rule = "evenodd, "
			}
			parts = parts[1:]
		}
		if name == "path" {
			p := cssTrimWS(parts[0])
			if len(parts) != 1 || len(p) != 1 || !p[0].isToken(tkString) {
				return "", false
			}
			return "path(" + rule + cssQuoteString(cssPathData(p[0].tok.value)) + ")", true
		}
		var pts []string
		for _, part := range parts {
			var xy []cssValue
			for _, v := range part {
				if !v.isWS() {
					xy = append(xy, v)
				}
			}
			l, ok := lengths(xy, false)
			if !ok || len(l) != 2 {
				return "", false
			}
			pts = append(pts, l[0]+" "+l[1])
		}
		return "polygon(" + rule + strings.Join(pts, ", ") + ")", true
	}
	return "", false
}

// cssShortestSides drops the side values that repeat the opposite one
// (as margin and border-radius serialize).
func cssShortestSides(l []string) []string {
	switch len(l) {
	case 1:
		return l
	case 2:
		l = []string{l[0], l[1], l[0], l[1]}
	case 3:
		l = []string{l[0], l[1], l[2], l[1]}
	}
	switch {
	case l[0] == l[1] && l[1] == l[2] && l[2] == l[3]:
		return l[:1]
	case l[0] == l[2] && l[1] == l[3]:
		return l[:2]
	case l[1] == l[3]:
		return l[:3]
	}
	return l
}

// cssShapeRadii serializes the <border-radius> of an inset().
func cssShapeRadii(vals []cssValue) (string, bool) {
	var h, v []string
	cur := &h
	for i := range vals {
		if vals[i].isDelim("/") {
			if cur == &v || len(h) == 0 {
				return "", false
			}
			cur = &v
			continue
		}
		s, ok := cssShapeLength(&vals[i], true)
		if !ok {
			return "", false
		}
		*cur = append(*cur, s)
	}
	if len(h) == 0 || len(h) > 4 || cur == &v && (len(v) == 0 || len(v) > 4) {
		return "", false
	}
	s := strings.Join(cssShortestSides(h), " ")
	if len(v) > 0 {
		vs := strings.Join(cssShortestSides(v), " ")
		if vs != s {
			s += " / " + vs
		}
	}
	return s, true
}

// cssShapePosition serializes a shape's <position>: two values (the
// keywords kept, center center for center), or computed: percentages and
// lengths (left top is 0% 0%).
func cssShapePosition(vals []cssValue, computed bool) (string, bool) {
	type part struct {
		kw  string // left, right, top, bottom, center, or "" for a length
		len string
	}
	var ps []part
	for i := range vals {
		v := &vals[i]
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			switch k {
			case "left", "right", "top", "bottom", "center":
				ps = append(ps, part{kw: k})
				continue
			}
			return "", false
		}
		s, ok := cssShapeLength(v, false)
		if !ok {
			return "", false
		}
		ps = append(ps, part{len: s})
	}
	vert := func(p part) bool { return p.kw == "top" || p.kw == "bottom" }
	horiz := func(p part) bool { return p.kw == "left" || p.kw == "right" }
	var x, y []part // a keyword and its offset, or a value
	switch len(ps) {
	case 1:
		if vert(ps[0]) {
			x, y = []part{{kw: "center"}}, ps
		} else {
			x, y = ps, []part{{kw: "center"}}
		}
	case 2:
		a, b := ps[0], ps[1]
		if vert(a) || horiz(b) {
			a, b = b, a
		}
		if vert(a) || horiz(b) {
			return "", false
		}
		x, y = []part{a}, []part{b}
	case 3, 4:
		for i := 0; i < len(ps); {
			p := ps[i]
			if p.kw == "" {
				return "", false
			}
			g := []part{p}
			if i+1 < len(ps) && ps[i+1].kw == "" {
				g = append(g, ps[i+1])
				i++
			}
			i++
			switch {
			case vert(p) && y == nil:
				y = g
			case horiz(p) && x == nil:
				x = g
			case p.kw == "center" && x == nil && !(len(ps) > i && horiz(ps[i])):
				x = g
			case p.kw == "center" && y == nil:
				y = g
			default:
				return "", false
			}
		}
		if x == nil || y == nil {
			return "", false
		}
	default:
		return "", false
	}
	pct := map[string]string{"left": "0%", "top": "0%", "center": "50%", "right": "100%", "bottom": "100%"}
	axis := func(g []part) string {
		if !computed {
			s := g[0].kw + g[0].len
			if len(g) == 2 {
				s += " " + g[1].len
			}
			return s
		}
		if g[0].kw == "" {
			return g[0].len
		}
		if len(g) == 1 {
			return pct[g[0].kw]
		}
		if g[0].kw == "left" || g[0].kw == "top" {
			return g[1].len
		}
		c, ok := cssParseCalc(&cssParseComponents("calc(100% - " + g[1].len + ")")[0])
		if !ok {
			return g[1].len
		}
		return c.String()
	}
	return axis(x) + " " + axis(y), true
}

// cssPathData serializes SVG path data as Chrome does: commands and
// numbers apart, by single spaces.
func cssPathData(d string) string {
	var out []string
	for _, t := range pathTokensOf(d) {
		out = append(out, t)
	}
	return strings.Join(out, " ")
}

// pathTokensOf splits SVG path data into its commands and numbers.
func pathTokensOf(d string) []string {
	var out []string
	i := 0
	for i < len(d) {
		c := d[i]
		switch {
		case c == ' ' || c == ',' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			out = append(out, string(c))
			i++
		default:
			j := i
			if d[j] == '+' || d[j] == '-' {
				j++
			}
			dot, exp := false, false
			for j < len(d) {
				ch := d[j]
				switch {
				case ch >= '0' && ch <= '9':
				case ch == '.' && !dot && !exp:
					dot = true
				case (ch == 'e' || ch == 'E') && !exp && j+1 < len(d):
					exp = true
					if d[j+1] == '+' || d[j+1] == '-' {
						j++
					}
				default:
					goto done
				}
				j++
			}
		done:
			if j == i {
				j++ // (not a number: kept as is)
			}
			out = append(out, d[i:j])
			i = j
		}
	}
	return out
}
