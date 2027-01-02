package browser

// CSS values: lengths, calc(), colors, display, and the validation and
// serialization of specified values.

import (
	"math"
	"strconv"
	"strings"
	"sync"
)

// cssMemo caches the results of a function of values that depends on
// nothing else: styling every element parses the same few hundred colors
// and values again and again. Safe for concurrent use (pages style on
// goroutines of their own).
type cssMemo[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]V
}

// cssMemoMax bounds a memo's entries (past it, it starts afresh).
const cssMemoMax = 1 << 12

// get returns f(k), from the memo when it has it.
func (m *cssMemo[K, V]) get(k K, f func(K) V) V {
	m.mu.Lock()
	v, ok := m.m[k]
	m.mu.Unlock()
	if ok {
		return v
	}
	v = f(k)
	k, v = cssMemoCopy(k), cssMemoCopy(v)
	m.mu.Lock()
	if m.m == nil || len(m.m) >= cssMemoMax {
		m.m = map[K]V{}
	}
	m.m[k] = v
	m.mu.Unlock()
	return v
}

// cssMemoCopy copies the strings of a key or result a memo keeps: a value
// is often part of a style sheet's text, which the memo would keep
// otherwise.
func cssMemoCopy[T any](x T) T {
	switch y := any(x).(type) {
	case string:
		return any(strings.Clone(y)).(T)
	case [2]string:
		return any([2]string{strings.Clone(y[0]), strings.Clone(y[1])}).(T)
	case cssSchemeColor:
		return any(cssSchemeColor{strings.Clone(y.v), y.dep}).(T)
	}
	return x
}

// cssMemoKeyMax is the longest string memoized: longer values are rare and
// would hold on to their text.
const cssMemoKeyMax = 256

var cssLengthUnits = map[string]bool{
	"px": true, "em": true, "rem": true, "ex": true, "rex": true, "ch": true, "rch": true, "cap": true, "rcap": true,
	"ic": true, "ric": true, "lh": true, "rlh": true, "vw": true, "vh": true, "vmin": true, "vmax": true, "vi": true,
	"vb": true, "svw": true, "svh": true, "svi": true, "svb": true, "svmin": true, "svmax": true, "lvw": true, "lvh": true,
	"lvi": true, "lvb": true, "lvmin": true, "lvmax": true, "dvw": true, "dvh": true, "dvi": true, "dvb": true,
	"dvmin": true, "dvmax": true, "cqw": true, "cqh": true, "cqi": true, "cqb": true, "cqmin": true, "cqmax": true,
	"cm": true, "mm": true, "q": true, "in": true, "pt": true, "pc": true,
}

var cssAngleUnits = map[string]bool{"deg": true, "rad": true, "grad": true, "turn": true}
var cssTimeUnits = map[string]bool{"s": true, "ms": true}
var cssResolutionUnits = map[string]bool{"dpi": true, "dpcm": true, "dppx": true, "x": true}

var cssMathFunctions = map[string]bool{
	"calc": true, "min": true, "max": true, "clamp": true, "round": true, "mod": true, "rem": true, "sin": true,
	"cos": true, "tan": true, "asin": true, "acos": true, "atan": true, "atan2": true, "pow": true, "sqrt": true,
	"hypot": true, "progress": true, "random": true, cssRandomFn: true, "log": true, "exp": true, "abs": true, "sign": true, "-webkit-calc": true, "calc-size": true,
}

// cssCalc is a parsed math function: a sum of unit terms ("" for numbers,
// "%" for percentages) when it simplifies to one, else a calculation tree
// (node, serialized in opaque), or an opaque expression (var() inside).
type cssCalc struct {
	terms  map[string]float64
	opaque string
	isNum  bool
	node   *calcNode
}

// cssDimKind classifies a value for validation: "length", "percentage",
// "number", "angle", "time", "length-percentage"...
func cssUnitKind(unit string) string {
	u := strings.ToLower(unit)
	switch {
	case u == "":
		return "number"
	case u == "%":
		return "percentage"
	case cssLengthUnits[u]:
		return "length"
	case cssAngleUnits[u]:
		return "angle"
	case cssTimeUnits[u]:
		return "time"
	case cssResolutionUnits[u]:
		return "resolution"
	case u == "fr":
		return "flex"
	}
	return ""
}

// cssParseCalc parses and simplifies a math function (css_math.go).
func cssParseCalc(v *cssValue) (*cssCalc, bool) {
	name := strings.ToLower(v.tok.value)
	if !cssMathFunctions[name] {
		return nil, false
	}
	n, st := calcParseFn(name, v.children, 0)
	switch st {
	case calcInvalid:
		return nil, false
	case calcOpaque:
		return &cssCalc{opaque: cssSerializeCalcFn(v)}, true
	}
	return cssCalcOf(calcParseEnv.simplify(n)), true
}

// cssCalcOf wraps a simplified calculation.
func cssCalcOf(n *calcNode) *cssCalc {
	if t, ok := n.linear(); ok {
		_, isNum := t[""]
		return &cssCalc{terms: t, isNum: isNum}
	}
	return &cssCalc{node: n, opaque: n.String()}
}

func cssSerializeCalcFn(v *cssValue) string {
	return strings.ToLower(v.tok.value) + "(" + cssSerializeValues(cssTrimWS(v.children)) + ")"
}

// eval evaluates the calculation; unit resolves the relative units and
// percentages (in px for lengths). A nil resolver accepts only absolute units.
func (c *cssCalc) eval(unit func(v float64, u string) (float64, bool)) (float64, bool) {
	if unit == nil {
		unit = func(float64, string) (float64, bool) { return 0, false }
	}
	if c.node != nil {
		return c.node.eval(unit)
	}
	if c.opaque != "" {
		return 0, false
	}
	total := 0.0
	for u, x := range c.terms {
		if u == "" {
			total += x
			continue
		}
		if cu, _ := calcUnitOf(u); cu.canon != "" {
			total += x * cu.f
			continue
		}
		v, ok := unit(x, u)
		if !ok {
			return 0, false
		}
		total += v
	}
	return total, true
}

