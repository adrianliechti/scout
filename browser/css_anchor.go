package browser

// CSS anchor positioning (css-anchor-position-1, as Chrome 158 ships it):
// the grammar and serialization of anchor-name, anchor-scope,
// position-anchor, position-area, position-try-fallbacks, position-try
// and position-visibility; anchor() and anchor-size() in lengths;
// @position-try rules; and the layout styles they map to (layout/anchor.go
// lays the boxes out).

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

var cssAnchorSideKw = map[string]layout.AnchorSide{
	"top": layout.AnchorTop, "right": layout.AnchorRight, "bottom": layout.AnchorBottom, "left": layout.AnchorLeft,
	"start": layout.AnchorStart, "end": layout.AnchorEnd, "self-start": layout.AnchorSelfStart, "self-end": layout.AnchorSelfEnd,
	"center": layout.AnchorCenter, "inside": layout.AnchorInside, "outside": layout.AnchorOutside,
}

var cssAnchorSizeKw = map[string]layout.AnchorSide{
	"width": layout.SizeWidth, "height": layout.SizeHeight, "block": layout.SizeBlock, "inline": layout.SizeInline,
	"self-block": layout.SizeSelfBlock, "self-inline": layout.SizeSelfInline,
}

func cssIsDashedIdent(v *cssValue) bool {
	return v.isToken(tkIdent) && len(v.tok.value) > 2 && strings.HasPrefix(v.tok.value, "--")
}

// cssAnchorArgs splits the arguments of anchor() or anchor-size() at
// their first comma: the anchor and side (or size), and the fallback.
func cssAnchorArgs(args []cssValue) (head, fallback []cssValue, comma bool) {
	for i := range args {
		if args[i].isToken(tkComma) {
			return cssTrimWS(args[:i]), cssTrimWS(args[i+1:]), true
		}
	}
	return cssTrimWS(args), nil, false
}

// cssIsAnchorFn reports whether v is anchor() or anchor-size().
func cssIsAnchorFn(v *cssValue) bool {
	if !v.fn {
		return false
	}
	n := strings.ToLower(v.tok.value)
	return n == "anchor" || n == "anchor-size"
}

// cssHasAnchorFn reports whether values use anchor() or anchor-size().
func cssHasAnchorFn(vals []cssValue) bool {
	for i := range vals {
		if cssIsAnchorFn(&vals[i]) || (vals[i].fn || vals[i].block != 0) && cssHasAnchorFn(vals[i].children) {
			return true
		}
	}
	return false
}

// cssAnchorAllowed returns whether a property takes anchor() (the insets)
// and anchor-size() (the insets, sizes and margins).
func cssAnchorAllowed(name string) (anchor, size bool) {
	switch name {
	case "top", "right", "bottom", "left", "inset-block-start", "inset-block-end", "inset-inline-start", "inset-inline-end":
		return true, true
	case "width", "height", "min-width", "min-height", "max-width", "max-height", "inline-size", "block-size",
		"min-inline-size", "min-block-size", "max-inline-size", "max-block-size":
		return false, true
	}
	if strings.HasPrefix(name, "margin-") {
		return false, true
	}
	return false, false
}

// cssAnchorFnOK validates anchor() or anchor-size() (§6.1, §7.1): an
// anchor name and a side (a percentage, of anchor()) or size, and a
// <length-percentage> fallback, which may use them as the property does.
func cssAnchorFnOK(v *cssValue, anchor, size bool) bool {
	name := strings.ToLower(v.tok.value)
	if name == "anchor" && !anchor || name == "anchor-size" && !size {
		return false
	}
	head, fb, comma := cssAnchorArgs(v.children)
	dashed, kw := 0, 0
	for _, p := range cssSplitSpaces(head) {
		if len(p) != 1 {
			return false
		}
		x := &p[0]
		switch {
		case cssIsDashedIdent(x):
			dashed++
		case name == "anchor" && x.isToken(tkIdent):
			if _, ok := cssAnchorSideKw[strings.ToLower(x.tok.value)]; !ok {
				return false
			}
			kw++
		case name == "anchor" && x.isToken(tkPercentage):
			kw++
		case name == "anchor" && x.fn && cssMathFunctions[strings.ToLower(x.tok.value)]:
			if c, ok := cssParseCalc(x); !ok || c.kind() != "percentage" {
				return false
			}
			kw++
		case name == "anchor-size" && x.isToken(tkIdent):
			if _, ok := cssAnchorSizeKw[strings.ToLower(x.tok.value)]; !ok {
				return false
			}
			kw++
		default:
			return false
		}
	}
	if dashed > 1 || kw > 1 || name == "anchor" && kw != 1 {
		return false
	}
	if comma {
		if len(fb) != 1 || !cssAnchorLengthOK(&fb[0], anchor, size) {
			return false
		}
	}
	return true
}

