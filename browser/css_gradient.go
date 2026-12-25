package browser

import (
	"image/color"
	"strings"
)

// The color-interpolation-method in a gradient may precede or follow
// the geometry. Separate it before parsing positions and angles, and
// serialize it last, omitting the default for the color stops used.
func cssGradientHeader(head, stops []cssValue) (geometry []cssValue, method string, ok bool) {
	head = cssTrimWS(head)
	if len(head) == 0 {
		return nil, "", false
	}
	geometry = head
	for i := range head {
		if !head[i].isIdent("in") {
			continue
		}
		s := cssTrimWS(head[i+1:])
		if len(s) == 0 || !s[0].isToken(tkIdent) {
			return nil, "", false
		}
		space, valid := cssColorSpaceByName(s[0].tok.value, false)
		if !valid {
			return nil, "", false
		}
		s = cssTrimWS(s[1:])
		hue := hueShorter
		if len(s) > 0 && s[0].isToken(tkIdent) {
			for j, k := range cssHueMethodNames {
				if !s[0].isIdent(k) {
					continue
				}
				h := cssTrimWS(s[1:])
				if !space.polar() || len(h) == 0 || !h[0].isIdent("hue") {
					return nil, "", false
				}
				hue = cssHueMethod(j)
				s = cssTrimWS(h[1:])
				break
			}
		}
		if i == 0 {
			geometry = s
		} else {
			if len(s) != 0 {
				return nil, "", false
			}
			geometry = cssTrimWS(head[:i])
		}
		if space != cssGradientDefaultSpace(stops) || hue != hueShorter {
			method = "in " + cssColorSpaceNames[space]
			if hue != hueShorter {
				method += " " + cssHueMethodNames[hue] + " hue"
			}
		}
		break
	}
	for i := range geometry {
		if cssMisplacedColorSpace(&geometry[i]) {
			return nil, "", false
		}
	}
	if len(geometry) > 0 && geometry[0].isIdent("ellipse") {
		geometry = cssTrimWS(geometry[1:])
	}
	return geometry, method, true
}

// Reject bare interpolation keywords (a color space isn't a color stop).
func cssMisplacedColorSpace(v *cssValue) bool {
	if !v.isToken(tkIdent) {
		return false
	}
	switch strings.ToLower(v.tok.value) {
	case "in", "hue", "shorter", "longer", "increasing", "decreasing":
		return true
	}
	_, ok := cssColorSpaceByName(v.tok.value, false)
	return ok
}

func cssGradientDefaultSpace(stops []cssValue) cssColorSpace {
	for i := range stops {
		if stops[i].fn {
			switch strings.ToLower(stops[i].tok.value) {
			case "color", "color-mix", "lab", "lch", "oklab", "oklch", "light-dark":
				return csOklab
			}
		}
	}
	return csSRGB
}

func cssGradientPosition(v *cssValue, conic bool) bool {
	if v.isToken(tkPercentage) || v.isToken(tkNumber) && v.tok.num == 0 {
		return true
	}
	if v.fn {
		return cssMathFunctions[strings.ToLower(v.tok.value)]
	}
	if !v.isToken(tkDimension) {
		return false
	}
	if conic {
		_, ok := cssAngleDeg(v)
		return ok
	}
	return cssLengthUnits[strings.ToLower(v.tok.value)]
}

// A stop list can be a single color. An interpolation hint, in contrast,
// must be a single position between two actual stops.
func cssGradientStops(vals []cssValue, conic bool) bool {
	needColor := true
	for {
		vals = cssTrimWS(vals)
		if len(vals) == 0 {
			return false
		}
		if cssGradientPosition(&vals[0], conic) {
			if needColor {
				return false
			}
			needColor = true
			vals = cssTrimWS(vals[1:])
		} else {
			if _, _, ok := cssParseColor(&vals[0]); !ok {
				return false
			}
			needColor = false
			vals = cssTrimWS(vals[1:])
			for i := 0; i < 2 && len(vals) > 0 && cssGradientPosition(&vals[0], conic); i++ {
				vals = cssTrimWS(vals[1:])
			}
		}
		if len(vals) == 0 {
			return !needColor
		}
		if !vals[0].isToken(tkComma) {
			return false
		}
		vals = vals[1:]
	}
}

func cssNormalizeGradient(v *cssValue) (string, bool) {
	name := strings.ToLower(v.tok.value)
	conic := strings.Contains(name, "conic")
	vals := cssTrimWS(v.children)
	if len(vals) == 0 {
		return "", false
	}
	if _, _, ok := cssParseColor(&vals[0]); ok {
		if !cssGradientStops(vals, conic) {
			return "", false
		}
		return cssSerializeValues([]cssValue{*v}), true
	}
	comma := 0
	for comma < len(vals) && !vals[comma].isToken(tkComma) {
		comma++
	}
	if comma == len(vals) {
		return "", false
	}
	first, stops := cssTrimWS(vals[:comma]), cssTrimWS(vals[comma+1:])
	if !cssGradientStops(stops, conic) {
		return "", false
	}
	shape, method, ok := cssGradientHeader(first, stops)
	if !ok {
		return "", false
	}
	if len(shape) == 1 && shape[0].isToken(tkPercentage) {
		return "", false
	}
	if len(shape) == len(first) && method == "" {
		return cssSerializeValues([]cssValue{*v}), true
	}
	var s strings.Builder
	s.WriteString(strings.ToLower(v.tok.value))
	s.WriteByte('(')
	if len(shape) != 0 {
		s.WriteString(cssSerializeValues(shape))
		if method != "" {
			s.WriteByte(' ')
		}
	}
	if method != "" {
		s.WriteString(method)
	}
	if len(shape) != 0 || method != "" {
		s.WriteString(", ")
	}
	s.WriteString(cssSerializeValues(stops))
	s.WriteByte(')')
	return s.String(), true
}

// cssGradientColors keeps converted stops for the paint lookup table.
// The ordinary sRGB path needs no extra stop data or interface call.
type cssGradientColors struct {
	space cssColorSpace
	hue   cssHueMethod
	stops []cssColor
}

func (g *cssGradientColors) At(i int, f float64) color.NRGBA {
	return cssInterpolate(g.stops[i], g.stops[i+1], f, g.space, g.hue).nrgba()
}