// kind of a calculation: "number", "length", "percentage", "length-percentage",
// "angle", "time"...
func (c *cssCalc) kind() string {
	if c.node != nil {
		return c.node.typ.kind()
	}
	if c.opaque != "" {
		return "any"
	}
	k := ""
	hasPct := false
	for u := range c.terms {
		uk := cssUnitKind(u)
		if uk == "percentage" {
			hasPct = true
			continue
		}
		if k == "" {
			k = uk
		} else if k != uk {
			return "invalid"
		}
	}
	switch {
	case k == "" && hasPct:
		return "percentage"
	case k == "":
		return "number"
	case hasPct && k == "length":
		return "length-percentage"
	case hasPct:
		return k + "-percentage"
	}
	return k
}

// String serializes a calculation as a specified value (calc() kept unless it
// is a single term).
func (c *cssCalc) String() string {
	if c.opaque != "" {
		return c.opaque
	}
	units := make([]string, 0, len(c.terms))
	for u := range c.terms {
		units = append(units, u)
	}
	cssSortCalcUnits(units)
	s := "calc("
	for i, u := range units {
		x := c.terms[u]
		switch {
		case i == 0:
			s += calcValueString(x, u)
		case x < 0 || math.IsInf(x, -1):
			s += " - " + calcValueString(-x, u)
		default:
			s += " + " + calcValueString(x, u)
		}
	}
	return s + ")"
}

func cssSortCalcUnits(units []string) {
	rank := func(u string) string {
		switch u {
		case "":
			return "0"
		case "%":
			return "1"
		}
		return "2" + u
	}
	for i := 1; i < len(units); i++ {
		for j := i; j > 0 && rank(units[j]) < rank(units[j-1]); j-- {
			units[j], units[j-1] = units[j-1], units[j]
		}
	}
}

// ---------------------------------------------------------------------------
// Validation of single component values

// cssLengthValue reports whether a component value is a <length-percentage>
// (allowPct) and returns its specified serialization.
func cssLengthValue(v *cssValue, allowPct, nonNeg, quirk bool) (string, bool) {
	switch {
	case v.isToken(tkNumber):
		if v.tok.num == 0 {
			return "0px", true
		}
		if quirk {
			if nonNeg && v.tok.num < 0 {
				return "", false
			}
			return cssNumberString(v.tok.num) + "px", true
		}
		return "", false
	case v.isToken(tkDimension):
		u := strings.ToLower(v.tok.value)
		if !cssLengthUnits[u] {
			return "", false
		}
		if nonNeg && v.tok.num < 0 {
			return "", false
		}
		return cssNumberString(v.tok.num) + u, true
	case v.isToken(tkPercentage):
		if !allowPct || nonNeg && v.tok.num < 0 {
			return "", false
		}
		return cssNumberString(v.tok.num) + "%", true
	case v.fn:
		if strings.EqualFold(v.tok.value, "anchor-size") {
			if !cssAnchorFnOK(v, true, true) {
				return "", false
			}
			return cssAnchorSize(v)
		}
		if strings.EqualFold(v.tok.value, "anchor") {
			if !cssAnchorFnOK(v, true, true) {
				return "", false
			}
			return cssSerializeValues([]cssValue{*v}), true
		}
		if cssMathFunctions[strings.ToLower(v.tok.value)] && cssHasAnchorFn(v.children) {
			// a math function of anchor functions: kept as written
			if !cssAnchorLengthOK(v, true, true) {
				return "", false
			}
			return cssSerializeValues([]cssValue{*v}), true
		}
		c, ok := cssParseCalc(v)
		if !ok {
			return "", false
		}
		k := c.kind()
		switch k {
		case "length", "any":
		case "percentage", "length-percentage":
			if !allowPct {
				return "", false
			}
		case "number":
			if c.terms[""] == 0 {
				return "", false
			}
			return "", false
		default:
			return "", false
		}
		if c.opaque != "" && c.node == nil {
			return cssSerializeValues([]cssValue{*v}), true
		}
		return c.String(), true
	}
	return "", false
}

// cssAnchorSize serializes anchor-size() with the anchor name first.
func cssAnchorSize(v *cssValue) (string, bool) {
	parts := cssSplitCommas(cssTrimWS(v.children))
	head := cssSplitSpaces(cssTrimWS(parts[0]))
	var name, size string
	for _, h := range head {
		if len(h) != 1 || !h[0].isToken(tkIdent) {
			return "", false
		}
		t := h[0].tok.value
		if strings.HasPrefix(t, "--") {
			name = t
		} else {
			size = strings.ToLower(t)
		}
	}
	s := strings.TrimSpace(name + " " + size)
	if len(parts) > 1 {
		fb := cssTrimWS(parts[1])
		if len(fb) == 1 && fb[0].fn {
			if fv, ok := cssLengthValue(&fb[0], true, false, false); ok {
				s += ", " + fv
			} else {
				return "", false
			}
		} else if len(fb) == 1 {
			fv, ok := cssLengthValue(&fb[0], true, false, false)
			if !ok {
				return "", false
			}
			s += ", " + fv
		} else {
			return "", false
		}
	}
	return "anchor-size(" + s + ")", true
}

func cssNumberValue(v *cssValue, nonNeg, integer bool) (string, bool) {
	switch {
	case v.isToken(tkNumber):
		if nonNeg && v.tok.num < 0 || integer && !v.tok.isInt {
			return "", false
		}
		return cssNumberString(v.tok.num), true
	case v.fn:
		c, ok := cssParseCalc(v)
		if !ok {
			return "", false
		}
		if c.opaque != "" && c.node == nil {
			return cssSerializeValues([]cssValue{*v}), true
		}
		if c.kind() != "number" {
			return "", false
		}
		if c.node != nil {
			return c.String(), true
		}
		n := c.terms[""]
		if integer {
			n = math.Round(n)
		}
		return "calc(" + cssCalcNumber(n) + ")", true
	}
	return "", false
}

