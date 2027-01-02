package browser

// Computed values (getComputedStyle) from the cascade: inheritance, initial
// values, CSS-wide keywords, var() substitution and value computation.

import (
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

// cssPx formats a pixel length like Chrome (6 significant digits).
func cssPx(f float64) string { return cssNum(f) + "px" }

func cssNum(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "0"
	}
	if f == 0 {
		return "0"
	}
	a := math.Abs(f)
	var s string
	if a >= 1e6 {
		s = strconv.FormatFloat(math.Round(f), 'f', -1, 64)
	} else {
		s = strconv.FormatFloat(f, 'g', 6, 64)
		if strings.ContainsAny(s, "e") {
			s = strconv.FormatFloat(f, 'f', 6, 64)
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

// cssHasComputedStyle reports whether getComputedStyle has values for n.
func (c *Context) cssHasComputedStyle(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && c.isConnected(n)
}

// cssInheritParent returns the element a node inherits from (flat tree).
func (c *Context) cssInheritParent(n *html.Node) *html.Node {
	p := n.Parent
	if p == nil {
		return nil
	}
	if p.Type == html.ElementNode {
		if c.shadowRoots.get(p) != nil {
			if slot := c.cssAssignedSlot(n); slot != nil {
				return slot
			}
		}
		return p
	}
	if h := c.shadowHosts.get(p); h != nil {
		return h
	}
	return nil
}

func (c *Context) cssParentStyle(es *cssElemStyle) *cssElemStyle {
	if es.dropped {
		return es.parent // (values not computed before are the ones it had)
	}
	if es.pseudo != "" {
		return c.cssStyleOf(es.n, "")
	}
	p := c.cssInheritParent(es.n)
	if p == nil {
		return nil
	}
	return c.cssStyleOf(p, "")
}

// cssComputedValue is getComputedStyle(n, pseudo).getPropertyValue(name).
func (c *Context) cssComputedValue(n *html.Node, pseudo, name string) string {
	if !c.cssHasComputedStyle(n) {
		return ""
	}
	c.cssAnimCatchUp(n, false)
	st := c.cssState()
	if !st.pinned {
		// Container queries and scroll timelines read sizes from layout.
		if len(st.cq.used) == 0 {
			c.cssStyleOf(n, pseudo) // (the first may)
		}
		if len(st.cq.used) > 0 || st.anim != nil && len(st.anim.scroll) > 0 {
			c.layoutTree()
		} else {
			// Lazy computation can discover the first container unit
			// while resolving this very value. Lay out and read it
			// again if it was based on a provisional size.
			v := c.cssResolvedValue(n, pseudo, name)
			if len(st.cq.used) == 0 {
				return v
			}
			c.layoutTree()
		}
	}
	return c.cssResolvedValue(n, pseudo, name)
}

func (c *Context) cssResolvedValue(n *html.Node, pseudo, name string) string {
	if !strings.HasPrefix(name, "--") {
		name = cssCanonicalProperty(name)
		if name == "" {
			return ""
		}
	}
	es := c.cssStyleOf(n, pseudo)
	if strings.HasPrefix(name, "--") {
		v, _ := c.cssCustom(es, name)
		return v
	}
	if pseudo == "marker" {
		outside := c.cssGet(c.cssStyleOf(n, ""), "list-style-position") != "inside"
		switch {
		case name == "display" && outside:
			return "inline-block"
		case name == "display":
			return "inline"
		case name == "white-space-collapse" && outside:
			return "preserve"
		case name == "text-wrap-mode" && outside:
			return "nowrap"
		}
	}
	if (name == "color" || name == "background-color") && pseudo == "" && isTag(n, "option") {
		if bg, fg, ok := c.chosenColors(es, n); ok {
			if name == "color" {
				bg = fg
			}
			return cssRGBA{float64(bg.R), float64(bg.G), float64(bg.B), float64(bg.A) / 255}.String()
		}
	}
	if p := cssProps[name]; p != nil && p.kind == pkAny && (cssBlockShorthands[name] != nil || cssWholeShorthands[name] != nil) {
		return c.cssComputedShorthand(es, name)
	}
	if l, ok := cssLogicalToPhysical[name]; ok && l != "" {
		// a logical property's computed value is its physical twin's,
		// in the computed writing mode and direction
		name = cssFlow{c.cssGet(es, "writing-mode"), c.cssGet(es, "direction") == "rtl"}.physical(name)
	}
	v := c.cssGet(es, name)
	if v == "" {
		v = cssShorthandInitials[name]
	}
	if tv, ok := c.cssTryComputed(es, name); ok {
		v = tv // the position option layout chose (css_anchor.go)
	}
	// resolved values that differ from the computed ones
	if v == "currentcolor" {
		if p := cssProps[name]; p != nil && p.kind == pkColor {
			return c.cssGet(es, "color") // (inherited colors keep the keyword)
		}
	}
	switch name {
	case "animation-duration":
		// CSSOM resolves auto to zero only on the single default timeline.
		if strings.Contains(v, "auto") && c.cssGet(es, "animation-timeline") == "auto" {
			return strings.ReplaceAll(v, "auto", "0s")
		}
	case "text-align":
		if v == "-internal-center" {
			return "center"
		}
	case "caret-color":
		if v == "auto" {
			return c.cssGet(es, "color")
		}
	case "text-emphasis-color":
		if v == "currentcolor" {
			return c.cssGet(es, "color")
		}
	case "text-emphasis-style":
		return cssResolveEmphasisStyle(v, c.cssGet(es, "writing-mode"))
	case "letter-spacing":
		if v == "0px" {
			return "normal"
		}
	case "word-spacing":
		if v == "normal" {
			return "0px"
		}
	case "line-height":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return cssPx(f * c.cssFontSize(es))
		}
	case "stroke-width", "stroke-dashoffset":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return cssPx(f) // a bare number is user units
		}
	case "transform":
		if v == "none" && es.n != nil && es.n.Namespace == "svg" && es.pseudo == "" {
			v = c.svgTransformText(es, v)
		}
		return c.cssTransformMatrix(es, v)
	case "transform-origin", "perspective-origin":
		return c.cssResolvedOrigin(es, name, v)
	case "width", "height":
		return c.cssResolvedSize(es, name, v)
	case "margin-top", "margin-right", "margin-bottom", "margin-left",
		"padding-top", "padding-right", "padding-bottom", "padding-left":
		if strings.ContainsAny(v, "%(") || v == "auto" {
			return c.cssResolvedEdge(es, name, v)
		}
	case "top", "right", "bottom", "left":
		return c.cssResolvedInset(es, name, v)
	case "position-area":
		return cssPositionAreaComputed(v)
	case "contain-intrinsic-width", "contain-intrinsic-height":
		v = c.cssComputeLengths(es, v, true)
		if !strings.HasPrefix(v, "auto ") && c.cssGet(es, "content-visibility") == "auto" {
			v = "auto " + v // content-visibility: auto remembers its size (css-contain-2 §4)
		}
		return v
	case "grid-template-columns", "grid-template-rows":
		return c.cssResolvedTracks(es, name, v)
	case "grid-auto-flow":
		// row is the default: "row dense" is "dense" (Chrome)
		f := strings.Fields(v)
		dense, col := slices.Contains(f, "dense"), slices.Contains(f, "column")
		switch {
		case dense && col:
			return "column dense"
		case dense:
			return "dense"
		}
	case "grid-template-areas":
		if rows, ok := cssGridAreas(v); ok {
			var sb strings.Builder
			for i, r := range rows {
				if i > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(`"` + strings.Join(r, " ") + `"`)
			}
			return sb.String()
		}
	case "min-width", "min-height":
		// auto resolves to 0px except for flex and grid items (as Chrome)
		if v == "auto" && !c.cssIsFlexOrGridItem(es) {
			return "0px"
		}
	}
	return v
}

// cssIsFlexOrGridItem reports whether es is the style of a flex or grid
// item (an in-flow child of a flex or grid container).
func (c *Context) cssIsFlexOrGridItem(es *cssElemStyle) bool {
	if es.pseudo != "" && es.pseudo != "before" && es.pseudo != "after" {
		return false
	}
	switch c.cssGet(es, "position") {
	case "absolute", "fixed":
		return false
	}
	ps := es
	if es.pseudo == "" {
		ps = c.cssParentStyle(es)
	} else {
		ps = c.cssStyleOf(es.n, "")
	}
	for ps != nil && c.cssGet(ps, "display") == "contents" {
		ps = c.cssParentStyle(ps)
	}
	if ps == nil {
		return false
	}
	d := c.cssGet(ps, "display")
	return strings.Contains(d, "flex") || strings.Contains(d, "grid")
}

// cssComputedShorthand serializes a shorthand from its computed longhands.
func (c *Context) cssComputedShorthand(es *cssElemStyle, name string) string {
	get := func(l string) string { return c.cssComputedValue(es.n, es.pseudo, l) }
	switch name {
	case "transition":
		return cssComputedTransition(get)
	case "animation":
		return cssComputedAnimation(get)
	case "animation-range":
		return cssAnimationRangeText(get("animation-range-start"), get("animation-range-end"))
	}
	if longs := cssBlockShorthands[name]; longs != nil {
		vals := make([]string, len(longs))
		for i, l := range longs {
			vals[i] = c.cssComputedValue(es.n, es.pseudo, l)
		}
		if len(vals) == 4 {
			t, r, b, l := vals[0], vals[1], vals[2], vals[3]
			switch {
			case t == r && r == b && b == l:
				return t
			case t == b && r == l:
				return t + " " + r
			case r == l:
				return t + " " + r + " " + b
			}
			return strings.Join(vals, " ")
		}
		if vals[0] == vals[1] {
			return vals[0]
		}
		return vals[0] + " " + vals[1]
	}
	switch name {
	case "all":
		return "" // as Chrome
	case "border", "border-top", "border-right", "border-bottom", "border-left":
		sides := []string{"top", "right", "bottom", "left"}
		if name != "border" {
			sides = []string{strings.TrimPrefix(name, "border-")}
		}
		var first string
		for i, s := range sides {
			v := get("border-"+s+"-width") + " " + get("border-"+s+"-style") + " " + get("border-"+s+"-color")
			if i == 0 {
				first = v
			} else if v != first {
				return ""
			}
		}
		return first
	case "outline":
		return get("outline-width") + " " + get("outline-style") + " " + get("outline-color")
	case "column-rule":
		return cssJoin(get("column-rule-width"), cssUnless(get("column-rule-style"), "none"), get("column-rule-color"))
	case "flex":
		return get("flex-grow") + " " + get("flex-shrink") + " " + get("flex-basis")
	case "flex-flow":
		return get("flex-direction") + " " + get("flex-wrap")
	case "gap":
		r, cg := get("row-gap"), get("column-gap")
		if r == cg {
			return r
		}
		return r + " " + cg
	case "place-content", "place-items", "place-self":
		longs := cssWholeShorthands[name]
		a, b := get(longs[0]), get(longs[1])
		if a == b {
			return a
		}
		return a + " " + b
	case "list-style":
		return get("list-style-position") + " " + get("list-style-image") + " " + get("list-style-type")
	case "text-decoration":
		return cssComputedDecoration(get)
	case "background-position":
		x := strings.Split(get("background-position-x"), ", ")
		y := strings.Split(get("background-position-y"), ", ")
		var out []string
		for i := range x {
			yy := "0%"
			if i < len(y) {
				yy = y[i]
			}
			out = append(out, x[i]+" "+yy)
		}
		return strings.Join(out, ", ")
	case "background":
		return c.cssComputedBackground(es, get)
	case "border-radius":
		return cssComputedRadius(get)
	case "text-box":
		return cssTextBoxText(get("text-box-trim"), get("text-box-edge"))
	case "white-space":
		col, wrap := get("white-space-collapse"), get("text-wrap-mode")
		switch col + " " + wrap {
		case "collapse wrap":
			return "normal"
		case "preserve nowrap":
			return "pre"
		case "collapse nowrap":
			return "nowrap"
		case "preserve wrap":
			return "pre-wrap"
		case "preserve-breaks wrap":
			return "pre-line"
		case "break-spaces wrap":
			return "break-spaces"
		}
		return col + " " + wrap
	case "font":
		return cssComputedFont(get)
	case "font-variant":
		return cssComputedFontVariant(get)
	case "columns":
		v := cssJoin(cssUnless(get("column-width"), "auto"), cssUnless(get("column-count"), "auto"))
		if v == "" {
			v = "auto"
		}
		if h := get("column-height"); h != "auto" {
			v += " / " + h
		}
		return v
	case "container":
		if t := get("container-type"); t != "normal" {
			return get("container-name") + " / " + t
		}
		return get("container-name")
	case "text-wrap":
		mode, style := get("text-wrap-mode"), get("text-wrap-style")
		switch {
		case style == "auto":
			return mode
		case mode == "wrap":
			return style
		}
		return mode + " " + style
	case "position-try":
		return cssJoin(cssUnless(get("position-try-order"), "normal"), get("position-try-fallbacks"))
	case "font-synthesis":
		return c.fontSynthesis(es)
	case "-webkit-column-break-before", "-webkit-column-break-after", "-webkit-column-break-inside",
		"page-break-before", "page-break-after", "page-break-inside":
		_, side, _ := strings.Cut(name, "break-")
		switch v := get("break-" + side); v {
		case "page", "column":
			return "always"
		default:
			return v
		}
	case "border-block", "border-inline":
		start := cssJoin(get(name+"-start-width"), get(name+"-start-style"), get(name+"-start-color"))
		if start == cssJoin(get(name+"-end-width"), get(name+"-end-style"), get(name+"-end-color")) {
			return start
		}
		return ""
	case "-webkit-text-stroke":
		return get("-webkit-text-stroke-width") + " " + get("-webkit-text-stroke-color")
	case "overflow":
		x, y := get("overflow-x"), get("overflow-y")
		if x == y {
			return x
		}
		return x + " " + y
	case "border-image", "-webkit-border-image":
		if get("border-image-source") == "none" {
			return "none"
		}
		return cssJoinBorderImage(get("border-image-source"), get("border-image-slice"), get("border-image-width"),
			get("border-image-outset"), get("border-image-repeat"))
	case "mask":
		return cssMaskText(func(l string) string { return c.cssComputedValue(es.n, es.pseudo, l) })
	case "grid-template", "grid":
		// computed values, not the resolved track sizes (Chrome)
		cg := func(l string) string { return c.cssGet(es, l) }
		rows, cols, areas := cg("grid-template-rows"), cg("grid-template-columns"), cg("grid-template-areas")
		if name == "grid" {
			flow, ar, ac := c.cssComputedValue(es.n, es.pseudo, "grid-auto-flow"), cg("grid-auto-rows"), cg("grid-auto-columns")
			switch {
			case flow == "row" && ar == "auto" && ac == "auto":
			case areas == "none" && rows == "none" && ac == "auto" && (flow == "row" || flow == "dense"):
				f := "auto-flow"
				if flow == "dense" {
					f += " dense"
				}
				if ar != "auto" {
					f += " " + ar
				}
				return f + " / " + cols
			case areas == "none" && cols == "none" && ar == "auto" && strings.HasPrefix(flow, "column"):
				f := "auto-flow"
				if strings.HasSuffix(flow, "dense") {
					f += " dense"
				}
				if ac != "auto" {
					f += " " + ac
				}
				return rows + " / " + f
			default:
				return ""
			}
		}
		return cssGridTemplateText(rows, cols, areas)
	case "grid-area", "grid-row", "grid-column":
		longs := cssWholeShorthands[name]
		vals := make([]string, len(longs))
		for i, l := range longs {
			vals[i] = get(l)
		}
		return cssGridPlacementText(vals)
	}
	var parts []string
	for _, l := range cssLeafLonghands(name) {
		if cssProps[l] != nil {
			parts = append(parts, get(l))
		}
	}
	return strings.Join(parts, " ")
}

// cssFlowAlign renames flex-start and flex-end, kept as specified, to
// flow-start and flow-end in an alignment value.
func cssFlowAlign(v string) string {
	if !strings.Contains(v, "flex-") {
		return v
	}
	f := strings.Fields(v)
	for i, w := range f {
		switch strings.ToLower(w) {
		case "flex-start":
			f[i] = "flow-start"
		case "flex-end":
			f[i] = "flow-end"
		}
	}
	return strings.Join(f, " ")
}

// cssShorthandInitials are the values of the shorthands kept as they are
// written, where they are not.
var cssShorthandInitials = map[string]string{
	"scroll-timeline": "none", "view-timeline": "none", "marker": "none",
	"offset": "none 0px auto 0deg",
}

// cssInitial returns a property's initial computed value.
func cssInitial(prop string) string {
	if p := cssProps[prop]; p != nil {
		return p.initial
	}
	return ""
}

// cssDeclFor returns the cascaded declaration of a longhand, considering its
// logical/physical twin.
func (c *Context) cssDeclFor(es *cssElemStyle, prop string) (cssDecl, cssKey, *cssMatched, bool) {
	ex, k, m, ok := es.cascaded(prop, nil, false)
	twin := cssPhysicalToLogical[prop]
	if twin != "" {
		// the logical property mapping to prop in the element's writing
		// mode and direction (css_logical.go)
		twin = c.cssFlowOf(es).logical(prop)
	} else {
		twin = cssSurrogates[prop]
	}
	if twin != "" {
		ex2, k2, m2, ok2 := es.cascaded(twin, nil, false)
		if ok2 && (!ok || k.less(k2) || k == k2 && m2 == m && m.block.index(twin) > m.block.index(prop)) {
			return ex2, k2, m2, true
		}
	}
	return ex, k, m, ok
}

// cssGet returns the computed value of a longhand.
func (c *Context) cssGet(es *cssElemStyle, prop string) string {
	vals := es.computedVals()
	if v, ok := vals.lookup(prop); ok {
		if vals.uses != 0 {
			c.unitReads.read(vals.units[prop])
		}
		return v
	}
	if !es.begin(prop) {
		return cssInitial(prop)
	}
	reads := c.unitReads
	v := c.cssCompute(es, prop)
	es.end(prop)
	vals.store(prop, v)
	if c.unitReads != reads {
		es.ofUnits(prop, c.unitReads.since(reads))
	}
	return v
}

func (c *Context) cssInherited(es *cssElemStyle, prop string) string {
	if ps := c.cssParentStyle(es); ps != nil {
		v := c.cssGet(ps, prop)
		if info := cssProps[prop]; info != nil && !info.inherited {
			ps.vals.given = true
		}
		return v
	}
	if prop == "color" {
		// CanvasText, in the root's color scheme
		return c.cssColorIn(es, cssInitial(prop), "")
	}
	return cssInitial(prop)
}

// cssSpecified resolves the cascaded value of prop to a specified value:
// CSS-wide keywords, var() and pending shorthands are handled. It returns
// "" with inherit=true when the value is inherited.
func (c *Context) cssSpecified(es *cssElemStyle, prop string) (val string, base *url.URL, inherit bool) {
	info := cssProps[prop]
	inheritedProp := info != nil && info.inherited
	if v := es.vals; v != nil && v.props != nil && !v.props.mayDeclare(info) {
		return "", nil, inheritedProp
	}
	ex, _, m, ok := c.cssDeclFor(es, prop)
	for guard := 0; guard < 4; guard++ {
		if !ok {
			return "", nil, inheritedProp
		}
		if m != nil {
			base = m.base
		}
		v := ex.value
		if ex.pending != nil {
			sub, valid := c.cssSubstituteVars(es, ex.pending.text)
			if !valid {
				return "", nil, inheritedProp
			}
			v, valid = c.cssLonghandFromShorthand(ex.pending.name, sub, prop)
			if !valid {
				return "", nil, inheritedProp
			}
		} else if cssHasSubstText(v) {
			sub, valid := c.cssSubstituteVars(es, v)
			if !valid {
				return "", nil, inheritedProp
			}
			vals := cssTrimWS(cssParseComponents(sub))
			if len(vals) == 1 && vals[0].isToken(tkIdent) && cssIsWideKeyword(vals[0].tok.value) {
				v = strings.ToLower(vals[0].tok.value)
			} else {
				norm, valid := cssNormalizeValue(prop, vals)
				if !valid {
					return "", nil, inheritedProp
				}
				v = norm
			}
		}
		switch strings.ToLower(v) {
		case "inherit":
			return "", nil, true
		case "initial":
			if prop == "font-size" {
				return "medium", nil, false // (13px in monospace)
			}
			return cssInitial(prop), nil, false
		case "unset":
			return "", nil, inheritedProp
		case "revert":
			if m != nil && m.ua {
				return "", nil, inheritedProp
			}
			ex, _, m, ok = c.cssUADecl(es, prop)
			continue
		case "revert-layer":
			ex, _, m, ok = c.cssRevertLayer(es, prop, m)
			continue
		}
		return v, base, false
	}
	return "", nil, inheritedProp
}

// cssUADecl finds the user-agent declaration of a property.
func (c *Context) cssUADecl(es *cssElemStyle, prop string) (cssDecl, cssKey, *cssMatched, bool) {
	var best cssDecl
	var bestKey cssKey
	var bestM *cssMatched
	found := false
	for i := range es.matched {
		m := &es.matched[i]
		if !m.ua {
			continue
		}
		ex, ok := m.block.lookup(prop)
		if !ok {
			continue
		}
		k := cssKeyOf(m, ex.important)
		if !found || bestKey.less(k) {
			best, bestKey, bestM, found = ex, k, m, true
		}
	}
	return best, bestKey, bestM, found
}

type cssShorthandExpansion struct {
	value string
	parts []string
	whole [][2]string
}

// cssLonghandFromShorthand expands a shorthand after substitution. All its
// longhands can use the same expansion. Cache only the result of parsing
// the substituted text: each read still resolves the variables and records
// dependencies on the element that reads them.
func (c *Context) cssLonghandFromShorthand(shorthand, value, prop string) (string, bool) {
	st := c.cssState()
	expanded, hit := st.shorthands[shorthand]
	longs := cssBlockShorthands[shorthand]
	if !hit || expanded.value != value {
		vals := cssTrimWS(cssParseComponents(value))
		if len(vals) == 1 && vals[0].isToken(tkIdent) && cssIsWideKeyword(vals[0].tok.value) {
			return strings.ToLower(vals[0].tok.value), true
		}
		expanded = cssShorthandExpansion{value: value}
		var ok bool
		if longs != nil {
			expanded.parts, ok = cssExpandShorthand(shorthand, vals)
		} else {
			expanded.whole, ok = cssExpandWhole(shorthand, vals, nil)
		}
		if !ok {
			return "", false
		}
		if len(value) <= cssParsedMaxLen {
			if st.shorthands == nil {
				st.shorthands = make(map[string]cssShorthandExpansion)
			}
			st.shorthands[shorthand] = expanded
		}
	}
	if longs != nil {
		for i, l := range longs {
			if l == prop || cssLogicalToPhysical[l] == prop {
				return expanded.parts[i], true
			}
		}
		return "", false
	}
	for _, kv := range expanded.whole {
		if kv[0] == prop || cssLogicalToPhysical[kv[0]] == prop {
			return kv[1], true
		}
	}
	return cssInitial(prop), true
}

// ---------------------------------------------------------------------------
// Custom properties and var()

// missingBit shares the keys for absent variables across descendants.
// Fall back to the ordinary map for further names or very long ones.
func (st *cssState) missingBit(name string) uint32 {
	if bit := st.missingCustom[name]; bit != 0 {
		return bit
	}
	if len(st.missingCustom) >= 32 || len(name) > 128 {
		return 0
	}
	if st.missingCustom == nil {
		st.missingCustom = make(map[string]uint32)
	}
	bit := uint32(1) << len(st.missingCustom)
	st.missingCustom[strings.Clone(name)] = bit
	return bit
}

// cssCustom returns the computed value of a custom property.
func (c *Context) cssCustom(es *cssElemStyle, name string) (string, bool) {
	key := name
	if es.missing != 0 && es.missing&c.cssState().missingCustom[key] != 0 {
		return "", false
	}
	v, ok := es.inherited[key]
	if !ok && es.vals != nil {
		v, ok = es.vals.m[key]
	}
	if ok {
		if es.vals != nil && es.vals.uses != 0 {
			c.unitReads.read(es.vals.units[key])
		}
		if s, tainted := strings.CutPrefix(v, cssAttrCustom); tainted {
			c.cssState().attrUses++
			v = s
		}
		if v == cssInvalidCustom {
			return "", false
		}
		return v, true
	}
	st := c.cssState()
	attrUses := st.attrUses
	if !es.begin(key) {
		// a cycle: each of its properties is invalid at computed-value
		// time, whatever their fallbacks
		i := slices.Index(es.inProgress, key)
		es.cyclic = append(es.cyclic, es.inProgress[i:]...)
		return "", false
	}
	reads := c.unitReads
	defer func() {
		es.end(key)
		if c.unitReads != reads {
			es.ofUnits(key, c.unitReads.since(reads))
		}
	}()
	reg := c.cssRegisteredProperty(name)
	inherits := reg == nil || reg.inherits
	initial := func() (string, bool) {
		if reg == nil || !reg.hasInitial {
			return "", false
		}
		return c.cssRegisteredInitial(es, reg), true
	}
	ex, priority, match, found := es.cascaded(name, nil, false)
	// A substitution can return a CSS-wide keyword. Treat it just like
	// the literal keyword here, including looking up the next matching
	// declaration when it rolls back part of the cascade.
	valid, own := false, true
resolve:
	for steps := len(es.matched); found; steps-- {
		if steps == 0 {
			found = false
			break
		}
		v, valid = ex.value, true
		if cssHasSubstText(v) {
			v, valid = c.cssSubstitute(es, v, true)
		}
		if !valid {
			break
		}
		if len(v) > len("revert-layer") {
			break
		}
		switch strings.ToLower(v) {
		case "revert":
			if match == nil || match.ua {
				found = false
				continue
			}
			ex, priority, match, found = c.cssUADecl(es, name)
		case "revert-layer":
			ex, priority, match, found = c.cssRevertLayer(es, name, match)
		case "revert-rule":
			ex, priority, match, found = es.cascaded(name, &priority, false)
		default:
			break resolve
		}
	}
	inherit := !found && inherits
	if !found {
		valid = false
	} else if valid {
		switch {
		case strings.EqualFold(v, "initial"):
			valid = false
		case strings.EqualFold(v, "inherit"), strings.EqualFold(v, "unset"):
			inherit = inherits || strings.EqualFold(v, "inherit")
			valid = false
		case reg != nil:
			v, valid = c.cssRegisteredValue(es, reg, v)
			inherit = !valid && inherits
		}
	} else if reg != nil && inherits {
		inherit = true // invalid at computed-value time: as unset
	}
	if inherit {
		if ps := c.cssParentStyle(es); ps != nil {
			v, valid = c.cssCustom(ps, name)
			if !inherits {
				ps.computedVals().given = true
			}
			own = false
		}
	}
	if !valid {
		v, valid = initial()
		own = own || valid
	}
	if len(es.cyclic) > 0 && slices.Contains(es.cyclic, key) {
		if es.cyclic = slices.DeleteFunc(es.cyclic, func(p string) bool { return p == key }); own {
			valid = false
		}
	}
	// Attribute taint and unit dependencies must be replayed on a hit.
	if !own && !valid && st.attrUses == attrUses && c.unitReads == reads {
		if bit := st.missingBit(key); bit != 0 {
			es.missing |= bit
			return "", false
		}
	}
	vals := es.inherited
	switch {
	case own:
		vals = es.computedVals().extra()
	case vals == nil:
		vals = map[string]string{}
		es.inherited = vals
	}
	cached := v
	if !valid {
		v, cached = "", cssInvalidCustom
	}
	if st.attrUses != attrUses {
		cached = cssAttrCustom + cached
	}
	vals[key] = cached
	return v, valid
}

// cssRegisteredColor computes the value of a custom property registered
// as a <color>, as Chrome does: a color computes where it is declared (in
// that element's color scheme, which light-dark() and system colors
// follow), and descendants inherit the computed color; currentcolor stays
// the keyword, each element's own color.
func (c *Context) cssRegisteredColor(es *cssElemStyle, v string) string {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) != 1 {
		return v
	}
	if vals[0].isIdent("currentcolor") {
		return "currentcolor"
	}
	if _, ok := cssColorSpecified(&vals[0]); !ok {
		return v
	}
	if cssSchemeDependent(v) && c.cssColorIn(es, v, "currentcolor") == "currentcolor" {
		return "currentcolor" // light-dark(currentcolor, ...)
	}
	return c.cssColorIn(es, v, "") // (a color that reads currentcolor stays as specified)
}

