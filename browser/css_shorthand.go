package browser

// Expansion of shorthands kept whole in declaration blocks (font, background,
// border...) into their longhands, for the cascade.

import (
	"slices"
	"strconv"
	"strings"
)

// logical longhands and the physical ones they map to (horizontal-tb, ltr)
var cssLogicalToPhysical = map[string]string{
	"margin-block-start": "margin-top", "margin-block-end": "margin-bottom",
	"margin-inline-start": "margin-left", "margin-inline-end": "margin-right",
	"padding-block-start": "padding-top", "padding-block-end": "padding-bottom",
	"padding-inline-start": "padding-left", "padding-inline-end": "padding-right",
	"inset-block-start": "top", "inset-block-end": "bottom", "inset-inline-start": "left", "inset-inline-end": "right",
	"border-block-start-width": "border-top-width", "border-block-end-width": "border-bottom-width",
	"border-inline-start-width": "border-left-width", "border-inline-end-width": "border-right-width",
	"border-block-start-style": "border-top-style", "border-block-end-style": "border-bottom-style",
	"border-inline-start-style": "border-left-style", "border-inline-end-style": "border-right-style",
	"border-block-start-color": "border-top-color", "border-block-end-color": "border-bottom-color",
	"border-inline-start-color": "border-left-color", "border-inline-end-color": "border-right-color",
	"border-start-start-radius": "border-top-left-radius", "border-start-end-radius": "border-top-right-radius",
	"border-end-start-radius": "border-bottom-left-radius", "border-end-end-radius": "border-bottom-right-radius",
	"inline-size": "width", "block-size": "height", "min-inline-size": "min-width", "min-block-size": "min-height",
	"max-inline-size": "max-width", "max-block-size": "max-height",
	"scroll-margin-block-start": "scroll-margin-top", "scroll-margin-block-end": "scroll-margin-bottom",
	"scroll-margin-inline-start": "scroll-margin-left", "scroll-margin-inline-end": "scroll-margin-right",
	"scroll-padding-block-start": "scroll-padding-top", "scroll-padding-block-end": "scroll-padding-bottom",
	"scroll-padding-inline-start": "scroll-padding-left", "scroll-padding-inline-end": "scroll-padding-right",
	"overscroll-behavior-inline": "overscroll-behavior-x", "overscroll-behavior-block": "overscroll-behavior-y",
	"overflow-inline": "overflow-x", "overflow-block": "overflow-y",
	"contain-intrinsic-inline-size": "contain-intrinsic-width", "contain-intrinsic-block-size": "contain-intrinsic-height",
	"-webkit-border-horizontal-spacing": "", "-webkit-border-vertical-spacing": "",
}

var cssPhysicalToLogical = map[string]string{}

// cssLigatureGroups are the keywords of font-variant-ligatures, each also
// with "no-".
var cssLigatureGroups = []string{"common-ligatures", "discretionary-ligatures", "historical-ligatures", "contextual"}

func init() {
	for l, p := range cssLogicalToPhysical {
		if p != "" {
			cssPhysicalToLogical[p] = l
		}
	}
	// the logical border shorthands set the logical longhands
	for _, name := range []string{"border-block", "border-inline", "border-block-start", "border-block-end", "border-inline-start", "border-inline-end"} {
		cssWholeShorthands[name] = cssLeafLonghands(name)
	}
}

var cssTextBoxTrims = map[string]bool{"none": true, "trim-start": true, "trim-end": true, "trim-both": true}

// cssTextEdges are the keywords of text-box-edge.
var cssTextEdges = map[string]bool{"auto": true, "text": true, "cap": true, "ex": true, "alphabetic": true}

// cssTextBoxEdge validates and serializes a text-box-edge as Chrome does:
// auto, text, or an over edge (text, cap, ex) and an under edge (text,
// alphabetic); "text text" is "text".
func cssTextBoxEdge(kw []string) (string, bool) {
	switch len(kw) {
	case 0:
		return "auto", true
	case 1:
		if kw[0] == "auto" || kw[0] == "text" {
			return kw[0], true
		}
		return "", false
	}
	over := kw[0] == "text" || kw[0] == "cap" || kw[0] == "ex"
	under := kw[1] == "text" || kw[1] == "alphabetic"
	if len(kw) > 2 || !over || !under {
		return "", false
	}
	if kw[0] == "text" && kw[1] == "text" {
		return "text", true
	}
	return kw[0] + " " + kw[1], true
}

// cssTextBoxText serializes text-box from its longhands, shortest first.
func cssTextBoxText(trim, edge string) string {
	switch {
	case trim == "none" && edge == "auto":
		return "normal"
	case edge == "auto":
		return trim
	case trim == "trim-both":
		return edge
	}
	return trim + " " + edge
}

var cssBorderStyles = map[string]bool{"none": true, "hidden": true, "dotted": true, "dashed": true, "solid": true,
	"double": true, "groove": true, "ridge": true, "inset": true, "outset": true}

// cssLeafLonghands lists the longhands a whole shorthand sets.
func cssLeafLonghands(name string) []string {
	switch name {
	case "border-image", "-webkit-border-image":
		return cssBorderImageLonghands
	case "border":
		return []string{"border-top-width", "border-right-width", "border-bottom-width", "border-left-width",
			"border-top-style", "border-right-style", "border-bottom-style", "border-left-style",
			"border-top-color", "border-right-color", "border-bottom-color", "border-left-color",
			"border-image-source", "border-image-slice", "border-image-width", "border-image-outset", "border-image-repeat"}
	case "background":
		return []string{"background-color", "background-image", "background-position-x", "background-position-y",
			"background-size", "background-repeat", "background-attachment", "background-origin", "background-clip"}
	case "font":
		return []string{"font-style", "font-variant-caps", "font-variant-ligatures", "font-variant-numeric",
			"font-variant-east-asian", "font-variant-alternates", "font-variant-position", "font-variant-emoji",
			"font-weight", "font-stretch", "font-size", "line-height", "font-family", "font-kerning",
			"font-optical-sizing", "font-feature-settings", "font-variation-settings", "font-size-adjust", "font-language-override"}
	case "background-position":
		return []string{"background-position-x", "background-position-y"}
	case "border-block", "border-inline":
		// logical longhands: their sides depend on the writing mode and
		// direction (css_logical.go)
		return []string{name + "-start-width", name + "-end-width", name + "-start-style", name + "-end-style",
			name + "-start-color", name + "-end-color"}
	case "border-block-start", "border-block-end", "border-inline-start", "border-inline-end":
		return []string{name + "-width", name + "-style", name + "-color"}
	}
	return cssWholeShorthands[name]
}

func cssExpandWholeText(name, value string) ([][2]string, bool) {
	return cssExpandWhole(name, cssTrimWS(cssParseComponents(value)), nil)
}

