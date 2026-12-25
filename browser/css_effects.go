package browser

import (
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/internal/svgpath"
)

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
	vals := cssTrimWS(f.children)
	for i := range vals {
		if !vals[i].isWS() {
			continue
		}
		args := make([]cssValue, i, len(vals))
		copy(args, vals[:i])
		for j := i + 1; j < len(vals); j++ {
			if !vals[j].isWS() {
				args = append(args, vals[j])
			}
		}
		return args
	}
	return vals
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

// cssShapeParser serializes the basic shapes shared by clip-path and
// shape-outside. The zero value validates a specified value. When computing
// a value use the element for relative lengths and convert positions.
type cssShapeParser struct {
	c  *Context
	es *cssElemStyle
}

func (sh cssShapeParser) parse(vals []cssValue, outside bool) (string, bool) {
	if len(vals) == 1 {
		v := &vals[0]
		if v.isIdent("none") {
			return "none", true
		}
		if outside || v.isToken(tkURL) || v.fn && strings.EqualFold(v.tok.value, "url") {
			if s, ok := cssNormalizeImage(v); ok {
				return s, true
			}
		}
	}
	var shape, box string
	for i := range vals {
		v := &vals[i]
		switch {
		case v.isWS():
		case v.isToken(tkIdent) && box == "":
			box = strings.ToLower(v.tok.value)
			switch box {
			case "border-box", "padding-box", "content-box", "margin-box", "half-border-box":
			case "fill-box", "stroke-box", "view-box":
				if outside {
					return "", false
				}
			default:
				return "", false
			}
		case v.fn && shape == "":
			s, ok := sh.basic(v)
			if !ok {
				return "", false
			}
			shape = s
		default:
			return "", false
		}
	}
	if shape == "" {
		return box, box != ""
	}
	if box == "" || outside && box == "margin-box" || !outside && box == "border-box" {
		return shape, true
	}
	return shape + " " + box, true
}