// ---------------------------------------------------------------------------
// Specified values

// cssNormalizeValue validates a property's value and serializes it as the
// CSSOM specified value. vals is trimmed, without var() or wide keywords.
func cssNormalizeValue(name string, vals []cssValue) (string, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 0 {
		return "", false
	}
	for i := range vals {
		if vals[i].isToken(tkBadString) || vals[i].isToken(tkBadURL) || vals[i].isToken(tkRBrace) || vals[i].isToken(tkRParen) || vals[i].isToken(tkRBracket) {
			return "", false
		}
		if cssIsImageSet(&vals[i]) {
			if _, ok := cssImageSetOptions(&vals[i]); !ok {
				return "", false
			}
		}
	}
	if s, ok, handled := cssNormalizeSpecial(name, vals); handled {
		return s, ok
	}
	p := cssProps[name]
	if p == nil {
		return cssSerializeValues(vals), true
	}
	single := len(vals) == 1
	v := &vals[0]
	kw := ""
	if single && v.isToken(tkIdent) {
		kw = strings.ToLower(v.tok.value)
	}
	switch p.kind {
	case pkKeyword:
		switch name {
		case "align-items", "align-self", "align-content", "justify-items", "justify-self", "justify-content":
			value, rest := cssTakeAlignment(name, vals)
			if len(rest) > 0 {
				return "", false
			}
			return value, value != ""
		}
		if kw != "" && p.keywords[kw] {
			return kw, true
		}
		return "", false
	case pkLength:
		if kw != "" && p.keywords[kw] {
			return kw, true
		}
		if !single {
			return "", false
		}
		if cssHasAnchorFn(vals) {
			// anchor() in the insets, anchor-size() in them, the sizes
			// and the margins (css-anchor-position-1 §6, §7)
			if a, sz := cssAnchorAllowed(name); !cssAnchorLengthOK(v, a, sz) {
				return "", false
			}
		}
		return cssLengthValue(v, name != "column-width" && name != "column-height", p.nonNeg, false)
	case pkBorderWidth:
		if kw == "thin" || kw == "medium" || kw == "thick" {
			return kw, true
		}
		if !single {
			return "", false
		}
		return cssLengthValue(v, false, true, false)
	case pkColor:
		if kw != "" && p.keywords[kw] {
			return kw, true
		}
		if !single {
			return "", false
		}
		return cssColorSpecified(v)
	case pkNumber:
		if kw != "" && p.keywords[kw] {
			return kw, true
		}
		if !single {
			return "", false
		}
		if name == "shape-image-threshold" && v.isToken(tkPercentage) {
			return cssNumberString(v.tok.num / 100), true
		}
		if name == "opacity" || strings.HasSuffix(name, "-opacity") {
			if v.isToken(tkPercentage) {
				return cssNumberString(v.tok.num) + "%", true
			}
		}
		return cssNumberValue(v, p.nonNeg, false)
	case pkInteger:
		if kw != "" && p.keywords[kw] {
			return kw, true
		}
		if !single {
			return "", false
		}
		s, ok := cssNumberValue(v, false, true)
		if ok && p.nonNeg && v.isToken(tkNumber) && v.tok.num < 1 {
			return "", false
		}
		return s, ok
	case pkLengths:
		parts := cssSplitSpaces(vals)
		if len(parts) > 2 {
			if strings.HasSuffix(name, "radius") {
				return cssNormalizeRadius(vals)
			}
			return "", false
		}
		var out []string
		for _, part := range parts {
			if len(part) != 1 {
				return "", false
			}
			s, ok := cssLengthValue(&part[0], name != "border-spacing", true, false)
			if !ok {
				return "", false
			}
			out = append(out, s)
		}
		if len(out) == 2 && out[0] == out[1] {
			out = out[:1]
		}
		return strings.Join(out, " "), true
	case pkFontSize:
		if kw != "" && cssFontSizeKeyword(kw) {
			return kw, true
		}
		if !single {
			return "", false
		}
		return cssLengthValue(v, true, true, false)
	case pkLineHeight:
		if kw == "normal" {
			return kw, true
		}
		if !single {
			return "", false
		}
		if v.isToken(tkNumber) {
			if v.tok.num < 0 {
				return "", false
			}
			return cssNumberString(v.tok.num), true
		}
		if v.fn {
			if c, ok := cssParseCalc(v); ok && c.kind() == "number" {
				return c.String(), true
			}
		}
		return cssLengthValue(v, true, true, false)
	case pkFontWeight:
		if kw == "normal" || kw == "bold" || kw == "bolder" || kw == "lighter" {
			return kw, true
		}
		if !single {
			return "", false
		}
		if v.isToken(tkNumber) {
			if v.tok.num < 1 || v.tok.num > 1000 {
				return "", false
			}
			return cssNumberString(v.tok.num), true
		}
		return cssNumberValue(v, true, false)
	case pkFontFamily:
		return cssNormalizeFontFamily(vals)
	case pkDisplay:
		d, ok := cssParseDisplay(vals)
		return d, ok
	case pkImage:
		if name == "border-image-source" && len(vals) != 1 {
			return "", false
		}
		return cssNormalizeImageList(vals)
	case pkTime:
		var out []string
		for _, part := range cssSplitSeq(vals, tkComma) {
			part = cssTrimWS(part)
			if len(part) != 1 {
				return "", false
			}
			v := &part[0]
			switch {
			case name == "animation-duration" && v.isIdent("auto"):
				out = append(out, "auto")
			case v.isToken(tkDimension) && cssTimeUnits[strings.ToLower(v.tok.value)]:
				if v.tok.num < 0 && strings.HasSuffix(name, "-duration") {
					return "", false
				}
				out = append(out, cssSerializeValues(part))
			case v.fn && cssMathFunctions[strings.ToLower(v.tok.value)]:
				c, ok := cssParseCalc(v)
				if !ok || c.kind() != "time" && c.kind() != "any" {
					return "", false
				}
				out = append(out, c.String())
			default:
				return "", false
			}
		}
		return strings.Join(out, ", "), true
	}
	return cssNormalizeAny(name, vals)
}