// cssExpandWhole expands a whole shorthand into [longhand, value] pairs.
func cssExpandWhole(name string, vals []cssValue, _ any) ([][2]string, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 0 {
		return nil, false
	}
	if len(vals) == 1 && vals[0].isToken(tkIdent) && cssIsWideKeyword(vals[0].tok.value) {
		kw := strings.ToLower(vals[0].tok.value)
		var out [][2]string
		for _, l := range cssLeafLonghands(name) {
			out = append(out, [2]string{l, kw})
		}
		return out, true
	}
	switch name {
	case "font":
		return cssExpandFont(vals)
	case "background":
		return cssExpandBackground(vals)
	case "background-position":
		// one position per layer, comma separated
		var xs, ys []string
		for _, layer := range cssSplitCommas(vals) {
			x, y, ok := cssParseBgPosition(cssTrimWS(layer))
			if !ok {
				return nil, false
			}
			xs, ys = append(xs, x), append(ys, y)
		}
		return [][2]string{{"background-position-x", strings.Join(xs, ", ")}, {"background-position-y", strings.Join(ys, ", ")}}, true
	case "border", "border-top", "border-right", "border-bottom", "border-left", "outline", "column-rule", "-webkit-text-stroke",
		"border-block", "border-inline", "border-block-start", "border-block-end", "border-inline-start", "border-inline-end":
		return cssExpandBorderLike(name, vals)
	case "flex":
		return cssExpandFlex(vals)
	case "flex-flow":
		var dir, wrap string
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return nil, false
			}
			k := strings.ToLower(p[0].tok.value)
			switch k {
			case "row", "row-reverse", "column", "column-reverse":
				if dir != "" {
					return nil, false
				}
				dir = k
			case "nowrap", "wrap", "wrap-reverse":
				if wrap != "" {
					return nil, false
				}
				wrap = k
			default:
				return nil, false
			}
		}
		if dir == "" {
			dir = "row"
		}
		if wrap == "" {
			wrap = "nowrap"
		}
		return [][2]string{{"flex-direction", dir}, {"flex-wrap", wrap}}, true
	case "gap":
		parts := cssSplitSpaces(vals)
		if len(parts) > 2 {
			return nil, false
		}
		var out []string
		for _, p := range parts {
			v, ok := cssNormalizeValue("row-gap", p)
			if !ok {
				return nil, false
			}
			out = append(out, v)
		}
		if len(out) == 1 {
			out = append(out, out[0])
		}
		return [][2]string{{"row-gap", out[0]}, {"column-gap", out[1]}}, true
	case "place-content", "place-items", "place-self":
		longs := cssWholeShorthands[name]
		parts := cssSplitSpaces(vals)
		var a, b string
		var ok bool
		switch len(parts) {
		case 1:
			if a, ok = cssNormalizeValue(longs[0], parts[0]); !ok {
				return nil, false
			}
			b = a
			if b == "baseline" || b == "last baseline" {
				b = "start"
				if name != "place-content" {
					b = a
				}
			}
		case 2:
			if a, ok = cssNormalizeValue(longs[0], parts[0]); !ok {
				// "first baseline" / "last baseline" as one
				if v, ok2 := cssNormalizeValue(longs[0], vals); ok2 {
					return [][2]string{{longs[0], v}, {longs[1], v}}, true
				}
				return nil, false
			}
			if b, ok = cssNormalizeValue(longs[1], parts[1]); !ok {
				return nil, false
			}
		default:
			return nil, false
		}
		return [][2]string{{longs[0], a}, {longs[1], b}}, true
	case "list-style":
		return cssExpandListStyle(vals)
	case "columns":
		var w, n string
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 {
				return nil, false
			}
			switch {
			case p[0].isIdent("auto"):
				if w == "" {
					w = "auto"
				} else {
					n = "auto"
				}
			case p[0].isToken(tkNumber):
				n = cssNumberString(p[0].tok.num)
			default:
				v, ok := cssLengthValue(&p[0], false, true, false)
				if !ok {
					return nil, false
				}
				w = v
			}
		}
		if w == "" {
			w = "auto"
		}
		if n == "" {
			n = "auto"
		}
		return [][2]string{{"column-width", w}, {"column-count", n}}, true
	case "text-decoration":
		return cssExpandTextDecoration(vals)
	case "border-radius":
		return cssExpandRadius(vals)
	case "transition", "animation":
		return cssExpandAnimation(name, vals)
	case "animation-range":
		return cssExpandAnimationRange(vals)
	case "white-space":
		if len(vals) == 1 && vals[0].isToken(tkIdent) {
			switch strings.ToLower(vals[0].tok.value) {
			case "normal":
				return [][2]string{{"white-space-collapse", "collapse"}, {"text-wrap-mode", "wrap"}}, true
			case "pre":
				return [][2]string{{"white-space-collapse", "preserve"}, {"text-wrap-mode", "nowrap"}}, true
			case "nowrap":
				return [][2]string{{"white-space-collapse", "collapse"}, {"text-wrap-mode", "nowrap"}}, true
			case "pre-wrap":
				return [][2]string{{"white-space-collapse", "preserve"}, {"text-wrap-mode", "wrap"}}, true
			case "pre-line":
				return [][2]string{{"white-space-collapse", "preserve-breaks"}, {"text-wrap-mode", "wrap"}}, true
			case "break-spaces":
				return [][2]string{{"white-space-collapse", "break-spaces"}, {"text-wrap-mode", "wrap"}}, true
			}
		}
		// <'white-space-collapse'> || <'text-wrap-mode'> (CSS Text 4)
		col, wrap := "", ""
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return nil, false
			}
			switch k := strings.ToLower(p[0].tok.value); k {
			case "collapse", "preserve", "preserve-breaks", "preserve-spaces", "break-spaces":
				if col != "" {
					return nil, false
				}
				col = k
			case "wrap", "nowrap":
				if wrap != "" {
					return nil, false
				}
				wrap = k
			default:
				return nil, false
			}
		}
		if col == "" && wrap == "" {
			return nil, false
		}
		if col == "" {
			col = "collapse"
		}
		if wrap == "" {
			wrap = "wrap"
		}
		return [][2]string{{"white-space-collapse", col}, {"text-wrap-mode", wrap}}, true
	case "text-box":
		// normal | <'text-box-trim'> || <'text-box-edge'>
		var trim string
		var edge []string
		for i, p := range cssSplitSpaces(vals) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return nil, false
			}
			k := strings.ToLower(p[0].tok.value)
			switch {
			case k == "normal" && len(vals) == 1:
				return [][2]string{{"text-box-trim", "none"}, {"text-box-edge", "auto"}}, true
			case cssTextBoxTrims[k] && trim == "" && (i == 0 || len(edge) > 0):
				trim = k
			case cssTextEdges[k] && len(edge) < 2:
				edge = append(edge, k)
			default:
				return nil, false
			}
		}
		e, ok := cssTextBoxEdge(edge)
		if !ok {
			return nil, false
		}
		if trim == "" {
			trim = "trim-both"
		}
		return [][2]string{{"text-box-trim", trim}, {"text-box-edge", e}}, true
	case "text-wrap":
		var mode, style string
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 || !p[0].isToken(tkIdent) {
				return nil, false
			}
			k := strings.ToLower(p[0].tok.value)
			switch k {
			case "wrap", "nowrap":
				mode = k
			case "auto", "balance", "pretty", "stable":
				style = k
			default:
				return nil, false
			}
		}
		if mode == "" {
			mode = "wrap"
		}
		if style == "" {
			style = "auto"
		}
		return [][2]string{{"text-wrap-mode", mode}, {"text-wrap-style", style}}, true
	case "font-variant":
		if len(vals) == 1 && (vals[0].isIdent("normal") || vals[0].isIdent("none")) {
			lig := "normal"
			if vals[0].isIdent("none") {
				lig = "none"
			}
			out := [][2]string{}
			for _, l := range cssWholeShorthands["font-variant"] {
				v := "normal"
				if l == "font-variant-ligatures" {
					v = lig
				}
				out = append(out, [2]string{l, v})
			}
			return out, true
		}
		out := [][2]string{}
		set := map[string][]string{}
		for _, p := range cssSplitSpaces(vals) {
			if len(p) != 1 {
				return nil, false
			}
			if !p[0].isToken(tkIdent) {
				if !p[0].fn {
					return nil, false
				}
				l := "font-variant-alternates"
				set[l] = append(set[l], cssSerializeValues(p))
				continue
			}
			k, l := strings.ToLower(p[0].tok.value), ""
			switch {
			case k == "normal" || k == "none":
				return nil, false // (alone)
			case cssProps["font-variant-caps"].keywords[k]:
				l = "font-variant-caps"
			case cssProps["font-variant-position"].keywords[k]:
				l = "font-variant-position"
			case cssProps["font-variant-emoji"].keywords[k]:
				l = "font-variant-emoji"
			case slices.Contains(cssLigatureGroups, strings.TrimPrefix(k, "no-")):
				l = "font-variant-ligatures"
			case k == "historical-forms":
				l = "font-variant-alternates"
			case slices.Contains([]string{"lining-nums", "oldstyle-nums", "proportional-nums", "tabular-nums", "diagonal-fractions",
				"stacked-fractions", "ordinal", "slashed-zero"}, k):
				l = "font-variant-numeric"
			case slices.Contains([]string{"jis78", "jis83", "jis90", "jis04", "simplified", "traditional", "full-width",
				"proportional-width", "ruby"}, k):
				l = "font-variant-east-asian"
			default:
				return nil, false
			}
			set[l] = append(set[l], k)
		}
		for _, l := range cssWholeShorthands["font-variant"] {
			v := "normal"
			if set[l] != nil {
				v = strings.Join(set[l], " ")
			}
			out = append(out, [2]string{l, v})
		}
		return out, true
	case "grid-area", "grid-row", "grid-column":
		// css-grid "Placement shorthands": an omitted end line copies its
		// start line when that is a lone <custom-ident>, else is auto; in
		// grid-area an omitted grid-column-start copies grid-row-start the
		// same way. grid-area: hdr sets all four lines to hdr.
		longs := cssWholeShorthands[name]
		parts := cssSplitOn(vals, "/")
		if len(parts) > len(longs) {
			return nil, false
		}
		lines := make([]string, len(longs))
		idents := make([]bool, len(longs))
		for i := range longs {
			if i < len(parts) {
				lines[i], idents[i] = cssGridLineText(cssTrimWS(parts[i]))
				continue
			}
			from := 0 // grid-row, grid-column: the end copies the start
			if len(longs) == 4 {
				from = map[int]int{1: 0, 2: 0, 3: 1}[i]
			}
			if idents[from] {
				lines[i], idents[i] = lines[from], true
			} else {
				lines[i] = "auto"
			}
		}
		out := make([][2]string, len(longs))
		for i, l := range longs {
			out[i] = [2]string{l, lines[i]}
		}
		return out, true
	case "grid-template":
		return cssExpandGridTemplate(vals)
	case "mask":
		return cssExpandMask(vals)
	case "border-image", "-webkit-border-image":
		return cssExpandBorderImage(name, vals)
	case "page-break-before", "page-break-after", "page-break-inside":
		if v := cssTrimWS(vals); len(v) == 1 && v[0].isToken(tkIdent) {
			k := strings.ToLower(v[0].tok.value)
			long := strings.TrimPrefix(name, "page-")
			switch {
			case k == "auto" || k == "avoid" || long != "break-inside" && (k == "left" || k == "right"):
				return [][2]string{{long, k}}, true
			case k == "always" && long != "break-inside":
				return [][2]string{{long, "page"}}, true
			}
		}
		return nil, false
	case "font-synthesis":
		// none, or which of these may be synthesized
		out := [][2]string{{"font-synthesis-weight", "none"}, {"font-synthesis-style", "none"}, {"font-synthesis-small-caps", "none"}}
		if len(vals) == 1 && vals[0].isIdent("none") {
			return out, true
		}
		for _, p := range cssSplitSpaces(vals) {
			at := -1
			for i, k := range [...]string{"weight", "style", "small-caps"} {
				if len(p) == 1 && p[0].isIdent(k) && out[i][1] == "none" {
					at = i
				}
			}
			if at < 0 {
				return nil, false
			}
			out[at][1] = "auto"
		}
		return out, true
	case "-webkit-column-break-before", "-webkit-column-break-after", "-webkit-column-break-inside":
		// auto, avoid, and always (a column break) for before and after
		if v := cssTrimWS(vals); len(v) == 1 && v[0].isToken(tkIdent) {
			k := strings.ToLower(v[0].tok.value)
			long := "break-" + strings.TrimPrefix(name, "-webkit-column-break-")
			switch {
			case k == "auto" || k == "avoid":
				return [][2]string{{long, k}}, true
			case k == "always" && long != "break-inside":
				return [][2]string{{long, "column"}}, true
			}
		}
		return nil, false
	case "grid":
		return cssExpandGrid(vals)
	case "position-try":
		v, ok, _ := cssNormalizeAnchorProp(name, vals)
		if !ok {
			return nil, false
		}
		order := "normal"
		switch f := strings.Fields(v); f[0] {
		case "most-width", "most-height", "most-block-size", "most-inline-size":
			order, v = f[0], strings.TrimSpace(strings.TrimPrefix(v, f[0]))
		}
		return [][2]string{{"position-try-order", order}, {"position-try-fallbacks", v}}, true
	case "text-emphasis":
		return cssExpandEmphasis(vals)
	case "container":
		longs := cssWholeShorthands[name]
		parts := cssSplitOn(vals, "/")
		out := [][2]string{}
		for i, l := range longs {
			v := "none"
			if i == 1 {
				v = "normal"
			}
			if i < len(parts) {
				v = cssSerializeValues(cssTrimWS(parts[i]))
			}
			out = append(out, [2]string{l, v})
		}
		return out, true
	}
	return nil, false
}