func (sh cssShapeParser) length(v *cssValue, nonNeg bool) (string, bool) {
	if sh.c != nil && (v.isToken(tkDimension) || v.fn) {
		fs := sh.c.cssFontSize(sh.es)
		if px, ok := sh.c.cssLengthPx(sh.es, v, fs, -1); ok {
			if nonNeg && px < 0 {
				if !v.fn {
					return "", false
				}
				px = 0
			}
			return cssPx(px), true
		}
		if s, ok := sh.c.cssComputeCalcPct(sh.es, v, fs); ok {
			return s, true
		}
	}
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

// cssPathArgs separates the optional fill rule and polygon radius
// from the point pairs or path string. Leave the coordinates in place.
func cssPathArgs(vals []cssValue) (args []cssValue, radius *cssValue, evenOdd, ok bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 0 {
		return nil, nil, false, false
	}
	if !vals[0].isToken(tkIdent) {
		return vals, nil, false, true
	}
	if vals[0].isIdent("evenodd") || vals[0].isIdent("nonzero") {
		evenOdd = vals[0].isIdent("evenodd")
		vals = cssTrimWS(vals[1:])
	}
	if len(vals) > 0 && vals[0].isIdent("round") {
		vals = cssTrimWS(vals[1:])
		if len(vals) == 0 {
			return nil, nil, false, false
		}
		radius = &vals[0]
		vals = cssTrimWS(vals[1:])
	}
	if len(vals) < 2 || !vals[0].isToken(tkComma) {
		return nil, nil, false, false
	}
	return cssTrimWS(vals[1:]), radius, evenOdd, true
}

func (sh cssShapeParser) basic(f *cssValue) (string, bool) {
	name := strings.ToLower(f.tok.value)
	var args []cssValue
	switch name {
	case "inset", "rect", "xywh", "circle", "ellipse":
		args = cssFilterArgs(f)
	}
	cut := func(kw string) ([]cssValue, []cssValue, bool) {
		for i := range args {
			if args[i].isIdent(kw) {
				return args[:i], args[i+1:], true
			}
		}
		return args, nil, false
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
			s, ok := sh.length(r, true)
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
			pos, ok := sh.position(at)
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
			s, ok := sh.length(&vals[i], name == "xywh" && i >= 2)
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
			s, ok := sh.radii(round)
			if !ok {
				return "", false
			}
			if s != "0px" {
				r = " round " + s
			}
		}
		if name == "inset" {
			return "inset(" + strings.Join(cssShortestSides(l), " ") + r + ")", true
		}
		if sh.c == nil {
			return name + "(" + strings.Join(l, " ") + r + ")", true
		}
		// the inset() they compute to: the far sides from the boxes' far
		// edges
		edge := func(s, auto string) string {
			if s == "auto" {
				return auto
			}
			return s
		}
		var in [4]string
		if name == "xywh" {
			in = [4]string{l[1], cssShapeFarEdge(l[0], l[2]), cssShapeFarEdge(l[1], l[3]), l[0]}
		} else {
			in = [4]string{edge(l[0], "0%"), cssShapeFarEdge(edge(l[1], "100%")), cssShapeFarEdge(edge(l[2], "100%")), edge(l[3], "0%")}
		}
		return "inset(" + strings.Join(cssShortestSides(in[:]), " ") + r + ")", true
	case "shape":
		return sh.commands(f)
	case "polygon", "path":
		points, r, evenOdd, ok := cssPathArgs(f.children)
		if !ok {
			return "", false
		}
		rule := ""
		if evenOdd {
			rule = "evenodd"
		}
		if r != nil {
			if name != "polygon" || r.isToken(tkPercentage) {
				return "", false
			}
			if r.fn {
				if v, ok := cssParseCalc(r); v.kindOr(ok) != "length" {
					return "", false
				}
			}
			s, ok := sh.length(r, true)
			if !ok {
				return "", false
			}
			if s != "0px" {
				if rule != "" {
					rule += " "
				}
				rule += "round " + s
			}
		}
		if rule != "" {
			rule += ", "
		}
		if name == "path" {
			p := points
			if len(p) != 1 || !p[0].isToken(tkString) {
				return "", false
			}
			d, ok := cssPathData(p[0].tok.value, sh.c != nil)
			if !ok {
				return "", false
			}
			return "path(" + rule + cssQuoteString(d) + ")", true
		}
		var out strings.Builder
		out.WriteString("polygon(")
		out.WriteString(rule)
		for i, part := range cssSplitCommas(points) {
			if i > 0 {
				out.WriteString(", ")
			}
			n := 0
			for j := range part {
				if part[j].isWS() {
					continue
				}
				s, ok := sh.length(&part[j], false)
				if !ok || n >= 2 {
					return "", false
				}
				if n > 0 {
					out.WriteByte(' ')
				}
				out.WriteString(s)
				n++
			}
			if n != 2 {
				return "", false
			}
		}
		out.WriteByte(')')
		return out.String(), true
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

// radii serializes the <border-radius> of an inset().
func (sh cssShapeParser) radii(vals []cssValue) (string, bool) {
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
		s, ok := sh.length(&vals[i], true)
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

// position accepts one or two components, or two edge-offset pairs.
// The three-value form is specific to background-position.
func (sh cssShapeParser) position(vals []cssValue) (string, bool) {
	type part struct{ kw, length string }
	if n := len(vals); n != 1 && n != 2 && n != 4 {
		return "", false
	}
	var ps [4]part
	for i := range vals {
		v := &vals[i]
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			switch k {
			case "left", "right", "top", "bottom", "center":
				ps[i].kw = k
			default:
				return "", false
			}
		} else {
			s, ok := sh.length(v, false)
			if !ok {
				return "", false
			}
			ps[i].length = s
		}
	}
	vertical := func(p part) bool { return p.kw == "top" || p.kw == "bottom" }
	horizontal := func(p part) bool { return p.kw == "left" || p.kw == "right" }
	x, y := ps[0], ps[1]
	switch len(vals) {
	case 1:
		y.kw = "center"
		if vertical(x) {
			x, y = y, x
		}
	case 2:
		if vertical(x) || horizontal(y) {
			if x.kw == "" || y.kw == "" {
				return "", false
			}
			x, y = y, x
		}
		if vertical(x) || horizontal(y) {
			return "", false
		}
	case 4:
		if ps[1].length == "" || ps[3].length == "" {
			return "", false
		}
		y = ps[2]
		x.length, y.length = ps[1].length, ps[3].length
		if vertical(x) {
			x, y = y, x
		}
		if !horizontal(x) || !vertical(y) {
			return "", false
		}
	}
	axis := func(a part) string {
		if a.kw == "" {
			return a.length
		}
		if sh.c == nil {
			if a.length == "" {
				return a.kw
			}
			return a.kw + " " + a.length
		}
		switch a.kw {
		case "center":
			return "50%"
		case "left", "top":
			if a.length == "" {
				return "0%"
			}
			return a.length
		default:
			if a.length == "" {
				return "100%"
			}
			return cssShapeFarEdge(a.length)
		}
	}
	return axis(x) + " " + axis(y), true
}

// A right or bottom offset is subtracted from 100%. A computed length
// and percentage can be combined directly, even across nested calc()s.
func cssShapeFarEdge(offsets ...string) string {
	pct, px := 100.0, 0.0
	for _, s := range offsets {
		switch {
		case strings.HasSuffix(s, "%"):
			n, _ := strconv.ParseFloat(s[:len(s)-1], 64)
			pct -= n
		case strings.HasSuffix(s, "px"):
			n, _ := strconv.ParseFloat(s[:len(s)-2], 64)
			px -= n
		default:
			vals := cssParseComponents(s)
			if len(vals) == 1 && vals[0].fn {
				if cl, ok := cssParseCalc(&vals[0]); ok && cl.opaque == "" {
					pct -= cl.terms["%"]
					px -= cl.terms["px"]
					continue
				}
			}
			return "calc(100% - " + strings.Join(offsets, " - ") + ")"
		}
	}
	return cssPctPx(pct, px)
}

// Computed path() commands use absolute coordinates. The scanner keeps
// its original command so repeated relative segments stay relative.
type cssPathPosition struct {
	x, y, sx, sy float64
}

func (p *cssPathPosition) absolute(scan *svgpath.Scanner) byte {
	cmd := scan.Cmd
	args := scan.Args[:scan.N]
	dx, dy := 0.0, 0.0
	if cmd >= 'a' {
		cmd -= 'a' - 'A'
		dx, dy = p.x, p.y
	}
	switch cmd {
	case 'Z':
		p.x, p.y = p.sx, p.sy
	case 'H':
		args[0] += dx
		p.x = args[0]
	case 'V':
		args[0] += dy
		p.y = args[0]
	default:
		if cmd == 'A' {
			args = args[5:]
		}
		for i := 0; i < len(args); i += 2 {
			args[i] += dx
			args[i+1] += dy
		}
		p.x, p.y = args[len(args)-2], args[len(args)-1]
		if cmd == 'M' {
			p.sx, p.sy = p.x, p.y
		}
	}
	return cmd
}

// CSS path() must parse completely. Write explicit commands and a single
// space between tokens, including for implicit line-tos and compact arcs.
func cssPathData(d string, computed bool) (string, bool) {
	var pos cssPathPosition
	scan := svgpath.New(d)
	var out strings.Builder
	for scan.Next() {
		cmd := scan.Cmd
		if out.Len() == 0 {
			if cmd|0x20 != 'm' {
				return "", false
			}
		} else {
			out.WriteByte(' ')
		}
		if computed {
			cmd = pos.absolute(&scan)
		} else if cmd == 'z' {
			cmd = 'Z'
		}
		out.WriteByte(cmd)
		for _, v := range scan.Args[:scan.N] {
			if math.Abs(v) > math.MaxFloat32 {
				return "", false
			}
			out.WriteByte(' ')
			out.WriteString(cssNumberString(v))
		}
	}
	return out.String(), scan.Complete()
}
