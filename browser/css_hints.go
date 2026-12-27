package browser

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/paint"
)

// Presentational hints (HTML §15, "Rendering"): attributes such as
// bgcolor, width, align, border and <font color> map to CSS declarations
// in the author origin with zero specificity, before all author rules.
// Quirks-mode documents also get the quirks UA rules for tables and forms.

// cssHintBlock returns the presentational hints of an HTML element, or the
// presentation attributes of an SVG element, as a declaration block (nil
// if it has none).
func (c *Context) cssHintBlock(n *html.Node) *cssDeclBlock {
	var text string
	switch {
	case n.Namespace == "svg" && len(n.Attr) > 0:
		text = cssSVGHintText(n)
	case n.Namespace != "" || len(n.Attr) == 0 && !cssHintsFromTable(n.Data):
		return nil
	default:
		text = c.cssHintText(n)
	}
	text += cssLangHint(n)
	if text == "" {
		return nil
	}
	st := c.cssState()
	if hc := st.hints.get(n); hc != nil && hc.text == text {
		return hc.block
	}
	// one block per text, so that elements with the same hints can share
	// their computed values (cssShare)
	b := st.hintBlocks[text]
	if b == nil {
		if st.hintBlocks == nil || len(st.hintBlocks) > 4096 {
			st.hintBlocks = map[string]*cssDeclBlock{}
		}
		b = cssParseInlineStyle(text, false)
		st.hintBlocks[text] = b
	}
	st.hints.set(n, &cssInlineCache{text: text, block: b})
	return b
}

// cssLangHint returns the declaration of n's language, the inherited
// -webkit-locale as in Chrome: from xml:lang or lang.
func cssLangHint(n *html.Node) string {
	lang, found := "", false
	for _, a := range n.Attr {
		if a.Key == "lang" && (a.Namespace == "xml" || a.Namespace == "" && !found) {
			lang, found = a.Val, true
			if a.Namespace == "xml" {
				break
			}
		}
	}
	switch {
	case !found:
		return ""
	case lang == "":
		return "-webkit-locale: auto; "
	}
	return "-webkit-locale: " + cssQuoteString(lang) + "; "
}

// cssLocale returns the language of a computed -webkit-locale, "" for auto.
func cssLocale(v string) string {
	if len(v) < 2 || v[0] != '"' {
		return ""
	}
	if strings.IndexByte(v, '\\') < 0 {
		return v[1 : len(v)-1]
	}
	if p := cssParseComponents(v); len(p) == 1 && p[0].isToken(tkString) {
		return p[0].tok.value
	}
	return ""
}

// svgPresentationAttrs are the SVG presentation attributes the cascade
// takes, each setting the property of its name (SVG 2 §6.6), and whether
// a number alone is a length in px there. The transform of an element in a
// drawing is left to the SVG renderer.
var svgPresentationAttrs = map[string]bool{
	"alignment-baseline": false, "baseline-shift": true, "clip-path": false, "clip-rule": false,
	"color": false, "color-interpolation": false, "color-interpolation-filters": false, "color-rendering": false,
	"cursor": false, "direction": false, "display": false, "dominant-baseline": false, "fill": false, "fill-opacity": false,
	"fill-rule": false, "filter": false, "flood-color": false, "flood-opacity": false, "font-family": false,
	"font-size": true, "font-size-adjust": false, "font-stretch": false, "font-style": false, "font-variant": false,
	"font-weight": false, "image-rendering": false, "letter-spacing": true, "lighting-color": false,
	"marker-end": false, "marker-mid": false, "marker-start": false, "mask": false, "mask-type": false,
	"opacity": false, "overflow": false, "paint-order": false, "pointer-events": false, "shape-rendering": false,
	"stop-color": false, "stop-opacity": false, "stroke": false, "stroke-dasharray": false,
	"stroke-dashoffset": true, "stroke-linecap": false, "stroke-linejoin": false, "stroke-miterlimit": false,
	"stroke-opacity": false, "stroke-width": true, "text-anchor": false, "text-decoration": false,
	"text-rendering": false, "transform-origin": false, "unicode-bidi": false, "vector-effect": false, "visibility": false,
	"word-spacing": true, "writing-mode": false,
}

