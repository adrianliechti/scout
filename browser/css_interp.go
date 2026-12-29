package browser

// Interpolation of computed values (CSS Values 4 §3, CSS Transforms 1 §9,
// CSS Color 4 §12 for legacy colors) and easing functions (CSS Easing 2),
// for CSS animations, CSS transitions and Web Animations (css_anim.go).

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------------------
// Easing functions

// cssEasing is an easing function; the zero value (and nil) is linear.
type cssEasing struct {
	kind           byte // 0 linear, 'c' cubic-bezier, 's' steps, 'p' linear() stops
	x1, y1, x2, y2 float64
	steps          int
	pos            string // steps: jump-start, jump-end, jump-none or jump-both
	pts            [][2]float64
}

var cssEasingKeywords = map[string]*cssEasing{
	"linear":      nil,
	"ease":        {kind: 'c', x1: 0.25, y1: 0.1, x2: 0.25, y2: 1},
	"ease-in":     {kind: 'c', x1: 0.42, y1: 0, x2: 1, y2: 1},
	"ease-out":    {kind: 'c', x1: 0, y1: 0, x2: 0.58, y2: 1},
	"ease-in-out": {kind: 'c', x1: 0.42, y1: 0, x2: 0.58, y2: 1},
	"step-start":  {kind: 's', steps: 1, pos: "jump-start"},
	"step-end":    {kind: 's', steps: 1, pos: "jump-end"},
}

// The parsed curves are immutable. Cache short, resolved function
// strings shared by many elements (such as a page-wide transition).
// Specified values still evaluate in the context of each element.
var cssEasingMemo cssMemo[string, *cssEasing]

// cssParseEasing parses an <easing-function>. The keyword linear uses
// a nil curve, distinct from a function that failed to parse.
func cssParseEasing(s string) (*cssEasing, bool) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "(") {
		e, ok := cssEasingKeywords[cssLowerASCII(s)]
		return e, ok
	}
	var curve *cssEasing
	if len(s) <= cssMemoKeyMax {
		curve = cssEasingMemo.get(s, cssParseCurve)
	} else {
		curve = cssParseCurve(s)
	}
	return curve, curve != nil
}

func cssParseCurve(s string) *cssEasing {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 || !vals[0].fn {
		return nil
	}
	e, _ := cssParseEasingFunction(&vals[0], nil)
	return e
}

func cssParseEasingFunction(v *cssValue, unit func(float64, string) (float64, bool)) (*cssEasing, bool) {
	args := cssSplitCommas(v.children)
	switch cssLowerASCII(v.tok.value) {
	case "cubic-bezier":
		params, ok := cssBezierArgs(args)
		if !ok {
			return nil, false
		}
		var f [4]float64
		for i, a := range params {
			n, ok := a.resolve(unit)
			if !ok {
				return nil, false
			}
			if i%2 == 0 {
				n = min(max(n, 0), 1)
			}
			f[i] = n
		}
		return &cssEasing{kind: 'c', x1: f[0], y1: f[1], x2: f[2], y2: f[3]}, true
	case "steps":
		s, ok := cssParseSteps(args)
		if !ok || !s.resolve(unit) {
			return nil, false
		}
		pos := s.pos
		switch pos {
		case "":
			pos = "jump-end"
		case "start":
			pos = "jump-start"
		}
		return &cssEasing{kind: 's', steps: s.n, pos: pos}, true
	case "linear":
		return cssParseLinearEasing(args, unit)
	}
	return nil, false
}

// A literal count must be in range when parsed. A calculation instead
// rounds and clamps to the range when computed, possibly after layout.
type cssSteps struct {
	n    int
	calc *cssCalc
	pos  string
}

func cssParseSteps(args [][]cssValue) (cssSteps, bool) {
	var s cssSteps
	if len(args) < 1 || len(args) > 2 {
		return s, false
	}
	if len(args) == 2 {
		p := cssTrimWS(args[1])
		if len(p) != 1 || !p[0].isToken(tkIdent) {
			return s, false
		}
		switch kw := cssLowerASCII(p[0].tok.value); kw {
		case "start", "jump-start", "jump-both", "jump-none":
			s.pos = kw
		case "end", "jump-end":
		default:
			return s, false
		}
	}
	a := cssTrimWS(args[0])
	if len(a) != 1 {
		return s, false
	}
	v := &a[0]
	if v.isToken(tkNumber) && v.tok.isInt {
		s.n = int(min(v.tok.num, math.MaxInt32))
		return s, s.n >= s.minimum()
	}
	if v.fn && cssMathFunctions[cssLowerASCII(v.tok.value)] {
		cl, ok := cssParseCalc(v)
		if ok && cl.kind() == "number" {
			if n, ok := cl.eval(nil); ok && math.IsNaN(n) {
				return s, false
			}
			s.calc = cl
			return s, true
		}
	}
	return s, false
}

func (s cssSteps) minimum() int {
	if s.pos == "jump-none" {
		return 2
	}
	return 1
}

func (s *cssSteps) resolve(unit func(float64, string) (float64, bool)) bool {
	if s.calc == nil {
		return true
	}
	n, ok := s.calc.eval(unit)
	if !ok {
		return false
	}
	if math.IsNaN(n) {
		n = 0
	}
	s.n = int(max(float64(s.minimum()), min(math.Floor(n+.5), math.MaxInt32)))
	s.calc = nil
	return true
}

func (s cssSteps) text() string {
	var n string
	if s.calc != nil {
		n = s.calc.String()
	} else {
		n = strconv.Itoa(s.n)
	}
	if s.pos != "" {
		return "steps(" + n + ", " + s.pos + ")"
	}
	return "steps(" + n + ")"
}

func (c *Context) cssComputeEasings(es *cssElemStyle, spec string) string {
	if !strings.Contains(spec, "linear(") && strings.Count(spec, "(") < 2 {
		return spec
	}
	vals := cssParseOwned(spec)
	unit := c.cssUnitsOf(es)
	changed := false
	for i := range vals {
		v := &vals[i]
		if !v.fn {
			continue
		}
		var text string
		switch v.tok.value {
		case "steps":
			s, ok := cssParseSteps(cssSplitCommas(v.children))
			if ok && s.calc != nil && s.resolve(unit) {
				text = s.text()
			}
		case "linear", "cubic-bezier":
			if curve, ok := cssParseEasingFunction(v, unit); ok {
				text = curve.curveText()
			}
		}
		if text != "" {
			*v = cssValue{tok: cssTk{typ: tkDelim, value: text}}
			changed = true
		}
	}
	if !changed {
		return spec
	}
	return cssSerializeValues(vals)
}