// cssAnchorLengthOK reports whether v is a <length-percentage>, its anchor
// functions allowed as anchor and size say.
func cssAnchorLengthOK(v *cssValue, anchor, size bool) bool {
	if cssIsAnchorFn(v) {
		return cssAnchorFnOK(v, anchor, size)
	}
	if v.fn && cssHasAnchorFn(v.children) {
		rep, ok := cssReplaceAnchorFns([]cssValue{*v}, anchor, size)
		if !ok {
			return false
		}
		_, ok = cssLengthValue(&rep[0], true, false, false)
		return ok
	}
	_, ok := cssLengthValue(v, true, false, false)
	return ok
}

// cssReplaceAnchorFns returns vals with their anchor functions, validated,
// replaced by 0px (to type-check the math functions around them).
func cssReplaceAnchorFns(vals []cssValue, anchor, size bool) ([]cssValue, bool) {
	out := make([]cssValue, len(vals))
	for i := range vals {
		v := vals[i]
		switch {
		case cssIsAnchorFn(&v):
			if !cssAnchorFnOK(&v, anchor, size) {
				return nil, false
			}
			v = cssValue{tok: cssTk{typ: tkDimension, num: 0, value: "px"}}
		case v.fn || v.block != 0:
			kids, ok := cssReplaceAnchorFns(v.children, anchor, size)
			if !ok {
				return nil, false
			}
			v.children = kids
		}
		out[i] = v
	}
	return out, true
}

// cssAnchorFnOf reads anchor() or anchor-size() for layout, and returns
// its fallback (nil: none).
func cssAnchorFnOf(v *cssValue) (layout.AnchorFn, []cssValue) {
	size := strings.EqualFold(v.tok.value, "anchor-size")
	fn := layout.AnchorFn{Size: size}
	if size {
		fn.Side = layout.SizeAxis
	}
	head, fb, _ := cssAnchorArgs(v.children)
	for _, p := range cssSplitSpaces(head) {
		if len(p) != 1 {
			continue
		}
		x := &p[0]
		switch {
		case cssIsDashedIdent(x):
			fn.Name = x.tok.value
		case x.isToken(tkIdent) && size:
			fn.Side = cssAnchorSizeKw[strings.ToLower(x.tok.value)]
		case x.isToken(tkIdent):
			fn.Side = cssAnchorSideKw[strings.ToLower(x.tok.value)]
		case x.isToken(tkPercentage):
			fn.Side, fn.Pct = layout.AnchorPct, x.tok.num
		case x.fn:
			if c, ok := cssParseCalc(x); ok {
				pct, _ := c.eval(func(v float64, u string) (float64, bool) { return v, u == "%" })
				fn.Side, fn.Pct = layout.AnchorPct, pct
			}
		}
	}
	return fn, fb
}

// anchorLength maps a computed length with anchor functions to a layout
// length that evaluates them when layout positions the box.
func (s *lyStyler) anchorLength(es *cssElemStyle, v string, fs float64) (layout.Length, bool) {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 || !cssHasAnchorFn(vals) {
		return layout.Length{}, false
	}
	c, expr := s.c, vals[0]
	eval := func(base float64, res func(layout.AnchorFn) (float64, bool)) (float64, bool) {
		return lyEvalAnchor(c, es, fs, &expr, base, res, 0)
	}
	return layout.Length{Anchor: &layout.AnchorExpr{Text: v + "|" + cssNumberString(fs), Eval: eval}}, true
}