// svgGeometryAttrs are the geometry properties an SVG element's attributes
// set. Like Blink, an attribute is an SVG length there: an invalid value is
// 0, and so is a negative size. The <svg> element's width and height are
// CSS sizes too, but an invalid one is ignored (cssSVGHintText).
var svgGeometryAttrs = map[string]map[string]bool{
	"rect":          {"x": true, "y": true, "width": true, "height": true, "rx": true, "ry": true},
	"circle":        {"cx": true, "cy": true, "r": true},
	"ellipse":       {"cx": true, "cy": true, "rx": true, "ry": true},
	"image":         {"x": true, "y": true, "width": true, "height": true},
	"foreignObject": {"x": true, "y": true, "width": true, "height": true},
	"svg":           {"x": true, "y": true},
	"use":           {"x": true, "y": true},
}

// svgStyleAttr tells whether an attribute of an SVG element can decide its
// style by itself: a presentation attribute, or one pseudo-classes read.
func svgStyleAttr(n *html.Node, name string) bool {
	switch name {
	case "transform", "width", "height":
		if svgOutermost(n) {
			return true
		}
	case "href", "xlink:href":
		return n.Data == "a" // (:link)
	case "lang", "xml:lang", "dir":
		return true // (cssLangHint; :lang, :dir)
	}
	_, ok := svgPresentationAttrs[name]
	return ok || svgGeometryAttrs[n.Data][name]
}

// svgOutermost tells whether n is an <svg> with a box, not one in the
// drawing of another.
func svgOutermost(n *html.Node) bool {
	return n.Data == "svg" && n.Namespace == "svg" &&
		(n.Parent == nil || n.Parent.Namespace != "svg" || n.Parent.Data == "foreignObject")
}

// svgLengthUnits are the units of an SVG length attribute.
var svgLengthUnits = []string{"px", "em", "ex", "rem", "ch", "vw", "vh", "vmin", "vmax", "cm", "mm", "q", "in", "pt", "pc", "%"}

