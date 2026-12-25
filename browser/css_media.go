package browser

// Media queries (MediaList, @media, matchMedia), @supports conditions and a
// cheap @container evaluation.

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout/font"
)

// cssMediaList is a parsed media query list.
type cssMediaList struct {
	queries []*cssMQ
	obj     *js.Object
	// onChange runs after mediaText or appendMedium/deleteMedium changes
	onChange func()
}

type cssMQ struct {
	text    string // serialization ("not all" when invalid)
	invalid bool
	not     bool
	only    bool
	typ     string
	cond    *cssMCond
}

type cssMCond struct {
	op   string // "and", "or", "not", "feature", "test", "unknown"
	kids []*cssMCond
	feat *cssMFeature
	test func(c *Context) int // of "test": what cssEvalMCond returns
	text string
}

// cssCondGrammar reads the leaves of conditions: what is in parentheses,
// and functions. A condition whose leaf cannot be read is invalid.
type cssCondGrammar struct {
	parens func(children []cssValue) (*cssMCond, bool)
	fn     func(v *cssValue) (*cssMCond, bool)
}

// cssEnclosed is a condition of a future syntax: unknown.
func cssEnclosed(v *cssValue) (*cssMCond, bool) {
	return &cssMCond{op: "unknown", text: cssSerializeValues([]cssValue{*v})}, true
}

// cssMediaGrammar reads the features of media queries.
var cssMediaGrammar = cssCondGrammar{parens: func(children []cssValue) (*cssMCond, bool) {
	f, text, ok := cssParseMFeature(children, cssMRangeFeatures)
	return &cssMCond{op: "feature", feat: f, text: text}, ok
}, fn: cssEnclosed}

type cssMFeature struct {
	name   string // lowercase, without min-/max-
	prefix string // "min", "max" or ""
	value  []cssValue
	// range form: comparisons of the feature
	ranges []cssMRange
	bool   bool
}

type cssMRange struct {
	op    string // <, <=, >, >=, = (feature OP value)
	value []cssValue
}

func cssParseMediaListText(s string) *cssMediaList {
	return cssParseMediaList(cssParseComponents(s))
}

// cssParseMediaList parses a comma-separated media query list.
func cssParseMediaList(vals []cssValue) *cssMediaList {
	ml := &cssMediaList{}
	vals = cssTrimWS(vals)
	if len(vals) == 0 {
		return ml
	}
	for _, part := range cssSplitCommas(vals) {
		ml.queries = append(ml.queries, cssParseMQ(cssTrimWS(part)))
	}
	return ml
}

func (ml *cssMediaList) text() string {
	if ml == nil {
		return ""
	}
	var parts []string
	for _, q := range ml.queries {
		parts = append(parts, q.text)
	}
	return strings.Join(parts, ", ")
}

func (ml *cssMediaList) setText(s string) {
	nl := cssParseMediaListText(s)
	ml.queries = nl.queries
}

func cssInvalidMQ() *cssMQ { return &cssMQ{text: "not all", invalid: true} }

func cssIsMQKeyword(v *cssValue, kw string) bool { return v.isIdent(kw) }