// An easing argument can be a calculation involving this element's font or
// container. Keep the calculation for specified values and defer evaluation
// and numeric range restrictions to computed-value time.
type cssEasingArg struct {
	n    float64
	pct  bool
	calc *cssCalc
}

func cssReadEasingArg(v *cssValue) (cssEasingArg, bool) {
	switch {
	case v.isToken(tkNumber), v.isToken(tkPercentage):
		return cssEasingArg{n: v.tok.num, pct: v.isToken(tkPercentage)}, true
	case v.fn && cssMathFunctions[cssLowerASCII(v.tok.value)]:
		if cl, ok := cssParseCalc(v); ok {
			switch cl.kind() {
			case "number":
				return cssEasingArg{calc: cl}, true
			case "percentage":
				return cssEasingArg{calc: cl, pct: true}, true
			}
		}
	}
	return cssEasingArg{}, false
}

func (a cssEasingArg) text() string {
	if a.calc != nil {
		return a.calc.String()
	}
	if a.pct {
		return cssNumberString(a.n) + "%"
	}
	return cssNumberString(a.n)
}

func (a cssEasingArg) resolve(unit func(float64, string) (float64, bool)) (float64, bool) {
	if a.calc == nil {
		return a.n, true
	}
	v, ok := a.calc.eval(func(n float64, u string) (float64, bool) {
		if u == "%" {
			return n, true
		}
		if unit != nil {
			return unit(n, u)
		}
		return 0, false
	})
	if math.IsNaN(v) {
		v = 0
	}
	return v, ok
}

func cssBezierArgs(args [][]cssValue) ([4]cssEasingArg, bool) {
	var out [4]cssEasingArg
	if len(args) != 4 {
		return out, false
	}
	for i, p := range args {
		p = cssTrimWS(p)
		if len(p) != 1 {
			return out, false
		}
		v, ok := cssReadEasingArg(&p[0])
		if !ok || v.pct || i%2 == 0 && v.calc == nil && (v.n < 0 || v.n > 1) {
			return out, false
		}
		out[i] = v
	}
	return out, true
}

// The output number may precede or follow the pair of input percentages,
// but cannot split the pair.
type cssLinearStop struct {
	out   cssEasingArg
	in    [2]cssEasingArg
	count int
}

func cssReadLinearStop(vals []cssValue) (cssLinearStop, bool) {
	var s cssLinearStop
	hasOut, closed := false, false
	for i := range vals {
		if vals[i].isWS() {
			continue
		}
		v, ok := cssReadEasingArg(&vals[i])
		if !ok {
			return s, false
		}
		if v.pct {
			if closed || s.count == 2 {
				return s, false
			}
			s.in[s.count] = v
			s.count++
		} else {
			if hasOut {
				return s, false
			}
			closed = s.count != 0
			hasOut = true
			s.out = v
		}
	}
	return s, hasOut
}

func cssSpecifiedCurve(v *cssValue) string {
	args := cssSplitCommas(v.children)
	switch cssLowerASCII(v.tok.value) {
	case "cubic-bezier":
		f, ok := cssBezierArgs(args)
		if !ok {
			return ""
		}
		return "cubic-bezier(" + f[0].text() + ", " + f[1].text() + ", " + f[2].text() + ", " + f[3].text() + ")"
	case "linear":
		if len(args) < 2 {
			return ""
		}
		var b strings.Builder
		b.WriteString("linear(")
		for i, p := range args {
			s, ok := cssReadLinearStop(p)
			if !ok {
				return ""
			}
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(s.out.text())
			for _, x := range s.in[:s.count] {
				b.WriteByte(' ')
				b.WriteString(x.text())
			}
		}
		b.WriteByte(')')
		return b.String()
	}
	return ""
}

// Fill the final interpolation points directly. An explicit input fixes
// the positions of any intervening stops with an omitted input.
func cssParseLinearEasing(args [][]cssValue, unit func(float64, string) (float64, bool)) (*cssEasing, bool) {
	if len(args) < 2 {
		return nil, false
	}
	pts := make([][2]float64, 0, len(args))
	last := -1
	for i, p := range args {
		s, ok := cssReadLinearStop(p)
		if !ok {
			return nil, false
		}
		y, ok := s.out.resolve(unit)
		if !ok {
			return nil, false
		}
		if s.count == 0 && i != 0 && i != len(args)-1 {
			pts = append(pts, [2]float64{0, y})
			continue
		}
		for j := range max(1, s.count) {
			x := 0.0
			if s.count != 0 {
				v, ok := s.in[j].resolve(unit)
				if !ok {
					return nil, false
				}
				x = v / 100
			} else if i > 0 {
				x = 1
			}
			n := len(pts)
			if last >= 0 {
				prev := pts[last][0]
				x = max(x, prev)
				for k := last + 1; k < n; k++ {
					pts[k][0] = prev + (x-prev)*float64(k-last)/float64(n-last)
				}
			}
			last = n
			pts = append(pts, [2]float64{x, y})
		}
	}
	return &cssEasing{kind: 'p', pts: pts}, true
}

func (e *cssEasing) curveText() string {
	if e.kind == 'c' {
		return "cubic-bezier(" + cssNumberString(e.x1) + ", " + cssNumberString(e.y1) + ", " + cssNumberString(e.x2) + ", " + cssNumberString(e.y2) + ")"
	}
	var b strings.Builder
	b.WriteString("linear(")
	for i, p := range e.pts {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(cssNumberString(p[1]))
		b.WriteByte(' ')
		b.WriteString(cssNumberString(p[0] * 100))
		b.WriteByte('%')
	}
	b.WriteByte(')')
	return b.String()
}