// cssTakeAlignment consumes one axis. A baseline or an overflow
// position can itself have two keywords, even inside a place-* value.
func cssTakeAlignment(name string, vals []cssValue) (string, []cssValue) {
	if len(vals) == 0 || !vals[0].isToken(tkIdent) {
		return "", nil
	}
	k := strings.ToLower(vals[0].tok.value)
	allowed := cssProps[name].keywords
	if !allowed[k] {
		return "", nil
	}
	rest := cssTrimWS(vals[1:])
	next := ""
	if len(rest) != 0 && rest[0].isToken(tkIdent) {
		next = strings.ToLower(rest[0].tok.value)
	}
	switch k {
	case "first", "last":
		if next != "baseline" || !allowed[next] {
			return "", nil
		}
		if k == "first" {
			return "baseline", cssTrimWS(rest[1:])
		}
		return "last baseline", cssTrimWS(rest[1:])
	case "safe", "unsafe":
		switch next {
		case "center", "start", "end", "self-start", "self-end", "flex-start", "flex-end", "flow-start", "flow-end", "left", "right":
			if allowed[next] {
				return k + " " + next, cssTrimWS(rest[1:])
			}
		}
		return "", nil
	case "legacy":
		if next == "center" || next == "left" || next == "right" {
			return "legacy " + next, cssTrimWS(rest[1:])
		}
	case "center", "left", "right":
		if next == "legacy" && name == "justify-items" {
			return "legacy " + k, cssTrimWS(rest[1:])
		}
	}
	return k, rest
}

func cssPlacePair(name string, vals []cssValue) (string, string, bool) {
	longs := cssWholeShorthands[name]
	a, rest := cssTakeAlignment(longs[0], vals)
	if a == "" {
		return "", "", false
	}
	if len(rest) == 0 {
		if name == "place-content" && (a == "baseline" || a == "last baseline") {
			return a, "start", true
		}
		return a, a, true
	}
	b, rest := cssTakeAlignment(longs[1], rest)
	return a, b, b != "" && len(rest) == 0
}

func cssNormalizeRadius(vals []cssValue) (string, bool) {
	return "", false
}

func cssFontSizeKeyword(k string) bool {
	switch k {
	case "xx-small", "x-small", "small", "medium", "large", "x-large", "xx-large", "xxx-large", "larger", "smaller", "math":
		return true
	}
	return false
}

func cssNormalizeFontFamily(vals []cssValue) (string, bool) {
	var fams []string
	for _, part := range cssSplitSeq(vals, tkComma) {
		part = cssTrimWS(part)
		if len(part) == 0 {
			return "", false
		}
		if len(part) == 1 && part[0].isToken(tkString) {
			fams = append(fams, cssFontFamilyName(part[0].tok.value))
			continue
		}
		var names []string
		for _, w := range cssSplitSeq(part, tkWhitespace) {
			if len(w) != 1 || !w[0].isToken(tkIdent) {
				return "", false
			}
			names = append(names, w[0].tok.value)
		}
		if len(names) == 1 {
			switch strings.ToLower(names[0]) {
			case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "math", "emoji", "fangsong",
				"ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded", "-webkit-body":
				fams = append(fams, strings.ToLower(names[0]))
				continue
			case "inherit", "initial", "unset", "default", "revert", "revert-layer":
				return "", false
			}
		}
		fams = append(fams, cssFontFamilyName(strings.Join(names, " ")))
	}
	return strings.Join(fams, ", "), true
}