func cssParseMQ(vals []cssValue) *cssMQ {
	if len(vals) == 0 {
		return cssInvalidMQ()
	}
	for i := range vals {
		if vals[i].isToken(tkSemicolon) || vals[i].block == '{' || vals[i].isToken(tkRBrace) || vals[i].isToken(tkLBrace) {
			return cssInvalidMQ()
		}
	}
	// skip whitespace into a token list
	var toks []cssValue
	for _, v := range vals {
		if !v.isWS() {
			toks = append(toks, v)
		}
	}
	q := &cssMQ{}
	i := 0
	if toks[0].isToken(tkIdent) {
		// [not|only]? <media-type> [and <condition-without-or>]?
		first := strings.ToLower(toks[0].tok.value)
		if first == "not" && len(toks) > 1 && toks[1].block == '(' {
			c, ok := cssParseMCond(toks, true)
			if !ok {
				return cssInvalidMQ()
			}
			q.cond = c
			q.text = cssRoundNumbers(c.text)
			return q
		}
		if first == "not" || first == "only" {
			if first == "not" {
				q.not = true
			} else {
				q.only = true
			}
			i++
			if i >= len(toks) || !toks[i].isToken(tkIdent) {
				return cssInvalidMQ()
			}
		}
		typ := strings.ToLower(toks[i].tok.value)
		switch typ {
		case "only", "not", "and", "or", "layer":
			return cssInvalidMQ()
		}
		q.typ = typ
		i++
		if i < len(toks) {
			if !toks[i].isIdent("and") || i+1 >= len(toks) {
				return cssInvalidMQ()
			}
			c, ok := cssParseMCond(toks[i+1:], false)
			if !ok {
				return cssInvalidMQ()
			}
			q.cond = c
		}
		var sb strings.Builder
		if q.not {
			sb.WriteString("not ")
		} else if q.only {
			sb.WriteString("only ")
		}
		sb.WriteString(q.typ)
		if q.cond != nil {
			sb.WriteString(" and " + q.cond.text)
		}
		q.text = cssRoundNumbers(sb.String())
		return q
	}
	c, ok := cssParseMCond(toks, true)
	if !ok {
		return cssInvalidMQ()
	}
	q.cond = c
	q.text = cssRoundNumbers(c.text) // the serialization: numbers as Chrome writes them
	return q
}

// cssParseMCond parses a <media-condition> from non-whitespace tokens.
func cssParseMCond(toks []cssValue, allowOr bool) (*cssMCond, bool) {
	return cssMediaGrammar.parse(toks, allowOr)
}

// parse parses a condition from non-whitespace tokens.
func (g *cssCondGrammar) parse(toks []cssValue, allowOr bool) (*cssMCond, bool) {
	if len(toks) == 0 {
		return nil, false
	}
	if toks[0].isIdent("not") {
		if len(toks) != 2 {
			return nil, false
		}
		in, ok := g.inParens(&toks[1])
		if !ok {
			return nil, false
		}
		return &cssMCond{op: "not", kids: []*cssMCond{in}, text: "not " + in.text}, true
	}
	first, ok := g.inParens(&toks[0])
	if !ok {
		return nil, false
	}
	if len(toks) == 1 {
		return first, true
	}
	op := ""
	c := &cssMCond{kids: []*cssMCond{first}}
	for i := 1; i < len(toks); i += 2 {
		if !toks[i].isToken(tkIdent) || i+1 >= len(toks) {
			return nil, false
		}
		kw := strings.ToLower(toks[i].tok.value)
		if kw != "and" && kw != "or" || kw == "or" && !allowOr {
			return nil, false
		}
		if op == "" {
			op = kw
		} else if op != kw {
			return nil, false
		}
		k, ok := g.inParens(&toks[i+1])
		if !ok {
			return nil, false
		}
		c.kids = append(c.kids, k)
	}
	c.op = op
	var parts []string
	for _, k := range c.kids {
		parts = append(parts, k.text)
	}
	c.text = strings.Join(parts, " "+op+" ")
	return c, true
}

func (g *cssCondGrammar) inParens(v *cssValue) (*cssMCond, bool) {
	if v.fn {
		return g.fn(v)
	}
	if v.block != '(' {
		return nil, false
	}
	var inner []cssValue
	for _, x := range v.children {
		if !x.isWS() {
			inner = append(inner, x)
		}
	}
	if len(inner) == 0 {
		return nil, false
	}
	// nested condition
	if inner[0].block == '(' || inner[0].isIdent("not") && len(inner) == 2 && inner[1].block == '(' || inner[0].fn {
		c, ok := g.parse(inner, true)
		if !ok {
			return &cssMCond{op: "unknown", text: "(" + cssSerializeValues(cssTrimWS(v.children)) + ")"}, true
		}
		return &cssMCond{op: c.op, kids: c.kids, feat: c.feat, test: c.test, text: "(" + c.text + ")"}, true
	}
	return g.parens(v.children)
}