// cssSVGLength is the CSS value of an SVG length attribute of property prop:
// a number in px, a number with a unit or a calculation, else 0.
func cssSVGLength(prop, v string) string {
	if strings.Contains(v, "(") {
		vals := cssTrimWS(cssParseComponents(v))
		if len(vals) != 1 || !vals[0].fn {
			return "0px"
		}
		calc, ok := cssParseCalc(&vals[0])
		if !ok {
			return "0px"
		}
		switch calc.kind() {
		case "length", "percentage", "length-percentage":
			// The SVG viewport resolves the percentages at paint time.
			return calc.String()
		case "number":
			n, ok := calc.eval(nil)
			if !ok {
				return "0px"
			}
			v = cssNumberString(n)
		default:
			return "0px"
		}
	}
	num, unit := v, ""
	lower := strings.ToLower(v)
	for _, u := range svgLengthUnits {
		if strings.HasSuffix(lower, u) {
			num, unit = v[:len(v)-len(u)], u
			break
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f-f != 0 || num == "" || strings.ContainsAny(num, " \t\n_xXpP") || f < 0 && prop != "x" && prop != "y" && prop != "cx" && prop != "cy" {
		return "0px"
	}
	if unit == "" {
		unit = "px"
	}
	return strconv.FormatFloat(f, 'f', -1, 64) + unit
}

// svgTransformCSS returns the CSS transform a transform attribute stands
// for, ok false if it isn't valid or empty.
func svgTransformCSS(v string) (css string, ok bool) {
	m, ok := paint.ParseSVGTransform(v)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	var sb strings.Builder
	sb.WriteString("matrix(")
	for i, f := range m {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
	}
	sb.WriteByte(')')
	return sb.String(), true
}

// svgTransformText returns the transform of an element in a drawing whose
// style sets none: that of its attribute, which only the SVG renderer
// takes (the cascade doesn't, so that shapes can share their styles).
func (c *Context) svgTransformText(es *cssElemStyle, computed string) string {
	v, ok := getAttr(es.n, "transform")
	if !ok || svgOutermost(es.n) {
		return computed
	}
	if _, _, _, set := c.cssDeclFor(es, "transform"); set {
		return computed // (none, by a rule)
	}
	if css, ok := svgTransformCSS(v); ok {
		return css
	}
	return computed
}

// cssSVGHintText builds the declarations of an SVG element's presentation
// attributes: each a value of its property alone, else ignored.
func cssSVGHintText(n *html.Node) string {
	var sb strings.Builder
	geometry := svgGeometryAttrs[n.Data]
	outer := svgOutermost(n)
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		v := strings.TrimSpace(a.Val)
		px, ok := svgPresentationAttrs[a.Key]
		if !ok && geometry[a.Key] {
			v, ok = cssSVGLength(a.Key, v), true
		}
		if !ok && outer && a.Key == "transform" {
			v, ok = svgTransformCSS(v)
		}
		if !ok && outer && (a.Key == "width" || a.Key == "height") {
			// the size of an <svg> (SVG 2, as in Chrome): a valid
			// non-negative length or percentage, else none
			if l := cssSVGLength(a.Key, v); l != "0px" || strings.TrimSuffix(strings.TrimSpace(v), "px") == "0" {
				v, ok = l, true
			}
		}
		if !ok {
			continue
		}
		if px {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f == f {
				v += "px"
			}
		}
		ds := cssParseDeclList(a.Key + ":" + v)
		if v == "" || len(ds) != 1 || ds[0].name != a.Key || ds[0].important {
			continue
		}
		sb.WriteString(a.Key)
		sb.WriteString(": ")
		sb.WriteString(v)
		sb.WriteString("; ")
	}
	return sb.String()
}

// cssHintsFromTable reports whether an element can get hints from its
// table's attributes (cellpadding, border).
func cssHintsFromTable(tag string) bool { return tag == "td" || tag == "th" }

// cssHintText builds the declarations of n's presentational hints.
func (c *Context) cssHintText(n *html.Node) string {
	var sb strings.Builder
	decl := func(prop, val string) {
		sb.WriteString(prop)
		sb.WriteString(": ")
		sb.WriteString(val)
		sb.WriteString("; ")
	}
	get := func(name string) (string, bool) { return getAttr(n, name) }
	color := func(attr, prop string) {
		if v, ok := get(attr); ok {
			if col, ok := cssLegacyColor(v); ok {
				decl(prop, col)
			}
		}
	}
	dim := func(attr, prop string, nonZero bool) {
		if v, ok := get(attr); ok {
			if d, ok := cssHTMLDimension(v, nonZero); ok {
				decl(prop, d)
			}
		}
	}
	pixels := func(attr string, props ...string) {
		if v, ok := get(attr); ok {
			if px, ok := cssHTMLNonNegInt(v); ok {
				for _, p := range props {
					decl(p, strconv.Itoa(px)+"px")
				}
			}
		}
	}
	background := func() {
		if v, ok := get("background"); ok && strings.TrimSpace(v) != "" {
			decl("background-image", cssURLString(strings.TrimSpace(v)))
		}
	}
	blockAlign := func() {
		if v, ok := get("align"); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "left":
				decl("text-align", "-webkit-left")
			case "right":
				decl("text-align", "-webkit-right")
			case "center", "middle":
				decl("text-align", "-webkit-center")
			case "justify":
				decl("text-align", "justify")
			}
		}
	}
	valign := func() {
		if v, ok := get("valign"); ok {
			switch v := strings.ToLower(strings.TrimSpace(v)); v {
			case "top", "middle", "bottom", "baseline":
				decl("vertical-align", v)
			}
		}
	}
	replacedAlign := func() {
		if v, ok := get("align"); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "left":
				decl("float", "left")
				decl("vertical-align", "top")
			case "right":
				decl("float", "right")
				decl("vertical-align", "top")
			case "top":
				decl("vertical-align", "top")
			case "middle", "absmiddle", "abscenter", "center":
				decl("vertical-align", "middle")
			case "bottom", "baseline":
				decl("vertical-align", "baseline")
			case "texttop":
				decl("vertical-align", "text-top")
			case "absbottom":
				decl("vertical-align", "bottom")
			}
		}
	}
	// sizes maps the width and height attributes of src (n, or the
	// <source> an img shows) to width, height and, with ratio, the
	// aspect-ratio they give
	sizes := func(src *html.Node, ratio bool) {
		w, h := attr(src, "width"), attr(src, "height")
		if d, ok := cssHTMLDimension(w, false); ok {
			decl("width", d)
		}
		if d, ok := cssHTMLDimension(h, false); ok {
			decl("height", d)
		}
		if ratio {
			wv, ok1 := cssHTMLNumber(w)
			hv, ok2 := cssHTMLNumber(h)
			if ok1 && ok2 && wv > 0 && hv > 0 && !strings.Contains(w, "%") && !strings.Contains(h, "%") {
				decl("aspect-ratio", "auto "+cssNum(wv)+" / "+cssNum(hv))
			}
		}
	}
	space := func() {
		pixels("hspace", "margin-left", "margin-right")
		pixels("vspace", "margin-top", "margin-bottom")
	}

	switch n.Data {
	case "body":
		color("bgcolor", "background-color")
		color("text", "color")
		background()
		pixels("marginheight", "margin-top", "margin-bottom")
		pixels("topmargin", "margin-top")
		pixels("bottommargin", "margin-bottom")
		pixels("marginwidth", "margin-left", "margin-right")
		pixels("leftmargin", "margin-left")
		pixels("rightmargin", "margin-right")
	case "table":
		color("bgcolor", "background-color")
		background()
		dim("width", "width", true)
		dim("height", "height", false)
		pixels("cellspacing", "border-spacing")
		if v, ok := get("align"); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "left":
				decl("float", "left")
			case "right":
				decl("float", "right")
			case "center":
				decl("margin-left", "auto")
				decl("margin-right", "auto")
			}
		}
		if v, ok := get("border"); ok {
			px, ok := cssHTMLNonNegInt(v)
			if !ok {
				px = 1
			}
			decl("border-width", strconv.Itoa(px)+"px")
			if px > 0 {
				decl("border-style", "outset")
			}
		}
	case "caption":
		blockAlign()
	case "thead", "tbody", "tfoot", "tr":
		color("bgcolor", "background-color")
		background()
		blockAlign()
		valign()
		if n.Data == "tr" {
			dim("height", "height", false)
		}
	case "td", "th":
		color("bgcolor", "background-color")
		background()
		blockAlign()
		valign()
		dim("width", "width", true)
		dim("height", "height", false)
		if _, ok := get("nowrap"); ok {
			decl("white-space", "nowrap")
		}
		if t := cssCellTable(n); t != nil {
			if v, ok := getAttr(t, "cellpadding"); ok {
				if px, ok := cssHTMLNonNegInt(v); ok {
					decl("padding", strconv.Itoa(px)+"px")
				}
			}
			if v, ok := getAttr(t, "border"); ok {
				if px, ok := cssHTMLNonNegInt(v); !ok || px > 0 {
					decl("border-width", "1px")
					decl("border-style", "inset")
				}
			}
		}
	case "col", "colgroup":
		dim("width", "width", true)
		blockAlign()
		valign()
	case "div":
		blockAlign()
	case "legend":
		// Chrome: a legend's align is its text-align, which places it on
		// its fieldset's border, and its justify-self
		if v, ok := get("align"); ok {
			switch v := strings.ToLower(strings.TrimSpace(v)); v {
			case "left", "right", "center":
				decl("text-align", v)
				decl("justify-self", v)
			case "justify":
				decl("text-align", v)
			}
		}
	case "p", "h1", "h2", "h3", "h4", "h5", "h6":
		blockAlign()
	case "img":
		sizes(c.imgDimensionSource(n), true)
		replacedAlign()
		space()
		if v, ok := get("border"); ok {
			if px, ok := cssHTMLNonNegInt(v); ok {
				decl("border-width", strconv.Itoa(px)+"px")
				decl("border-style", "solid")
			}
		}
	case "video":
		sizes(n, true)
	case "canvas":
		// the attributes are the natural size, and the ratio
		w, h := 300, 150
		if v, ok := get("width"); ok {
			if x, ok := cssHTMLNonNegInt(v); ok {
				w = x
			}
		}
		if v, ok := get("height"); ok {
			if x, ok := cssHTMLNonNegInt(v); ok {
				h = x
			}
		}
		if w > 0 && h > 0 && (hasAttr(n, "width") || hasAttr(n, "height")) {
			decl("aspect-ratio", "auto "+strconv.Itoa(w)+" / "+strconv.Itoa(h))
		}
	case "iframe", "embed", "object":
		sizes(n, false)
		replacedAlign()
		space()
		if n.Data == "iframe" {
			if v, ok := get("frameborder"); ok {
				if v = strings.TrimSpace(v); v == "0" || strings.EqualFold(v, "no") {
					decl("border-width", "0px")
				}
			}
		}
	case "input":
		if strings.EqualFold(attr(n, "type"), "image") {
			sizes(n, true)
			replacedAlign()
			space()
		}
	case "hr":
		dim("width", "width", false)
		if v, ok := get("color"); ok {
			decl("border-style", "solid")
			if col, ok := cssLegacyColor(v); ok {
				decl("border-color", col)
				decl("background-color", col)
			}
		}
		if _, ok := get("noshade"); ok && !hasAttr(n, "color") {
			decl("border-style", "solid")
			decl("border-color", "gray")
			decl("background-color", "gray")
		}
		if v, ok := get("size"); ok {
			if px, ok := cssHTMLNonNegInt(v); ok && px > 1 {
				decl("height", strconv.Itoa(px-2)+"px")
			}
		}
		if v, ok := get("align"); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "left":
				decl("margin-left", "0")
				decl("margin-right", "auto")
			case "right":
				decl("margin-left", "auto")
				decl("margin-right", "0")
			case "center":
				decl("margin-left", "auto")
				decl("margin-right", "auto")
			}
		}
	case "font":
		color("color", "color")
		if v, ok := get("face"); ok {
			if f := cssFontFaceList(v); f != "" {
				decl("font-family", f)
			}
		}
		if v, ok := get("size"); ok {
			if sz := cssLegacyFontSize(v); sz != "" {
				decl("font-size", sz)
			}
		}
	case "br":
		if v, ok := get("clear"); ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "all", "both":
				decl("clear", "both")
			case "left":
				decl("clear", "left")
			case "right":
				decl("clear", "right")
			}
		}
	case "basefont":
	case "ol", "ul", "li":
		if v, ok := get("type"); ok {
			if t := cssListType(n.Data, v); t != "" {
				decl("list-style-type", t)
			}
		}
	case "pre", "listing", "xmp":
		if _, ok := get("wrap"); ok && n.Data == "pre" {
			decl("white-space", "pre-wrap")
		}
	case "marquee":
		color("bgcolor", "background-color")
		sizes(n, false)
	}
	return sb.String()
}