// lyEvalAnchor evaluates a length that may use anchor functions: res
// answers each (nil: none answers), and a function it does not answer
// takes its fallback.
func lyEvalAnchor(c *Context, es *cssElemStyle, fs float64, v *cssValue, base float64,
	res func(layout.AnchorFn) (float64, bool), depth int) (float64, bool) {
	if depth > 16 {
		return 0, false
	}
	if cssIsAnchorFn(v) {
		fn, fb := cssAnchorFnOf(v)
		if res != nil {
			if x, ok := res(fn); ok {
				return x, true
			}
		}
		if len(fb) != 1 {
			return 0, false
		}
		return lyEvalAnchor(c, es, fs, &fb[0], base, res, depth+1)
	}
	expr := *v
	if v.fn && cssHasAnchorFn(v.children) {
		var subst func(vals []cssValue) ([]cssValue, bool)
		subst = func(vals []cssValue) ([]cssValue, bool) {
			out := make([]cssValue, len(vals))
			for i := range vals {
				x := vals[i]
				switch {
				case cssIsAnchorFn(&x):
					px, ok := lyEvalAnchor(c, es, fs, &x, base, res, depth+1)
					if !ok {
						return nil, false
					}
					x = cssValue{tok: cssTk{typ: tkDimension, num: px / c.cssZoom(es), value: "px"}}
				case x.fn || x.block != 0:
					kids, ok := subst(x.children)
					if !ok {
						return nil, false
					}
					x.children = kids
				}
				out[i] = x
			}
			return out, true
		}
		kids, ok := subst(v.children)
		if !ok {
			return 0, false
		}
		expr.children = kids
	}
	ls := &lyStyler{c: c, zoom: c.cssZoom(es)}
	l, ok := ls.lengthVal(es, &expr, fs)
	if !ok {
		return 0, false
	}
	return l.Resolve(base)
}

// ---------------------------------------------------------------------------
// position-area (§3)

// cssAreaKw is a position-area keyword: its axis and the tracks it spans
// (0-2, from the axis' start).
type cssAreaKw struct {
	axis byte // x, y, X (x-start...), Y, p (x-self-*), q (y-self-*), b(lock), i(nline), B, I (self-), g(eneric), G (self-), a (center, span-all)
	span [2]int8
}

var cssAreaKws = func() map[string]cssAreaKw {
	m := map[string]cssAreaKw{"center": {'a', [2]int8{1, 1}}, "span-all": {'a', [2]int8{0, 2}}}
	add := func(axis byte, start, end string) {
		m[start] = cssAreaKw{axis, [2]int8{0, 0}}
		m[end] = cssAreaKw{axis, [2]int8{2, 2}}
		m["span-"+start] = cssAreaKw{axis, [2]int8{0, 1}}
		m["span-"+end] = cssAreaKw{axis, [2]int8{1, 2}}
	}
	add('x', "left", "right")
	add('y', "top", "bottom")
	add('X', "x-start", "x-end")
	add('Y', "y-start", "y-end")
	add('p', "x-self-start", "x-self-end")
	add('q', "y-self-start", "y-self-end")
	add('b', "block-start", "block-end")
	add('i', "inline-start", "inline-end")
	add('B', "self-block-start", "self-block-end")
	add('I', "self-inline-start", "self-inline-end")
	add('g', "start", "end")
	add('G', "self-start", "self-end")
	return m
}()

// cssAreaPair reports which keyword of a valid pair is on the first axis
// (x, block, or the first generic one): 0 or 1; -1 if they don't pair.
func cssAreaPair(a, b cssAreaKw) int {
	first := func(k cssAreaKw) int {
		switch k.axis {
		case 'x', 'X', 'p', 'b', 'B':
			return 1
		case 'y', 'Y', 'q', 'i', 'I':
			return 2
		}
		return 0
	}
	group := func(k cssAreaKw) byte {
		switch k.axis {
		case 'x', 'y', 'X', 'Y':
			return 'x'
		case 'p', 'q':
			return 'p'
		case 'b', 'i':
			return 'b'
		case 'B', 'I':
			return 'B'
		}
		return k.axis
	}
	switch {
	case a.axis == 'a' || b.axis == 'a':
		return 0
	case (a.axis == 'g' || a.axis == 'G') && a.axis == b.axis:
		return 0
	case group(a) != group(b) || first(a) == 0 || first(b) == 0 || first(a) == first(b):
		return -1
	case first(a) == 2:
		return 1
	}
	return 0
}