// cssExpandGridTemplate expands grid-template (CSS Grid §7.4): none;
// <grid-template-rows> / <grid-template-columns>; or rows drawn as area
// strings, each with its line names and track size, then optionally
// / <explicit-track-list>.
func cssExpandGridTemplate(vals []cssValue) ([][2]string, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 1 && vals[0].isIdent("none") {
		return [][2]string{{"grid-template-rows", "none"}, {"grid-template-columns", "none"}, {"grid-template-areas", "none"}}, true
	}
	parts := cssSplitOn(vals, "/")
	if len(parts) > 2 {
		return nil, false
	}
	art := false
	for i := range parts[0] {
		if parts[0][i].isToken(tkString) {
			art = true
		}
	}
	if !art {
		if len(parts) != 2 {
			return nil, false
		}
		rows, cols := cssSerializeValues(cssTrimWS(parts[0])), cssSerializeValues(cssTrimWS(parts[1]))
		if rows == "" || cols == "" {
			return nil, false
		}
		return [][2]string{{"grid-template-rows", rows}, {"grid-template-columns", cols}, {"grid-template-areas", "none"}}, true
	}
	var items []cssValue
	for _, v := range parts[0] {
		if !v.isWS() {
			items = append(items, v)
		}
	}
	var rows, areas, names []string
	flush := func() {
		if len(names) > 0 {
			rows = append(rows, "["+strings.Join(names, " ")+"]")
			names = nil
		}
	}
	for i := 0; i < len(items); i++ {
		v := items[i]
		switch {
		case v.block == '[':
			for _, n := range v.children {
				if n.isToken(tkIdent) {
					names = append(names, n.tok.value)
				} else if !n.isWS() {
					return nil, false
				}
			}
		case v.isToken(tkString):
			flush()
			cells, ok := cssGridAreaRow(v.tok.value)
			if !ok || len(cells) == 0 {
				return nil, false
			}
			areas = append(areas, `"`+strings.Join(cells, " ")+`"`)
			size := "auto"
			if i+1 < len(items) && items[i+1].block != '[' && !items[i+1].isToken(tkString) {
				size = cssSerializeValues(items[i+1 : i+2])
				i++
			}
			rows = append(rows, size)
		default:
			return nil, false // a track size without its row
		}
	}
	flush()
	area := strings.Join(areas, " ")
	if _, ok := cssGridAreas(area); !ok {
		return nil, false
	}
	cols := "none"
	if len(parts) == 2 {
		if cols = cssSerializeValues(cssTrimWS(parts[1])); cols == "" {
			return nil, false
		}
	}
	return [][2]string{{"grid-template-rows", strings.Join(rows, " ")}, {"grid-template-columns", cols}, {"grid-template-areas", area}}, true
}

// cssGridTemplateText serializes grid-template from its longhands: rows /
// columns, or with areas each row's line names, string and size (auto
// left out), then / columns.
func cssGridTemplateText(rows, cols, areas string) string {
	if areas == "none" {
		if rows == "none" && cols == "none" {
			return "none"
		}
		return rows + " / " + cols
	}
	strs, ok := cssGridAreas(areas)
	if !ok {
		return ""
	}
	// rows' sizes and the line names between them
	var sizes []string
	names := []string{""}
	if rows != "none" {
		for _, v := range cssTrimWS(cssParseComponents(rows)) {
			switch {
			case v.isWS():
			case v.block == '[':
				names[len(names)-1] = cssSerializeValues([]cssValue{v})
			default:
				sizes = append(sizes, cssSerializeValues([]cssValue{v}))
				names = append(names, "")
			}
		}
	}
	var parts []string
	for i, r := range strs {
		if i < len(names) && names[i] != "" {
			parts = append(parts, names[i])
		}
		parts = append(parts, `"`+strings.Join(r, " ")+`"`)
		if i < len(sizes) && sizes[i] != "auto" {
			parts = append(parts, sizes[i])
		}
	}
	if n := len(strs); n < len(names) && names[n] != "" {
		parts = append(parts, names[n])
	}
	out := strings.Join(parts, " ")
	if cols != "none" {
		out += " / " + cols
	}
	return out
}