// ---------------------------------------------------------------------------
// Computation

var (
	cssFontSizeKeywords = map[string]uint8{
		"xx-small": 0, "x-small": 1, "small": 2, "medium": 3, "large": 4, "x-large": 5, "xx-large": 6, "xxx-large": 7,
	}
	cssFontSizes = [...]float64{9, 10, 13, 16, 18, 24, 32, 48}
)

// noTickBoxEdge reports whether prop is a border width or padding of a
// checkbox or radio button in the platform's look, which has none
// (Blink's LayoutTheme::AdjustCheckboxStyle).
func (c *Context) noTickBoxEdge(es *cssElemStyle, prop string) bool {
	switch prop {
	case "padding-top", "padding-right", "padding-bottom", "padding-left",
		"border-top-width", "border-right-width", "border-bottom-width", "border-left-width":
	default:
		return false
	}
	t := inputType(es.n)
	return (t == "checkbox" || t == "radio") && c.cssGet(es, "appearance") != "none"
}

func (c *Context) cssRootStyle(es *cssElemStyle) *cssElemStyle {
	root := documentElement(c.ownerDocument(es.n))
	if root == nil || root == es.n && es.pseudo == "" {
		return nil
	}
	if es.dropped {
		for es.parent != nil {
			es = es.parent
		}
		return es
	}
	return c.cssStyleOf(root, "")
}