// cssNormalizeAny serializes a loosely validated value.
func cssNormalizeAny(name string, vals []cssValue) (string, bool) {
	switch name {
	case "scrollbar-gutter":
		switch cssLowerIdents(vals) {
		case "auto":
			return "auto", true
		case "stable":
			return "stable", true
		case "stable both-edges", "both-edges stable":
			return "stable both-edges", true
		}
		return "", false
	case "animation-range-start", "animation-range-end":
		return cssAnimationRange(vals, name == "animation-range-end")
	case "animation-name", "animation-composition", "animation-iteration-count", "animation-play-state",
		"animation-fill-mode", "animation-direction", "animation-timing-function", "transition-property",
		"transition-timing-function", "transition-behavior":
		return cssAnimationList(name, vals)
	case "border-image-slice", "border-image-width", "border-image-outset", "border-image-repeat":
		return cssBorderImageValue(strings.TrimPrefix(name, "border-image-"), vals)
	case "-webkit-mask-box-image-slice", "-webkit-mask-box-image-width", "-webkit-mask-box-image-outset", "-webkit-mask-box-image-repeat":
		return cssBorderImageValue(strings.TrimPrefix(name, "-webkit-mask-box-image-"), vals)
	case "border-image", "-webkit-border-image":
		return cssBorderImageText(name, vals)
	case "font-style":
		parts := cssSplitSpaces(vals)
		if len(parts) == 1 && len(parts[0]) == 1 && parts[0][0].isToken(tkIdent) {
			k := strings.ToLower(parts[0][0].tok.value)
			if k == "normal" || k == "italic" || k == "oblique" {
				return k, true
			}
			return "", false
		}
		if len(parts) == 2 && parts[0][0].isIdent("oblique") && len(parts[1]) == 1 && parts[1][0].isToken(tkDimension) && cssAngleUnits[strings.ToLower(parts[1][0].tok.value)] {
			return "oblique " + cssSerializeValues(parts[1]), true
		}
		return "", false
	case "text-transform":
		// none | math-auto | [capitalize | uppercase | lowercase] ||
		// full-width || full-size-kana; only the case transform is kept
		parts := cssSplitSpaces(vals)
		var cs string
		seen := map[string]bool{}
		for _, p := range parts {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return "", false
			}
			k := strings.ToLower(p[0].tok.value)
			switch k {
			case "none", "math-auto":
				if len(parts) != 1 {
					return "", false
				}
				return k, true
			case "capitalize", "uppercase", "lowercase":
				if cs != "" {
					return "", false
				}
				cs = k
			case "full-width", "full-size-kana":
				if seen[k] {
					return "", false
				}
				seen[k] = true
			default:
				return "", false
			}
		}
		if cs == "" {
			cs = "none"
		}
		return cs, true
	case "text-indent":
		var out, hanging, eachLine string
		for _, p := range cssSplitSeq(vals, tkWhitespace) {
			switch {
			case len(p) != 1:
				return "", false
			case p[0].isIdent("hanging") && hanging == "":
				hanging = " hanging"
			case p[0].isIdent("each-line") && eachLine == "":
				eachLine = " each-line"
			default:
				s, ok := cssLengthValue(&p[0], true, false, false)
				if !ok || out != "" {
					return "", false
				}
				out = s
			}
		}
		if out == "" {
			return "", false
		}
		return out + hanging + eachLine, true
	case "clip":
		if len(vals) == 1 && vals[0].isIdent("auto") {
			return "auto", true
		}
		if len(vals) == 1 && vals[0].fn && strings.EqualFold(vals[0].tok.value, "rect") {
			args := cssTrimWS(vals[0].children)
			parts := cssSplitCommas(args)
			if len(parts) == 1 {
				parts = cssSplitSpaces(args)
			}
			if len(parts) != 4 {
				return "", false
			}
			var out []string
			for _, p := range parts {
				p = cssTrimWS(p)
				if len(p) != 1 {
					return "", false
				}
				if p[0].isIdent("auto") {
					out = append(out, "auto")
					continue
				}
				s, ok := cssLengthValue(&p[0], false, false, false)
				if !ok {
					return "", false
				}
				out = append(out, s)
			}
			return "rect(" + strings.Join(out, ", ") + ")", true
		}
		return "", false
	case "cursor":
		parts := cssSplitCommas(vals)
		last := cssTrimWS(parts[len(parts)-1])
		if len(last) != 1 || !last[0].isToken(tkIdent) {
			return "", false
		}
		return cssLowerIdents(vals), true
	case "transform":
		if len(vals) == 1 && vals[0].isIdent("none") {
			return "none", true
		}
		for _, p := range vals {
			if p.isWS() {
				continue
			}
			if !p.fn {
				return "", false
			}
		}
		return cssSerializeValues(vals), true
	case "text-combine-upright":
		return "", false
	case "clip-path", "shape-outside":
		return cssShapeParser{}.parse(vals, name == "shape-outside")
	case "offset-path":
		return cssNormalizeOffsetPath(vals)
	case "background-position-x", "background-position-y", "object-position", "perspective-origin", "transform-origin",
		"background-attachment", "background-origin", "background-clip", "mask-origin", "mask-clip", "mask-mode",
		"background-repeat", "background-size":
		if !cssValidLayers(name, vals) {
			return "", false
		}
		if name == "background-clip" {
			return strings.ReplaceAll(cssLowerKeywordsValue(vals), "text border-area", "border-area text"), true
		}
		return cssLowerKeywordsValue(vals), true
	case "zoom":
		if len(vals) == 1 {
			if vals[0].isIdent("normal") {
				return "normal", true
			}
			if vals[0].isToken(tkNumber) && vals[0].tok.num >= 0 || vals[0].isToken(tkPercentage) && vals[0].tok.num >= 0 {
				return cssSerializeValues(vals), true
			}
			if cl, ok := cssParseCalc(&vals[0]); vals[0].fn && ok {
				if k := cl.kind(); k == "number" || k == "percentage" {
					return cl.String(), true
				}
			}
		}
		return "", false
	case "column-count":
		if len(vals) == 1 && vals[0].isIdent("auto") {
			return "auto", true
		}
		if len(vals) == 1 && vals[0].isToken(tkNumber) && vals[0].tok.isInt && vals[0].tok.num >= 1 {
			return cssNumberString(vals[0].tok.num), true
		}
		return "", false
	case "hyphenate-limit-chars": // [ auto | <integer [1,∞]> ]{1,3}
		parts := cssSplitSpaces(vals)
		if len(parts) == 0 || len(parts) > 3 {
			return "", false
		}
		out := []string{"auto", "auto", "auto"}
		for i, p := range parts {
			if len(p) != 1 {
				return "", false
			}
			if !p[0].isIdent("auto") {
				v, ok := cssNumberValue(&p[0], false, true)
				if !ok || p[0].isToken(tkNumber) && p[0].tok.num < 1 {
					return "", false
				}
				out[i] = v
			}
			if i == 1 {
				out[2] = out[1]
			}
		}
		switch {
		case out[1] == "auto" && out[2] == "auto":
			out = out[:1]
		case len(parts) < 3:
			out = out[:2]
		}
		return strings.Join(out, " "), true
	case "-webkit-locale":
		if len(vals) == 1 && (vals[0].isToken(tkString) || vals[0].isIdent("auto")) {
			return cssSerializeValues(vals), true
		}
		return "", false
	case "tab-size":
		if len(vals) == 1 && vals[0].isToken(tkNumber) && vals[0].tok.num >= 0 {
			return cssNumberString(vals[0].tok.num), true
		}
		if len(vals) == 1 {
			return cssLengthValue(&vals[0], false, true, false)
		}
		return "", false
	case "color-scheme":
		// normal | [ light | dark | <custom-ident> ]+ && only?
		parts := cssSplitSpaces(vals)
		var schemes []string
		only := false
		for i, p := range parts {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return "", false
			}
			switch kw := strings.ToLower(p[0].tok.value); kw {
			case "normal":
				if len(parts) != 1 {
					return "", false
				}
				return "normal", true
			case "only":
				if only || i != 0 && i != len(parts)-1 {
					return "", false
				}
				only = true
			case "light", "dark":
				schemes = append(schemes, kw)
			case "default":
				return "", false
			default:
				if cssIsWideKeyword(kw) {
					return "", false
				}
				schemes = append(schemes, p[0].tok.value)
			}
		}
		if len(schemes) == 0 {
			return "", false
		}
		if only {
			schemes = append(schemes, "only") // Chrome serializes it last
		}
		return strings.Join(schemes, " "), true
	case "text-box":
		exp, ok := cssExpandWhole(name, vals, nil)
		if !ok {
			return "", false
		}
		return cssTextBoxText(exp[0][1], exp[1][1]), true
	case "text-decoration-line":
		for _, p := range vals {
			if p.isWS() {
				continue
			}
			if !p.isToken(tkIdent) {
				return "", false
			}
			switch strings.ToLower(p.tok.value) {
			case "none", "underline", "overline", "line-through", "blink", "spelling-error", "grammar-error":
			default:
				return "", false
			}
		}
		return cssDecorationLines(strings.Fields(cssLowerIdents(vals))), true
	case "place-content", "place-items", "place-self":
		a, b, ok := cssPlacePair(name, vals)
		if !ok {
			return "", false
		}
		if a == b {
			return a, true
		}
		return a + " " + b, true
	case "scroll-snap-align", "overscroll-behavior", "gap":
		parts := cssSplitSpaces(vals)
		if len(parts) == 2 && cssSerializeValues(parts[0]) == cssSerializeValues(parts[1]) {
			vals = parts[0]
		}
		if name == "gap" {
			var out []string
			for _, p := range cssSplitSeq(vals, tkWhitespace) {
				if len(p) != 1 {
					return "", false
				}
				if p[0].isIdent("normal") {
					out = append(out, "normal")
					continue
				}
				s, ok := cssLengthValue(&p[0], true, true, false)
				if !ok {
					return "", false
				}
				out = append(out, s)
			}
			if len(out) > 2 {
				return "", false
			}
			return strings.Join(out, " "), true
		}
		return cssLowerIdents(vals), true
	}
	if cssShorthandFromTokens(name) {
		if _, ok := cssExpandWhole(name, vals, nil); !ok {
			return "", false
		}
		return cssWholeShorthandText(name, vals), true
	}
	return cssSerializeValues(cssNormalizeMath(vals)), true
}

