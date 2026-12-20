package browser

import "strings"

// text-emphasis (css-text-decor-4 §3), as Chrome 158 parses, serializes
// and computes it: text-emphasis-style is none, a fill (filled, open)
// and/or a shape (dot, circle, double-circle, triangle, sesame), or a
// string; text-emphasis-position is over or under, and right or left; the
// text-emphasis shorthand sets the style and the color.

var cssEmphasisShapes = map[string]bool{"dot": true, "circle": true, "double-circle": true, "triangle": true, "sesame": true}

// cssEmphasisStyle parses a text-emphasis-style (the parts of a value
// split at spaces) into its specified serialization: "none", the string,
// or the fill and the shape that were given, in that order.
func cssEmphasisStyle(parts [][]cssValue) (string, bool) {
	fill, shape := "", ""
	for i, p := range parts {
		if len(p) != 1 {
			return "", false
		}
		v := &p[0]
		if v.isToken(tkString) {
			if len(parts) != 1 {
				return "", false
			}
			return cssSerializeValues(p), true
		}
		if !v.isToken(tkIdent) {
			return "", false
		}
		switch k := strings.ToLower(v.tok.value); {
		case k == "none" && len(parts) == 1 && i == 0:
			return k, true
		case (k == "filled" || k == "open") && fill == "":
			fill = k
		case cssEmphasisShapes[k] && shape == "":
			shape = k
		default:
			return "", false
		}
	}
	return strings.TrimSpace(fill + " " + shape), fill != "" || shape != ""
}

// cssEmphasisPosition parses a text-emphasis-position: [over | under] &&
// [right | left]?, serialized in that order.
func cssEmphasisPosition(parts [][]cssValue) (string, bool) {
	ou, rl := "", ""
	for _, p := range parts {
		if len(p) != 1 || !p[0].isToken(tkIdent) {
			return "", false
		}
		switch k := strings.ToLower(p[0].tok.value); {
		case (k == "over" || k == "under") && ou == "":
			ou = k
		case (k == "right" || k == "left") && rl == "":
			rl = k
		default:
			return "", false
		}
	}
	if ou == "" {
		return "", false
	}
	return strings.TrimSpace(ou + " " + rl), true
}

// cssEmphasisShorthand parses text-emphasis (<style> || <color>) into
// the style and color given ("" for one left out).
func cssEmphasisShorthand(vals []cssValue) (style, color string, ok bool) {
	parts := cssSplitSpaces(cssTrimWS(vals))
	if len(parts) == 0 {
		return "", "", false
	}
	var rest [][]cssValue
	before := 0 // the parts of the style before the color
	for _, p := range parts {
		if len(p) == 1 && color == "" && !p[0].isToken(tkString) {
			if !p[0].isToken(tkIdent) || !cssEmphasisKeyword(p[0].tok.value) {
				if c, ok := cssColorSpecified(&p[0]); ok {
					color, before = c, len(rest)
					continue
				}
			}
		}
		rest = append(rest, p)
	}
	if color != "" && before > 0 && before < len(rest) {
		return "", "", false // the style's keywords are together
	}
	if len(rest) > 0 {
		s, ok := cssEmphasisStyle(rest)
		if !ok {
			return "", "", false
		}
		style = s
	}
	return style, color, style != "" || color != ""
}

func cssEmphasisKeyword(k string) bool {
	k = strings.ToLower(k)
	return k == "none" || k == "filled" || k == "open" || cssEmphasisShapes[k]
}

// cssNormalizeEmphasis validates and serializes the specified value of a
// text-emphasis property.
func cssNormalizeEmphasis(name string, vals []cssValue) (string, bool) {
	switch name {
	case "text-emphasis-style":
		return cssEmphasisStyle(cssSplitSpaces(vals))
	case "text-emphasis-position":
		return cssEmphasisPosition(cssSplitSpaces(vals))
	}
	style, color, ok := cssEmphasisShorthand(vals)
	return strings.TrimSpace(style + " " + color), ok
}

// cssExpandEmphasis expands the text-emphasis shorthand.
func cssExpandEmphasis(vals []cssValue) ([][2]string, bool) {
	style, color, ok := cssEmphasisShorthand(vals)
	if !ok {
		return nil, false
	}
	if style == "" {
		style = "none"
	}
	if color == "" {
		color = "currentcolor"
	}
	return [][2]string{{"text-emphasis-style", style}, {"text-emphasis-color", color}}, true
}

// cssComputeEmphasisStyle computes text-emphasis-style: filled is left
// out before a shape; a fill alone stays, its shape resolved by the
// writing mode of each element that inherits it (cssResolveEmphasisStyle).
func cssComputeEmphasisStyle(spec string) string {
	if strings.HasPrefix(spec, "filled ") {
		return strings.TrimPrefix(spec, "filled ")
	}
	return spec
}

// cssResolveEmphasisStyle resolves a computed text-emphasis-style with a
// fill but no shape: dot in a horizontal typographic mode, sesame in a
// vertical one (Chrome's TextEmphasisMark::kAuto).
func cssResolveEmphasisStyle(v, writingMode string) string {
	if v != "filled" && v != "open" {
		return v
	}
	shape := "dot"
	if writingMode == "vertical-rl" || writingMode == "vertical-lr" {
		shape = "sesame"
	}
	if v == "open" {
		return "open " + shape
	}
	return shape
}

// cssComputeEmphasisPosition computes text-emphasis-position: right, the
// default, is left out.
func cssComputeEmphasisPosition(spec string) string {
	return strings.TrimSuffix(spec, " right")
}