var cssMRangeFeatures = map[string]bool{
	"width": true, "height": true, "aspect-ratio": true, "resolution": true, "color": true, "color-index": true,
	"monochrome": true, "device-width": true, "device-height": true, "device-aspect-ratio": true,
	"-webkit-device-pixel-ratio": true,
}

var cssMDiscreteFeatures = map[string]map[string]bool{
	"orientation":                  {"portrait": true, "landscape": true},
	"scan":                         {"interlace": true, "progressive": true},
	"grid":                         nil,
	"update":                       {"none": true, "slow": true, "fast": true},
	"overflow-block":               {"none": true, "scroll": true, "paged": true},
	"overflow-inline":              {"none": true, "scroll": true},
	"color-gamut":                  {"srgb": true, "p3": true, "rec2020": true},
	"pointer":                      {"none": true, "coarse": true, "fine": true},
	"any-pointer":                  {"none": true, "coarse": true, "fine": true},
	"hover":                        {"none": true, "hover": true},
	"any-hover":                    {"none": true, "hover": true},
	"prefers-color-scheme":         {"light": true, "dark": true},
	"prefers-reduced-motion":       {"no-preference": true, "reduce": true},
	"prefers-reduced-transparency": {"no-preference": true, "reduce": true},
	"prefers-reduced-data":         {"no-preference": true, "reduce": true},
	"prefers-contrast":             {"no-preference": true, "more": true, "less": true, "custom": true},
	"forced-colors":                {"none": true, "active": true},
	"inverted-colors":              {"none": true, "inverted": true},
	"display-mode":                 {"browser": true, "fullscreen": true, "standalone": true, "minimal-ui": true, "picture-in-picture": true, "window-controls-overlay": true},
	"scripting":                    {"none": true, "initial-only": true, "enabled": true},
	"dynamic-range":                {"standard": true, "high": true},
	"video-dynamic-range":          {"standard": true, "high": true},
	"-webkit-transform-3d":         nil,
	"device-posture":               {"continuous": true, "folded": true},
}

// cssParseMFeature parses the inside of a (media-feature).
func cssParseMFeature(children []cssValue, ranges map[string]bool) (*cssMFeature, string, bool) {
	vals := cssTrimWS(children)
	if len(vals) == 0 {
		return nil, "", false
	}
	// boolean: (name)
	if len(vals) == 1 && vals[0].isToken(tkIdent) {
		name := strings.ToLower(vals[0].tok.value)
		if !ranges[name] && cssMDiscreteFeatures[name] == nil && !cssMHasDiscrete(name) {
			return nil, "", false
		}
		return &cssMFeature{name: name, bool: true}, "(" + name + ")", true
	}
	// plain: (name: value)
	if vals[0].isToken(tkIdent) {
		rest := cssTrimWS(vals[1:])
		if len(rest) > 0 && rest[0].isToken(tkColon) {
			name := strings.ToLower(vals[0].tok.value)
			value := cssTrimWS(rest[1:])
			if len(value) == 0 {
				return nil, "", false
			}
			prefix := ""
			base := name
			if name == "-webkit-min-device-pixel-ratio" || name == "-webkit-max-device-pixel-ratio" {
				// WebKit's prefixed range: -webkit-min-device-pixel-ratio
				// is min- of -webkit-device-pixel-ratio
				prefix, base = name[8:11], "-webkit-device-pixel-ratio"
			} else if strings.HasPrefix(name, "min-") || strings.HasPrefix(name, "max-") {
				prefix, base = name[:3], name[4:]
				if !ranges[base] {
					return nil, "", false
				}
			}
			if !ranges[base] && !cssMHasDiscrete(base) {
				return nil, "", false
			}
			if !cssMValidValue(base, value, ranges) {
				return nil, "", false
			}
			f := &cssMFeature{name: base, prefix: prefix, value: value}
			return f, "(" + name + ": " + cssSerializeValues(value) + ")", true
		}
	}
	// range syntax
	return cssParseMRange(vals, ranges)
}