// cssPositionArea validates a position-area and serializes it as Chrome
// specifies it: the x (or block) keyword first, span-all left out beside
// an axis keyword, a pair of equal ones as one.
func cssPositionArea(vals []cssValue) ([]string, bool) {
	parts := cssSplitSpaces(vals)
	if len(parts) == 0 || len(parts) > 2 {
		return nil, false
	}
	var kws []string
	for _, p := range parts {
		if len(p) != 1 || !p[0].isToken(tkIdent) {
			return nil, false
		}
		k := strings.ToLower(p[0].tok.value)
		if _, ok := cssAreaKws[k]; !ok {
			return nil, false
		}
		kws = append(kws, k)
	}
	if len(kws) == 1 {
		return kws, true
	}
	a, b := cssAreaKws[kws[0]], cssAreaKws[kws[1]]
	first := cssAreaPair(a, b)
	if first < 0 {
		return nil, false
	}
	if kws[0] == kws[1] {
		return kws[:1], true
	}
	onX := func(k cssAreaKw) bool { return strings.IndexByte("xXpbB", k.axis) >= 0 }
	switch {
	case a.axis == 'a' && b.axis == 'a', a.axis == 'g' || a.axis == 'G' || b.axis == 'g' || b.axis == 'G':
		return kws, true
	case a.axis == 'a' || b.axis == 'a':
		// span-all beside a keyword of one axis is that keyword alone;
		// center takes the other axis' place
		amb, other := kws[0], kws[1]
		ok := b
		if b.axis == 'a' {
			amb, other, ok = kws[1], kws[0], a
		}
		if amb == "span-all" {
			return []string{other}, true
		}
		if onX(ok) {
			return []string{other, amb}, true
		}
		return []string{amb, other}, true
	case first == 1:
		return []string{kws[1], kws[0]}, true
	}
	return kws, true
}

// cssPositionAreaComputed is a position-area's computed value: a pair of
// block and inline keywords takes their generic form (end start).
func cssPositionAreaComputed(v string) string {
	f := strings.Fields(v)
	if len(f) != 2 {
		return v
	}
	a, b := cssAreaKws[f[0]], cssAreaKws[f[1]]
	switch {
	case a.axis == 'b' && b.axis == 'i':
		f[0], f[1] = strings.Replace(f[0], "block-", "", 1), strings.Replace(f[1], "inline-", "", 1)
	case a.axis == 'B' && b.axis == 'I':
		f[0], f[1] = strings.Replace(f[0], "self-block-", "self-", 1), strings.Replace(f[1], "self-inline-", "self-", 1)
	default:
		return v
	}
	if f[0] == f[1] {
		return f[0]
	}
	return f[0] + " " + f[1]
}

// lyPositionArea maps a computed position-area to the layout's tracks;
// rtl and wm are the inline direction and writing mode (of the box and,
// as scout assumes, its containing block).
func lyPositionArea(v string, rtl bool, wm layout.WritingMode) *layout.PositionArea {
	f := strings.Fields(v)
	if len(f) == 0 || f[0] == "none" {
		return nil
	}
	mirror := func(s [2]int8) [2]int8 { return [2]int8{2 - s[1], 2 - s[0]} }
	ks := make([]cssAreaKw, len(f))
	for i, w := range f {
		k, ok := cssAreaKws[w]
		if !ok {
			return nil
		}
		ks[i] = k
	}
	if len(ks) == 1 {
		// one keyword: both axes for center, span-all and the generic
		// ones, else its axis and span-all on the other
		ks = append(ks, ks[0])
		if k := ks[0]; k.axis != 'a' && k.axis != 'g' && k.axis != 'G' {
			ks[1] = cssAreaKws["span-all"]
		}
	}
	// the axis each keyword is on: x or y; generic keywords and those of
	// either axis are block first, inline second; the inline axis is y in
	// vertical writing modes
	vert := wm.Vertical()
	axisOf := func(i int) byte {
		switch ks[i].axis {
		case 'x', 'X', 'p':
			return 'x'
		case 'y', 'Y', 'q':
			return 'y'
		case 'i', 'I':
			if vert {
				return 'y'
			}
			return 'x'
		case 'b', 'B':
			if vert {
				return 'x'
			}
			return 'y'
		case 'g', 'G':
			if (i == 0) != vert {
				return 'y'
			}
			return 'x'
		}
		return 0
	}
	ax := [2]byte{axisOf(0), axisOf(1)}
	other := func(a byte) byte {
		if a == 'x' {
			return 'y'
		}
		return 'x'
	}
	switch {
	case ax[0] == 0 && ax[1] == 0:
		ax = [2]byte{'y', 'x'}
	case ax[0] == 0:
		ax[0] = other(ax[1])
	case ax[1] == 0:
		ax[1] = other(ax[0])
	}
	if ax[0] == ax[1] {
		return nil
	}
	var pa layout.PositionArea
	// an axis whose start is at its right or bottom (right to left,
	// blocks flowing right to left...) mirrors the logical keywords
	far := [2]bool{
		vert && wm.FlowRL() || !vert && rtl,
		vert && rtl != (wm == layout.SidewaysLR),
	}
	for i, k := range ks {
		s := k.span
		if ax[i] == 'x' {
			if far[0] && k.axis != 'x' {
				s = mirror(s)
			}
			pa.X = s
		} else {
			if far[1] && k.axis != 'y' {
				s = mirror(s)
			}
			pa.Y = s
		}
	}
	return &pa
}