// at applies the easing function to an input progress. before is the
// before flag of step easings (CSS Easing 1 §3.2).
func (e *cssEasing) at(p float64, before bool) float64 {
	if e == nil {
		return p
	}
	switch e.kind {
	case 'c':
		return cssBezier(e.x1, e.y1, e.x2, e.y2, p)
	case 's':
		step := math.Floor(p * float64(e.steps))
		if e.pos == "jump-start" || e.pos == "jump-both" {
			step++
		}
		if before && math.Mod(p*float64(e.steps), 1) == 0 {
			step--
		}
		if p >= 0 && step < 0 {
			step = 0
		}
		jumps := float64(e.steps)
		switch e.pos {
		case "jump-none":
			jumps--
		case "jump-both":
			jumps++
		}
		if p <= 1 && step > jumps {
			step = jumps
		}
		return step / jumps
	case 'p':
		pts := e.pts
		// the last stop at or before p (extrapolating from the first and
		// last segments)
		i := sort.Search(len(pts), func(i int) bool { return pts[i][0] > p }) - 1
		switch {
		case i < 0:
			i = 0
		case i >= len(pts)-1:
			// at the last input, the last output (several stops may share it)
			if p == pts[len(pts)-1][0] {
				return pts[len(pts)-1][1]
			}
			i = len(pts) - 2
		}
		a, b := pts[i], pts[i+1]
		if b[0] == a[0] {
			return b[1]
		}
		return a[1] + (b[1]-a[1])*(p-a[0])/(b[0]-a[0])
	}
	return p
}

// cssBezier evaluates cubic-bezier(x1, y1, x2, y2) at x, extrapolating
// outside [0, 1] along the end tangents.
func cssBezier(x1, y1, x2, y2, x float64) float64 {
	if x <= 0 {
		switch {
		case x1 > 0:
			return y1 / x1 * x
		case y1 == 0 && x2 > 0:
			return y2 / x2 * x
		}
		return 0
	}
	if x >= 1 {
		switch {
		case x2 < 1:
			return 1 + (y2-1)/(x2-1)*(x-1)
		case y2 == 1 && x1 < 1:
			return 1 + (y1-1)/(x1-1)*(x-1)
		}
		return 1
	}
	bx := func(t float64) float64 { return ((1-3*x2+3*x1)*t+(3*x2-6*x1))*t*t + 3*x1*t }
	by := func(t float64) float64 { return ((1-3*y2+3*y1)*t+(3*y2-6*y1))*t*t + 3*y1*t }
	dx := func(t float64) float64 { return 3*(1-3*x2+3*x1)*t*t + 2*(3*x2-6*x1)*t + 3*x1 }
	t := x
	for i := 0; i < 8; i++ {
		e := bx(t) - x
		if math.Abs(e) < 1e-7 {
			return by(t)
		}
		d := dx(t)
		if math.Abs(d) < 1e-6 {
			break
		}
		t -= e / d
	}
	lo, hi := 0.0, 1.0
	t = x
	for i := 0; i < 50 && hi-lo > 1e-7; i++ {
		if bx(t) < x {
			lo = t
		} else {
			hi = t
		}
		t = (lo + hi) / 2
	}
	return by(t)
}

// ---------------------------------------------------------------------------
// Interpolation of computed values

// cssNotAnimatable are the longhands that do not animate (CSS Animations 1
// §3, and the properties whose animation type is "not animatable").
var cssNotAnimatable = map[string]bool{
	"direction": true, "unicode-bidi": true, "writing-mode": true, "text-orientation": true, "will-change": true,
	"animation-name": true, "animation-duration": true, "animation-timing-function": true, "animation-delay": true,
	"animation-iteration-count": true, "animation-direction": true, "animation-fill-mode": true,
	"animation-play-state": true, "animation-composition": true, "animation-timeline": true,
	"animation-range-start": true, "animation-range-end": true, "transition-property": true,
	"transition-duration": true, "transition-timing-function": true, "transition-delay": true,
	"transition-behavior": true, "all": true,
}

// cssAnimatable reports whether a longhand animates at all (discretely or
// by interpolation).
func cssAnimatable(prop string) bool {
	return !cssNotAnimatable[prop] && !strings.HasPrefix(prop, "--") && cssProps[prop] != nil
}

// cssIntegerProps interpolate as integers.
var cssIntegerProps = map[string]bool{"z-index": true, "order": true, "column-count": true, "orphans": true, "widows": true}

// cssInterpolate interpolates two computed values of prop at progress p.
// ok is false when they do not interpolate: the caller then animates
// them discretely (cssDiscrete).
func (c *Context) cssInterpolate(es *cssElemStyle, prop, a, b string, p float64) (string, bool) {
	if a == b {
		return a, true
	}
	if strings.HasPrefix(prop, "--") {
		// Untyped custom properties animate discretely, even when both
		// endpoints happen to look like numbers or lengths.
		reg := c.cssRegisteredProperty(prop)
		if reg == nil || reg.types == nil {
			return "", false
		}
		if reg.syntax == "<integer>" {
			v := cssLerp(cssParseFloat(a), cssParseFloat(b), p)
			return cssNumberString(math.Floor(v + 0.5)), true
		}
	}
	switch prop {
	case "letter-spacing":
		if a == "normal" {
			a = "0px"
		}
		if b == "normal" {
			b = "0px"
		}
	case "visibility":
		// "visible" during the whole interval when one end is visible
		if a != "visible" && b != "visible" {
			return "", false
		}
		switch {
		case p <= 0:
			return a, true
		case p >= 1:
			return b, true
		}
		return "visible", true
	case "transform":
		return c.cssInterpTransform(es, a, b, p)
	case "box-shadow", "text-shadow":
		return c.cssInterpShadows(es, prop, a, b, p)
	case "display", "content", "font-family", "position", "float", "clear", "overflow-x", "overflow-y",
		"pointer-events", "white-space-collapse", "text-wrap-mode", "box-sizing", "cursor",
		// discrete in Chrome, though they hold numbers
		"counter-increment", "counter-reset", "counter-set", "overflow-clip-margin",
		"scroll-margin-top", "scroll-margin-right", "scroll-margin-bottom", "scroll-margin-left",
		"scroll-padding-top", "scroll-padding-right", "scroll-padding-bottom", "scroll-padding-left":
		return "", false
	case "translate", "scale", "rotate", "filter", "backdrop-filter":
		return c.cssInterpEffect(es, prop, a, b, p)
	case "aspect-ratio":
		return cssInterpRatio(a, b, p)
	}
	if cssProps[prop] != nil && cssProps[prop].kind == pkColor {
		if ca, ok := c.cssInterpColorOf(es, a); ok {
			if cb, ok := c.cssInterpColorOf(es, b); ok {
				return cssLerpColor(ca, cb, p).String(), true
			}
		}
		return "", false
	}
	if cssRepeatableList[prop] {
		return c.cssInterpList(es, prop, a, b, p)
	}
	va := cssTrimWS(cssParseComponents(a))
	vb := cssTrimWS(cssParseComponents(b))
	out, ok := c.cssInterpValues(es, prop, va, vb, p)
	if !ok {
		return "", false
	}
	return cssSerializeValues(out), true
}