func cssMHasDiscrete(name string) bool {
	_, ok := cssMDiscreteFeatures[name]
	return ok
}

func cssMValidValue(name string, value []cssValue, ranges map[string]bool) bool {
	if ranges[name] {
		switch name {
		case "aspect-ratio", "device-aspect-ratio":
			_, ok := cssMRatio(value)
			return ok
		case "resolution":
			return len(value) == 1 && (value[0].isToken(tkDimension) && cssResolutionUnits[strings.ToLower(value[0].tok.value)] || value[0].isIdent("infinite"))
		case "color", "color-index", "monochrome", "-webkit-device-pixel-ratio":
			return len(value) == 1 && value[0].isToken(tkNumber)
		}
		return len(value) == 1 && (value[0].isToken(tkDimension) && cssLengthUnits[strings.ToLower(value[0].tok.value)] ||
			value[0].isToken(tkNumber) && value[0].tok.num == 0 || value[0].fn)
	}
	allowed := cssMDiscreteFeatures[name]
	if len(value) != 1 {
		return false
	}
	if allowed == nil {
		return value[0].isToken(tkNumber)
	}
	return value[0].isToken(tkIdent) && allowed[strings.ToLower(value[0].tok.value)]
}

func cssParseMRange(vals []cssValue, ranges map[string]bool) (*cssMFeature, string, bool) {
	parts, ops := cssSplitComparisons(vals)
	if len(ops) == 0 || len(ops) > 2 {
		return nil, "", false
	}
	for _, p := range parts {
		if len(p) == 0 {
			return nil, "", false
		}
	}
	isName := func(p []cssValue) bool {
		return len(p) == 1 && p[0].isToken(tkIdent) && ranges[strings.ToLower(p[0].tok.value)]
	}
	flip := map[string]string{"<": ">", "<=": ">=", ">": "<", ">=": "<=", "=": "="}
	f := &cssMFeature{}
	var text string
	if len(ops) == 1 {
		switch {
		case isName(parts[0]):
			f.name = strings.ToLower(parts[0][0].tok.value)
			f.ranges = []cssMRange{{op: ops[0], value: parts[1]}}
			text = "(" + f.name + " " + ops[0] + " " + cssSerializeValues(parts[1]) + ")"
		case isName(parts[1]):
			f.name = strings.ToLower(parts[1][0].tok.value)
			f.ranges = []cssMRange{{op: flip[ops[0]], value: parts[0]}}
			text = "(" + cssSerializeValues(parts[0]) + " " + ops[0] + " " + f.name + ")"
		default:
			return nil, "", false
		}
	} else {
		if !isName(parts[1]) || ops[0] == "=" || ops[1] == "=" || ops[0][0] != ops[1][0] {
			return nil, "", false
		}
		f.name = strings.ToLower(parts[1][0].tok.value)
		f.ranges = []cssMRange{{op: flip[ops[0]], value: parts[0]}, {op: ops[1], value: parts[2]}}
		text = "(" + cssSerializeValues(parts[0]) + " " + ops[0] + " " + f.name + " " + ops[1] + " " + cssSerializeValues(parts[2]) + ")"
	}
	for _, r := range f.ranges {
		if !cssMValidValue(f.name, r.value, ranges) {
			return nil, "", false
		}
	}
	return f, text, true
}