// ---------------------------------------------------------------------------
// The properties

// cssNormalizeAnchorProp validates and serializes the anchor positioning
// properties; handled is false for others.
func cssNormalizeAnchorProp(name string, vals []cssValue) (string, bool, bool) {
	idents := func() ([]string, bool) {
		var out []string
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return nil, false
			}
			out = append(out, p[0].tok.value)
		}
		return out, len(out) > 0
	}
	dashedList := func(extra ...string) (string, bool) {
		if len(vals) == 1 && vals[0].isToken(tkIdent) && slices.Contains(extra, strings.ToLower(vals[0].tok.value)) {
			return strings.ToLower(vals[0].tok.value), true
		}
		var out []string
		for _, p := range cssSplitCommas(vals) {
			p = cssTrimWS(p)
			if len(p) != 1 || !cssIsDashedIdent(&p[0]) {
				return "", false
			}
			out = append(out, p[0].tok.value)
		}
		return strings.Join(out, ", "), true
	}
	switch name {
	case "anchor-name":
		s, ok := dashedList("none")
		return s, ok, true
	case "anchor-scope":
		s, ok := dashedList("none", "all")
		return s, ok, true
	case "position-anchor":
		if len(vals) == 1 && vals[0].isToken(tkIdent) {
			k := strings.ToLower(vals[0].tok.value)
			switch {
			case k == "normal" || k == "none" || k == "auto":
				return k, true, true
			case cssIsDashedIdent(&vals[0]):
				return vals[0].tok.value, true, true
			}
		}
		return "", false, true
	case "position-area":
		if len(vals) == 1 && vals[0].isIdent("none") {
			return "none", true, true
		}
		kws, ok := cssPositionArea(vals)
		return strings.Join(kws, " "), ok, true
	case "position-try-fallbacks":
		s, ok := cssTryFallbacks(vals)
		return s, ok, true
	case "position-try":
		order := ""
		rest := vals
		if len(vals) > 0 && vals[0].isToken(tkIdent) {
			switch k := strings.ToLower(vals[0].tok.value); k {
			case "normal", "most-width", "most-height", "most-block-size", "most-inline-size":
				order, rest = k, cssTrimWS(vals[1:])
			}
		}
		s, ok := cssTryFallbacks(rest)
		if !ok {
			return "", false, true
		}
		if order != "" && order != "normal" {
			s = order + " " + s
		}
		return s, true, true
	case "position-visibility":
		kws, ok := idents()
		if !ok {
			return "", false, true
		}
		if len(kws) == 1 && strings.EqualFold(kws[0], "always") {
			return "always", true, true
		}
		seen := map[string]bool{}
		for _, k := range kws {
			k = strings.ToLower(k)
			if k == "anchors-visible" {
				k = "anchor-visible"
			}
			if k != "anchor-valid" && k != "anchor-visible" && k != "no-overflow" || seen[k] {
				return "", false, true
			}
			seen[k] = true
		}
		var out []string
		for _, k := range []string{"anchor-valid", "anchor-visible", "no-overflow"} {
			if seen[k] {
				out = append(out, k)
			}
		}
		return strings.Join(out, " "), true, true
	}
	return "", false, false
}

// cssTryTactics are the <try-tactic>s, flip-x and flip-y as Chrome reads
// them.
var cssTryTactics = map[string]bool{"flip-block": true, "flip-inline": true, "flip-start": true, "flip-x": true, "flip-y": true}