// cssCellTable returns the table a cell belongs to.
func cssCellTable(n *html.Node) *html.Node {
	p := n.Parent // tr
	for i := 0; p != nil && i < 2; i++ {
		p = p.Parent
		if p != nil && p.Type == html.ElementNode && p.Namespace == "" && p.Data == "table" {
			return p
		}
	}
	return nil
}

// cssQuirksTableBlock holds quirks mode's UA rules (Chrome's quirks.css).
var cssQuirksBlocks = map[string]string{
	"table":    "white-space: normal; line-height: normal; font-weight: normal; font-size: medium; font-variant: normal; font-style: normal; text-align: start",
	"form":     "margin-block-end: 1em",
	"textarea": "box-sizing: border-box",
}

// cssQuirksBlock returns the quirks-mode UA declarations of n, if any.
func (c *Context) cssQuirksBlock(n *html.Node) *cssDeclBlock {
	text := cssQuirksBlocks[n.Data]
	if n.Data == "input" && !strings.EqualFold(attr(n, "type"), "image") {
		text = "box-sizing: border-box"
	}
	if text == "" || n.Namespace != "" || !c.cssQuirksMode(n) {
		return nil
	}
	st := c.cssState()
	if st.quirkBlocks == nil {
		st.quirkBlocks = map[string]*cssDeclBlock{}
	}
	if b := st.quirkBlocks[text]; b != nil {
		return b
	}
	b := cssParseInlineStyle(text, false)
	st.quirkBlocks[text] = b
	return b
}