// cssFontSize returns an element's computed font size in px.
func (c *Context) cssFontSize(es *cssElemStyle) float64 {
	v := c.cssGet(es, "font-size")
	f, _ := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
	if f == 0 && v != "0px" {
		return 16
	}
	return f
}

func (c *Context) cssParentFontSize(es *cssElemStyle) float64 {
	if ps := c.cssParentStyle(es); ps != nil {
		return c.cssFontSize(ps)
	}
	return 16
}

// fontSynthesis returns which of weight, style and small-caps may be
// synthesized, or none (font-synthesis).
func (c *Context) fontSynthesis(es *cssElemStyle) string {
	v := ""
	for _, l := range [...]string{"weight", "style", "small-caps"} {
		if c.cssGet(es, "font-synthesis-"+l) != "none" {
			v = cssJoin(v, l)
		}
	}
	if v == "" {
		return "none"
	}
	return v
}

// cssFontMetric returns the x height (ex), cap height (cap), normal line
// height (lh) or the advance of "0" (ch) of es's font at size, the font
// layout uses.
func (c *Context) cssFontMetric(es *cssElemStyle, unit string, size float64) float64 {
	weight := 400
	if w, err := strconv.Atoi(c.cssGet(es, "font-weight")); err == nil {
		weight = w
	}
	fst := c.cssGet(es, "font-style")
	fams := lyFamilies(c.cssGet(es, "font-family"))
	f, _ := font.Lookup(fams, weight, fst == "italic" || strings.HasPrefix(fst, "oblique"))
	if wf := c.webFont(fams, cssLocale(c.cssGet(es, "-webkit-locale")), weight, fst, c.cssGet(es, "font-stretch"), c.fontSynthesis(es), c.fontAxesOf(es, size), fontFeatures{adjust: parseSizeAdjustment(c.cssGet(es, "font-size-adjust"))}); wf != nil {
		f = wf
	}
	// A face added to document.fonts can also replace the fallback.
	c.unitReads.font++
	switch unit {
	case "ex":
		return f.Metrics(size).XHeight
	case "cap":
		return f.Metrics(size).CapHeight
	case "lh":
		return f.Metrics(size).LineHeight
	}
	// The ch unit uses the glyph metric, before the platform's tracking.
	return f.UntrackedAdvance('0', size)
}

// cssLengthPx converts an absolute or font/viewport-relative length to px.
// pctBase < 0 leaves percentages unresolved.
func (c *Context) cssLengthPx(es *cssElemStyle, v *cssValue, fontSize float64, pctBase float64) (float64, bool) {
	return cssLengthIn(v, func(n float64, u string) (float64, bool) {
		if u = strings.ToLower(u); u == "%" {
			return n * pctBase / 100, pctBase >= 0
		}
		if px, ok := c.cssOuterUnitPx(n, u); ok {
			return px, true
		}
		// (the root's units on the root: its own font)
		fe, fs := es, fontSize
		if len(u) > 2 && u[0] == 'r' {
			u = u[1:]
			if r := c.cssRootStyle(es); r != nil {
				fe, fs = r, c.cssFontSize(r)
			} else if es.pseudo != "" || es.n != documentElement(c.ownerDocument(es.n)) {
				fs = 16
			}
		}
		switch u {
		case "em", "ic":
			return n * fs, true
		case "ex", "cap", "ch":
			return n * c.cssFontMetric(fe, u, fs), true
		case "lh":
			return n * c.cssLineHeightPx(fe, fs), true
		case "cqw", "cqi", "cqh", "cqb", "cqmin", "cqmax":
			return n * c.cssCQLength(es, u) / 100, true
		}
		return 0, false
	})
}

// cssLineHeightPx returns the used line height of es, whose font size is
// size (lh). The properties it depends on read the parent's.
func (c *Context) cssLineHeightPx(es *cssElemStyle, size float64) float64 {
	for es != nil && (slices.Contains(es.inProgress, "line-height") || slices.Contains(es.inProgress, "font-size")) {
		if es = c.cssParentStyle(es); es != nil {
			size = c.cssFontSize(es)
		}
	}
	if es == nil {
		h, _ := c.cssMediaUnitPx(1, "lh")
		return h
	}
	v := c.cssGet(es, "line-height")
	if v == "normal" {
		return c.cssFontMetric(es, "lh", size)
	}
	num, px := strings.CutSuffix(v, "px")
	h, _ := strconv.ParseFloat(num, 64)
	if !px {
		h *= size
	}
	return h
}

// cssOuterUnitPx converts a length that depends on no element to px: an
// absolute one, or one of the viewport.
func (c *Context) cssOuterUnitPx(n float64, u string) (float64, bool) {
	switch u {
	case "px":
		return n, true
	case "cm":
		return n * 96 / 2.54, true
	case "mm":
		return n * 96 / 25.4, true
	case "q":
		return n * 96 / 101.6, true
	case "in":
		return n * 96, true
	case "pt":
		return n * 96 / 72, true
	case "pc":
		return n * 16, true
	}
	if len(u) > 1 && u[0] != 'c' && strings.IndexByte(u, 'v') >= 0 { // (vw, svh, dvmin...)
		vw, vh := c.viewport()
		c.unitReads.view++
		switch strings.TrimLeft(u, "sld") {
		case "vw", "vi":
			return n * vw / 100, true
		case "vh", "vb":
			return n * vh / 100, true
		case "vmin":
			return n * math.Min(vw, vh) / 100, true
		case "vmax":
			return n * math.Max(vw, vh) / 100, true
		}
	}
	return 0, false
}

// cssLengthIn converts a length or a calculation of one to px, unit
// converting the units.
func cssLengthIn(v *cssValue, unit func(n float64, u string) (float64, bool)) (float64, bool) {
	switch {
	case v.isToken(tkNumber) && v.tok.num == 0:
		return 0, true
	case v.isToken(tkDimension):
		return unit(v.tok.num, v.tok.value)
	case v.isToken(tkPercentage):
		return unit(v.tok.num, "%")
	case v.fn:
		cl, ok := cssParseCalc(v)
		if !ok {
			return 0, false
		}
		switch cl.kind() {
		case "length", "percentage", "length-percentage":
		case "number": // calc(0)
			return 0, cl.node == nil && cl.terms[""] == 0
		default:
			return 0, false
		}
		px, ok := cl.eval(unit)
		if !ok {
			return 0, false
		}
		return cssClampCalcPx(px), true
	}
	return 0, false
}

// cssClampCalcPx clamps the result of a calculation to the range of
// lengths: NaN is 0 and infinities are the largest length (as Chrome's).
func cssClampCalcPx(px float64) float64 {
	const max = float64(math.MaxInt32) / 64
	switch {
	case math.IsNaN(px):
		return 0
	case px > max:
		return max
	case px < -max:
		return -max
	}
	return px
}

// cssCompute computes a longhand's value.
// cssSizeAlias maps the legacy names of the sizing keywords.
func cssSizeAlias(v string) string {
	switch strings.ToLower(v) {
	case "-webkit-fill-available":
		return "stretch"
	case "-webkit-min-content", "-webkit-max-content", "-webkit-fit-content":
		return strings.ToLower(v[len("-webkit-"):])
	}
	return v
}