// cssFilterNone are the arguments with which filter functions do nothing.
var cssFilterNone = map[string]string{"blur": "0px", "brightness": "1", "contrast": "1", "saturate": "1", "opacity": "1",
	"grayscale": "0", "sepia": "0", "invert": "0", "hue-rotate": "0deg", "drop-shadow": "rgba(0, 0, 0, 0) 0px 0px 0px"}

// cssInterpEffect interpolates two values of translate, scale, rotate or a
// filter: none, and what the shorter one leaves out, is what has no effect.
func (c *Context) cssInterpEffect(es *cssElemStyle, prop, a, b string, p float64) (string, bool) {
	parse := func(s string) [][]cssValue {
		if s == "none" {
			return nil
		}
		return cssSplitSpaces(cssTrimWS(cssParseComponents(s)))
	}
	va, vb := parse(a), parse(b)
	one := func(s string) []cssValue { return cssTrimWS(cssParseComponents(s)) }
	switch prop {
	case "scale":
		for _, v := range []*[][]cssValue{&va, &vb} {
			if len(*v) == 0 {
				*v = [][]cssValue{one("1")}
			}
			if len(*v) == 1 {
				*v = append(*v, (*v)[0])
			}
		}
	case "rotate":
		// (about the same axis)
		if len(va) == 0 && len(vb) > 0 {
			va = append(vb[:len(vb)-1:len(vb)-1], one("0deg"))
		} else if len(vb) == 0 && len(va) > 0 {
			vb = append(va[:len(va)-1:len(va)-1], one("0deg"))
		}
	}
	fill := func(short, long [][]cssValue) ([][]cssValue, bool) {
		for i := len(short); i < len(long); i++ {
			none := map[string]string{"translate": "0px", "scale": "1"}[prop]
			if long[i][0].fn && none == "" {
				name := strings.ToLower(long[i][0].tok.value)
				if none = cssFilterNone[name]; none != "" {
					none = name + "(" + none + ")"
				}
			}
			if none == "" {
				return nil, false
			}
			short = append(short, one(none))
		}
		return short, true
	}
	va, ok := fill(va, vb)
	if ok {
		vb, ok = fill(vb, va)
	}
	if !ok {
		return "", false
	}
	var out []string
	for i := range va {
		v, ok := c.cssInterpValues(es, prop, va[i], vb[i], p)
		if !ok {
			return "", false
		}
		out = append(out, cssSerializeValues(v))
	}
	if prop == "scale" && len(out) == 2 && out[0] == out[1] {
		out = out[:1]
	}
	return strings.Join(out, " "), true
}

// cssInterpRatio interpolates two aspect ratios (CSS Values 4 §10.2.1):
// their logarithms interpolate, and a degenerate ratio (0 or infinite)
// does not. Both need the same auto flag.
func cssInterpRatio(a, b string, p float64) (string, bool) {
	ratio := func(s string) (auto bool, r float64, ok bool) {
		f := strings.Fields(s)
		if len(f) > 0 && f[0] == "auto" {
			auto, f = true, f[1:]
		}
		var num, den float64 = 0, 1
		var err error
		switch {
		case len(f) == 1:
			num, err = strconv.ParseFloat(f[0], 64)
		case len(f) == 3 && f[1] == "/":
			num, err = strconv.ParseFloat(f[0], 64)
			if err == nil {
				den, err = strconv.ParseFloat(f[2], 64)
			}
		default:
			return false, 0, false
		}
		if err != nil || num <= 0 || den <= 0 || math.IsInf(num, 0) || math.IsInf(den, 0) {
			return false, 0, false
		}
		return auto, num / den, true
	}
	autoA, ra, okA := ratio(a)
	autoB, rb, okB := ratio(b)
	if !okA || !okB || autoA != autoB {
		return "", false
	}
	v := cssNumberString(math.Exp(cssLerp(math.Log(ra), math.Log(rb), p))) + " / 1"
	if autoA {
		v = "auto " + v
	}
	return v, true
}

// cssInterpRange bounds the values a property takes, which interpolation
// past an end (an easing going below 0 or above 1) stays in.
var cssInterpRange = func() map[string][2]float64 {
	m := map[string][2]float64{}
	inf := math.Inf(1)
	for _, p := range strings.Fields(`width height min-width min-height max-width max-height
		inline-size block-size min-inline-size min-block-size max-inline-size max-block-size
		padding-top padding-right padding-bottom padding-left padding-inline-start padding-inline-end
		padding-block-start padding-block-end
		border-top-width border-right-width border-bottom-width border-left-width
		border-inline-start-width border-inline-end-width border-block-start-width border-block-end-width
		outline-width column-rule-width -webkit-text-stroke-width
		border-top-left-radius border-top-right-radius border-bottom-right-radius border-bottom-left-radius
		border-start-start-radius border-start-end-radius border-end-start-radius border-end-end-radius
		font-size line-height column-gap row-gap column-width column-height flex-grow flex-shrink flex-basis
		stroke-width r rx ry perspective background-size mask-size shape-margin tab-size
		border-image-width border-image-outset border-image-slice font-size-adjust zoom
		text-size-adjust font-stretch border-spacing
		scroll-padding-top scroll-padding-right scroll-padding-bottom scroll-padding-left`) {
		m[p] = [2]float64{0, inf}
	}
	for _, p := range []string{"opacity", "fill-opacity", "stroke-opacity", "flood-opacity", "stop-opacity", "shape-image-threshold"} {
		m[p] = [2]float64{0, 1}
	}
	for _, p := range []string{"orphans", "widows", "column-count", "stroke-miterlimit"} {
		m[p] = [2]float64{1, inf}
	}
	m["font-weight"] = [2]float64{1, 1000}
	return m
}()

// cssInterpClamp keeps an interpolated number of prop in its range.
func cssInterpClamp(prop string, v float64) float64 {
	if r, ok := cssInterpRange[prop]; ok {
		return math.Max(r[0], math.Min(r[1], v))
	}
	return v
}