// cssExpandGrid expands grid (CSS Grid §7.8): a grid-template value, or
// rows / auto-flow [dense] [auto-columns], or auto-flow [dense]
// [auto-rows] / columns. The longhands it leaves out reset.
func cssExpandGrid(vals []cssValue) ([][2]string, bool) {
	parts := cssSplitOn(cssTrimWS(vals), "/")
	// autoFlow reads auto-flow && dense? and the remaining track sizes
	autoFlow := func(p []cssValue) (bool, bool, string) {
		flow, dense := false, false
		var rest []cssValue
		for _, v := range cssTrimWS(p) {
			switch {
			case v.isIdent("auto-flow") && !flow:
				flow = true
			case v.isIdent("dense") && !dense:
				dense = true
			default:
				rest = append(rest, v)
			}
		}
		size := cssSerializeValues(cssTrimWS(rest))
		if size == "" {
			size = "auto"
		}
		return flow, dense, size
	}
	if len(parts) == 2 {
		if flow, dense, size := autoFlow(parts[0]); flow {
			cols := cssSerializeValues(cssTrimWS(parts[1]))
			f := "row"
			if dense {
				f = "row dense"
			}
			return [][2]string{{"grid-template-rows", "none"}, {"grid-template-columns", cols}, {"grid-template-areas", "none"},
				{"grid-auto-rows", size}, {"grid-auto-columns", "auto"}, {"grid-auto-flow", f}}, cols != ""
		}
		if flow, dense, size := autoFlow(parts[1]); flow {
			rows := cssSerializeValues(cssTrimWS(parts[0]))
			f := "column"
			if dense {
				f = "column dense"
			}
			return [][2]string{{"grid-template-rows", rows}, {"grid-template-columns", "none"}, {"grid-template-areas", "none"},
				{"grid-auto-rows", "auto"}, {"grid-auto-columns", size}, {"grid-auto-flow", f}}, rows != ""
		}
	}
	out, ok := cssExpandGridTemplate(vals)
	if !ok {
		return nil, false
	}
	return append(out, [2]string{"grid-auto-rows", "auto"}, [2]string{"grid-auto-columns", "auto"}, [2]string{"grid-auto-flow", "row"}), true
}

// cssGridPlacementText serializes grid-area, grid-row or grid-column from
// their lines: trailing lines the shorthand would set by itself are left
// out (see the expansion above).
func cssGridPlacementText(lines []string) string {
	isIdent := func(v string) bool {
		if v == "auto" || v == "" || strings.ContainsRune(v, ' ') {
			return false
		}
		_, err := strconv.Atoi(v)
		return err != nil
	}
	n := len(lines)
	for ; n > 1; n-- {
		from := 0
		if len(lines) == 4 {
			from = map[int]int{1: 0, 2: 0, 3: 1}[n-1]
		}
		want := "auto"
		if isIdent(lines[from]) {
			want = lines[from]
		}
		if lines[n-1] != want {
			break
		}
	}
	return strings.Join(lines[:n], " / ")
}

// cssGridLineText serializes a <grid-line> the way Chrome does (span first,
// then the integer, then the name: "foo 2" is "2 foo") and reports whether
// it is a lone <custom-ident>.
func cssGridLineText(vals []cssValue) (string, bool) {
	var span, num, ident string
	n := 0
	for _, v := range vals {
		if v.isWS() {
			continue
		}
		n++
		switch {
		case v.isIdent("span"):
			span = "span"
		case v.isToken(tkNumber):
			num = cssSerializeValues([]cssValue{v})
		case v.isToken(tkIdent) && ident == "":
			ident = v.tok.value
		default:
			return cssSerializeValues(vals), false
		}
	}
	if n == 1 && ident != "" {
		return ident, !strings.EqualFold(ident, "auto")
	}
	var parts []string
	for _, p := range []string{span, num, ident} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) != n {
		return cssSerializeValues(vals), false
	}
	return strings.Join(parts, " "), false
}

// cssSplitOn splits component values at a top-level delimiter.
func cssSplitOn(vals []cssValue, delim string) [][]cssValue {
	var out [][]cssValue
	start := 0
	for i := range vals {
		if vals[i].isDelim(delim) {
			out = append(out, vals[start:i])
			start = i + 1
		}
	}
	return append(out, vals[start:])
}

func cssExpandFont(vals []cssValue) ([][2]string, bool) {
	// system fonts
	if len(vals) == 1 && vals[0].isToken(tkIdent) {
		switch strings.ToLower(vals[0].tok.value) {
		case "caption", "icon", "menu", "message-box", "small-caption", "status-bar", "-webkit-small-control",
			"-webkit-control", "-webkit-mini-control":
			return slices.Concat([][2]string{{"font-style", "normal"}, {"font-weight", "400"}, {"font-size", "13.3333px"},
				{"line-height", "normal"}, {"font-family", "system-ui"}, {"font-variant-caps", "normal"},
				{"font-stretch", "100%"}}, cssFontResets), true
		}
	}
	style, variant, weight, stretch := "", "", "", ""
	i := 0
	n := 0
	for i < len(vals) {
		v := &vals[i]
		if v.isWS() {
			i++
			continue
		}
		if n >= 4 {
			break
		}
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			matched := true
			switch {
			case k == "normal":
				// normal applies to any of the four
			case k == "italic" || k == "oblique":
				if style != "" {
					return nil, false
				}
				style = k
			case k == "small-caps":
				if variant != "" {
					return nil, false
				}
				variant = k
			case k == "bold" || k == "bolder" || k == "lighter":
				if weight != "" {
					return nil, false
				}
				weight = k
			case cssFontStretchKeyword(k) != "":
				if stretch != "" {
					return nil, false
				}
				stretch = cssFontStretchKeyword(k)
			default:
				matched = false
			}
			if !matched {
				break
			}
			i++
			n++
			continue
		}
		if v.isToken(tkNumber) && v.tok.num >= 1 && v.tok.num <= 1000 {
			// a number is a weight unless it is followed by a font size slot
			if weight != "" {
				return nil, false
			}
			weight = cssNumberString(v.tok.num)
			i++
			n++
			continue
		}
		if v.fn && strings.EqualFold(v.tok.value, "calc") {
			if c, ok := cssParseCalc(v); ok && c.kind() == "number" {
				if weight != "" {
					return nil, false
				}
				weight = cssNumberString(c.terms[""])
				i++
				n++
				continue
			}
		}
		break
	}
	rest := cssTrimWS(vals[i:])
	if len(rest) == 0 {
		return nil, false
	}
	// font-size [/ line-height]
	size, ok := cssNormalizeValue("font-size", rest[:1])
	if !ok {
		return nil, false
	}
	rest = cssTrimWS(rest[1:])
	lh := "normal"
	if len(rest) > 0 && rest[0].isDelim("/") {
		rest = cssTrimWS(rest[1:])
		if len(rest) == 0 {
			return nil, false
		}
		if lh, ok = cssNormalizeValue("line-height", rest[:1]); !ok {
			return nil, false
		}
		rest = cssTrimWS(rest[1:])
	}
	fam, ok := cssNormalizeFontFamily(rest)
	if !ok {
		return nil, false
	}
	if style == "" {
		style = "normal"
	}
	if variant == "" {
		variant = "normal"
	}
	if weight == "" {
		weight = "normal"
	}
	if stretch == "" {
		stretch = "normal"
	}
	return slices.Concat([][2]string{{"font-style", style}, {"font-variant-caps", variant}, {"font-weight", weight},
		{"font-stretch", stretch}, {"font-size", size}, {"line-height", lh}, {"font-family", fam}}, cssFontResets), true
}

// cssFontResets are the properties the font shorthand resets without
// taking a value for them.
var cssFontResets = [][2]string{
	{"font-variant-ligatures", "normal"}, {"font-variant-numeric", "normal"}, {"font-variant-east-asian", "normal"},
	{"font-variant-alternates", "normal"}, {"font-variant-position", "normal"}, {"font-variant-emoji", "normal"},
	{"font-kerning", "auto"}, {"font-optical-sizing", "auto"}, {"font-feature-settings", "normal"},
	{"font-variation-settings", "normal"}, {"font-size-adjust", "none"}, {"font-language-override", "normal"},
}

func cssFontStretchKeyword(k string) string {
	switch k {
	case "ultra-condensed":
		return "50%"
	case "extra-condensed":
		return "62.5%"
	case "condensed":
		return "75%"
	case "semi-condensed":
		return "87.5%"
	case "semi-expanded":
		return "112.5%"
	case "expanded":
		return "125%"
	case "extra-expanded":
		return "150%"
	case "ultra-expanded":
		return "200%"
	}
	return ""
}