// cssShorthandFromTokens reports which shorthands are fully validated by
// expansion during normalization. They don't need to be parsed and expanded
// again before installing the declaration.
func cssShorthandFromTokens(name string) bool {
	switch name {
	case "font", "background", "border", "border-top", "border-right", "border-bottom", "border-left", "outline",
		"flex", "flex-flow", "list-style", "column-rule", "-webkit-text-stroke", "columns", "text-decoration", "border-radius",
		"border-block", "border-inline", "border-block-start", "border-block-end", "border-inline-start", "border-inline-end",
		"all":
		return true
	}
	return false
}

// cssNormalizeMath serializes the top-level math functions of a value in
// their simplified form (calc(1turn) is calc(360deg)).
func cssNormalizeMath(vals []cssValue) []cssValue {
	var out []cssValue
	for i := range vals {
		v := &vals[i]
		if !v.fn || !cssMathFunctions[strings.ToLower(v.tok.value)] {
			continue
		}
		c, ok := cssParseCalc(v)
		if !ok || c.opaque != "" && c.node == nil || c.kind() == "invalid" {
			continue
		}
		if out == nil {
			out = append([]cssValue(nil), vals...)
		}
		out[i] = cssValue{tok: cssTk{typ: tkDelim, value: c.String()}}
	}
	if out == nil {
		return vals
	}
	return out
}

// cssWholeShorthandText serializes a shorthand kept whole: url()s keep their
// written form and unitless zero widths become 0px.
func cssWholeShorthandText(name string, vals []cssValue) string {
	var cp []cssValue
	zeroPx := false
	switch name {
	case "border", "border-top", "border-right", "border-bottom", "border-left", "outline", "column-rule", "-webkit-text-stroke",
		"border-block", "border-inline", "border-block-start", "border-block-end", "border-inline-start", "border-inline-end":
		zeroPx = true
	}
	for i := range vals {
		v := vals[i]
		switch {
		case v.isToken(tkURL):
			v.tok = cssTk{typ: tkDelim, value: "url(" + v.tok.value + ")"}
		case zeroPx && v.isToken(tkNumber) && v.tok.num == 0:
			v.tok = cssTk{typ: tkDelim, value: "0px"}
		case v.isToken(tkIdent) && !strings.HasPrefix(v.tok.value, "--") && name != "font":
			// keywords are ASCII case-insensitive; font family names keep
			// their case
			v.tok.value = strings.ToLower(v.tok.value)
		}
		if v.tok.typ != vals[i].tok.typ || v.tok.value != vals[i].tok.value {
			if cp == nil {
				cp = append([]cssValue(nil), vals...)
			}
			cp[i] = v
		}
	}
	if cp == nil {
		cp = vals
	}
	if zeroPx {
		if s, ok := cssLineText(name, cp); ok {
			return s
		}
	}
	return cssSerializeValues(cp)
}