// cssLegacyColor parses a legacy color value (HTML's "rules for parsing a
// legacy colour value") into a CSS color.
func cssLegacyColor(v string) (string, bool) {
	v = strings.Trim(v, " \t\n\f\r")
	if v == "" || strings.EqualFold(v, "transparent") {
		return "", false
	}
	if cssIsAlphaWord(v) {
		if _, ok := cssNamedColors[strings.ToLower(v)]; ok {
			return strings.ToLower(v), true
		}
	}
	if len(v) == 4 && v[0] == '#' && cssIsHexString(v[1:]) {
		return strings.ToLower(v), true
	}
	var b strings.Builder
	for _, r := range v {
		if r > 0xFFFF {
			b.WriteString("00")
		} else if r < utf8.RuneSelf {
			b.WriteByte(byte(r))
		} else {
			b.WriteByte('0')
		}
	}
	s := b.String()
	if len(s) > 128 {
		s = s[:128]
	}
	s = strings.TrimPrefix(s, "#")
	buf := []byte(s)
	for i, ch := range buf {
		if !cssIsHexByte(ch) {
			buf[i] = '0'
		}
	}
	for len(buf) == 0 || len(buf)%3 != 0 {
		buf = append(buf, '0')
	}
	l := len(buf) / 3
	comps := [3][]byte{buf[:l], buf[l : 2*l], buf[2*l:]}
	if l > 8 {
		for i := range comps {
			comps[i] = comps[i][l-8:]
		}
		l = 8
	}
	for l > 2 && comps[0][0] == '0' && comps[1][0] == '0' && comps[2][0] == '0' {
		for i := range comps {
			comps[i] = comps[i][1:]
		}
		l--
	}
	if l > 2 {
		for i := range comps {
			comps[i] = comps[i][:2]
		}
	}
	out := "#"
	for _, c := range comps {
		x, _ := strconv.ParseUint(string(c), 16, 8)
		out += strconv.FormatUint(x>>4, 16) + strconv.FormatUint(x&15, 16)
	}
	return out, true
}

func cssIsAlphaWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i] | 0x20
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return s != ""
}

func cssIsHexByte(c byte) bool {
	return c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'f'
}

func cssIsHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		if !cssIsHexByte(s[i]) {
			return false
		}
	}
	return true
}

// cssHTMLNumber parses the leading number of a dimension value.
func cssHTMLNumber(v string) (float64, bool) {
	v = strings.TrimLeft(v, " \t\n\f\r")
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, false
	}
	j := i
	if j < len(v) && v[j] == '.' {
		j++
		for j < len(v) && v[j] >= '0' && v[j] <= '9' {
			j++
		}
		if j == i+1 {
			j = i
		}
	}
	f, err := strconv.ParseFloat(v[:j], 64)
	return f, err == nil
}

// cssHTMLDimension parses a dimension value ("85%", "200", "200px") into
// a CSS length; nonZero rejects zero.
func cssHTMLDimension(v string, nonZero bool) (string, bool) {
	f, ok := cssHTMLNumber(v)
	if !ok || nonZero && f == 0 {
		return "", false
	}
	t := strings.TrimLeft(v, " \t\n\f\r")
	i := 0
	for i < len(t) && (t[i] >= '0' && t[i] <= '9' || t[i] == '.') {
		i++
	}
	if i < len(t) && t[i] == '%' {
		return cssNum(f) + "%", true
	}
	return cssNum(f) + "px", true
}

// cssHTMLNonNegInt parses a non-negative integer (trailing garbage
// ignored).
func cssHTMLNonNegInt(v string) (int, bool) {
	v = strings.TrimLeft(v, " \t\n\f\r")
	v = strings.TrimPrefix(v, "+")
	i := 0
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i == 0 || i > 9 {
		return 0, false
	}
	x, err := strconv.Atoi(v[:i])
	return x, err == nil
}

// cssLegacyFontSize maps <font size> to a font-size keyword.
func cssLegacyFontSize(v string) string {
	v = strings.TrimLeft(v, " \t\n\f\r")
	mode := byte(0)
	if v != "" && (v[0] == '+' || v[0] == '-') {
		mode, v = v[0], v[1:]
	}
	x, ok := cssHTMLNonNegInt(v)
	if !ok {
		return ""
	}
	switch mode {
	case '+':
		x = 3 + x
	case '-':
		x = 3 - x
	}
	x = min(max(x, 1), 7)
	return [...]string{"", "x-small", "small", "medium", "large", "x-large", "xx-large", "xxx-large"}[x]
}

// cssFontFaceList turns a <font face> list into a safe font-family value.
func cssFontFaceList(v string) string {
	var out []string
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		switch strings.ToLower(f) {
		case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui":
			out = append(out, strings.ToLower(f))
			continue
		}
		f = strings.Map(func(r rune) rune {
			if r == '"' || r == '\\' || r == '\n' || r == '\r' || r == ';' || r == '{' || r == '}' {
				return -1
			}
			return r
		}, f)
		out = append(out, `"`+f+`"`)
	}
	return strings.Join(out, ", ")
}

// cssListType maps a list's type attribute.
func cssListType(tag, v string) string {
	switch v {
	case "1":
		return "decimal"
	case "a":
		return "lower-alpha"
	case "A":
		return "upper-alpha"
	case "i":
		return "lower-roman"
	case "I":
		return "upper-roman"
	}
	switch strings.ToLower(v) {
	case "disc", "circle", "square":
		return strings.ToLower(v)
	case "none":
		return "none"
	}
	return ""
}

// cssURLString quotes a URL for url().
func cssURLString(u string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", "", "\r", "", "\f", "")
	return `url("` + r.Replace(u) + `")`
}