func (c *Context) cssCompute(es *cssElemStyle, prop string) string {
	if es.pseudo == "" && isTag(es.n, "input") && c.noTickBoxEdge(es, prop) {
		return "0px"
	}
	switch prop {
	case "-webkit-border-horizontal-spacing", "-webkit-border-vertical-spacing":
		f := strings.Fields(c.cssGet(es, "border-spacing"))
		if len(f) == 0 {
			return "0px"
		}
		if prop == "-webkit-border-horizontal-spacing" {
			return f[0]
		}
		return f[len(f)-1]
	case "-webkit-text-decorations-in-effect":
		// the element's own lines and those it is under
		v := c.cssGet(es, "text-decoration-line")
		if v != "none" {
			return v
		}
		return c.cssInherited(es, prop)
	case "-webkit-writing-mode":
		return c.cssGet(es, "writing-mode") // (writing-mode's value)
	case "-webkit-text-orientation":
		if v := c.cssGet(es, "text-orientation"); v != "mixed" {
			return v
		}
		return "vertical-right" // (mixed's legacy name)
	case "direction":
		if cssTemporalInput(es) {
			// Chrome sets a date or time input in its locale's
			// direction, left to right for en-US, once its logical
			// properties have taken the cascaded one (cssFlowOf)
			return "ltr"
		}
	}
	spec, base, inherit := c.cssSpecified(es, prop)
	if inherit {
		if prop == "font-size" {
			return c.cssInheritedFontSize(es)
		}
		return c.cssInherited(es, prop)
	}
	if spec == "" {
		spec = cssInitial(prop)
		if base = nil; prop == "font-size" {
			spec = "medium"
		}
	}
	info := cssProps[prop]
	if info == nil {
		return spec
	}
	if prop == "zoom" {
		return cssComputeZoom(spec)
	}
	if len(spec) > 8 && spec[0] == '-' {
		spec = cssSizeAlias(spec)
	}
	if info.hasColors {
		spec = c.cssSchemeIn(es, spec) // light-dark() and system colors in them
	}
	switch prop {
	case "display":
		return c.cssComputeDisplay(es, spec)
	case "font-size":
		return c.cssComputeFontSize(es, spec)
	case "font-weight":
		return c.cssComputeFontWeight(es, spec)
	case "font-stretch":
		if v, ok := stretchKeywords[strings.ToLower(spec)]; ok {
			return cssNum(v) + "%"
		}
		return spec
	case "text-align-last":
		if spec == "match-parent" {
			v := c.cssInherited(es, "text-align-last")
			if v == "start" || v == "end" {
				if (c.cssInherited(es, "direction") == "rtl") == (v == "start") {
					return "right"
				}
				return "left"
			}
			return v
		}
	case "text-align":
		if spec == "match-parent" || spec == "-webkit-match-parent" {
			v := c.cssInherited(es, "text-align")
			if spec[0] == '-' && (v == "start" || v == "end") {
				if (c.cssInherited(es, "direction") == "rtl") == (v == "start") {
					return "right"
				}
				return "left"
			}
			return v
		}
	case "line-height":
		if c.cssMenuList(es) || c.cssNativeInputButton(es) {
			// Chrome locks a drop-down select's line height
			// (LayoutTheme::AdjustMenuListStyle), and that of an input
			// button in the platform's look
			return "normal"
		}
		return c.cssComputeLineHeight(es, spec)
	case "color":
		if strings.EqualFold(spec, "currentcolor") {
			return c.cssInherited(es, "color")
		}
		return c.cssColorIn(es, spec, c.cssInherited(es, "color"))
	case "position":
		if (spec == "static" || spec == "relative" || spec == "sticky") &&
			(es.pseudo == "backdrop" || es.pseudo == "" && c.inTopLayer(es.n)) {
			return "absolute" // (css-position-4 §3.2)
		}
		return spec
	case "writing-mode":
		// the SVG 1.1 values (css-writing-modes-4 §2.1)
		switch strings.ToLower(spec) {
		case "lr", "lr-tb", "rl", "rl-tb":
			return "horizontal-tb"
		case "tb", "tb-rl":
			return "vertical-rl"
		}
		return spec
	case "text-orientation":
		switch strings.ToLower(spec) {
		case "sideways-right":
			return "sideways"
		case "vertical-right": // (-webkit-text-orientation's)
			return "mixed"
		}
		return spec
	case "align-content", "align-items", "align-self", "justify-content", "justify-items", "justify-self":
		// Chrome computes the flex-* positions to their flow-* names.
		return cssFlowAlign(spec)
	case "font-variation-settings":
		return cssComputeFontVariations(spec)
	case "text-emphasis-style":
		return cssComputeEmphasisStyle(spec)
	case "text-emphasis-position":
		return cssComputeEmphasisPosition(spec)
	case "text-emphasis-color":
		// currentcolor inherits as itself: the marks take the color of
		// the text they are on (resolved by cssComputedValue and layout)
		if strings.EqualFold(spec, "currentcolor") {
			return "currentcolor"
		}
		return c.cssColorIn(es, spec, c.cssGet(es, "color"))
	case "overflow-x", "overflow-y":
		// visible and clip compute to auto and hidden when the other
		// axis is neither (css-overflow-3 §3.1)
		other := "overflow-y"
		if prop == "overflow-y" {
			other = "overflow-x"
		}
		o, _, inh := c.cssSpecified(es, other)
		if inh {
			o = c.cssInherited(es, other)
		}
		if o = strings.ToLower(o); !cssProps[other].keywords[o] {
			o = "visible"
		}
		clips := func(v string) bool { return v == "hidden" || v == "clip" }
		if v := strings.ToLower(spec); (v != "visible" || o != "visible") && !(clips(v) && clips(o)) {
			// tables may clip, but do not scroll (Chrome)
			if d := c.cssGet(es, "display"); d == "table" || d == "inline-table" {
				return "visible"
			}
		}
		if o != "visible" && o != "clip" {
			switch strings.ToLower(spec) {
			case "visible":
				return "auto"
			case "clip":
				return "hidden"
			}
		}
		return spec
	case "float":
		if c.cssGet(es, "position") == "absolute" || c.cssGet(es, "position") == "fixed" {
			return "none"
		}
		return spec
	case "width", "height":
		return c.cssComputeSize(es, prop, spec)
	case "fill", "stroke":
		// colors compute; a paint server's url() resolves, unless it is
		// a fragment of this document
		var parts []string
		for _, p := range cssSplitSeq(cssTrimWS(cssParseComponents(spec)), tkWhitespace) {
			t := cssSerializeValues(p)
			switch {
			case len(p) != 1 || p[0].isIdent("none") || p[0].isIdent("context-fill") || p[0].isIdent("context-stroke"):
			case p[0].isToken(tkURL) || p[0].fn && strings.EqualFold(p[0].tok.value, "url"):
				if !strings.HasPrefix(t, `url("#`) && !strings.HasPrefix(t, "url(#") {
					t = c.cssResolveURLs(es, t, base)
				}
			default:
				t = c.cssColorIn(es, t, c.cssGet(es, "color"))
			}
			parts = append(parts, t)
		}
		return strings.Join(parts, " ")
	case "stroke-dasharray":
		if spec == "none" {
			return spec
		}
		var parts []string
		for _, item := range strings.Split(spec, ", ") {
			if n, err := strconv.ParseFloat(item, 64); err == nil {
				parts = append(parts, cssPx(n))
				continue
			}
			parts = append(parts, c.cssComputeLengths(es, item, true))
		}
		return strings.Join(parts, ", ")
	case "opacity", "fill-opacity", "stroke-opacity", "flood-opacity", "stop-opacity", "shape-image-threshold":
		vals := cssTrimWS(cssParseComponents(spec))
		if len(vals) == 1 {
			if vals[0].isToken(tkPercentage) {
				return cssNum(math.Max(0, math.Min(1, vals[0].tok.num/100)))
			}
			if vals[0].isToken(tkNumber) {
				return cssNum(math.Max(0, math.Min(1, vals[0].tok.num)))
			}
			if vals[0].fn {
				if cl, ok := cssParseCalc(&vals[0]); ok && cl.opaque == "" {
					return cssNum(math.Max(0, math.Min(1, cl.terms[""])))
				}
			}
		}
		return spec
	case "border-top-width", "border-right-width", "border-bottom-width", "border-left-width":
		side := strings.TrimSuffix(strings.TrimPrefix(prop, "border-"), "-width")
		if s := c.cssGet(es, "border-"+side+"-style"); s == "none" || s == "hidden" {
			return "0px"
		}
	case "cursor":
		return c.cssComputeImages(es, spec, base)
	case "visibility", "pointer-events", "text-transform", "white-space-collapse", "text-wrap-mode":
		return spec
	case "content":
		if spec == "normal" && (es.pseudo == "before" || es.pseudo == "after") {
			return "none" // as Chrome computes it
		}
		return c.cssComputeContent(es, spec, base)
	case "transform":
		return c.cssComputeTransform(es, spec)
	case "filter", "backdrop-filter":
		return c.cssComputeFilter(es, spec)
	case "background-blend-mode":
		// a mode per background-image layer, the list repeated or cut
		modes := strings.Split(spec, ",")
		n := len(cssSplitCommas(cssParseComponents(c.cssGet(es, "background-image"))))
		out := make([]string, max(n, 1))
		for i := range out {
			out[i] = strings.TrimSpace(modes[i%len(modes)])
		}
		return strings.Join(out, ", ")
	case "clip-path", "shape-outside":
		if !strings.Contains(spec, "(") {
			return spec
		}
		if strings.HasPrefix(spec, "url(") || prop == "shape-outside" && (strings.Contains(spec, "gradient(") || strings.Contains(spec, "image-set(")) {
			return c.cssComputeImages(es, spec, base)
		}
		sh := cssShapeParser{c: c, es: es}
		if s, ok := sh.parse(cssTrimWS(cssParseComponents(spec)), prop == "shape-outside"); ok {
			return s
		}
		return spec
	case "object-position":
		return cssComputePosition(c.cssComputeLengths(es, spec, false))
	}
	switch info.kind {
	case pkColor:
		if strings.EqualFold(spec, "currentcolor") {
			if info.inherited {
				// inherited as the keyword: each element's own color
				// (resolved by getComputedStyle and the layout style)
				return "currentcolor"
			}
			return c.cssGet(es, "color")
		}
		if info.inherited && cssSchemeDependent(spec) && c.cssColorIn(es, spec, "currentcolor") == "currentcolor" {
			return "currentcolor" // light-dark(currentcolor, ...)
		}
		return c.cssColorIn(es, spec, c.cssGet(es, "color"))
	case pkBorderWidth:
		switch spec {
		case "thin":
			return "1px"
		case "medium":
			return "3px"
		case "thick":
			return "5px"
		}
		v := c.cssComputeLengths(es, spec, false)
		if px, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64); err == nil && strings.HasSuffix(v, "px") {
			z := c.cssZoom(es)
			return cssPx(c.lineWidth(px*z) / z)
		}
		return v
	case pkLength, pkLengths:
		return c.cssComputeLengths(es, spec, info.nonNeg)
	case pkNumber, pkInteger:
		vals := cssTrimWS(cssParseComponents(spec))
		if len(vals) == 1 && vals[0].fn {
			if cl, ok := cssParseCalc(&vals[0]); ok && cl.opaque == "" && cl.isNum {
				n := cl.terms[""]
				if info.kind == pkInteger {
					n = math.Floor(n + 0.5) // the nearest integer, ties toward +infinity
				}
				return cssNum(n)
			}
		}
		return spec
	case pkImage:
		return c.cssComputeImages(es, spec, base)
	case pkTime:
		return c.cssComputeTimes(es, spec, strings.HasSuffix(prop, "-duration"))
	}
	return c.cssComputeAny(es, prop, spec, base)
}

// cssSchemeColorProps are the properties that are not colors but have
// colors (shadows, filters, gradients): their light-dark() functions and
// system colors are resolved in the element's color scheme.
var cssSchemeColorProps = []string{
	"background-image", "mask-image", "border-image-source", "list-style-image", "shape-outside", "box-shadow",
	"text-shadow", "filter", "backdrop-filter", "scrollbar-color", "-webkit-box-reflect",
}

// cssComputeMathValue computes a math function of numbers, angles, times
// or resolutions to its canonical unit (calc(1turn) is 360deg).
func cssComputeMathValue(v *cssValue) (string, bool) {
	if !v.fn {
		return "", false
	}
	cl, ok := cssParseCalc(v)
	if !ok {
		return "", false
	}
	unit := ""
	switch cl.kind() {
	case "number":
	case "angle":
		unit = "deg"
	case "time":
		unit = "s"
	case "resolution":
		unit = "dppx"
	default:
		return "", false
	}
	x, ok := cl.eval(nil)
	if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
		return "", false
	}
	return cssNum(x) + unit, true
}

// cssComputeTimes converts time lists to seconds. Delays may be negative,
// while a duration calculated below zero clamps at computed-value time.
func (c *Context) cssComputeTimes(es *cssElemStyle, spec string, duration bool) string {
	if !strings.ContainsAny(spec, "mMS(") {
		return spec
	}
	vals := cssParseOwned(spec)
	unit := c.cssUnitsOf(es)
	changed := false
	for i := range vals {
		v := &vals[i]
		var seconds float64
		switch {
		case v.isToken(tkDimension):
			seconds = v.tok.num
			if strings.EqualFold(v.tok.value, "ms") {
				seconds /= 1000
			}
		case v.fn && cssMathFunctions[strings.ToLower(v.tok.value)]:
			cl, ok := cssParseCalc(v)
			if !ok || cl.kind() != "time" {
				continue
			}
			// A time can depend on a length, e.g. sign(1em - 10px) * 1s.
			seconds, ok = cl.eval(unit)
			if !ok {
				continue
			}
			seconds = min(seconds, cssMaxSeconds)
			if duration {
				seconds = max(0, seconds)
			} else {
				seconds = max(-cssMaxSeconds, seconds)
			}
		default:
			continue
		}
		*v = cssValue{tok: cssTk{typ: tkDelim, value: cssNum(seconds) + "s"}}
		changed = true
	}
	if !changed {
		return spec
	}
	return cssSerializeValues(vals)
}