func cssExpandBorderLike(name string, vals []cssValue) ([][2]string, bool) {
	var width, style, color string
	for _, p := range cssSplitSpaces(vals) {
		if len(p) != 1 {
			return nil, false
		}
		v := &p[0]
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			if name != "-webkit-text-stroke" && cssBorderStyles[k] && (k != "hidden" || name != "outline") || k == "auto" && name == "outline" {
				if style != "" {
					return nil, false
				}
				style = k
				continue
			}
			if k == "thin" || k == "medium" || k == "thick" {
				if width != "" {
					return nil, false
				}
				width = k
				continue
			}
		}
		if lv, ok := cssLengthValue(v, false, true, false); ok {
			if width != "" {
				return nil, false
			}
			width = lv
			continue
		}
		if cv, ok := cssColorSpecified(v); ok {
			if color != "" {
				return nil, false
			}
			color = cv
			continue
		}
		return nil, false
	}
	if width == "" {
		width = "medium"
		if name == "-webkit-text-stroke" {
			width = "0px"
		}
	}
	if style == "" {
		style = "none"
	}
	if color == "" {
		color = "currentcolor"
	}
	sides := map[string][]string{
		"border":        {"top", "right", "bottom", "left"},
		"border-top":    {"top"},
		"border-right":  {"right"},
		"border-bottom": {"bottom"},
		"border-left":   {"left"},
		"border-block":  {"block-start", "block-end"}, "border-inline": {"inline-start", "inline-end"},
		"border-block-start": {"block-start"}, "border-block-end": {"block-end"},
		"border-inline-start": {"inline-start"}, "border-inline-end": {"inline-end"},
	}
	var out [][2]string
	switch name {
	case "outline":
		return [][2]string{{"outline-width", width}, {"outline-style", style}, {"outline-color", color}}, true
	case "-webkit-text-stroke":
		return [][2]string{{"-webkit-text-stroke-width", width}, {"-webkit-text-stroke-color", color}}, true
	case "column-rule":
		return [][2]string{{"column-rule-width", width}, {"column-rule-style", style}, {"column-rule-color", color}}, true
	}
	for _, s := range sides[name] {
		out = append(out, [2]string{"border-" + s + "-width", width}, [2]string{"border-" + s + "-style", style},
			[2]string{"border-" + s + "-color", color})
	}
	if name == "border" {
		out = append(out, [2]string{"border-image-source", "none"}, [2]string{"border-image-slice", "100%"},
			[2]string{"border-image-width", "1"}, [2]string{"border-image-outset", "0"}, [2]string{"border-image-repeat", "stretch"})
	}
	return out, true
}

func cssExpandFlex(vals []cssValue) ([][2]string, bool) {
	if len(vals) == 1 && vals[0].isToken(tkIdent) {
		switch strings.ToLower(vals[0].tok.value) {
		case "none":
			return [][2]string{{"flex-grow", "0"}, {"flex-shrink", "0"}, {"flex-basis", "auto"}}, true
		case "auto":
			return [][2]string{{"flex-grow", "1"}, {"flex-shrink", "1"}, {"flex-basis", "auto"}}, true
		}
	}
	var nums []string
	basis := ""
	for _, p := range cssSplitSpaces(vals) {
		if len(p) != 1 {
			return nil, false
		}
		v := &p[0]
		if v.isToken(tkNumber) && v.tok.num >= 0 && !(v.tok.num == 0 && len(nums) == 2) {
			if len(nums) >= 2 || basis != "" && len(nums) == 0 && false {
				return nil, false
			}
			nums = append(nums, cssNumberString(v.tok.num))
			continue
		}
		if v.fn {
			if c, ok := cssParseCalc(v); ok && c.kind() == "number" {
				nums = append(nums, cssNumberString(c.terms[""]))
				continue
			}
		}
		if basis != "" {
			return nil, false
		}
		if v.isToken(tkNumber) && v.tok.num == 0 {
			basis = "0px"
			continue
		}
		b, ok := cssNormalizeValue("flex-basis", p)
		if !ok {
			return nil, false
		}
		basis = b
	}
	if len(nums) == 0 && basis == "" {
		return nil, false
	}
	grow, shrink := "1", "1"
	if len(nums) > 0 {
		grow = nums[0]
	}
	if len(nums) > 1 {
		shrink = nums[1]
	}
	if basis == "" {
		basis = "0%"
	}
	return [][2]string{{"flex-grow", grow}, {"flex-shrink", shrink}, {"flex-basis", basis}}, true
}

func cssExpandListStyle(vals []cssValue) ([][2]string, bool) {
	var typ, pos, img string
	nones := 0
	for _, p := range cssSplitSpaces(vals) {
		if len(p) != 1 {
			return nil, false
		}
		v := &p[0]
		switch {
		case v.isIdent("none"):
			nones++
		case v.isIdent("inside") || v.isIdent("outside"):
			if pos != "" {
				return nil, false
			}
			pos = strings.ToLower(v.tok.value)
		case v.isToken(tkURL) || v.fn && (strings.HasSuffix(strings.ToLower(v.tok.value), "gradient") || strings.EqualFold(v.tok.value, "url")):
			if img != "" {
				return nil, false
			}
			img = cssSerializeValues(p)
		case v.isToken(tkIdent) || v.isToken(tkString) || v.fn:
			if typ != "" {
				return nil, false
			}
			typ = cssSerializeValues(p)
		default:
			return nil, false
		}
	}
	for ; nones > 0; nones-- {
		if typ == "" {
			typ = "none"
		} else if img == "" {
			img = "none"
		} else {
			return nil, false
		}
	}
	if typ == "" {
		typ = "disc"
	}
	if pos == "" {
		pos = "outside"
	}
	if img == "" {
		img = "none"
	}
	return [][2]string{{"list-style-type", typ}, {"list-style-position", pos}, {"list-style-image", img}}, true
}

// cssDecorationLines puts the lines of a text decoration in their order.
func cssDecorationLines(lines []string) string {
	var out []string
	for _, k := range [...]string{"none", "spelling-error", "grammar-error", "underline", "overline", "line-through", "blink"} {
		if slices.Contains(lines, k) {
			out = append(out, k)
		}
	}
	return strings.Join(out, " ")
}

func cssExpandTextDecoration(vals []cssValue) ([][2]string, bool) {
	var lines []string
	style, color, thick := "", "", ""
	for _, p := range cssSplitSpaces(vals) {
		if len(p) != 1 {
			return nil, false
		}
		v := &p[0]
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			switch k {
			case "none", "underline", "overline", "line-through", "blink":
				lines = append(lines, k)
				continue
			case "solid", "double", "dotted", "dashed", "wavy":
				style = k
				continue
			case "auto", "from-font":
				thick = k
				continue
			}
		}
		if cv, ok := cssColorSpecified(v); ok {
			color = cv
			continue
		}
		if lv, ok := cssLengthValue(v, true, false, false); ok {
			thick = lv
			continue
		}
		return nil, false
	}
	line := "none"
	if len(lines) > 0 {
		line = cssDecorationLines(lines)
	}
	if style == "" {
		style = "solid"
	}
	if color == "" {
		color = "currentcolor"
	}
	if thick == "" {
		thick = "auto"
	}
	return [][2]string{{"text-decoration-line", line}, {"text-decoration-style", style}, {"text-decoration-color", color},
		{"text-decoration-thickness", thick}}, true
}

func cssExpandRadius(vals []cssValue) ([][2]string, bool) {
	halves := cssSplitOn(vals, "/")
	if len(halves) > 2 {
		return nil, false
	}
	var sets [2][4]string
	for h := 0; h < 2; h++ {
		src := halves[0]
		if h == 1 {
			if len(halves) < 2 {
				sets[1] = sets[0]
				continue
			}
			src = halves[1]
		}
		var vs []string
		for _, p := range cssSplitSpaces(cssTrimWS(src)) {
			if len(p) != 1 {
				return nil, false
			}
			lv, ok := cssLengthValue(&p[0], true, true, false)
			if !ok {
				return nil, false
			}
			vs = append(vs, lv)
		}
		switch len(vs) {
		case 1:
			sets[h] = [4]string{vs[0], vs[0], vs[0], vs[0]}
		case 2:
			sets[h] = [4]string{vs[0], vs[1], vs[0], vs[1]}
		case 3:
			sets[h] = [4]string{vs[0], vs[1], vs[2], vs[1]}
		case 4:
			sets[h] = [4]string{vs[0], vs[1], vs[2], vs[3]}
		default:
			return nil, false
		}
	}
	names := []string{"border-top-left-radius", "border-top-right-radius", "border-bottom-right-radius", "border-bottom-left-radius"}
	var out [][2]string
	for i, n := range names {
		v := sets[0][i]
		if sets[1][i] != v {
			v += " " + sets[1][i]
		}
		out = append(out, [2]string{n, v})
	}
	return out, true
}