// cssLineText serializes the shorthand of a border, an outline or a column
// rule: its width, style and color in this order, less those that are the
// initial value (which an outline keeps).
func cssLineText(name string, vals []cssValue) (string, bool) {
	var part [3]string
	for _, f := range cssSplitSeq(vals, tkWhitespace) {
		if len(f) != 1 {
			return "", false
		}
		v := &f[0]
		at := 0
		if v.isToken(tkIdent) {
			switch k := v.tok.value; {
			case cssBorderStyles[k] || k == "auto":
				at = 1
			case k != "thin" && k != "medium" && k != "thick":
				at = 2
			}
		} else if _, ok := cssColorSpecified(v); ok && !v.isToken(tkNumber) {
			at = 2
		}
		if part[at] != "" {
			return "", false
		}
		part[at] = cssSerializeValues(f)
	}
	if name != "outline" && name != "border-block-start" && name != "border-block-end" && name != "border-inline-start" && name != "border-inline-end" {
		kept := part
		for i, initial := range [3]string{"medium", "none", "currentcolor"} {
			if part[i] == initial {
				part[i] = ""
			}
		}
		if part == ([3]string{}) {
			part = kept
		}
	}
	out := part[:0]
	for _, p := range part {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " "), true
}

func cssNormalizeOffsetPath(vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	for i := range vals {
		v := &vals[i]
		if v.fn {
			switch strings.ToLower(v.tok.value) {
			case "inset":
				// lengths may not be unitless (except 0)
				for _, a := range v.children {
					if a.isToken(tkNumber) && a.tok.num != 0 {
						return "", false
					}
				}
			case "circle", "ellipse", "polygon", "path", "url", "linear-gradient", "radial-gradient", "rect", "xywh", "shape", "ray":
			default:
				return "", false
			}
		}
	}
	return cssSerializeValues(vals), true
}

func cssLowerIdents(vals []cssValue) string {
	cp := make([]cssValue, len(vals))
	copy(cp, vals)
	for i := range cp {
		if cp[i].isToken(tkIdent) {
			cp[i].tok.value = strings.ToLower(cp[i].tok.value)
		}
	}
	return cssSerializeValues(cp)
}

func cssLowerKeywordsValue(vals []cssValue) string {
	cp := make([]cssValue, len(vals))
	copy(cp, vals)
	for i := range cp {
		if cp[i].isToken(tkIdent) {
			cp[i].tok.value = strings.ToLower(cp[i].tok.value)
		}
		if cp[i].isToken(tkNumber) && cp[i].tok.num == 0 {
			cp[i].tok = cssTk{typ: tkDimension, num: 0, value: "px"}
		}
	}
	return cssSerializeValues(cp)
}

// cssNormalizeSpecial handles properties whose serialization differs from
// their generic kind. handled is false to fall through.
func cssNormalizeSpecial(name string, vals []cssValue) (string, bool, bool) {
	if s, ok, handled := cssNormalizeAnchorProp(name, vals); handled {
		return s, ok, true
	}
	switch name {
	case "contain-intrinsic-width", "contain-intrinsic-height", "contain-intrinsic-block-size", "contain-intrinsic-inline-size":
		parts, ok := cssExpandIntrinsicSize(vals)
		if !ok || len(cssSplitSpaces(vals)) > 2 || parts[0] != parts[1] {
			return "", false, true
		}
		return parts[0], true, true
	case "counter-reset", "counter-increment", "counter-set":
		s, ok := cssNormalizeCounterOps(name, vals)
		return s, ok, true
	case "content":
		s, ok := cssNormalizeContent(vals)
		return s, ok, true
	case "font-variation-settings", "font-feature-settings":
		s, ok := cssNormalizeFontSettings(vals, name == "font-feature-settings")
		return s, ok, true
	case "text-emphasis", "text-emphasis-style", "text-emphasis-position":
		s, ok := cssNormalizeEmphasis(name, vals)
		return s, ok, true
	case "filter", "backdrop-filter":
		s, ok := cssNormalizeFilter(vals)
		return s, ok, true
	case "fill", "stroke":
		s, ok := cssNormalizePaint(vals)
		return s, ok, true
	case "stroke-dasharray":
		s, ok := cssNormalizeDashArray(vals)
		return s, ok, true
	case "stroke-width", "stroke-dashoffset":
		// SVG's <number> (user units, px) besides <length-percentage>,
		// kept as written (it computes to px)
		if len(vals) == 1 && vals[0].isToken(tkNumber) {
			if name == "stroke-width" && vals[0].tok.num < 0 {
				return "", false, true
			}
			return cssNumberString(vals[0].tok.num), true, true
		}
		return "", false, false
	case "aspect-ratio":
		s, ok := cssNormalizeAspectRatio(vals)
		return s, ok, true
	case "text-box-edge":
		var kw []string
		for _, p := range cssSplitSeq(vals, tkWhitespace) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return "", false, true
			}
			kw = append(kw, strings.ToLower(p[0].tok.value))
		}
		if len(kw) == 0 || len(kw) > 2 {
			return "", false, true
		}
		s, ok := cssTextBoxEdge(kw)
		return s, ok, true
	}
	return "", false, false
}

// cssNormalizeAspectRatio validates aspect-ratio (auto || <ratio>) and
// serializes it as Chrome does: "auto" first, the ratio as "a / b".
func cssNormalizeAspectRatio(vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isToken(tkIdent) && cssIsWideKeyword(strings.ToLower(vals[0].tok.value)) {
		return strings.ToLower(vals[0].tok.value), true
	}
	auto := false
	var nums []string
	slash, autoAfter := false, false
	for i := range vals {
		v := &vals[i]
		switch {
		case v.isWS():
		case v.isIdent("auto"):
			if auto {
				return "", false
			}
			auto, autoAfter = true, len(nums) > 0
		case v.isDelim("/"):
			if len(nums) != 1 || slash || autoAfter {
				return "", false
			}
			slash = true
		default:
			if autoAfter || len(nums) == 2 || len(nums) == 1 && !slash {
				return "", false
			}
			s, ok := cssNumberValue(v, true, false)
			if !ok {
				return "", false
			}
			nums = append(nums, s)
		}
	}
	if slash && len(nums) != 2 {
		return "", false
	}
	switch len(nums) {
	case 0:
		if !auto {
			return "", false
		}
		return "auto", true
	case 1:
		nums = append(nums, "1")
	}
	s := nums[0] + " / " + nums[1]
	if auto {
		s = "auto " + s
	}
	return s, true
}