// cssTryFallbacks validates position-try-fallbacks: none, or options of
// an @position-try name and try tactics, or a position-area.
func cssTryFallbacks(vals []cssValue) (string, bool) {
	if len(vals) == 1 && vals[0].isIdent("none") {
		return "none", true
	}
	var out []string
	for _, opt := range cssSplitCommas(vals) {
		opt = cssTrimWS(opt)
		if len(opt) == 0 {
			return "", false
		}
		if kws, ok := cssPositionArea(opt); ok {
			out = append(out, strings.Join(kws, " "))
			continue
		}
		name := ""
		var tactics []string
		for _, p := range cssSplitSpaces(opt) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return "", false
			}
			k := p[0].tok.value
			switch lk := strings.ToLower(k); {
			case cssIsDashedIdent(&p[0]):
				if name != "" {
					return "", false
				}
				name = k
			case cssTryTactics[lk]:
				if slices.Contains(tactics, lk) {
					return "", false
				}
				tactics = append(tactics, lk)
			default:
				return "", false
			}
		}
		s := name
		if len(tactics) > 0 {
			s = strings.TrimSpace(s + " " + strings.Join(tactics, " "))
		}
		out = append(out, s)
	}
	return strings.Join(out, ", "), true
}

// cssPositionTryAllowed reports whether a property may be declared in a
// @position-try rule (§5.1.2): the insets, margins, sizes,
// self-alignment, position-anchor and position-area.
func cssPositionTryAllowed(name string) bool {
	switch name {
	case "top", "right", "bottom", "left", "inset", "inset-block", "inset-inline", "inset-block-start", "inset-block-end",
		"inset-inline-start", "inset-inline-end",
		"width", "height", "min-width", "min-height", "max-width", "max-height", "inline-size", "block-size",
		"min-inline-size", "min-block-size", "max-inline-size", "max-block-size",
		"align-self", "justify-self", "place-self", "position-anchor", "position-area":
		return true
	}
	return name == "margin" || strings.HasPrefix(name, "margin-")
}

// ---------------------------------------------------------------------------
// Layout styles