func cssMRatio(value []cssValue) (float64, bool) {
	var nums []float64
	for _, v := range value {
		if v.isWS() || v.isDelim("/") {
			continue
		}
		if !v.isToken(tkNumber) || v.tok.num < 0 {
			return 0, false
		}
		nums = append(nums, v.tok.num)
	}
	switch len(nums) {
	case 1:
		return nums[0], true
	case 2:
		if nums[1] == 0 {
			return math.Inf(1), true
		}
		return nums[0] / nums[1], true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Evaluation

// cssMediaMatches evaluates a media list (an empty list matches).
func (c *Context) cssMediaMatches(ml *cssMediaList) bool {
	if ml == nil || len(ml.queries) == 0 {
		return true
	}
	for _, q := range ml.queries {
		if c.cssEvalMQ(q) {
			return true
		}
	}
	return false
}

func (c *Context) cssMediaTextMatches(s string) bool {
	return c.cssMediaMatches(cssParseMediaListText(s))
}

func (c *Context) cssEvalMQ(q *cssMQ) bool {
	if q.invalid {
		return false
	}
	ok := true
	if q.typ != "" {
		ok = q.typ == "all" || q.typ == "screen"
	}
	if ok && q.cond != nil {
		ok = c.cssEvalMCond(q.cond) == 1
	}
	if q.not {
		return !ok
	}
	return ok
}

// cssEvalMCond returns 1 (true), 0 (false) or -1 (unknown).
func (c *Context) cssEvalMCond(m *cssMCond) int {
	switch m.op {
	case "unknown":
		return -1
	case "test":
		return m.test(c)
	case "feature":
		if c.cssEvalMFeature(m.feat) {
			return 1
		}
		return 0
	case "not":
		r := c.cssEvalMCond(m.kids[0])
		if r == -1 {
			return -1
		}
		return 1 - r
	case "and":
		res := 1
		for _, k := range m.kids {
			r := c.cssEvalMCond(k)
			if r == 0 {
				return 0
			}
			if r == -1 {
				res = -1
			}
		}
		return res
	case "or":
		res := 0
		for _, k := range m.kids {
			r := c.cssEvalMCond(k)
			if r == 1 {
				return 1
			}
			if r == -1 {
				res = -1
			}
		}
		return res
	}
	if len(m.kids) == 1 {
		return c.cssEvalMCond(m.kids[0])
	}
	return -1
}

// cssMLength converts the length of a media feature to px, or that of a
// container's size.
func (c *Context) cssMLength(value []cssValue) (float64, bool) {
	if len(value) != 1 {
		return 0, false
	}
	if q := c.cqEval; q != nil && q.size != nil {
		// relative to the query container's own font (css-conditional-5 §5)
		return c.cssLengthPx(q.es, &value[0], c.cssFontSize(q.es), -1)
	}
	return cssLengthIn(&value[0], c.cssMediaUnitPx)
}

// cssMediaUnitPx converts a length of a media query to px: relative ones
// are of the initial font (Media Queries 4 §1.3).
func (c *Context) cssMediaUnitPx(n float64, unit string) (float64, bool) {
	const size = 16
	unit = strings.ToLower(unit)
	if px, ok := c.cssOuterUnitPx(n, unit); ok {
		return px, true
	}
	switch strings.TrimPrefix(unit, "r") {
	case "em", "ic":
		return n * size, true
	case "ex", "cap", "ch", "lh":
		f, _ := font.Lookup(lyFamilies(cssInitial("font-family")), 400, false)
		m := f.Metrics(size)
		switch strings.TrimPrefix(unit, "r") {
		case "ex":
			return n * m.XHeight, true
		case "cap":
			return n * m.CapHeight, true
		case "lh":
			return n * m.LineHeight, true
		}
		return n * f.Advance('0', size), true
	}
	return 0, false
}

func cssMCompare(actual float64, op string, want float64) bool {
	const eps = 1e-9
	switch op {
	case "<":
		return actual < want-eps
	case "<=":
		return actual <= want+eps
	case ">":
		return actual > want+eps
	case ">=":
		return actual >= want-eps
	case "=":
		return math.Abs(actual-want) <= eps
	}
	return false
}

func (c *Context) cssMFeatureValue(name string) (float64, string) {
	if q := c.cqEval; q != nil && q.size != nil {
		// a container query: the container's size (css_container.go)
		size := q.size
		switch name {
		case "width":
			return size[0], ""
		case "height":
			return size[1], ""
		case "inline-size", "block-size":
			if (name == "inline-size") == c.cssVerticalWriting(q.es) {
				return size[1], ""
			}
			return size[0], ""
		case "aspect-ratio":
			if size[1] == 0 {
				return math.Inf(1), ""
			}
			return size[0] / size[1], ""
		case "orientation":
			if size[1] > size[0] {
				return 0, "portrait"
			}
			return 0, "landscape"
		}
		return 0, ""
	}
	var vw, vh float64
	switch name {
	case "width", "height", "aspect-ratio", "orientation", "device-width", "device-height", "device-aspect-ratio":
		vw, vh = c.viewport() // (that of a frame may take a layout of the page)
	}
	sw, sh := vw, vh
	if (name == "device-width" || name == "device-height" || name == "device-aspect-ratio") && c.page != nil {
		// the screen, as window.screen reports it
		if prof := c.page.profile(); prof.ScreenWidth > 0 && prof.ScreenHeight > 0 {
			sw, sh = float64(prof.ScreenWidth), float64(prof.ScreenHeight)
		}
	}
	switch name {
	case "width":
		return vw, ""
	case "height":
		return vh, ""
	case "device-width":
		return sw, ""
	case "device-height":
		return sh, ""
	case "aspect-ratio":
		return vw / vh, ""
	case "device-aspect-ratio":
		return sw / sh, ""
	case "resolution", "-webkit-device-pixel-ratio":
		// window.devicePixelRatio, in dppx
		if c.page != nil {
			if dpr := c.page.profile().DevicePixelRatio; dpr > 0 {
				return dpr, ""
			}
		}
		return 1, ""
	case "color":
		return 8, ""
	case "color-index", "monochrome", "grid":
		return 0, ""
	case "orientation":
		if vh > vw {
			return 0, "portrait"
		}
		return 0, "landscape"
	}
	switch name {
	case "scan":
		return 0, "progressive"
	case "update":
		return 0, "fast"
	case "overflow-block", "overflow-inline":
		return 0, "scroll"
	case "color-gamut":
		// Macs with a built-in (Retina) display report a P3 gamut.
		if c.page != nil {
			if prof := c.page.profile(); prof.UAPlatform == "macOS" && prof.DevicePixelRatio >= 2 {
				return 0, "p3"
			}
		}
		return 0, "srgb"
	case "pointer", "any-pointer":
		// a mouse on desktops, a finger on phones and tablets
		if c.page != nil && c.page.profile().Mobile {
			return 0, "coarse"
		}
		return 0, "fine"
	case "hover", "any-hover":
		if c.page != nil && c.page.profile().Mobile {
			return 0, "none"
		}
		return 0, "hover"
	case "forced-colors", "inverted-colors":
		return 0, "none"
	case "prefers-color-scheme":
		if c.page != nil && c.page.prefersDark {
			return 0, "dark"
		}
		return 0, "light"
	case "prefers-reduced-motion", "prefers-reduced-transparency", "prefers-reduced-data", "prefers-contrast":
		return 0, "no-preference"
	case "display-mode":
		if c.fullscreenElement() != nil {
			return 0, "fullscreen"
		}
		return 0, "browser"
	case "scripting":
		if !c.scripting {
			return 0, "none"
		}
		return 0, "enabled"
	case "dynamic-range", "video-dynamic-range":
		return 0, "standard"
	case "-webkit-transform-3d":
		return 1, ""
	case "device-posture":
		return 0, "continuous"
	}
	return 0, ""
}

func (c *Context) cssMNumeric(name string, value []cssValue) (float64, bool) {
	switch name {
	case "width", "height", "inline-size", "block-size", "device-width", "device-height":
		return c.cssMLength(value)
	case "aspect-ratio", "device-aspect-ratio":
		return cssMRatio(value)
	case "resolution":
		if len(value) != 1 {
			return 0, false
		}
		v := value[0]
		if v.isIdent("infinite") {
			return math.Inf(1), true
		}
		switch strings.ToLower(v.tok.value) {
		case "dppx", "x":
			return v.tok.num, true
		case "dpi":
			return v.tok.num / 96, true
		case "dpcm":
			return v.tok.num * 2.54 / 96, true
		}
		return 0, false
	}
	if len(value) == 1 && value[0].isToken(tkNumber) {
		return value[0].tok.num, true
	}
	return 0, false
}

func (c *Context) cssEvalMFeature(f *cssMFeature) bool {
	num, kw := c.cssMFeatureValue(f.name)
	if f.bool {
		switch kw {
		case "":
			return num != 0
		case "none", "no-preference":
			return false
		}
		if f.name == "prefers-color-scheme" || f.name == "orientation" || f.name == "scan" || f.name == "update" ||
			f.name == "overflow-block" || f.name == "overflow-inline" || f.name == "color-gamut" || f.name == "display-mode" ||
			f.name == "scripting" || f.name == "dynamic-range" || f.name == "video-dynamic-range" || f.name == "device-posture" {
			return true
		}
		return true
	}
	if f.ranges != nil {
		for _, r := range f.ranges {
			want, ok := c.cssMNumeric(f.name, r.value)
			if !ok || !cssMCompare(num, r.op, want) {
				return false
			}
		}
		return true
	}
	if f.name == "color-gamut" && len(f.value) == 1 {
		// a gamut matches every gamut it contains
		order := map[string]int{"srgb": 1, "p3": 2, "rec2020": 3}
		for g, n := range order {
			if f.value[0].isIdent(g) {
				return n <= order[kw]
			}
		}
		return false
	}
	if kw != "" {
		return len(f.value) == 1 && f.value[0].isIdent(kw)
	}
	want, ok := c.cssMNumeric(f.name, f.value)
	if !ok {
		return false
	}
	switch f.prefix {
	case "min":
		return cssMCompare(num, ">=", want)
	case "max":
		return cssMCompare(num, "<=", want)
	}
	return cssMCompare(num, "=", want)
}

// ---------------------------------------------------------------------------
// @supports

// cssValidSupportsCondition checks the grammar of a <supports-condition>.
func cssValidSupportsCondition(vals []cssValue) bool {
	_, ok := cssParseSupports(vals)
	return ok
}

// cssSupportsCondition evaluates a supports condition text.
func cssSupportsCondition(text string) bool {
	r, ok := cssParseSupports(cssParseComponents(text))
	return ok && r
}

// cssParseSupports parses and evaluates a <supports-condition>.
func cssParseSupports(vals []cssValue) (bool, bool) {
	var toks []cssValue
	for _, v := range vals {
		if !v.isWS() {
			toks = append(toks, v)
		}
	}
	if len(toks) == 0 {
		return false, false
	}
	if toks[0].isIdent("not") {
		if len(toks) != 2 {
			return false, false
		}
		r, ok := cssSupportsInParens(&toks[1])
		return !r, ok
	}
	res, ok := cssSupportsInParens(&toks[0])
	if !ok {
		return false, false
	}
	op := ""
	for i := 1; i < len(toks); i += 2 {
		if !toks[i].isToken(tkIdent) || i+1 >= len(toks) {
			return false, false
		}
		kw := strings.ToLower(toks[i].tok.value)
		if kw != "and" && kw != "or" || op != "" && op != kw {
			return false, false
		}
		// `and`/`or` must be followed by whitespace in the source; the
		// tokenizer would otherwise make `and(` a function
		op = kw
		r, ok := cssSupportsInParens(&toks[i+1])
		if !ok {
			return false, false
		}
		if op == "and" {
			res = res && r
		} else {
			res = res || r
		}
	}
	return res, true
}

// cssKnownAtRules are the at-rules at-rule() reports as supported, as
// Chrome 158 does: the rules, the @font-feature-values blocks and the
// @page margin rules.
var cssKnownAtRules = map[string]bool{
	"container": true, "counter-style": true, "font-face": true, "font-feature-values": true,
	"font-palette-values": true, "function": true, "import": true, "keyframes": true, "-webkit-keyframes": true,
	"layer": true, "media": true, "namespace": true, "page": true, "position-try": true, "property": true,
	"scope": true, "starting-style": true, "supports": true, "view-transition": true,
	"stylistic": true, "styleset": true, "character-variant": true, "swash": true, "ornaments": true, "annotation": true,
	"top-left-corner": true, "top-left": true, "top-center": true, "top-right": true, "top-right-corner": true,
	"bottom-left-corner": true, "bottom-left": true, "bottom-center": true, "bottom-right": true, "bottom-right-corner": true,
	"left-top": true, "left-middle": true, "left-bottom": true, "right-top": true, "right-middle": true, "right-bottom": true,
}

func cssSupportsInParens(v *cssValue) (bool, bool) {
	if v.fn {
		name := strings.ToLower(v.tok.value)
		switch name {
		case "selector":
			for _, x := range v.children {
				if x.isToken(tkComma) {
					return false, true
				}
			}
			// (the source text: serializing would drop the sign of :nth-child(3n+1))
			_, err := compileSelector(cssRawText(cssTrimWS(v.children)))
			return err == nil, true
		case "at-rule":
			// at-rule(@name): an at-rule the parser knows (Chrome's
			// CSSAtRuleID; @charset is not one)
			arg := cssTrimWS(v.children)
			return len(arg) == 1 && arg[0].isToken(tkAtKeyword) && cssKnownAtRules[strings.ToLower(arg[0].tok.value)], true
		case "font-tech", "font-format":
			arg := strings.ToLower(strings.TrimSpace(cssSerializeValues(v.children)))
			if strings.EqualFold(v.tok.value, "font-tech") {
				return fontTechs[arg], true
			}
			return fontFormats[arg], true
		}
		return false, true // general-enclosed: false
	}
	if v.block != '(' {
		return false, false
	}
	inner := cssTrimWS(v.children)
	if len(inner) == 0 {
		return false, true
	}
	// a nested condition?
	first := inner[0]
	if first.block == '(' || first.isIdent("not") || first.fn {
		if r, ok := cssParseSupports(inner); ok {
			return r, true
		}
		return false, true
	}
	// a declaration
	if first.isToken(tkIdent) {
		rest := cssTrimWS(inner[1:])
		if len(rest) > 0 && rest[0].isToken(tkColon) {
			return cssSupportsDecl(first.tok.value, cssTrimWS(rest[1:])), true
		}
	}
	return false, true
}

// cssSupportsDecl reports whether `name: value` is a supported declaration.
func cssSupportsDecl(name string, value []cssValue) bool {
	if strings.HasPrefix(name, "--") {
		elem := false
		return !cssHasSubstFn(value) || cssSubstValid(value, &elem)
	}
	name = strings.ToLower(name)
	important := false
	if n := len(value); n >= 2 && value[n-1].isIdent("important") {
		j := n - 2
		for j >= 0 && value[j].isWS() {
			j--
		}
		if j >= 0 && value[j].isDelim("!") {
			value = cssTrimWS(value[:j])
			important = true
		}
	}
	_ = important
	if len(value) == 0 {
		return false
	}
	b := &cssDeclBlock{}
	return cssBlockSet(b, name, value, false, true)
}

// ---------------------------------------------------------------------------
// @container (cheap): size queries against the viewport-sized containers are
// not evaluated; only conditions that hold for any size match.