// An animation range is a start and an optional end. A named start
// without an end spans the rest of that named range.
func cssExpandAnimationRange(vals []cssValue) ([][2]string, bool) {
	var starts, ends []string
	for _, layer := range cssSplitCommas(vals) {
		parts := cssSplitSpaces(cssTrimWS(layer))
		take := func() (name, value string) {
			if len(parts) == 0 || len(parts[0]) != 1 {
				return "", ""
			}
			if v := parts[0][0]; v.isToken(tkIdent) {
				parts = parts[1:]
				name = strings.ToLower(v.tok.value)
				switch name {
				case "normal":
					return "", name
				case "cover", "contain", "entry", "exit", "entry-crossing", "exit-crossing":
					if len(parts) == 0 || parts[0][0].isToken(tkIdent) {
						return name, name
					}
				default:
					return "", ""
				}
			}
			if len(parts[0]) != 1 {
				return "", ""
			}
			length, ok := cssLengthValue(&parts[0][0], true, false, false)
			if !ok {
				return "", ""
			}
			parts = parts[1:]
			return name, cssJoin(name, length)
		}
		name, start := take()
		end := "normal"
		if len(parts) > 0 {
			_, end = take()
		} else if name != "" {
			end = name
		}
		if start == "" || end == "" || len(parts) != 0 {
			return nil, false
		}
		starts, ends = append(starts, start), append(ends, end)
	}
	return [][2]string{{"animation-range-start", strings.Join(starts, ", ")},
		{"animation-range-end", strings.Join(ends, ", ")}}, len(starts) > 0
}

func cssExpandAnimation(name string, vals []cssValue) ([][2]string, bool) {
	longs := cssWholeShorthands[name]
	cols := make([][]string, len(longs))
	for _, layer := range cssSplitCommas(vals) {
		layer = cssTrimWS(layer)
		vals := map[string]string{}
		times := 0
		for _, p := range cssSplitSpaces(layer) {
			s := cssSerializeValues(p)
			ls := strings.ToLower(s)
			v := &p[0]
			switch {
			case len(p) == 1 && v.isToken(tkDimension) && cssTimeUnits[strings.ToLower(v.tok.value)]:
				if times == 0 {
					vals[longs[1]] = ls
				} else {
					if name == "transition" {
						vals["transition-delay"] = ls
					} else {
						vals["animation-delay"] = ls
					}
				}
				times++
			case ls == "ease" || ls == "linear" || ls == "ease-in" || ls == "ease-out" || ls == "ease-in-out" ||
				ls == "step-start" || ls == "step-end" || v.fn && (strings.HasPrefix(ls, "cubic-bezier(") || strings.HasPrefix(ls, "steps(") || strings.HasPrefix(ls, "linear(")):
				vals[longs[2]] = s
			case name == "animation" && (ls == "infinite" || v.isToken(tkNumber)):
				vals["animation-iteration-count"] = ls
			case name == "animation" && (ls == "normal" && vals["animation-direction"] == "" || ls == "reverse" || ls == "alternate" || ls == "alternate-reverse"):
				vals["animation-direction"] = ls
			case name == "animation" && (ls == "forwards" || ls == "backwards" || ls == "both" || ls == "none" && vals["animation-fill-mode"] == "" && vals["animation-name"] != ""):
				vals["animation-fill-mode"] = ls
			case name == "animation" && (ls == "running" || ls == "paused"):
				vals["animation-play-state"] = ls
			case name == "transition" && (ls == "allow-discrete" || ls == "normal"):
				vals["transition-behavior"] = ls
			default:
				vals[longs[0]] = s
			}
		}
		for i, l := range longs {
			v, ok := vals[l]
			if !ok {
				v = cssProps[l].initial
				if l == "animation-duration" {
					v = "0s"
				}
			}
			cols[i] = append(cols[i], v)
		}
	}
	var out [][2]string
	for i, l := range longs {
		out = append(out, [2]string{l, strings.Join(cols[i], ", ")})
	}
	return out, true
}

// ---------------------------------------------------------------------------
// background

var cssBgRepeat = map[string]bool{"repeat-x": true, "repeat-y": true, "repeat": true, "space": true, "round": true, "no-repeat": true}
var cssBgBox = map[string]bool{"border-box": true, "padding-box": true, "content-box": true}

// cssOldBox are the names of boxes in -webkit-mask-clip, -webkit-mask-origin
// and -webkit-mask.
var cssOldBox = map[string]string{"border": "border-box", "padding": "padding-box", "content": "content-box"}

// cssMaskKeywords reports whether the keywords of a declaration of a mask
// property are its own: mask-composite, mask-clip and mask-origin don't take
// those of their -webkit- names, nor these theirs. name is that declared.
func cssMaskKeywords(name string, vals []cssValue) bool {
	var ok func(k string) bool
	switch name {
	case "mask-composite":
		ok = func(k string) bool { return k == "add" || k == "subtract" || k == "intersect" || k == "exclude" }
	case "-webkit-mask-composite":
		ok = func(k string) bool {
			switch k {
			case "clear", "copy", "source-over", "source-in", "source-out", "source-atop", "destination-over", "destination-in",
				"destination-out", "destination-atop", "xor", "plus-lighter":
				return true
			}
			return false
		}
	case "mask-clip", "mask-origin":
		ok = func(k string) bool { return k != "text" && cssOldBox[k] == "" }
	case "-webkit-mask-clip", "-webkit-mask-origin":
		ok = func(k string) bool { return k != "no-clip" && k != "fill-box" && k != "stroke-box" && k != "view-box" }
	case "mask":
		// (its other keywords are read by cssExpandMask)
		for i := range vals {
			if v := &vals[i]; v.isToken(tkIdent) && (v.isIdent("text") || cssOldBox[strings.ToLower(v.tok.value)] != "") {
				return false
			}
		}
		return true
	default:
		return true
	}
	for _, l := range cssSplitCommas(vals) {
		p := cssTrimWS(l)
		if len(p) != 1 || !p[0].isToken(tkIdent) || !ok(strings.ToLower(p[0].tok.value)) {
			return false
		}
	}
	return true
}

// cssValidLayers reports whether vals is a comma-separated list of values of
// a property with one for each background or mask layer.
func cssValidLayers(name string, vals []cssValue) bool {
	var layer func(ks []string, p [][]cssValue) bool
	switch name {
	case "background-attachment":
		layer = func(ks []string, _ [][]cssValue) bool {
			return len(ks) == 1 && (ks[0] == "scroll" || ks[0] == "fixed" || ks[0] == "local")
		}
	case "background-origin":
		layer = func(ks []string, _ [][]cssValue) bool { return len(ks) == 1 && cssBgBox[ks[0]] }
	case "background-clip":
		layer = func(ks []string, _ [][]cssValue) bool {
			switch len(ks) {
			case 1:
				return cssBgBox[ks[0]] || ks[0] == "text" || ks[0] == "border-area"
			case 2:
				return ks[0] == "text" && ks[1] == "border-area" || ks[0] == "border-area" && ks[1] == "text"
			}
			return false
		}
	case "mask-origin", "mask-clip":
		layer = func(ks []string, _ [][]cssValue) bool {
			if len(ks) != 1 {
				return false
			}
			switch k := ks[0]; k {
			case "fill-box", "stroke-box", "view-box":
				return true
			case "no-clip", "text": // (text: -webkit-mask-clip)
				return name == "mask-clip"
			default:
				return cssBgBox[k] || cssOldBox[k] != "" // (cssMaskKeywords)
			}
		}
	case "mask-mode":
		layer = func(ks []string, _ [][]cssValue) bool {
			return len(ks) == 1 && (ks[0] == "match-source" || ks[0] == "alpha" || ks[0] == "luminance")
		}
	case "background-repeat":
		layer = func(ks []string, _ [][]cssValue) bool {
			switch len(ks) {
			case 1:
				return cssBgRepeat[ks[0]]
			case 2:
				return cssBgRepeat[ks[0]] && cssBgRepeat[ks[1]] && !strings.HasPrefix(ks[0]+" "+ks[1], "repeat-") && !strings.Contains(ks[1], "-x") && !strings.Contains(ks[1], "-y")
			}
			return false
		}
	case "background-size":
		layer = func(ks []string, p [][]cssValue) bool {
			if len(ks) == 1 && (ks[0] == "cover" || ks[0] == "contain") {
				return true
			}
			if len(ks) == 0 || len(ks) > 2 {
				return false
			}
			for i, k := range ks {
				if k == "auto" {
					continue
				}
				if len(p[i]) != 1 {
					return false
				}
				if _, ok := cssLengthValue(&p[i][0], true, true, false); !ok {
					return false
				}
			}
			return true
		}
	default:
		return true
	}
	for _, l := range cssSplitCommas(vals) {
		p := cssSplitSpaces(l)
		ks := make([]string, len(p))
		for i := range p {
			if len(p[i]) == 1 && p[i][0].isToken(tkIdent) {
				ks[i] = strings.ToLower(p[i][0].tok.value)
			}
		}
		if !layer(ks, p) {
			return false
		}
	}
	return true
}