// cssImageFunctions are the <image> functions, which do not interpolate
// (Chrome animates images discretely).
var cssImageFunctions = map[string]bool{"linear-gradient": true, "radial-gradient": true, "conic-gradient": true,
	"repeating-linear-gradient": true, "repeating-radial-gradient": true, "repeating-conic-gradient": true,
	"-webkit-linear-gradient": true, "-webkit-radial-gradient": true, "-webkit-repeating-linear-gradient": true,
	"-webkit-repeating-radial-gradient": true, "-webkit-gradient": true, "image-set": true, "-webkit-image-set": true,
	"cross-fade": true, "-webkit-cross-fade": true, "url": true, "image": true, "element": true, "paint": true}

// cssRepeatableList are the properties animated as repeatable lists (one
// value per background or mask layer).
var cssRepeatableList = map[string]bool{"background-position-x": true, "background-position-y": true,
	"background-size": true, "mask-position": true, "mask-size": true}

// cssInterpList interpolates repeatable lists (CSS Values §3.4): both are
// repeated to their least common multiple of items, then interpolated
// item by item.
func (c *Context) cssInterpList(es *cssElemStyle, prop, a, b string, p float64) (string, bool) {
	la := cssSplitCommas(cssTrimWS(cssParseComponents(a)))
	lb := cssSplitCommas(cssTrimWS(cssParseComponents(b)))
	if len(la) == 0 || len(lb) == 0 {
		return "", false
	}
	gcd := func(x, y int) int {
		for y != 0 {
			x, y = y, x%y
		}
		return x
	}
	n := len(la) / gcd(len(la), len(lb)) * len(lb)
	items := make([]string, n)
	for i := range n {
		out, ok := c.cssInterpValues(es, prop, cssTrimWS(la[i%len(la)]), cssTrimWS(lb[i%len(lb)]), p)
		if !ok {
			return "", false
		}
		items[i] = cssSerializeValues(out)
	}
	return strings.Join(items, ", "), true
}

// cssDiscrete is the discrete animation of two values: the first before
// the middle of the interval, the second from it.
func cssDiscrete(a, b string, p float64) string {
	if p < 0.5 {
		return a
	}
	return b
}

// cssInterpColorOf parses a computed color (currentcolor gives the
// element's color).
func (c *Context) cssInterpColorOf(es *cssElemStyle, s string) (cssRGBA, bool) {
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		return cssRGBA{}, false
	}
	return c.cssInterpColor(es, &vals[0])
}

func (c *Context) cssInterpColor(es *cssElemStyle, v *cssValue) (cssRGBA, bool) {
	col, kw, ok := cssParseColor(v)
	if !ok {
		return cssRGBA{}, false
	}
	switch kw {
	case "currentcolor":
		if es == nil || v.tok.value == "" {
			return cssRGBA{a: 1}, true
		}
		return c.cssInterpColorOf(nil, c.cssGet(es, "color"))
	case "opaque":
		return cssRGBA{}, false // a color space this file does not convert
	}
	return col, true
}

// cssLerpColor interpolates two sRGB colors with premultiplied alpha (CSS
// Color 4 §12.3).
func cssLerpColor(a, b cssRGBA, p float64) cssRGBA {
	// legacy colors keep alpha in a byte (Chrome)
	a.a, b.a = math.Round(a.a*255)/255, math.Round(b.a*255)/255
	alpha := a.a + (b.a-a.a)*p
	if alpha <= 0 {
		return cssRGBA{}
	}
	pre := func(x, y float64) float64 {
		v := (x*a.a + (y*b.a-x*a.a)*p) / alpha
		return math.Max(0, math.Min(255, v))
	}
	return cssRGBA{r: pre(a.r, b.r), g: pre(a.g, b.g), b: pre(a.b, b.b), a: math.Min(1, alpha)}
}

func cssLerp(a, b, p float64) float64 { return a + (b-a)*p }

// cssInterpValues interpolates two component lists of the same shape:
// numbers, lengths, percentages, angles, calc() and colors pairwise, the
// rest equal.
func (c *Context) cssInterpValues(es *cssElemStyle, prop string, va, vb []cssValue, p float64) ([]cssValue, bool) {
	// Walk the original lists. Animation samples often share these
	// component values, and copying them just to drop spaces is costly.
	count := func(vals []cssValue) int {
		n := 0
		for i := range vals {
			if !vals[i].isWS() {
				n++
			}
		}
		return n
	}
	n := count(va)
	if n != count(vb) {
		return nil, false
	}
	out := make([]cssValue, 0, max(0, 2*n-1))
	j := 0
	for i := range va {
		if va[i].isWS() {
			continue
		}
		for vb[j].isWS() {
			j++
		}
		if len(out) > 0 && !va[i].isToken(tkComma) {
			out = append(out, cssValue{tok: cssTk{typ: tkWhitespace, value: " "}})
		}
		v, ok := c.cssInterpValue(es, prop, &va[i], &vb[j], p)
		if !ok {
			return nil, false
		}
		out = append(out, v)
		j++
	}
	return out, true
}