// cssNormalizePaint validates a <paint> (fill, stroke): none, a color, a
// url() with an optional fallback (none or a color), context-fill or
// context-stroke.
func cssNormalizePaint(vals []cssValue) (string, bool) {
	parts := cssSplitSpaces(vals)
	if len(parts) == 0 || len(parts) > 2 {
		return "", false
	}
	color := func(p []cssValue) (string, bool) {
		if len(p) != 1 {
			return "", false
		}
		if p[0].isIdent("none") {
			return "none", true
		}
		return cssColorSpecified(&p[0])
	}
	if first := parts[0]; len(first) == 1 && (first[0].isToken(tkURL) || first[0].fn && strings.EqualFold(first[0].tok.value, "url")) {
		u, ok := cssNormalizeImage(&first[0])
		if !ok {
			return "", false
		}
		if len(parts) == 1 {
			return u, true
		}
		f, ok := color(parts[1])
		if !ok {
			return "", false
		}
		return u + " " + f, true
	}
	if len(parts) != 1 {
		return "", false
	}
	if p := parts[0]; len(p) == 1 && (p[0].isIdent("context-fill") || p[0].isIdent("context-stroke")) {
		return strings.ToLower(p[0].tok.value), true
	}
	return color(parts[0])
}

// cssNormalizeDashArray validates stroke-dasharray: none, or a list of
// non-negative lengths, percentages and numbers separated by commas and/or
// spaces, serialized with commas.
func cssNormalizeDashArray(vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	var out []string
	for _, part := range cssSplitSeq(vals, tkComma) {
		items := cssSplitSpaces(cssTrimWS(part))
		if len(items) == 0 {
			return "", false
		}
		for _, it := range items {
			if len(it) != 1 {
				return "", false
			}
			v := &it[0]
			s, ok := cssNumberValue(v, true, false)
			if !ok {
				s, ok = cssLengthValue(v, true, true, false)
			}
			if !ok {
				return "", false
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, ", "), true
}

// ---------------------------------------------------------------------------
// Display

// cssParseDisplay validates a display value and returns its short form.
func cssParseDisplay(vals []cssValue) (string, bool) {
	var kws []string
	for _, p := range cssSplitSeq(vals, tkWhitespace) {
		if len(p) != 1 || !p[0].isToken(tkIdent) {
			return "", false
		}
		kws = append(kws, strings.ToLower(p[0].tok.value))
	}
	if len(kws) == 0 || len(kws) > 3 {
		return "", false
	}
	if len(kws) == 1 {
		switch k := kws[0]; k {
		case "none", "contents", "block", "inline", "inline-block", "flex", "inline-flex", "grid", "inline-grid",
			"table", "inline-table", "list-item", "flow-root", "ruby", "ruby-text", "table-row-group",
			"table-header-group", "table-footer-group", "table-row", "table-cell", "table-column-group",
			"table-column", "table-caption", "-webkit-box", "-webkit-inline-box", "math", "inline-math":
			if k == "math" {
				return "inline", true
			}
			return k, true
		case "flow":
			return "block", true
		case "-webkit-flex":
			return "flex", true
		case "-webkit-inline-flex":
			return "inline-flex", true
		case "inline-list-item":
			return "inline list-item", true
		}
		return "", false
	}
	outer, inner := "", ""
	list := false
	for _, k := range kws {
		switch k {
		case "block", "inline", "run-in":
			if outer != "" {
				return "", false
			}
			outer = k
		case "flow", "flow-root", "table", "flex", "grid", "ruby", "math":
			if inner != "" {
				return "", false
			}
			inner = k
		case "list-item":
			if list {
				return "", false
			}
			list = true
		default:
			return "", false
		}
	}
	if list && inner != "" && inner != "flow" && inner != "flow-root" {
		return "", false
	}
	if outer == "" {
		outer = "block"
		if inner == "ruby" {
			outer = "inline"
		}
	}
	if inner == "" {
		inner = "flow"
	}
	if inner == "math" {
		if outer == "block" {
			return "block", true
		}
		return "inline", true
	}
	if list {
		switch {
		case outer == "block" && inner == "flow":
			return "list-item", true
		case outer == "inline" && inner == "flow":
			return "inline list-item", true
		}
		if outer == "block" && inner == "flow-root" {
			return "flow-root list-item", true
		}
		return outer + " " + inner + " list-item", true
	}
	switch outer + " " + inner {
	case "block flow":
		return "block", true
	case "inline flow":
		return "inline", true
	case "inline flow-root":
		return "inline-block", true
	case "block flow-root":
		return "flow-root", true
	case "block table":
		return "table", true
	case "inline table":
		return "inline-table", true
	case "block flex":
		return "flex", true
	case "inline flex":
		return "inline-flex", true
	case "block grid":
		return "grid", true
	case "inline grid":
		return "inline-grid", true
	case "inline ruby":
		return "ruby", true
	case "block ruby":
		return "block ruby", true
	}
	return outer + " " + inner, true
}

// cssBlockify returns the blockified form of a display value.
func cssBlockify(d string) string {
	switch d {
	case "inline", "inline-block", "run-in", "table-row-group", "table-column", "table-column-group",
		"table-header-group", "table-footer-group", "table-row", "table-cell", "table-caption", "ruby-text",
		"ruby-base", "inline list-item":
		if d == "inline list-item" {
			return "list-item"
		}
		return "block"
	case "inline-table":
		return "table"
	case "inline-flex":
		return "flex"
	case "inline-grid":
		return "grid"
	case "-webkit-inline-box":
		return "-webkit-box"
	case "ruby":
		return "block ruby"
	case "inline flow-root list-item":
		return "flow-root list-item"
	}
	return d
}

// ---------------------------------------------------------------------------
// Number formatting

func init() {
	_ = strconv.Itoa
}