// cssComputeLengths converts every length in a value to px. With nonNeg,
// math functions clamp to 0 (as calc() clamps to the property's range).
func (c *Context) cssComputeLengths(es *cssElemStyle, spec string, nonNeg bool) string {
	if !strings.ContainsAny(spec, "0123456789") {
		return spec // (no lengths)
	}
	vals := slices.Clone(cssParseComponents(spec))
	fs := c.cssFontSize(es)
	changed := false
	var walk func(vals []cssValue)
	walk = func(vals []cssValue) {
		for i := range vals {
			v := &vals[i]
			if v.isToken(tkDimension) && cssLengthUnits[strings.ToLower(v.tok.value)] || v.fn && cssMathFunctions[strings.ToLower(v.tok.value)] {
				if px, ok := c.cssLengthPx(es, v, fs, -1); ok {
					if nonNeg && px < 0 && v.fn {
						px = 0
					}
					*v = cssValue{tok: cssTk{typ: tkDelim, value: cssPx(px)}}
					changed = true
				} else if r, ok := c.cssComputeCalcPct(es, v, fs); ok {
					*v = cssValue{tok: cssTk{typ: tkDelim, value: r}}
					changed = true
				} else if r, ok := cssComputeMathValue(v); ok {
					*v = cssValue{tok: cssTk{typ: tkDelim, value: r}}
					changed = true
				}
			} else if v.fn && strings.EqualFold(v.tok.value, "rect") {
				v.children = slices.Clone(v.children)
				walk(v.children)
			}
		}
	}
	walk(vals)
	if !changed {
		return spec
	}
	return cssSerializeValues(vals)
}

// cssComputeCalcPct computes a calc() mixing a percentage with lengths:
// the lengths become one px term.
func (c *Context) cssComputeCalcPct(es *cssElemStyle, v *cssValue, fs float64) (string, bool) {
	return cssCalcPct(v, func(x float64, u string) (float64, bool) {
		return c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}, fs, -1)
	})
}

// cssCalcPct is cssComputeCalcPct with what converts units to px.
func cssCalcPct(v *cssValue, unit func(x float64, u string) (float64, bool)) (string, bool) {
	if !v.fn {
		return "", false
	}
	cl, ok := cssParseCalc(v)
	if !ok || cl.opaque != "" && cl.node == nil {
		return "", false
	}
	if cl.node != nil {
		switch cl.kind() {
		case "length", "percentage", "length-percentage":
		default:
			return "", false
		}
		// relative units resolve now; percentages stay for layout
		env := calcEnv{pct: -1, computed: true, unit: unit}
		n := env.simplify(cl.node)
		t, ok := n.linear()
		if !ok {
			return n.String(), true
		}
		cl = &cssCalc{terms: t}
	}
	pct, hasPct := cl.terms["%"]
	if !hasPct {
		return "", false
	}
	total := 0.0
	for u, x := range cl.terms {
		switch u {
		case "%":
		case "":
			if x != 0 {
				return "", false
			}
		default:
			px, ok := unit(x, u)
			if !ok {
				return "", false
			}
			total += px
		}
	}
	if total == 0 {
		return cssNumberString(pct) + "%", true
	}
	return (&cssCalc{terms: map[string]float64{"%": pct, "px": total}}).String(), true
}

func (c *Context) cssComputeAny(es *cssElemStyle, prop, spec string, base *url.URL) string {
	switch prop {
	case "animation-iteration-count":
		return c.cssIterationCounts(es, spec)
	case "transition-timing-function", "animation-timing-function":
		return c.cssComputeEasings(es, spec)
	}
	if strings.Contains(spec, "url(") || strings.Contains(spec, "image-set(") {
		return c.cssResolveURLs(es, spec, base)
	}
	if prop == "mask-clip" || prop == "mask-origin" {
		boxes := lySplitComma(spec)
		for i, b := range boxes {
			if n := cssOldBox[b]; n != "" {
				boxes[i] = n
			}
		}
		return strings.Join(boxes, ", ")
	}
	if prop == "border-image-slice" {
		return cssComputedBorderSlice(spec)
	}
	hasLen := false
	if len(spec) > cssMemoKeyMax {
		hasLen = cssHasRelLength(spec)
	} else {
		hasLen = cssHasRelLengthMemo.get(spec, func(s string) bool { return cssHasRelLength(s) })
	}
	if hasLen {
		computed := c.cssComputeLengths(es, spec, false)
		if prop == "animation-range-start" || prop == "animation-range-end" {
			if s, ok := cssAnimationRange(cssParseComponents(computed), prop == "animation-range-end"); ok {
				return s
			}
		}
		return computed
	}
	return spec
}

var cssHasRelLengthMemo cssMemo[string, bool]

// cssHasRelLength reports whether a value has lengths to compute: a length
// in a unit other than px (also in rect()), or a math function.
func cssHasRelLength(spec string) bool {
	vals := cssParseComponents(spec)
	hasLen := false
	var scan func(vals []cssValue)
	scan = func(vals []cssValue) {
		for i := range vals {
			v := &vals[i]
			if v.isToken(tkDimension) {
				u := strings.ToLower(v.tok.value)
				if cssLengthUnits[u] && u != "px" {
					hasLen = true
				}
			} else if v.fn && strings.EqualFold(v.tok.value, "rect") {
				scan(v.children)
			} else if v.fn && cssMathFunctions[strings.ToLower(v.tok.value)] {
				hasLen = true
			}
		}
	}
	scan(vals)
	return hasLen
}

func (c *Context) cssComputeImages(es *cssElemStyle, spec string, base *url.URL) string {
	lower := strings.ToLower(spec)
	if !strings.Contains(lower, "url(") && !strings.Contains(lower, "image-set(") && !strings.Contains(lower, "gradient(") {
		return spec
	}
	return c.cssResolveURLs(es, spec, base)
}

var cssGradientFns = map[string]bool{
	"linear-gradient": true, "repeating-linear-gradient": true, "radial-gradient": true,
	"repeating-radial-gradient": true, "conic-gradient": true, "repeating-conic-gradient": true,
}

// cssComputeGradient computes a gradient function in place: colors, lengths
// and angles computed, positions as percentages, a two-position color stop
// split in two.
func (c *Context) cssComputeGradient(es *cssElemStyle, v *cssValue) {
	name := strings.ToLower(v.tok.value)
	v.tok.value = name
	args := cssSplitCommas(v.children)
	var method string
	if len(args) > 1 {
		first, interp, ok := cssGradientHeader(args[0], v.children[len(args[0])+1:])
		if ok {
			args[0], method = first, interp
		}
	}
	// Build one list rather than a separate slice per stop. A two-position
	// stop adds one comma, a space and one more serialized stop.
	children := make([]cssValue, 0, 3*len(args))
	add := func(s string) {
		if len(children) > 0 {
			children = append(children, cssValue{tok: cssTk{typ: tkComma}}, cssSpace)
		}
		children = append(children, cssValue{tok: cssTk{typ: tkDelim, value: s}})
	}
	for i, a := range args {
		parts := cssSplitSpaces(cssTrimWS(a))
		var inline [4]string
		words := inline[:0]
		color := ""
		for _, p := range parts {
			if len(p) != 1 {
				words = append(words, cssSerializeValues(p))
				continue
			}
			x := p[0]
			if _, kw, ok := cssParseColor(&x); ok && kw == "" && !(x.isToken(tkIdent) && cssGradientKeyword(x.tok.value)) {
				color = cssColorComputed(cssSerializeValues(p), "", false) // (scheme resolved: cssSchemeIn)
				continue
			} else if ok && kw == "currentcolor" {
				color = "currentcolor"
				continue
			}
			words = append(words, c.cssGradientWord(es, x))
		}
		if i == 0 && color == "" {
			words = cssGradientPrelude(name, words)
			if method != "" {
				words = append(words, method)
			}
			if len(words) > 0 {
				add(strings.Join(words, " "))
			}
			continue
		}
		switch {
		case color == "":
			add(strings.Join(words, " "))
		case len(words) == 0:
			add(color)
		case len(words) == 2:
			add(color + " " + words[0])
			add(color + " " + words[1])
		default:
			add(color + " " + strings.Join(words, " "))
		}
	}
	v.children = children
}

func cssGradientKeyword(k string) bool {
	switch strings.ToLower(k) {
	case "to", "at", "from", "in", "circle", "ellipse", "closest-side", "closest-corner", "farthest-side",
		"farthest-corner", "left", "right", "top", "bottom", "center":
		return true
	}
	return false
}

// cssGradientWord computes one component of a gradient argument.
func (c *Context) cssGradientWord(es *cssElemStyle, x cssValue) string {
	switch {
	case x.isToken(tkIdent):
		return strings.ToLower(x.tok.value)
	case x.isToken(tkNumber) && x.tok.num == 0:
		return "0px"
	case x.isToken(tkDimension):
		u := strings.ToLower(x.tok.value)
		switch u {
		case "deg":
			return cssNum(x.tok.num) + "deg"
		case "turn":
			return cssNum(x.tok.num*360) + "deg"
		case "rad":
			return cssNum(x.tok.num*180/math.Pi) + "deg"
		case "grad":
			return cssNum(x.tok.num*0.9) + "deg"
		case "px":
			return cssPx(x.tok.num)
		}
		if f, ok := cssAbsoluteLengthPx[u]; ok {
			return cssPx(x.tok.num * f)
		}
		if cssLengthUnits[u] {
			if px, ok := c.cssLengthPx(es, &x, c.cssFontSize(es), -1); ok {
				return cssPx(px)
			}
		}
	}
	return cssSerializeValues([]cssValue{x})
}

var cssAbsoluteLengthPx = map[string]float64{"cm": 96 / 2.54, "mm": 96 / 25.4, "q": 96 / 101.6, "in": 96, "pt": 96.0 / 72, "pc": 16}

// cssGradientPrelude computes a gradient's first argument when it is not a
// color stop: "to" sides in canonical order, positions as percentages, the
// default direction left out.
func cssGradientPrelude(name string, words []string) []string {
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch w {
		case "to":
			sides := words[i+1:]
			if len(sides) == 2 && (sides[0] == "top" || sides[0] == "bottom") {
				sides = []string{sides[1], sides[0]}
			}
			if strings.Contains(name, "linear") && len(sides) == 1 && sides[0] == "bottom" {
				return out
			}
			return append(append(out, "to"), sides...)
		case "at":
			pos := cssComputePosition(strings.Join(words[i+1:], " "))
			if pos == "50% 50%" {
				return out
			}
			return append(out, "at", pos)
		}
		out = append(out, w)
	}
	if strings.Contains(name, "linear") && len(out) == 1 && out[0] == "180deg" {
		return nil
	}
	return out
}

// cssResolveURLs makes url()s absolute and quoted.
func (c *Context) cssResolveURLs(es *cssElemStyle, spec string, base *url.URL) string {
	if base == nil {
		base = c.baseURL()
	}
	vals := cssParseOwned(spec)
	var fix func(vs []cssValue)
	fix = func(vs []cssValue) {
		for i := range vs {
			v := &vs[i]
			if v.isToken(tkURL) {
				v.tok.value = cssResolveRef(base, v.tok.value)
				continue
			}
			if v.fn && (strings.EqualFold(v.tok.value, "url") || strings.EqualFold(v.tok.value, "src")) {
				args := cssTrimWS(v.children)
				if len(args) == 1 && args[0].isToken(tkString) {
					*v = cssValue{tok: cssTk{typ: tkURL, value: cssResolveRef(base, args[0].tok.value)}}
				}
				continue
			}
			if v.fn && cssGradientFns[strings.ToLower(v.tok.value)] {
				c.cssComputeGradient(es, v)
				continue
			}
			if cssIsImageSet(v) {
				cssComputeImageSet(v)
			}
			if v.fn || v.block != 0 {
				fix(v.children)
			}
		}
	}
	fix(vals)
	return cssSerializeValues(vals)
}

// cssResolveRef resolves the URL of a url(); a fragment alone references
// an element of the document, wherever the style sheet is from (CSS Values 4
// §4.5.1).
func cssResolveRef(base *url.URL, ref string) string {
	if ref == "" || ref[0] == '#' {
		return ref
	}
	u, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || base == nil {
		return ref
	}
	return base.ResolveReference(u).String()
}