func (c *Context) cssInterpValue(es *cssElemStyle, prop string, a, b *cssValue, p float64) (cssValue, bool) {
	raw := func(s string) cssValue { return cssValue{tok: cssTk{typ: tkDelim, value: s}} }
	// colors first: rgb() and rgba(), names and hashes mix
	if cssIsColorToken(a) && cssIsColorToken(b) {
		ca, ok1 := c.cssInterpColor(es, a)
		cb, ok2 := c.cssInterpColor(es, b)
		if ok1 && ok2 {
			return raw(cssLerpColor(ca, cb, p).String()), true
		}
		return cssValue{}, false
	}
	switch {
	case a.isToken(tkNumber) && b.isToken(tkNumber):
		v := cssLerp(a.tok.num, b.tok.num, p)
		if cssIntegerProps[prop] {
			v = math.Round(v)
		}
		return raw(cssNumberString(cssInterpClamp(prop, v))), true
	case a.isToken(tkIdent) && b.isToken(tkIdent):
		if strings.EqualFold(a.tok.value, b.tok.value) {
			return *a, true
		}
		return cssValue{}, false
	case a.isToken(tkComma) && b.isToken(tkComma), a.isToken(tkDelim) && b.isToken(tkDelim) && a.tok.value == b.tok.value:
		return *a, true
	case a.isToken(tkString) && b.isToken(tkString) && a.tok.value == b.tok.value:
		return *a, true
	}
	if a.isToken(tkDimension) && b.isToken(tkDimension) && strings.EqualFold(a.tok.value, "fr") && strings.EqualFold(b.tok.value, "fr") {
		return raw(cssNumberString(math.Max(0, cssLerp(a.tok.num, b.tok.num, p))) + "fr"), true
	}
	// Pixels and percentages already use canonical units. Avoid building
	// and merging unit maps for these common animation samples.
	ax, bx := a.isToken(tkDimension) && a.tok.value == "px", b.isToken(tkDimension) && b.tok.value == "px"
	if (ax || a.isToken(tkPercentage)) && (bx || b.isToken(tkPercentage)) {
		// As in the map-based fallback, round the first product
		// before adding the second (which may be a fused operation).
		x := float64(a.tok.num * (1 - p))
		switch {
		case ax && bx:
			return raw(cssPx(cssInterpClamp(prop, x+b.tok.num*p))), true
		case ax:
			return raw(cssPctPx(b.tok.num*p, x)), true
		case bx:
			return raw(cssPctPx(x, b.tok.num*p)), true
		default:
			return raw(cssNumberString(cssInterpClamp(prop, x+b.tok.num*p)) + "%"), true
		}
	}
	// angles
	if da, ok := cssAngleOnly(a); ok {
		if db, ok := cssAngleOnly(b); ok {
			v := cssLerp(da, db, p)
			if prop == "font-style" {
				v = math.Max(-90, math.Min(90, v)) // oblique angles
			}
			return raw(cssNumberString(v) + "deg"), true
		}
	}
	// lengths, percentages and calc() of them
	if ta, ok := c.cssInterpTerms(es, a); ok {
		if tb, ok := c.cssInterpTerms(es, b); ok {
			terms := map[string]float64{}
			for u, x := range ta {
				terms[u] += x * (1 - p)
			}
			for u, x := range tb {
				terms[u] += x * p
			}
			if len(terms) == 1 {
				// a length or a percentage, not a calc() of both: in range
				for u, x := range terms {
					terms[u] = cssInterpClamp(prop, x)
				}
			}
			return raw(cssTermsString(terms)), true
		}
	}
	if a.fn && b.fn && strings.EqualFold(a.tok.value, b.tok.value) {
		name := strings.ToLower(a.tok.value)
		if prop == "clip-path" || prop == "shape-outside" || prop == "offset-path" || prop == "d" {
			switch name {
			case "circle", "ellipse":
				s, ok := c.cssInterpEllipse(es, name, a, b, p)
				return raw(s), ok
			case "inset":
				s, ok := c.cssInterpInset(es, a, b, p)
				return raw(s), ok
			case "polygon", "path":
				s, ok := c.cssInterpPath(es, name, a, b, p)
				return raw(s), ok
			}
		}
		if cssImageFunctions[name] {
			if cssSerializeValues([]cssValue{*a}) == cssSerializeValues([]cssValue{*b}) {
				return *a, true
			}
			return cssValue{}, false
		}
		ch, ok := c.cssInterpValues(es, prop, cssTrimWS(a.children), cssTrimWS(b.children), p)
		if !ok {
			return cssValue{}, false
		}
		return cssValue{tok: a.tok, fn: true, children: ch}, true
	}
	if cssSerializeValues([]cssValue{*a}) == cssSerializeValues([]cssValue{*b}) {
		return *a, true
	}
	return cssValue{}, false
}

// cssIsColorToken reports whether v is a color: a hash, a named or system
// color, or a color function.
func cssIsColorToken(v *cssValue) bool {
	switch {
	case v.isToken(tkHash):
		return true
	case v.isToken(tkIdent):
		k := strings.ToLower(v.tok.value)
		if k == "transparent" || k == "currentcolor" {
			return true
		}
		_, named := cssNamedColors[k]
		_, sys := cssSystemColors[k]
		return named || sys
	case v.fn:
		return cssColorFunctions[strings.ToLower(v.tok.value)]
	}
	return false
}

// cssAngleOnly reads an angle that is not also a length (0 is not one).
func cssAngleOnly(v *cssValue) (float64, bool) {
	if v.isToken(tkDimension) && cssAngleUnits[strings.ToLower(v.tok.value)] {
		return cssAngleDeg(v)
	}
	if v.fn {
		if cl, ok := cssParseCalc(v); ok && cl.opaque == "" && cl.kind() == "angle" {
			return cssAngleDeg(v)
		}
	}
	return 0, false
}

// cssInterpTerms reads a length-percentage as px and % terms.
func (c *Context) cssInterpTerms(es *cssElemStyle, v *cssValue) (map[string]float64, bool) {
	fs := 16.0
	if es != nil {
		fs = c.cssFontSize(es)
	}
	switch {
	case v.isToken(tkNumber) && v.tok.num == 0:
		return map[string]float64{"px": 0}, true
	case v.isToken(tkPercentage):
		return map[string]float64{"%": v.tok.num}, true
	case v.isToken(tkDimension):
		if !cssLengthUnits[strings.ToLower(v.tok.value)] {
			return nil, false
		}
		if es == nil {
			if strings.EqualFold(v.tok.value, "px") {
				return map[string]float64{"px": v.tok.num}, true
			}
			return nil, false
		}
		px, ok := c.cssLengthPx(es, v, fs, -1)
		if !ok {
			return nil, false
		}
		return map[string]float64{"px": px}, true
	case v.fn:
		cl, ok := cssParseCalc(v)
		if !ok || cl.opaque != "" || cl.isNum {
			return nil, false
		}
		k := cl.kind()
		if k != "length" && k != "percentage" && k != "length-percentage" {
			return nil, false
		}
		out := map[string]float64{}
		for u, x := range cl.terms {
			if u == "%" {
				out["%"] += x
				continue
			}
			if es == nil {
				if u != "px" {
					return nil, false
				}
				out["px"] += x
				continue
			}
			px, ok := c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}, fs, -1)
			if !ok {
				return nil, false
			}
			out["px"] += px
		}
		return out, true
	}
	return nil, false
}

// cssTermsString serializes px and % terms: one of them alone, else
// calc().
func cssTermsString(t map[string]float64) string {
	if pct, ok := t["%"]; ok {
		return cssPctPx(pct, t["px"])
	}
	return cssPx(t["px"])
}

// Keep a percentage term even at 0%: its presence affects how the
// length resolves when the reference size is indefinite.
func cssPctPx(pct, px float64) string {
	if px == 0 {
		return cssNumberString(pct) + "%"
	}
	if px < 0 {
		return "calc(" + calcValueString(pct, "%") + " - " + calcValueString(-px, "px") + ")"
	}
	return "calc(" + calcValueString(pct, "%") + " + " + calcValueString(px, "px") + ")"
}