// cssSplitAtSlash splits space-separated parts further at "/" delimiters,
// which may touch their neighbors ("center/cover", "0 0/40px").
func cssSplitAtSlash(parts [][]cssValue) [][]cssValue {
	var out [][]cssValue
	for _, p := range parts {
		start := 0
		for i := range p {
			if p[i].isDelim("/") {
				if i > start {
					out = append(out, p[start:i])
				}
				out = append(out, p[i:i+1])
				start = i + 1
			}
		}
		if start < len(p) {
			out = append(out, p[start:])
		}
	}
	return out
}

func cssExpandBackground(vals []cssValue) ([][2]string, bool) {
	layers := cssSplitCommas(vals)
	var color string
	cols := map[string][]string{}
	for li, layer := range layers {
		layer = cssTrimWS(layer)
		if len(layer) == 0 {
			return nil, false
		}
		img, rep, att, posX, posY, size, origin, clip := "", "", "", "", "", "", "", ""
		parts := cssSplitAtSlash(cssSplitSpaces(layer))
		for i := 0; i < len(parts); i++ {
			p := parts[i]
			v := &p[0]
			if len(p) != 1 {
				return nil, false
			}
			k := ""
			if v.isToken(tkIdent) {
				k = strings.ToLower(v.tok.value)
			}
			switch {
			case k == "none" || v.isToken(tkURL) || v.fn && cssIsImageFunction(v.tok.value):
				if img != "" {
					return nil, false
				}
				if cssIsImageSet(v) {
					if _, ok := cssImageSetOptions(v); !ok {
						return nil, false
					}
				}
				if k == "none" {
					img = "none"
				} else {
					s, ok := cssNormalizeImage(v)
					if !ok {
						return nil, false
					}
					img = s
				}
			case cssBgRepeat[k]:
				if rep != "" {
					return nil, false
				}
				rep = k
				if (k == "repeat" || k == "space" || k == "round" || k == "no-repeat") && i+1 < len(parts) && len(parts[i+1]) == 1 && parts[i+1][0].isToken(tkIdent) {
					k2 := strings.ToLower(parts[i+1][0].tok.value)
					if k2 == "repeat" || k2 == "space" || k2 == "round" || k2 == "no-repeat" {
						rep = cssRepeatShort(k, k2)
						i++
					}
				}
			case k == "scroll" || k == "fixed" || k == "local":
				if att != "" {
					return nil, false
				}
				att = k
			case k == "text" || k == "border-area":
				// (a <bg-clip> only)
				switch {
				case clip == "":
					clip = k
				case clip == "text" && k == "border-area" || clip == "border-area" && k == "text":
					clip = "border-area text"
				default:
					return nil, false
				}
			case cssBgBox[k]:
				if origin == "" {
					origin = k
				} else if clip == "" {
					clip = k
				} else {
					return nil, false
				}
			case k == "left" || k == "right" || k == "top" || k == "bottom" || k == "center" || cssIsLengthish(v):
				if posX != "" {
					return nil, false
				}
				// collect position components
				j := i
				for j < len(parts) && len(parts[j]) == 1 {
					pv := &parts[j][0]
					pk := ""
					if pv.isToken(tkIdent) {
						pk = strings.ToLower(pv.tok.value)
					}
					if pk == "left" || pk == "right" || pk == "top" || pk == "bottom" || pk == "center" || cssIsLengthish(pv) {
						j++
						continue
					}
					break
				}
				var pvals []cssValue
				for k2 := i; k2 < j; k2++ {
					if k2 > i {
						pvals = append(pvals, cssValue{tok: cssTk{typ: tkWhitespace}})
					}
					pvals = append(pvals, parts[k2]...)
				}
				// a size after /
				x, y, ok := cssParseBgPosition(pvals)
				if !ok {
					return nil, false
				}
				posX, posY = x, y
				i = j - 1
				if j < len(parts) && len(parts[j]) == 1 && parts[j][0].isDelim("/") {
					// size: one or two values
					var svals []string
					k2 := j + 1
					for k2 < len(parts) && len(svals) < 2 && len(parts[k2]) == 1 {
						sv := &parts[k2][0]
						if sv.isIdent("auto") || sv.isIdent("cover") || sv.isIdent("contain") {
							svals = append(svals, strings.ToLower(sv.tok.value))
							k2++
							if svals[0] == "cover" || svals[0] == "contain" {
								break
							}
							continue
						}
						if lv, ok := cssLengthValue(sv, true, true, false); ok {
							svals = append(svals, lv)
							k2++
							continue
						}
						break
					}
					if len(svals) == 0 {
						return nil, false
					}
					if len(svals) == 1 && svals[0] != "cover" && svals[0] != "contain" {
						svals = append(svals, "auto")
					}
					size = strings.Join(svals, " ")
					if len(svals) == 2 && svals[1] == "auto" && svals[0] == "auto" {
						size = "auto"
					}
					i = k2 - 1
				}
			case k == "/":
				return nil, false
			default:
				if v.isDelim("/") {
					return nil, false
				}
				cv, ok := cssColorSpecified(v)
				if !ok || li != len(layers)-1 || color != "" {
					return nil, false
				}
				color = cv
			}
		}
		if img == "" {
			img = "none"
		}
		if rep == "" {
			rep = "repeat"
		}
		if att == "" {
			att = "scroll"
		}
		if posX == "" {
			posX, posY = "0%", "0%"
		}
		if size == "" {
			size = "auto"
		}
		if origin == "" {
			origin = "padding-box"
			if clip == "" {
				clip = "border-box"
			} else if clip != "text" {
				origin = "border-box"
			}
		}
		if clip == "" {
			clip = origin
		}
		cols["background-image"] = append(cols["background-image"], img)
		cols["background-repeat"] = append(cols["background-repeat"], rep)
		cols["background-attachment"] = append(cols["background-attachment"], att)
		cols["background-position-x"] = append(cols["background-position-x"], posX)
		cols["background-position-y"] = append(cols["background-position-y"], posY)
		cols["background-size"] = append(cols["background-size"], size)
		cols["background-origin"] = append(cols["background-origin"], origin)
		cols["background-clip"] = append(cols["background-clip"], clip)
	}
	if color == "" {
		color = "transparent"
	}
	out := [][2]string{{"background-color", color}}
	for _, l := range []string{"background-image", "background-position-x", "background-position-y", "background-size",
		"background-repeat", "background-attachment", "background-origin", "background-clip"} {
		out = append(out, [2]string{l, strings.Join(cols[l], ", ")})
	}
	return out, true
}