func (c *Context) cssComputeFontSize(es *cssElemStyle, spec string) string {
	parent := c.cssParentFontSize(es)
	if k, ok := cssFontSizeKeywords[spec]; ok {
		es.vals.size = k + 1
		if es.vals.mono = c.cssGet(es, "font-family") == "monospace"; es.vals.mono {
			return cssPx(c.monoFontSize(k))
		}
		return cssPx(cssFontSizes[k])
	}
	switch spec {
	case "larger":
		return c.cssRelativeFontSize(es, parent*1.2)
	case "smaller":
		return c.cssRelativeFontSize(es, parent/1.2)
	case "math":
		return c.cssRelativeFontSize(es, parent)
	}
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) == 1 {
		in := es
		if v := &vals[0]; v.isToken(tkDimension) && cssOfOwnFont(v.tok.value) {
			if ps := c.cssParentStyle(es); ps != nil {
				in = ps // (ex, ch and the like: of the parent's font)
			}
		}
		if px, ok := c.cssLengthPx(in, &vals[0], parent, parent); ok {
			if v := &vals[0]; v.isToken(tkPercentage) || v.isToken(tkDimension) && cssOfOwnFont(v.tok.value) {
				return c.cssRelativeFontSize(es, math.Max(0, px))
			}
			es.vals.size, es.vals.mono = cssSizeAbsolute, c.cssGet(es, "font-family") == "monospace"
			return cssPx(math.Max(0, px)) // calc() clamps to the range
		}
	}
	return c.cssRelativeFontSize(es, parent)
}

// The size of the generic family monospace. Chrome's default size is 13px
// for it, 16px for others, and sizes that come from the default differ in
// the same way: size keywords by a table of their own, relative sizes by a
// factor where the family changes between monospace and another. A font
// size is of one of these kinds (cssVals.size): 0 relative to the default,
// cssSizeAbsolute given in lengths of its own, or 1 and up a keyword.
const cssSizeAbsolute = 255

// cssOfOwnFont reports whether a unit is relative to the element's font.
func cssOfOwnFont(unit string) bool {
	switch strings.ToLower(unit) {
	case "em", "ex", "ch", "cap", "ic", "lh":
		return true
	}
	return false
}

// cssRelativeFontSize returns a font size that depends on the parent's.
func (c *Context) cssRelativeFontSize(es *cssElemStyle, px float64) string {
	es.vals.mono = c.cssGet(es, "font-family") == "monospace"
	ps := c.cssParentStyle(es)
	if ps == nil {
		if es.vals.mono {
			px *= 13.0 / 16
		}
		return cssPx(px)
	}
	c.cssGet(ps, "font-size")
	switch pv := ps.computedVals(); {
	case pv.size == cssSizeAbsolute:
		es.vals.size = cssSizeAbsolute
	case es.vals.mono && !pv.mono:
		px *= 13.0 / 16
	case !es.vals.mono && pv.mono:
		px /= 13.0 / 16
	}
	return cssPx(px)
}

// cssInheritedFontSize returns the font size of an element that has none
// of its own.
func (c *Context) cssInheritedFontSize(es *cssElemStyle) string {
	es.vals.mono = c.cssGet(es, "font-family") == "monospace"
	size, ps := "16px", c.cssParentStyle(es)
	pv := cssVals{size: cssFontSizeKeywords["medium"] + 1}
	if ps != nil {
		size = c.cssGet(ps, "font-size")
		pv = *ps.computedVals()
	}
	es.vals.size = pv.size
	switch {
	case pv.size == cssSizeAbsolute || pv.mono == es.vals.mono:
		return size
	case pv.size > 0 && es.vals.mono:
		return cssPx(c.monoFontSize(pv.size - 1))
	case pv.size > 0:
		return cssPx(cssFontSizes[pv.size-1])
	}
	px, _ := strconv.ParseFloat(strings.TrimSuffix(size, "px"), 64)
	if es.vals.mono {
		return cssPx(px * 13 / 16)
	}
	return cssPx(px * 16 / 13)
}

// monoFontSize returns the monospace size of a keyword.
func (c *Context) monoFontSize(keyword uint8) float64 {
	if c.quirksMode() {
		return [...]float64{9, 9, 10, 13, 16, 20, 26, 40}[keyword]
	}
	return [...]float64{9, 10, 12, 13, 16, 20, 26, 39}[keyword]
}

func (c *Context) cssComputeFontWeight(es *cssElemStyle, spec string) string {
	switch spec {
	case "normal":
		return "400"
	case "bold":
		return "700"
	case "bolder", "lighter":
		p := 400.0
		if ps := c.cssParentStyle(es); ps != nil {
			p, _ = strconv.ParseFloat(c.cssGet(ps, "font-weight"), 64)
		}
		if spec == "bolder" {
			switch {
			case p < 350:
				return "400"
			case p < 550:
				return "700"
			case p < 900:
				return "900"
			}
			return cssNum(p)
		}
		switch {
		case p < 100:
			return cssNum(p)
		case p < 550:
			return "100"
		case p < 750:
			return "400"
		}
		return "700"
	}
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) == 1 && vals[0].fn {
		if cl, ok := cssParseCalc(&vals[0]); ok && cl.isNum {
			return cssNum(math.Max(1, math.Min(1000, cl.terms[""])))
		}
	}
	return spec
}

func (c *Context) cssComputeLineHeight(es *cssElemStyle, spec string) string {
	if spec == "normal" {
		return spec
	}
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) != 1 {
		return spec
	}
	fs := c.cssFontSize(es)
	// a number computes to itself (children scale it by their font size)
	if vals[0].isToken(tkNumber) {
		return cssNum(vals[0].tok.num)
	}
	if px, ok := c.cssLengthPx(es, &vals[0], fs, fs); ok {
		return cssPx(px)
	}
	if vals[0].fn {
		if cl, ok := cssParseCalc(&vals[0]); ok && cl.isNum {
			return cssNum(cl.terms[""])
		}
	}
	return spec
}

// cssComputeSize returns width/height: the layout size for rendered
// elements whose size isn't a definite length.
func (c *Context) cssComputeSize(es *cssElemStyle, prop, spec string) string {
	if es.pseudo != "" {
		if spec == "auto" {
			return "auto"
		}
		return c.cssComputeLengths(es, spec, true)
	}
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) == 1 {
		if px, ok := c.cssLengthPx(es, &vals[0], c.cssFontSize(es), -1); ok {
			return cssPx(math.Max(0, px)) // calc() clamps to the range
		}
	}
	return c.cssComputeLengths(es, spec, true)
}

// styleBox returns the box of the element or pseudo-element es is the style
// of, nil when it is not rendered.
func (c *Context) styleBox(es *cssElemStyle) *layout.Box {
	if !c.isRendered(es.n) {
		return nil
	}
	switch es.pseudo {
	case "":
		return c.lyBox(es.n)
	case "before", "after", fileButton:
		return c.layoutTree().PseudoBox(es.n, es.pseudo)
	}
	return nil
}

// cssResolvedSize is the resolved value of width or height
// (getComputedStyle): the used size of a rendered box, and as in Chrome
// the computed value for inline boxes.
func (c *Context) cssResolvedSize(es *cssElemStyle, prop, computed string) string {
	if es.pseudo == "backdrop" && c.inTopLayer(es.n) && c.isRendered(es.n) {
		if b := c.layoutTree().Backdrop(es.n); b != nil {
			if r := b.ContentBox(); prop == "width" {
				return cssPx(r.W / c.cssZoom(es))
			} else {
				return cssPx(r.H / c.cssZoom(es))
			}
		}
	}
	if !c.isRendered(es.n) {
		return computed
	}
	disp := c.cssGet(es, "display")
	if disp == "none" || disp == "contents" {
		return computed
	}
	b := c.styleBox(es)
	if es.pseudo != "" && b == nil {
		return computed
	}
	if es.n.Namespace == "svg" && b == nil {
		// A rect's percentages resolve in its own SVG viewport, before
		// viewBox scaling or transforms. A zero width still has a used
		// height, even though the rectangle has no bounding box.
		if es.n.Data == "rect" && strings.ContainsAny(computed, "%(") {
			if p, _ := c.svgPart(es.n); p != nil && p.Laid && p.Shown {
				base, h := p.Viewport()
				if prop == "height" {
					base = h
				}
				vals := cssTrimWS(cssParseComponents(computed))
				if len(vals) == 1 {
					if px, ok := c.cssLengthPx(es, &vals[0], c.cssFontSize(es), base); ok {
						return cssPx(math.Max(0, px))
					}
				}
			}
		}
		return computed
	}
	if es.n.Namespace == "svg" && es.n.Data == "foreignObject" {
		if prop == "width" {
			return cssPx(b.W / c.cssZoom(es))
		}
		return cssPx(b.H / c.cssZoom(es))
	}
	if b == nil {
		return "auto"
	}
	if b.IsInline() && !b.IsReplaced() {
		return computed
	}
	r := b.ContentBox()
	if c.cssGet(es, "box-sizing") == "border-box" {
		r = b.BorderBox()
	}
	if prop == "width" {
		return cssPx(r.W / c.cssZoom(es))
	}
	return cssPx(math.Max(0, r.H+b.UsedHeight()-b.H) / c.cssZoom(es))
}

// cssResolvedOrigin is the resolved value of transform-origin or
// perspective-origin (getComputedStyle): px from the corner of the box they
// refer to, once there is one.
func (c *Context) cssResolvedOrigin(es *cssElemStyle, prop, computed string) string {
	f := lyFields(computed)
	if len(f) > 1 && (f[0] == "top" || f[0] == "bottom" || f[1] == "left" || f[1] == "right") {
		f[0], f[1] = f[1], f[0]
	}
	s := &lyStyler{c: c, zoom: 1}
	fs := c.cssFontSize(es)
	at := func(i int) layout.Length {
		if i >= len(f) {
			return layout.Pct(50)
		}
		return s.position(es, f[i], fs)
	}
	x, y, z := at(0), at(1), ""
	inSVG := prop == "transform-origin" && es.pseudo == "" && es.n.Namespace == "svg" && !svgOutermost(es.n)
	if inSVG {
		if _, _, _, set := c.cssDeclFor(es, prop); !set {
			x, y = layout.Px(0), layout.Px(0)
		}
	}
	if len(f) > 2 && f[2] != "0px" && f[2] != "0" {
		z = " " + c.cssComputeLengths(es, f[2], false)
	}
	if len(f) == 1 && (f[0] == "top" || f[0] == "bottom") {
		x, y = layout.Pct(50), s.position(es, f[0], fs)
	}
	if c.isRendered(es.n) {
		w, h, ok := 0.0, 0.0, false
		if es.pseudo == "" && es.n.Namespace == "svg" && !svgOutermost(es.n) && !inSVG {
			ok = true // (perspective-origin: of no box)
		} else if inSVG {
			if p, _ := c.svgPart(es.n); p != nil {
				w, h = p.Viewport()
				if box := c.cssGet(es, "transform-box"); box == "fill-box" || box == "content-box" {
					r := p.Box()
					w, h = r.W, r.H
				}
				ok = true
			}
		} else if b := c.styleBox(es); b != nil {
			if ok = true; !b.IsInline() || b.IsReplaced() {
				r := b.BorderBox()
				if prop == "transform-origin" && c.cssGet(es, "transform-box") == "content-box" {
					r = b.ContentBox()
				}
				zoom := c.cssZoom(es)
				w, h = r.W/zoom, r.H/zoom
			}
		}
		if ok {
			return cssPx(x.Or(w, 0)) + " " + cssPx(y.Or(h, 0)) + z
		}
	}
	text := func(l layout.Length) string {
		switch {
		case l.Calc != nil:
			return l.Calc.Text
		case l.Px == 0 && l.Pct != 0 || l.ZeroPct:
			return cssNum(l.Pct) + "%"
		case l.Pct == 0:
			return cssPx(l.Px)
		}
		return "calc(" + cssNum(l.Pct) + "% + " + cssPx(l.Px) + ")"
	}
	return text(x) + " " + text(y) + z
}

// cssResolvedEdge is the resolved value of a margin or padding that
// depends on a percentage (getComputedStyle): the used value of a rendered
// box that is not inline, as in Chrome.
func (c *Context) cssResolvedEdge(es *cssElemStyle, prop, computed string) string {
	if d := c.cssGet(es, "display"); d == "none" || d == "contents" {
		return computed
	}
	b := c.styleBox(es)
	if b == nil || b.IsInline() && !b.IsReplaced() {
		return computed
	}
	if prop == "margin-right" && strings.Contains(computed, "%") && b.Parent != nil {
		switch c.cssGet(es, "position") {
		case "absolute", "fixed":
		default:
			// not what is left of the containing block's width
			return cssPx(b.Style.Margin[layout.Right].Or(b.Parent.ContentBox().W, 0) / c.cssZoom(es))
		}
	}
	side := layout.Top
	switch {
	case strings.HasSuffix(prop, "right"):
		side = layout.Right
	case strings.HasSuffix(prop, "bottom"):
		side = layout.Bottom
	case strings.HasSuffix(prop, "left"):
		side = layout.Left
	}
	if strings.HasPrefix(prop, "margin") {
		return cssPx(b.Margin[side] / c.cssZoom(es))
	}
	return cssPx(b.Padding[side] / c.cssZoom(es))
}