// anchorStyle sets the anchor positioning properties of a layout style;
// try options last, from the rest of it.
func (s *lyStyler) anchorStyle(st *layout.Style, es *cssElemStyle, n *html.Node, get func(string) string, fs float64) {
	names := func(v string) []string {
		if v == "none" || v == "" || v == "all" {
			return nil
		}
		var out []string
		for _, x := range strings.Split(v, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
		return out
	}
	st.AnchorNames = names(get("anchor-name"))
	scope := get("anchor-scope")
	st.AnchorScope, st.AnchorScopeAll = names(scope), scope == "all"
	if pa := get("position-anchor"); pa != "normal" {
		st.PositionAnchor = pa
	}
	st.PositionArea = lyPositionArea(get("position-area"), st.RTL, st.WritingMode)
	switch get("position-try-order") {
	case "most-width", "most-inline-size":
		st.TryOrder = layout.TryMostWidth
	case "most-height", "most-block-size":
		st.TryOrder = layout.TryMostHeight
	}
	st.PositionVisibility = 0
	for _, k := range strings.Fields(get("position-visibility")) {
		switch k {
		case "anchor-visible", "anchors-visible":
			st.PositionVisibility |= layout.VisAnchorVisible
		case "no-overflow":
			st.PositionVisibility |= layout.VisNoOverflow
		}
	}
	if st.Position != layout.PositionAbsolute && st.Position != layout.PositionFixed {
		// anchor-center is center for a box not positioned against
		// anchors (§4.2)
		for _, a := range []*layout.Align{&st.JustifySelf, &st.AlignSelf, &st.JustifyItems, &st.AlignItems} {
			if *a == layout.AlignAnchorCenter {
				*a = layout.AlignCenter
			}
		}
		return
	}
	fb := get("position-try-fallbacks")
	if fb == "" || fb == "none" {
		return
	}
	for _, opt := range strings.Split(fb, ",") {
		f := strings.Fields(opt)
		if len(f) == 0 {
			continue
		}
		var o layout.TryOption
		if _, ok := cssAreaKws[f[0]]; ok {
			o.Area = lyPositionArea(strings.Join(f, " "), st.RTL, st.WritingMode)
			st.PositionTry = append(st.PositionTry, o)
			continue
		}
		known := true
		for _, w := range f {
			switch w {
			case "flip-block", "flip-y":
				o.Tactics = append(o.Tactics, layout.FlipBlock)
			case "flip-inline", "flip-x":
				o.Tactics = append(o.Tactics, layout.FlipInline)
			case "flip-start":
				o.Tactics = append(o.Tactics, layout.FlipStart)
			default:
				r := s.c.cssPositionTryRule(rootOf(n), w)
				if r == nil {
					known = false // an unknown name: the option is left out
					continue
				}
				o.Style = s.tryStyle(st, es, r, fs)
			}
		}
		if known {
			st.PositionTry = append(st.PositionTry, o)
		}
	}
}

// tryStyle returns the style of an @position-try rule's option: st with
// the rule's declarations, which override the element's own (they cascade
// as a separate origin above the author's).
func (s *lyStyler) tryStyle(st *layout.Style, es *cssElemStyle, r *cssRule, fs float64) *layout.Style {
	u := *st
	u.PositionTry = nil
	rtl := st.RTL
	for _, d := range r.decls.longhands() {
		name, v := d.name, d.value
		if d.pending != nil || cssHasSubstText(v) {
			text := v
			if d.pending != nil {
				text = d.pending.text
			}
			sv, ok := s.c.cssSubstituteVars(es, text)
			if !ok {
				continue
			}
			if d.pending != nil {
				exp := cssBlockExpansion(d.pending.name)
				parts, ok := cssExpandShorthand(d.pending.name, cssParseComponents(sv))
				if !ok {
					continue
				}
				for i, l := range exp {
					if l == name {
						v = parts[i]
					}
				}
			} else {
				v = sv
			}
		}
		if p, ok := cssLogicalToPhysical[name]; ok && p != "" {
			name = s.c.cssFlowOf(es).physical(name) // (its writing mode and direction)
		}
		v = strings.TrimSpace(v)
		if cssIsWideKeyword(v) {
			continue
		}
		side := map[string]int{"top": layout.Top, "right": layout.Right, "bottom": layout.Bottom, "left": layout.Left}
		if i, ok := side[name]; ok {
			u.Inset[i] = s.length(es, v, fs)
			continue
		}
		switch {
		case strings.HasPrefix(name, "margin-"):
			if i, ok := side[strings.TrimPrefix(name, "margin-")]; ok {
				u.Margin[i] = s.length(es, v, fs)
			}
		case name == "width":
			u.Width = s.length(es, v, fs)
		case name == "height":
			u.Height = s.length(es, v, fs)
		case name == "min-width":
			u.MinWidth = s.length(es, v, fs)
		case name == "min-height":
			u.MinHeight = s.length(es, v, fs)
		case name == "max-width":
			u.MaxWidth = s.length(es, v, fs)
		case name == "max-height":
			u.MaxHeight = s.length(es, v, fs)
		case name == "align-self":
			u.AlignSelf = lyAlign(v, layout.AlignAuto)
		case name == "justify-self":
			u.JustifySelf = lyAlign(v, layout.AlignAuto)
		case name == "position-anchor":
			u.PositionAnchor = v
			if v == "normal" {
				u.PositionAnchor = ""
			}
		case name == "position-area":
			u.PositionArea = lyPositionArea(v, rtl, st.WritingMode)
		}
	}
	return &u
}

// cssPositionTryRule finds the @position-try rule of a name for an element
// of the tree root: the last one in the tree, else in the trees outside
// it.
func (c *Context) cssPositionTryRule(root *html.Node, name string) *cssRule {
	for r := root; r != nil; {
		rs := c.cssScopeFor(r).tryRules
		for i := len(rs) - 1; i >= 0; i-- {
			if rs[i].name == name {
				return rs[i]
			}
		}
		h := c.shadowHosts.get(r)
		if h == nil {
			break
		}
		r = rootOf(h)
	}
	return nil
}

// ImplicitAnchor returns an element's implicit anchor element: the
// invoker of a showing popover (popovertarget, commandfor, or the source
// of showPopover()).
func (s *lyStyler) ImplicitAnchor(n *html.Node) *html.Node {
	if st := s.c.sel.popovers.get(n); st != nil && st.showing && st.invoker != nil && s.c.isConnected(st.invoker) {
		return st.invoker
	}
	return nil
}

// cssTryComputed returns the computed value of a property of an anchor-
// positioned element that the position option its layout chose sets: as
// in Chrome, getComputedStyle reads the option's styles (the insets and
// sizes come from the layout itself). ok is false for other properties
// and elements.
func (c *Context) cssTryComputed(es *cssElemStyle, name string) (string, bool) {
	switch {
	case strings.HasPrefix(name, "margin-"), strings.HasPrefix(name, "min-"), strings.HasPrefix(name, "max-"),
		name == "position-area", name == "align-self", name == "justify-self", name == "position-anchor":
	default:
		return "", false
	}
	if es.pseudo != "" || !c.isRendered(es.n) {
		return "", false
	}
	if p := c.cssGet(es, "position"); p != "absolute" && p != "fixed" || c.cssGet(es, "position-try-fallbacks") == "none" {
		return "", false
	}
	b := c.lyBox(es.n)
	if b == nil || b.PositionTry() == 0 {
		return "", false
	}
	opts := strings.Split(c.cssGet(es, "position-try-fallbacks"), ",")
	// the options layout had: those of known @position-try rules
	var kept []string
	for _, o := range opts {
		known := true
		for _, w := range strings.Fields(o) {
			if strings.HasPrefix(w, "--") && c.cssPositionTryRule(rootOf(es.n), w) == nil {
				known = false
			}
		}
		if known {
			kept = append(kept, o)
		}
	}
	i := b.PositionTry() - 1
	if i >= len(kept) {
		return "", false
	}
	props := []string{"margin-top", "margin-right", "margin-bottom", "margin-left", "min-width", "min-height", "max-width",
		"max-height", "align-self", "justify-self", "position-area", "position-anchor"}
	vals := map[string]string{}
	for _, p := range props {
		vals[p] = c.cssGet(es, p)
	}
	f := strings.Fields(kept[i])
	if len(f) > 0 {
		if _, ok := cssAreaKws[f[0]]; ok {
			vals["position-area"] = strings.Join(f, " ")
			f = nil
		}
	}
	for _, w := range f {
		if !strings.HasPrefix(w, "--") {
			continue
		}
		r := c.cssPositionTryRule(rootOf(es.n), w)
		for _, d := range r.decls.longhands() {
			n := d.name
			if p, ok := cssLogicalToPhysical[n]; ok && p != "" {
				n = p
			}
			if _, ok := vals[n]; ok && d.pending == nil && !cssIsWideKeyword(d.value) {
				vals[n] = c.cssComputeLengths(es, d.value, false)
			}
		}
	}
	swap := func(a, b string) { vals[a], vals[b] = vals[b], vals[a] }
	words := func(v string, m map[string]string) string {
		f := strings.Fields(v)
		for i, w := range f {
			if x, ok := m[w]; ok {
				f[i] = x
			}
		}
		return strings.Join(f, " ")
	}
	flipAlign := map[string]string{"start": "end", "end": "start", "self-start": "self-end", "self-end": "self-start",
		"flex-start": "flex-end", "flex-end": "flex-start", "left": "right", "right": "left"}
	for _, w := range f {
		switch w {
		case "flip-block", "flip-y":
			swap("margin-top", "margin-bottom")
			vals["align-self"] = words(vals["align-self"], flipAlign)
			vals["position-area"] = words(vals["position-area"], map[string]string{"top": "bottom", "bottom": "top",
				"span-top": "span-bottom", "span-bottom": "span-top", "block-start": "block-end", "block-end": "block-start",
				"y-start": "y-end", "y-end": "y-start"})
		case "flip-inline", "flip-x":
			swap("margin-left", "margin-right")
			vals["justify-self"] = words(vals["justify-self"], flipAlign)
			vals["position-area"] = words(vals["position-area"], map[string]string{"left": "right", "right": "left",
				"span-left": "span-right", "span-right": "span-left", "inline-start": "inline-end", "inline-end": "inline-start",
				"x-start": "x-end", "x-end": "x-start"})
		case "flip-start":
			swap("margin-top", "margin-left")
			swap("margin-bottom", "margin-right")
			swap("min-width", "min-height")
			swap("max-width", "max-height")
			swap("align-self", "justify-self")
			vals["position-area"] = words(vals["position-area"], map[string]string{"top": "left", "left": "top",
				"bottom": "right", "right": "bottom", "span-top": "span-left", "span-left": "span-top",
				"span-bottom": "span-right", "span-right": "span-bottom"})
		}
	}
	if v, ok := vals[name]; ok {
		if name == "position-area" {
			if kws, ok := cssPositionArea(cssParseComponents(v)); ok {
				v = cssPositionAreaComputed(strings.Join(kws, " "))
			}
		}
		return v, true
	}
	return "", false
}