// ---------------------------------------------------------------------------
// Transforms (CSS Transforms 1 §9, CSS Transforms 2 §16)

type cssTransformFn struct {
	name string
	args []cssValue
}

// cssTransformList parses a transform list; nil for none.
func cssTransformList(s string) ([]cssTransformFn, bool) {
	if strings.TrimSpace(s) == "none" {
		return nil, true
	}
	var out []cssTransformFn
	for _, v := range cssTrimWS(cssParseComponents(s)) {
		if v.isWS() {
			continue
		}
		if !v.fn {
			return nil, false
		}
		var args []cssValue
		for _, a := range cssSplitCommas(v.children) {
			a = cssTrimWS(a)
			if len(a) != 1 {
				return nil, false
			}
			args = append(args, a[0])
		}
		out = append(out, cssTransformFn{name: strings.ToLower(v.tok.value), args: args})
	}
	return out, true
}

// cssTransformPrimitive returns the 2D primitive of a transform function
// and its arguments in that form (translateX(a) is translate(a, 0)...).
func cssTransformPrimitive(f cssTransformFn) (cssTransformFn, bool) {
	zero := cssValue{tok: cssTk{typ: tkNumber, num: 0, value: "0"}}
	one := cssValue{tok: cssTk{typ: tkNumber, num: 1, value: "1"}}
	zeroDeg := cssValue{tok: cssTk{typ: tkDimension, num: 0, value: "deg"}}
	arg := func(i int, def cssValue) cssValue {
		if i < len(f.args) {
			return f.args[i]
		}
		return def
	}
	switch f.name {
	case "translate":
		return cssTransformFn{"translate", []cssValue{arg(0, zero), arg(1, zero)}}, true
	case "translatex":
		return cssTransformFn{"translate", []cssValue{arg(0, zero), zero}}, true
	case "translatey":
		return cssTransformFn{"translate", []cssValue{zero, arg(0, zero)}}, true
	case "scale":
		x := arg(0, one)
		return cssTransformFn{"scale", []cssValue{x, arg(1, x)}}, true
	case "scalex":
		return cssTransformFn{"scale", []cssValue{arg(0, one), one}}, true
	case "scaley":
		return cssTransformFn{"scale", []cssValue{one, arg(0, one)}}, true
	case "rotate", "rotatez":
		return cssTransformFn{"rotate", []cssValue{arg(0, zeroDeg)}}, true
	case "skew":
		return cssTransformFn{"skew", []cssValue{arg(0, zeroDeg), arg(1, zeroDeg)}}, true
	case "skewx":
		return cssTransformFn{"skew", []cssValue{arg(0, zeroDeg), zeroDeg}}, true
	case "skewy":
		return cssTransformFn{"skew", []cssValue{zeroDeg, arg(0, zeroDeg)}}, true
	}
	return f, false
}

// cssTransformIdentity is the identity transform function of f's kind.
func cssTransformIdentity(f cssTransformFn) cssTransformFn {
	zero := cssValue{tok: cssTk{typ: tkNumber, num: 0, value: "0"}}
	one := cssValue{tok: cssTk{typ: tkNumber, num: 1, value: "1"}}
	zeroDeg := cssValue{tok: cssTk{typ: tkDimension, num: 0, value: "deg"}}
	args := make([]cssValue, len(f.args))
	for i := range args {
		switch {
		case strings.HasPrefix(f.name, "scale"):
			args[i] = one
		case strings.HasPrefix(f.name, "rotate") && (f.name != "rotate3d" || i == 3), strings.HasPrefix(f.name, "skew"):
			args[i] = zeroDeg
		case f.name == "matrix":
			args[i] = [...]cssValue{one, zero, zero, one, zero, zero}[i%6]
		case f.name == "matrix3d":
			if i%5 == 0 {
				args[i] = one
			} else {
				args[i] = zero
			}
		default:
			args[i] = zero
		}
	}
	return cssTransformFn{name: f.name, args: args}
}

func cssTransformString(fns []cssTransformFn) string {
	if len(fns) == 0 {
		return "none"
	}
	var b strings.Builder
	for i, f := range fns {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(f.name)
		b.WriteByte('(')
		for j, a := range f.args {
			if j > 0 {
				b.WriteString(", ")
			}
			b.WriteString(cssSerializeValues([]cssValue{a}))
		}
		b.WriteByte(')')
	}
	return b.String()
}

func (c *Context) cssInterpTransform(es *cssElemStyle, a, b string, p float64) (string, bool) {
	la, ok1 := cssTransformList(a)
	lb, ok2 := cssTransformList(b)
	if !ok1 || !ok2 {
		return "", false
	}
	// none takes the identity functions of the other list
	if la == nil {
		for _, f := range lb {
			la = append(la, cssTransformIdentity(f))
		}
	}
	if lb == nil {
		for _, f := range la {
			lb = append(lb, cssTransformIdentity(f))
		}
	}
	if len(la) == len(lb) {
		out := make([]cssTransformFn, len(la))
		ok := true
		for i := range la {
			fa, fb := la[i], lb[i]
			if fa.name != fb.name {
				pa, okA := cssTransformPrimitive(fa)
				pb, okB := cssTransformPrimitive(fb)
				if !okA || !okB || pa.name != pb.name {
					ok = false
					break
				}
				fa, fb = pa, pb
			}
			if len(fa.args) != len(fb.args) {
				ok = false
				break
			}
			args := make([]cssValue, len(fa.args))
			for j := range fa.args {
				v, vok := c.cssInterpValue(es, "transform", &fa.args[j], &fb.args[j], p)
				if !vok {
					ok = false
					break
				}
				args[j] = v
			}
			if !ok {
				break
			}
			out[i] = cssTransformFn{name: fa.name, args: args}
		}
		if ok {
			return cssTransformString(out), true
		}
	}
	// otherwise, decomposed 2D matrices
	ma, ok1 := c.cssTransformCompose(es, cssTransformString(la), 0, 0)
	mb, ok2 := c.cssTransformCompose(es, cssTransformString(lb), 0, 0)
	if !ok1 || !ok2 || !cssIs2D(ma) || !cssIs2D(mb) {
		return "", false
	}
	da, ok1 := cssDecompose2D(ma)
	db, ok2 := cssDecompose2D(mb)
	if !ok1 || !ok2 {
		return "", false
	}
	return cssRecompose2D(cssInterpDecomposed(da, db, p)), true
}