// cssResolvedInset is the resolved value of top, right, bottom or left
// (getComputedStyle): the used value for a relatively, absolutely or fixed
// positioned box, as in Chrome (sticky ones keep the computed value). When
// neither it nor its opposite is auto that is the length given, if the box
// is of another size.
func (c *Context) cssResolvedInset(es *cssElemStyle, prop, computed string) string {
	switch c.cssGet(es, "position") {
	case "relative", "absolute", "fixed":
	default:
		return computed
	}
	if d := c.cssGet(es, "display"); d == "none" || d == "contents" {
		return computed
	}
	b := c.styleBox(es)
	if b == nil {
		return computed
	}
	ins, ok := b.UsedInsets()
	if !ok {
		return computed
	}
	side := map[string]int{"top": layout.Top, "right": layout.Right, "bottom": layout.Bottom, "left": layout.Left}[prop]
	opposite := side ^ 2 // (top, right, bottom, left)
	if in := b.Style.Inset; computed != "auto" && !in[side].IsAuto() && !in[opposite].IsAuto() && in[side].Anchor == nil {
		var cb float64
		if b.Style.Position == layout.PositionRelative {
			if p := b.ContainerBox(); p != nil {
				r := p.ContentBox()
				if cb = r.H; side == layout.Left || side == layout.Right {
					cb = r.W
				}
			}
		} else if side == layout.Left || side == layout.Right {
			cb = ins[layout.Left] + ins[layout.Right] + b.MarginBox().W
		} else {
			cb = ins[layout.Top] + ins[layout.Bottom] + b.MarginBox().H
		}
		if v, ok := in[side].Resolve(cb); ok {
			return cssPx(v / c.cssZoom(es))
		}
	}
	return cssPx(ins[side] / c.cssZoom(es))
}

// cssResolvedTracks is the resolved value of grid-template-columns or
// -rows (getComputedStyle): the used size of every track of a rendered grid
// container, implicit ones included, between the explicit grid's line
// names (a repeat() with line names keeps the computed value).
func (c *Context) cssResolvedTracks(es *cssElemStyle, prop, computed string) string {
	if es.pseudo != "" || !c.isRendered(es.n) || strings.Contains(computed, "subgrid") || strings.Contains(computed, "masonry") {
		return computed
	}
	if d := c.cssGet(es, "display"); d != "grid" && d != "inline-grid" {
		return computed
	}
	b := c.lyBox(es.n)
	if b == nil || computed == "none" && len(b.Children) == 0 {
		return computed // (an empty grid has no implicit tracks)
	}
	tracks, rows := b.GridTracks()
	if prop == "grid-template-rows" {
		tracks = rows
	}
	if len(tracks) == 0 {
		return computed
	}
	var parts []string
	zoom, i := c.cssZoom(es), 0
	if strings.Contains(computed, "[") {
		for _, v := range cssTrimWS(cssParseComponents(computed)) {
			switch {
			case v.isWS():
			case v.block == '[':
				parts = append(parts, cssSerializeValues([]cssValue{v}))
			case v.fn && strings.EqualFold(v.tok.value, "repeat"):
				return computed
			case i < len(tracks):
				parts = append(parts, cssPx(tracks[i]/zoom))
				i++
			}
		}
	}
	for ; i < len(tracks); i++ {
		parts = append(parts, cssPx(tracks[i]/zoom))
	}
	return strings.Join(parts, " ")
}

// ---------------------------------------------------------------------------
// display

// cssComputeDisplay applies blockification and the root element rules.
func (c *Context) cssComputeDisplay(es *cssElemStyle, spec string) string {
	if c.cssLineClamp(es, spec) > 0 {
		// a block container that clamps its lines, in Chrome
		if spec == "-webkit-box" {
			spec = "flow-root"
		} else {
			spec = "inline-block"
		}
	}
	if es.pseudo != "" {
		if es.pseudo == "backdrop" {
			return cssBlockify(spec)
		}
		if es.pseudo != "before" && es.pseudo != "after" {
			return spec
		}
		// generated boxes are blockified like children: as flex and grid
		// items, and when out of flow
		if spec == "none" || spec == "contents" {
			return spec
		}
		if pos := c.cssGet(es, "position"); pos == "absolute" || pos == "fixed" {
			return cssBlockify(spec)
		}
		if f := c.cssGet(es, "float"); f != "none" && f != "" {
			return cssBlockify(spec)
		}
		if pd := c.cssGet(c.cssStyleOf(es.n, ""), "display"); strings.Contains(pd, "flex") || strings.Contains(pd, "grid") {
			return cssBlockify(spec)
		}
		return spec
	}
	n := es.n
	doc := c.ownerDocument(n)
	isRoot := documentElement(doc) == n
	if isRoot {
		if spec == "contents" {
			return "block"
		}
		return cssBlockify(spec)
	}
	if spec == "contents" && isTag(n, "input") {
		return "none" // including a checkbox with generated content
	}
	if spec == "none" || spec == "contents" {
		return spec
	}
	pos := c.cssGet(es, "position")
	if pos == "absolute" || pos == "fixed" {
		return cssBlockify(spec)
	}
	if f := c.cssGet(es, "float"); f != "none" && f != "" {
		return cssBlockify(spec)
	}
	// flex and grid items
	if p := c.cssLayoutParent(n); p != nil {
		pd := c.cssGet(c.cssStyleOf(p, ""), "display")
		if strings.Contains(pd, "flex") || strings.Contains(pd, "grid") {
			return cssBlockify(spec)
		}
	}
	// a legend is blockified, as in Chrome (Blink's StyleAdjuster)
	if n.Namespace == "" && n.Data == "legend" {
		return cssBlockify(spec)
	}
	// an inline box in another writing mode than its parent is an
	// inline-block (css-writing-modes-4 §3.3)
	if spec == "inline" {
		if p := c.cssLayoutParent(n); p != nil && c.cssGet(c.cssStyleOf(p, ""), "writing-mode") != c.cssGet(es, "writing-mode") {
			return "inline-block"
		}
	}
	// A form control with a native appearance is an atomic box (Blink's
	// LayoutTheme::AdjustStyle): the inline and table display types
	// compute to inline-block, list-item and table to block.
	if n.Namespace == "" && c.cssGet(es, "appearance") != "none" {
		switch n.Data {
		case "button", "input", "select", "textarea", "meter", "progress":
			switch spec {
			case "inline", "inline-table", "table-row-group", "table-header-group", "table-footer-group",
				"table-row", "table-column-group", "table-column", "table-cell", "table-caption":
				return "inline-block"
			case "list-item", "table":
				return "block"
			}
		}
	}
	return spec
}

// cssTemporalInput reports whether es is the style of a date or time
// input, whose fields Chrome lays out in the locale's direction
// (MultipleFieldsTemporalInputTypeView::AdjustStyle).
func cssTemporalInput(es *cssElemStyle) bool {
	n := es.n
	if es.pseudo != "" || n == nil || n.Type != html.ElementNode || n.Namespace != "" || n.Data != "input" {
		return false
	}
	switch inputType(n) {
	case "date", "time", "datetime-local", "month", "week":
		return true
	}
	return false
}

// cssNativeInputButton reports whether es is an <input> button in the
// platform's look.
func (c *Context) cssNativeInputButton(es *cssElemStyle) bool {
	n := es.n
	if es.pseudo != "" || !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "button", "submit", "reset":
		return c.cssGet(es, "appearance") != "none" && !c.cssAuthorStyledControl(es, false)
	}
	return false
}

// cssMenuList reports whether es is a drop-down <select> (not a list box)
// with a native appearance.
func (c *Context) cssMenuList(es *cssElemStyle) bool {
	n := es.n
	if es.pseudo != "" || n == nil || n.Namespace != "" || n.Data != "select" || hasAttr(n, "multiple") {
		return false
	}
	if sz, err := strconv.Atoi(strings.TrimSpace(attr(n, "size"))); err == nil && sz > 1 {
		return false
	}
	a := c.cssGet(es, "appearance")
	return a != "none" && a != "base-select"
}

// viewportOverflowElement returns the element whose overflow applies to
// the viewport (css-overflow-3 §3.5): the root element, or, when the root
// is an <html> whose overflow is visible, its <body>. Containment on
// either stops propagation from the body. The element propagating its
// overflow has a used overflow of visible.
func (c *Context) viewportOverflowElement(doc *html.Node) *html.Node {
	root := documentElement(doc)
	if root == nil {
		return nil
	}
	if isTag(root, "html") {
		es := c.cssStyleOf(root, "")
		if c.cssGet(es, "overflow-x") == "visible" && c.cssGet(es, "overflow-y") == "visible" && !c.cssStopsBodyPropagation(es) {
			if b := docBody(doc); isTag(b, "body") {
				bs := c.cssStyleOf(b, "")
				if c.cssGet(bs, "display") != "none" && !c.cssStopsBodyPropagation(bs) {
					return b
				}
			}
		}
	}
	return root
}

func (c *Context) cssStopsBodyPropagation(es *cssElemStyle) bool {
	if c.cssGet(es, "contain") != "none" || c.cssGet(es, "content-visibility") != "visible" {
		return true
	}
	// Size queries imply containment. Scroll-state queries do not.
	t := c.cssGet(es, "container-type")
	return hasToken(t, "size") || hasToken(t, "inline-size")
}

// cssLineClamp returns the -webkit-line-clamp of a legacy -webkit-box
// (display, before computation) that clamps lines: a vertical one with a
// clamp, which Chrome lays out as a block container. 0 when it doesn't.
func (c *Context) cssLineClamp(es *cssElemStyle, display string) int {
	if display != "-webkit-box" && display != "-webkit-inline-box" {
		return 0
	}
	if o := c.cssGet(es, "-webkit-box-orient"); o != "vertical" && o != "block-axis" {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(c.cssGet(es, "-webkit-line-clamp")))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// cssLayoutParent is the box parent, skipping display:contents ancestors.
func (c *Context) cssLayoutParent(n *html.Node) *html.Node {
	p := c.cssInheritParent(n)
	for p != nil {
		if c.cssGet(c.cssStyleOf(p, ""), "display") != "contents" {
			return p
		}
		p = c.cssInheritParent(p)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Helpers for layout and other packages

// cssDisplay returns an element's computed display.
func (c *Context) cssDisplay(n *html.Node) string {
	if !c.cssHasComputedStyle(n) {
		return ""
	}
	return c.cssGet(c.cssStyleOf(n, ""), "display")
}

// cssDisplayIn is cssDisplayConnected with a cache the caller validated
// (layout walks look up thousands of elements).
func (c *Context) cssDisplayIn(st *cssState, n *html.Node) string {
	if es := st.styles[n]; es != nil {
		if v, ok := es.computedVals().lookup("display"); ok {
			return v
		}
	}
	return c.cssDisplayConnected(n)
}

// cssDisplayConnected is cssDisplay for a connected element.
func (c *Context) cssDisplayConnected(n *html.Node) string {
	return c.cssGet(c.cssStyleOf(n, ""), "display")
}

// cssProp returns a computed longhand of a connected element.
func (c *Context) cssProp(n *html.Node, prop string) string {
	return c.cssComputedValue(n, "", prop)
}

// cssComputeContent serializes content: components separated by single
// spaces, keywords lowercase; none and normal compute to normal on elements.
func (c *Context) cssComputeContent(es *cssElemStyle, spec string, base *url.URL) string {
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) == 1 && vals[0].isToken(tkIdent) {
		k := strings.ToLower(vals[0].tok.value)
		if k == "none" && es.pseudo == "" || k == "normal" {
			return "normal"
		}
		return k
	}
	var parts []string
	str := false // the part before is a string, which the next one joins
	joined := cssValue{}
	alt := false // (those of the alternative text stay apart)
	for i := range vals {
		v := vals[i]
		if v.isWS() {
			continue
		}
		if v.isToken(tkString) && !alt {
			if str {
				joined.tok.value += v.tok.value
				parts[len(parts)-1] = cssSerializeValues([]cssValue{joined})
				continue
			}
			joined = v
		}
		str = v.isToken(tkString)
		alt = alt || v.isDelim("/")
		if v.isToken(tkIdent) {
			v.tok.value = strings.ToLower(v.tok.value)
		}
		if v.fn {
			v.tok.value = strings.ToLower(v.tok.value)
		}
		if v.isToken(tkURL) || v.fn && (v.tok.value == "url" || cssIsImageSet(&v)) {
			parts = append(parts, c.cssResolveURLs(es, cssSerializeValues([]cssValue{v}), base))
			continue
		}
		parts = append(parts, cssSerializeValues([]cssValue{v}))
	}
	return strings.Join(parts, " ")
}

// cssRevertLayer finds the declaration revert-layer rolls back to: the
// cascade without the layer of m and the layers after it.
func (c *Context) cssRevertLayer(es *cssElemStyle, prop string, cur *cssMatched) (cssDecl, cssKey, *cssMatched, bool) {
	var best cssDecl
	var bestKey cssKey
	var bestM *cssMatched
	found := false
	for i := range es.matched {
		m := &es.matched[i]
		if m.anim != 0 {
			continue
		}
		if cur != nil && !cur.ua {
			if !m.ua && (m.ctx != cur.ctx || m.layer >= cur.layer) {
				continue
			}
		} else if cur != nil && cur.ua {
			continue
		}
		ex, ok := m.block.lookup(prop)
		if !ok {
			continue
		}
		k := cssKeyOf(m, ex.important)
		if !found || bestKey.less(k) {
			best, bestKey, bestM, found = ex, k, m, true
		}
	}
	return best, bestKey, bestM, found
}

// cssComputeTransform returns the resolved transform: a matrix() for
// transform functions that only need lengths and angles.
func (c *Context) cssComputeTransform(es *cssElemStyle, spec string) string { return spec }

// cssMat4 is a 4x4 matrix, m[row][col] (DOMMatrix's mXY is m[Y-1][X-1]).
type cssMat4 [4][4]float64

func cssIdentity() cssMat4 {
	return cssMat4{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}}
}

func (a cssMat4) mul(b cssMat4) cssMat4 {
	var r cssMat4
	for i := 0; i < 4; i++ {
		for j := 0; j < 4; j++ {
			for k := 0; k < 4; k++ {
				r[i][j] += a[i][k] * b[k][j]
			}
		}
	}
	return r
}

// cssSinCos is exact for multiples of 90 degrees.
func cssSinCos(deg float64) (float64, float64) {
	if q := deg / 90; q == math.Trunc(q) {
		switch ((int(q) % 4) + 4) % 4 {
		case 0:
			return 0, 1
		case 1:
			return 1, 0
		case 2:
			return 0, -1
		default:
			return -1, 0
		}
	}
	r := deg * math.Pi / 180
	return math.Sin(r), math.Cos(r)
}

func cssAngleDeg(v *cssValue) (float64, bool) {
	switch {
	case v.isToken(tkNumber) && v.tok.num == 0:
		return 0, true
	case v.isToken(tkDimension):
		switch strings.ToLower(v.tok.value) {
		case "deg":
			return v.tok.num, true
		case "turn":
			return v.tok.num * 360, true
		case "rad":
			return v.tok.num * 180 / math.Pi, true
		case "grad":
			return v.tok.num * 0.9, true
		}
	case v.fn:
		if cl, ok := cssParseCalc(v); ok && cl.opaque == "" {
			total := 0.0
			for u, x := range cl.terms {
				d, ok := cssAngleDeg(&cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}})
				if !ok {
					return 0, false
				}
				total += d
			}
			return total, true
		}
	}
	return 0, false
}