// cssExpandMask expands mask (CSS Masking §7): per layer <mask-reference>
// || <position> [/ <bg-size>] || <repeat-style> || <geometry-box> ||
// [<geometry-box> | no-clip] || <compositing-operator> || <masking-mode>.
// The layers parse as background layers once the mask-only keywords are
// taken out; the boxes default to border-box.
func cssExpandMask(vals []cssValue) ([][2]string, bool) {
	cols := map[string][]string{}
	for _, layer := range cssSplitCommas(vals) {
		var rest []cssValue
		composite, mode := "", ""
		var boxes []string
		for _, v := range cssTrimWS(layer) {
			k := ""
			if v.isToken(tkIdent) {
				k = strings.ToLower(v.tok.value)
			}
			switch {
			case k == "add" || k == "subtract" || k == "intersect" || k == "exclude":
				if composite != "" {
					return nil, false
				}
				composite = k
			case k == "alpha" || k == "luminance" || k == "match-source":
				if mode != "" {
					return nil, false
				}
				mode = k
			case k == "border-box" || k == "padding-box" || k == "content-box" || k == "fill-box" ||
				k == "stroke-box" || k == "view-box" || k == "no-clip" || k == "text" || cssOldBox[k] != "":
				if len(boxes) == 2 {
					return nil, false
				}
				boxes = append(boxes, k)
			case k == "scroll" || k == "fixed" || k == "local":
				return nil, false // background-attachment has no mask twin
			default:
				rest = append(rest, v)
			}
		}
		img, pos, size, rep := "none", "0% 0%", "auto", "repeat"
		if len(cssTrimWS(rest)) > 0 {
			bg, ok := cssExpandBackground(rest)
			if !ok {
				return nil, false
			}
			m := map[string]string{}
			for _, kv := range bg {
				m[kv[0]] = kv[1]
			}
			if m["background-color"] != "transparent" {
				return nil, false // a color is no mask layer
			}
			img, size, rep = m["background-image"], m["background-size"], m["background-repeat"]
			pos = m["background-position-x"] + " " + m["background-position-y"]
		}
		origin, clip := "border-box", "border-box"
		// one box sets both (no-clip and text only the clip), a second the
		// clip
		only := func(b string) bool { return b == "no-clip" || b == "text" }
		switch {
		case len(boxes) == 1 && only(boxes[0]):
			clip = boxes[0]
		case len(boxes) == 1:
			origin, clip = boxes[0], boxes[0]
		case len(boxes) == 2 && !only(boxes[0]):
			origin, clip = boxes[0], boxes[1]
		case len(boxes) == 2 && !only(boxes[1]):
			origin, clip = boxes[1], boxes[0]
		case len(boxes) == 2:
			return nil, false
		}
		if composite == "" {
			composite = "add"
		}
		if mode == "" {
			mode = "match-source"
		}
		for l, v := range map[string]string{"mask-image": img, "mask-position": pos, "mask-size": size, "mask-repeat": rep,
			"mask-origin": origin, "mask-clip": clip, "mask-composite": composite, "mask-mode": mode} {
			cols[l] = append(cols[l], v)
		}
	}
	var out [][2]string
	for _, l := range cssWholeShorthands["mask"] {
		out = append(out, [2]string{l, strings.Join(cols[l], ", ")})
	}
	return out, len(out) > 0 && len(cols["mask-image"]) > 0
}

// cssMaskText serializes mask from its longhands (get), layer by layer,
// leaving out the initial values as Chrome does ("none" if all are).
func cssMaskText(get func(string) string) string {
	split := func(v string) []string {
		var out []string
		for _, p := range cssSplitCommas(cssParseComponents(v)) {
			out = append(out, cssSerializeValues(cssTrimWS(p)))
		}
		return out
	}
	longs := cssWholeShorthands["mask"]
	cols := make([][]string, len(longs))
	n := 0
	for i, l := range longs {
		cols[i] = split(get(l))
		n = max(n, len(cols[i]))
	}
	at := func(i, layer int) string {
		if len(cols[i]) == 0 {
			return ""
		}
		return cols[i][layer%len(cols[i])]
	}
	var layers []string
	for li := 0; li < n; li++ {
		img, pos, size, rep := at(0, li), at(1, li), at(2, li), at(3, li)
		origin, clip, comp, mode := at(4, li), at(5, li), at(6, li), at(7, li)
		var parts []string
		if img != "none" {
			parts = append(parts, img)
		}
		if size != "auto" && size != "auto auto" {
			parts = append(parts, pos+" / "+size)
		} else if pos != "0% 0%" {
			parts = append(parts, pos)
		}
		if rep != "repeat" && rep != "repeat repeat" {
			parts = append(parts, rep)
		}
		switch {
		case origin == clip && origin != "border-box":
			parts = append(parts, origin)
		case clip == "no-clip" && origin == "border-box":
			parts = append(parts, clip)
		case origin != clip:
			parts = append(parts, origin, clip)
		}
		if comp != "add" {
			parts = append(parts, comp)
		}
		if mode != "match-source" {
			parts = append(parts, mode)
		}
		if len(parts) == 0 {
			parts = append(parts, "none")
		}
		layers = append(layers, strings.Join(parts, " "))
	}
	return strings.Join(layers, ", ")
}

func cssRepeatShort(x, y string) string {
	switch {
	case x == y:
		return x
	case x == "repeat" && y == "no-repeat":
		return "repeat-x"
	case x == "no-repeat" && y == "repeat":
		return "repeat-y"
	}
	return x + " " + y
}

func cssIsLengthish(v *cssValue) bool {
	if v.isToken(tkNumber) && v.tok.num == 0 || v.isToken(tkPercentage) {
		return true
	}
	if v.isToken(tkDimension) && cssLengthUnits[strings.ToLower(v.tok.value)] {
		return true
	}
	if v.fn {
		if _, ok := cssLengthValue(v, true, false, false); ok {
			return true
		}
	}
	return false
}

func cssIsImageFunction(name string) bool {
	switch strings.ToLower(name) {
	case "url", "linear-gradient", "radial-gradient", "conic-gradient", "repeating-linear-gradient",
		"repeating-radial-gradient", "repeating-conic-gradient", "image-set", "-webkit-image-set", "cross-fade",
		"-webkit-linear-gradient", "-webkit-radial-gradient", "-webkit-gradient", "element", "image", "paint", "src":
		return true
	}
	return false
}

// cssParseBgPosition parses a <bg-position> into x and y components, in the
// form Chrome computes (keywords to percentages, `right 5px` to calc()).
func cssParseBgPosition(vals []cssValue) (string, string, bool) {
	parts := cssSplitSpaces(cssTrimWS(vals))
	type item struct {
		kw  string
		len string
	}
	var items []item
	for _, p := range parts {
		if len(p) != 1 {
			return "", "", false
		}
		v := &p[0]
		if v.isToken(tkIdent) {
			k := strings.ToLower(v.tok.value)
			switch k {
			case "left", "right", "top", "bottom", "center":
				items = append(items, item{kw: k})
				continue
			}
			return "", "", false
		}
		lv, ok := cssLengthValue(v, true, false, false)
		if !ok {
			return "", "", false
		}
		items = append(items, item{len: lv})
	}
	kwPct := map[string]string{"left": "0%", "top": "0%", "center": "50%", "right": "100%", "bottom": "100%"}
	isX := func(k string) bool { return k == "left" || k == "right" }
	isY := func(k string) bool { return k == "top" || k == "bottom" }
	offset := func(kw, l string) string {
		if kw == "right" || kw == "bottom" {
			if strings.HasSuffix(l, "%") {
				n := strings.TrimSuffix(l, "%")
				f := cssParseFloat(n)
				return cssNumberString(100-f) + "%"
			}
			if l == "0px" {
				return "100%"
			}
			return "calc(100% - " + l + ")"
		}
		return l
	}
	switch len(items) {
	case 1:
		it := items[0]
		if it.len != "" {
			return it.len, "50%", true
		}
		if isY(it.kw) {
			return "50%", kwPct[it.kw], true
		}
		return kwPct[it.kw], "50%", true
	case 2:
		a, b := items[0], items[1]
		if a.kw != "" && b.kw != "" {
			if isY(a.kw) || isX(b.kw) {
				a, b = b, a
			}
			if isX(b.kw) || isY(a.kw) {
				return "", "", false
			}
			return kwPct[a.kw], kwPct[b.kw], true
		}
		x, y := a.len, b.len
		if a.kw != "" {
			if isY(a.kw) {
				return "", "", false
			}
			x = kwPct[a.kw]
		}
		if b.kw != "" {
			if isX(b.kw) {
				return "", "", false
			}
			y = kwPct[b.kw]
		}
		return x, y, true
	case 3, 4:
		// keyword offset pairs
		var x, y string
		centers := 0
		i := 0
		for i < len(items) {
			it := items[i]
			if it.kw == "" {
				return "", "", false
			}
			val := kwPct[it.kw]
			if i+1 < len(items) && items[i+1].len != "" {
				val = offset(it.kw, items[i+1].len)
				if it.kw == "center" {
					return "", "", false
				}
				i++
			}
			i++
			switch {
			case isX(it.kw):
				if x != "" {
					return "", "", false
				}
				x = val
			case isY(it.kw):
				if y != "" {
					return "", "", false
				}
				y = val
			default:
				centers++ // center takes the axis the other keyword leaves
			}
		}
		if centers > 1 || x != "" && y != "" && centers > 0 {
			return "", "", false
		}
		if x == "" {
			x = "50%"
		}
		if y == "" {
			y = "50%"
		}
		return x, y, true
	}
	return "", "", false
}