func cssIs2D(m cssMat4) bool {
	return m[2][0] == 0 && m[3][0] == 0 && m[2][1] == 0 && m[3][1] == 0 && m[0][2] == 0 && m[1][2] == 0 &&
		m[2][2] == 1 && m[3][2] == 0 && m[2][3] == 0 && m[3][3] == 1
}

// cssDecomposed2D is a decomposed 2D matrix (CSS Transforms 1 §9.2.1 of
// the 2016 draft, as browsers implement it).
type cssDecomposed2D struct {
	tx, ty, sx, sy, angle float64
	m11, m12, m21, m22    float64
}

func cssDecompose2D(m cssMat4) (cssDecomposed2D, bool) {
	a, b, c2, d := m[0][0], m[1][0], m[0][1], m[1][1]
	var r cssDecomposed2D
	r.tx, r.ty = m[0][3], m[1][3]
	row0x, row0y, row1x, row1y := a, b, c2, d
	r.sx = math.Hypot(row0x, row0y)
	r.sy = math.Hypot(row1x, row1y)
	if row0x*row1y-row0y*row1x < 0 {
		if row0x < row1y {
			r.sx = -r.sx
		} else {
			r.sy = -r.sy
		}
	}
	if r.sx != 0 {
		row0x /= r.sx
		row0y /= r.sx
	}
	if r.sy != 0 {
		row1x /= r.sy
		row1y /= r.sy
	}
	r.angle = math.Atan2(row0y, row0x)
	if r.angle != 0 {
		sn, cs := -row0y, row0x
		m11, m12, m21, m22 := row0x, row0y, row1x, row1y
		row0x = cs*m11 + sn*m21
		row0y = cs*m12 + sn*m22
		row1x = -sn*m11 + cs*m21
		row1y = -sn*m12 + cs*m22
	}
	r.m11, r.m12, r.m21, r.m22 = row0x, row0y, row1x, row1y
	r.angle = r.angle * 180 / math.Pi
	return r, true
}

func cssInterpDecomposed(a, b cssDecomposed2D, p float64) cssDecomposed2D {
	// a flip in one direction becomes a rotation by 180 degrees
	if a.sx < 0 && b.sy < 0 || a.sy < 0 && b.sx < 0 {
		a.sx, a.sy = -a.sx, -a.sy
		if a.angle < 0 {
			a.angle += 180
		} else {
			a.angle -= 180
		}
	}
	if a.angle == 0 {
		a.angle = 360
	}
	if b.angle == 0 {
		b.angle = 360
	}
	if math.Abs(a.angle-b.angle) > 180 {
		if a.angle > b.angle {
			a.angle -= 360
		} else {
			b.angle -= 360
		}
	}
	l := func(x, y float64) float64 { return x + (y-x)*p }
	return cssDecomposed2D{tx: l(a.tx, b.tx), ty: l(a.ty, b.ty), sx: l(a.sx, b.sx), sy: l(a.sy, b.sy),
		angle: l(a.angle, b.angle), m11: l(a.m11, b.m11), m12: l(a.m12, b.m12), m21: l(a.m21, b.m21), m22: l(a.m22, b.m22)}
}

func cssRecompose2D(d cssDecomposed2D) string {
	m11, m12, m21, m22 := d.m11, d.m12, d.m21, d.m22
	// rotate
	rad := d.angle * math.Pi / 180
	cs, sn := math.Cos(rad), math.Sin(rad)
	a := cs*m11 - sn*m12
	b := sn*m11 + cs*m12
	c := cs*m21 - sn*m22
	dd := sn*m21 + cs*m22
	// scale
	a, b = a*d.sx, b*d.sx
	c, dd = c*d.sy, dd*d.sy
	n := func(x float64) string {
		if math.Abs(x) < 1e-9 {
			return "0"
		}
		return cssNum(x)
	}
	return "matrix(" + n(a) + ", " + n(b) + ", " + n(c) + ", " + n(dd) + ", " + n(d.tx) + ", " + n(d.ty) + ")"
}

// ---------------------------------------------------------------------------
// Shadows

type cssShadow struct {
	col     cssRGBA
	lengths [4]float64 // x, y, blur, spread
	n       int        // lengths given
	inset   bool
}

func (c *Context) cssParseShadows(es *cssElemStyle, s string) ([]cssShadow, bool) {
	if strings.TrimSpace(s) == "none" {
		return nil, true
	}
	var out []cssShadow
	for _, part := range cssSplitCommas(cssParseComponents(s)) {
		var sh cssShadow
		hasColor := false
		for i := range part {
			v := &part[i]
			switch {
			case v.isWS():
			case v.isIdent("inset"):
				sh.inset = true
			case cssIsColorToken(v):
				col, ok := c.cssInterpColor(es, v)
				if !ok {
					return nil, false
				}
				sh.col, hasColor = col, true
			default:
				t, ok := c.cssInterpTerms(es, v)
				if !ok || sh.n >= 4 || t["%"] != 0 {
					return nil, false
				}
				sh.lengths[sh.n] = t["px"]
				sh.n++
			}
		}
		if sh.n < 2 {
			return nil, false
		}
		if !hasColor {
			col, _ := c.cssInterpColorOf(es, "currentcolor")
			sh.col = col
		}
		out = append(out, sh)
	}
	return out, true
}

func (c *Context) cssInterpShadows(es *cssElemStyle, prop, a, b string, p float64) (string, bool) {
	la, ok1 := c.cssParseShadows(es, a)
	lb, ok2 := c.cssParseShadows(es, b)
	if !ok1 || !ok2 {
		return "", false
	}
	// the shorter list is padded with transparent zero shadows
	for len(la) < len(lb) {
		la = append(la, cssShadow{inset: lb[len(la)].inset})
	}
	for len(lb) < len(la) {
		lb = append(lb, cssShadow{inset: la[len(lb)].inset})
	}
	if len(la) == 0 {
		return "none", true
	}
	var parts []string
	for i := range la {
		x, y := la[i], lb[i]
		if x.inset != y.inset {
			return "", false
		}
		s := cssLerpColor(x.col, y.col, p).String()
		n := 4
		if prop == "text-shadow" {
			n = 3
		}
		for k := 0; k < n; k++ {
			s += " " + cssPx(cssLerp(x.lengths[k], y.lengths[k], p))
		}
		if x.inset {
			s += " inset"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", "), true
}