// cssTransformMatrix resolves a transform list to matrix() or matrix3d().
func (c *Context) cssTransformMatrix(es *cssElemStyle, spec string) string {
	if spec == "none" || spec == "" {
		return spec
	}
	var bw, bh float64
	z := c.cssZoom(es)
	if es.pseudo != "" {
		if b := c.styleBox(es); b != nil {
			bw, bh = b.W/z, b.H/z
		}
	} else if c.isRendered(es.n) {
		bw, bh = c.boxSize(es.n)
		bw, bh = bw/z, bh/z
	}
	m, ok := c.cssTransformCompose(es, spec, bw, bh)
	if !ok {
		return spec
	}
	n := func(x float64) string {
		if math.Abs(x) < 1e-12 {
			return "0"
		}
		return cssNum(x)
	}
	if m[2][0] == 0 && m[3][0] == 0 && m[2][1] == 0 && m[3][1] == 0 && m[0][2] == 0 && m[1][2] == 0 &&
		m[2][2] == 1 && m[3][2] == 0 && m[2][3] == 0 && m[3][3] == 1 {
		return "matrix(" + n(m[0][0]) + ", " + n(m[1][0]) + ", " + n(m[0][1]) + ", " + n(m[1][1]) + ", " +
			n(m[0][3]) + ", " + n(m[1][3]) + ")"
	}
	parts := make([]string, 16)
	for i := 0; i < 16; i++ {
		parts[i] = n(m[i%4][i/4])
	}
	return "matrix3d(" + strings.Join(parts, ", ") + ")"
}

// cssTransformCompose composes a transform list into a matrix, for a
// border box of bw×bh (percentages); ok false if it does not parse.
func (c *Context) cssTransformCompose(es *cssElemStyle, spec string, bw, bh float64) (m cssMat4, ok bool) {
	fs := c.cssFontSize(es)
	m = cssIdentity()
	fail := func() (cssMat4, bool) { return m, false }
	for _, f := range cssTrimWS(cssParseComponents(spec)) {
		if f.isWS() {
			continue
		}
		if !f.fn {
			return fail()
		}
		var args []cssValue
		for _, a := range cssSplitSeq(f.children, tkComma) {
			a = cssTrimWS(a)
			if len(a) != 1 {
				return fail()
			}
			args = append(args, a[0])
		}
		num := func(i int) (float64, bool) {
			if i >= len(args) {
				return 0, false
			}
			v := &args[i]
			switch {
			case v.isToken(tkNumber):
				return v.tok.num, true
			case v.isToken(tkPercentage):
				return v.tok.num / 100, true
			case v.fn:
				// Ratios of lengths can be numbers that still depend on
				// the viewport or font, e.g. scale(calc(25vh / 200px)).
				cl, ok := cssParseCalc(v)
				if !ok {
					return 0, false
				}
				kind := cl.kind()
				if kind != "number" && kind != "percentage" {
					return 0, false
				}
				n, ok := cl.eval(func(x float64, u string) (float64, bool) {
					if u == "%" {
						return x, true
					}
					return c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: x, value: u}}, fs, -1)
				})
				if kind == "percentage" {
					n /= 100
				}
				return n, ok && !math.IsNaN(n) && !math.IsInf(n, 0)
			}
			return 0, false
		}
		length := func(i int, ref float64) (float64, bool) {
			if i >= len(args) {
				return 0, true
			}
			return c.cssLengthPx(es, &args[i], fs, ref)
		}
		angle := func(i int) (float64, bool) {
			if i >= len(args) {
				return 0, false
			}
			return cssAngleDeg(&args[i])
		}
		t := cssIdentity()
		ok := true
		switch strings.ToLower(f.tok.value) {
		case "matrix":
			if len(args) != 6 {
				return fail()
			}
			var v [6]float64
			for i := range v {
				if v[i], ok = num(i); !ok {
					return fail()
				}
			}
			t[0][0], t[1][0], t[0][1], t[1][1], t[0][3], t[1][3] = v[0], v[1], v[2], v[3], v[4], v[5]
		case "matrix3d":
			if len(args) != 16 {
				return fail()
			}
			for i := 0; i < 16; i++ {
				x, ok := num(i)
				if !ok {
					return fail()
				}
				t[i%4][i/4] = x
			}
		case "translate":
			var x, y float64
			x, ok = length(0, bw)
			if ok {
				y, ok = length(1, bh)
			}
			t[0][3], t[1][3] = x, y
		case "translatex":
			t[0][3], ok = length(0, bw)
		case "translatey":
			t[1][3], ok = length(0, bh)
		case "translatez":
			t[2][3], ok = length(0, -1)
		case "translate3d":
			var x, y, z float64
			x, ok = length(0, bw)
			if ok {
				y, ok = length(1, bh)
			}
			if ok {
				z, ok = length(2, -1)
			}
			t[0][3], t[1][3], t[2][3] = x, y, z
		case "scale", "scale3d":
			var x, y, z float64 = 1, 1, 1
			if x, ok = num(0); ok {
				y = x
				if len(args) > 1 {
					y, ok = num(1)
				}
				if ok && len(args) > 2 {
					z, ok = num(2)
				}
			}
			t[0][0], t[1][1], t[2][2] = x, y, z
		case "scalex":
			t[0][0], ok = num(0)
		case "scaley":
			t[1][1], ok = num(0)
		case "scalez":
			t[2][2], ok = num(0)
		case "rotate", "rotatez":
			var a float64
			if a, ok = angle(0); ok {
				sn, cs := cssSinCos(a)
				t[0][0], t[1][0], t[0][1], t[1][1] = cs, sn, -sn, cs
			}
		case "rotatex":
			var a float64
			if a, ok = angle(0); ok {
				sn, cs := cssSinCos(a)
				t[1][1], t[2][1], t[1][2], t[2][2] = cs, sn, -sn, cs
			}
		case "rotatey":
			var a float64
			if a, ok = angle(0); ok {
				sn, cs := cssSinCos(a)
				t[0][0], t[2][0], t[0][2], t[2][2] = cs, -sn, sn, cs
			}
		case "rotate3d":
			var x, y, z, a float64
			x, ok = num(0)
			if ok {
				y, ok = num(1)
			}
			if ok {
				z, ok = num(2)
			}
			if ok {
				a, ok = angle(3)
			}
			if !ok {
				return fail()
			}
			l := math.Sqrt(x*x + y*y + z*z)
			if l == 0 {
				break
			}
			x, y, z = x/l, y/l, z/l
			sn, cs := cssSinCos(a)
			k := 1 - cs
			t[0][0], t[1][0], t[2][0] = 1+k*(x*x-1), z*sn+x*y*k, -y*sn+x*z*k
			t[0][1], t[1][1], t[2][1] = -z*sn+x*y*k, 1+k*(y*y-1), x*sn+y*z*k
			t[0][2], t[1][2], t[2][2] = y*sn+x*z*k, -x*sn+y*z*k, 1+k*(z*z-1)
		case "skew":
			var ax, ay float64
			if ax, ok = angle(0); ok && len(args) > 1 {
				ay, ok = angle(1)
			}
			t[0][1], t[1][0] = math.Tan(ax*math.Pi/180), math.Tan(ay*math.Pi/180)
		case "skewx":
			var a float64
			a, ok = angle(0)
			t[0][1] = math.Tan(a * math.Pi / 180)
		case "skewy":
			var a float64
			a, ok = angle(0)
			t[1][0] = math.Tan(a * math.Pi / 180)
		case "perspective":
			if len(args) == 1 && args[0].isIdent("none") {
				break
			}
			var d float64
			if d, ok = length(0, -1); ok && d != 0 {
				t[3][2] = -1 / math.Max(d, 1)
			}
		default:
			return fail()
		}
		if !ok {
			return fail()
		}
		m = m.mul(t)
	}
	return m, true
}

// cssComputePosition is the computed value of a <position> (lengths
// already in px), as Chrome writes it: an x and a y, keywords as
// percentages, and offsets from the right or bottom edge as calc()
// ("right 20px top 10px" is "calc(100% - 20px) 10px").
func cssComputePosition(spec string) string {
	f := lyFields(strings.ToLower(spec))
	kw := map[string]struct {
		pct  string
		axis int // 0 either, 1 x, 2 y
	}{"left": {"0%", 1}, "right": {"100%", 1}, "top": {"0%", 2}, "bottom": {"100%", 2}, "center": {"50%", 0}}
	isKw := func(s string) bool { _, ok := kw[s]; return ok }
	switch len(f) {
	case 1:
		if k, ok := kw[f[0]]; ok {
			if k.axis == 2 {
				return "50% " + k.pct
			}
			return k.pct + " 50%"
		}
		return f[0] + " 50%"
	case 2:
		x, y := f[0], f[1]
		if isKw(x) && isKw(y) && (kw[x].axis == 2 || kw[y].axis == 1) || isKw(x) && kw[x].axis == 2 && !isKw(y) {
			x, y = y, x
		}
		if k, ok := kw[x]; ok {
			x = k.pct
		}
		if k, ok := kw[y]; ok {
			y = k.pct
		}
		return x + " " + y
	case 3, 4:
		out := [2]string{"50%", "50%"}
		for i := 0; i < len(f); i++ {
			k, ok := kw[f[i]]
			if !ok {
				continue
			}
			v := k.pct
			if i+1 < len(f) && !isKw(f[i+1]) {
				off := f[i+1]
				switch {
				case k.pct != "100%":
					v = off
				case strings.HasSuffix(off, "%"):
					if p, err := strconv.ParseFloat(strings.TrimSuffix(off, "%"), 64); err == nil {
						v = cssNumberString(100-p) + "%"
					}
				default:
					v = "calc(100% - " + off + ")"
				}
				i++
			}
			switch k.axis {
			case 1:
				out[0] = v
			case 2:
				out[1] = v
			}
		}
		return out[0] + " " + out[1]
	}
	return spec
}
