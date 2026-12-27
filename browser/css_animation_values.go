package browser

import "strings"

// An animation or transition shorthand is a list of layers. Parse each
// into the order used by cssBlockShorthands. The three reset-only
// properties of animation have a single value, regardless of layer count.
func cssExpandAnimation(name string, vals []cssValue) ([]string, bool) {
	longs := cssBlockShorthands[name]
	layers := cssSplitCommas(vals)
	out := make([]string, len(longs))
	n := len(longs)
	animation := name == "animation"
	if animation {
		n -= 3
		for i := n; i < len(longs); i++ {
			out[i] = cssProps[longs[i]].initial
		}
	}
	var cols [8]strings.Builder
	for i, layer := range layers {
		vals, ok := cssAnimationLayer(cssTrimWS(layer), animation)
		if !ok || !animation && len(layers) > 1 && vals[n-1] == "none" {
			return nil, false
		}
		for j, s := range vals[:n] {
			if s == "" {
				s = cssProps[longs[j]].initial
			}
			if len(layers) == 1 {
				out[j] = s
				continue
			}
			if i > 0 {
				cols[j].WriteString(", ")
			}
			cols[j].WriteString(s)
		}
	}
	if len(layers) > 1 {
		for i := range n {
			out[i] = cols[i].String()
		}
	}
	return out, true
}

// The first time that can be a duration is the duration. Other components
// take precedence over an ambiguous name only while still unset. Thus
// "ease Ease" sets the easing to ease and names the animation Ease.
func cssAnimationLayer(vals []cssValue, animation bool) ([8]string, bool) {
	var duration, timing, delay, count, direction, fill, play, behavior, name string
	var invalid [8]string
	if len(vals) == 0 {
		return invalid, false
	}
	for i := range vals {
		v := &vals[i]
		if v.isWS() {
			continue
		}
		var tm string
		switch {
		case v.isToken(tkDimension):
			unit := strings.ToLower(v.tok.value)
			if !cssTimeUnits[unit] {
				return invalid, false
			}
			tm = cssNumberString(v.tok.num) + unit
		case v.fn && cssMathFunctions[strings.ToLower(v.tok.value)]:
			cl, ok := cssParseCalc(v)
			if !ok {
				return invalid, false
			}
			switch cl.kind() {
			case "time":
				tm = cl.String()
			case "number":
				if !animation || count != "" {
					return invalid, false
				}
				count = cl.String()
			default:
				return invalid, false
			}
		case v.fn:
			if timing != "" {
				return invalid, false
			}
			timing = cssTimingFunction(v)
			if timing == "" {
				return invalid, false
			}
		case animation && v.isToken(tkNumber):
			if v.tok.num < 0 || count != "" {
				return invalid, false
			}
			count = cssNumberString(v.tok.num)
		case v.isToken(tkIdent):
			kw := cssLowerASCII(v.tok.value)
			_, ease := cssEasingKeywords[kw]
			switch {
			case timing == "" && ease:
				timing = cssTimingKeyword(kw)
			case !animation && behavior == "" && (kw == "normal" || kw == "allow-discrete"):
				behavior = kw
			case animation && duration == "" && kw == "auto":
				duration = kw
			case animation && count == "" && kw == "infinite":
				count = kw
			case animation && direction == "" && cssAnimationDirection(kw):
				direction = kw
			case animation && fill == "" && cssAnimationFill(kw):
				fill = kw
			case animation && play == "" && (kw == "paused" || kw == "running"):
				play = kw
			default:
				if name != "" {
					return invalid, false
				}
				name = cssAnimationIdentifier(v, animation)
				if name == "" {
					return invalid, false
				}
			}
		case animation && name == "" && v.isToken(tkString):
			name = cssAnimationIdentifier(v, true)
			if name == "" {
				return invalid, false
			}
		default:
			return invalid, false
		}
		if tm != "" {
			switch {
			case duration == "" && !(v.isToken(tkDimension) && v.tok.num < 0):
				duration = tm
			case delay == "":
				delay = tm
			default:
				return invalid, false
			}
		}
	}
	if animation {
		return [8]string{duration, timing, delay, count, direction, fill, play, name}, true
	}
	return [8]string{behavior, duration, timing, delay, name}, true
}

func cssAnimationDirection(kw string) bool {
	return kw == "normal" || kw == "reverse" || kw == "alternate" || kw == "alternate-reverse"
}

func cssAnimationFill(kw string) bool {
	return kw == "none" || kw == "forwards" || kw == "backwards" || kw == "both"
}

func cssAnimationIdentifier(v *cssValue, animation bool) string {
	s := v.tok.value
	kw := cssLowerASCII(s)
	reserved := kw == "default" || cssIsWideKeyword(kw)
	if animation && v.isToken(tkString) {
		if reserved || kw == "none" {
			return cssQuoteString(s)
		}
		return cssEscapeIdent(s)
	}
	if !v.isToken(tkIdent) || reserved {
		return ""
	}
	if kw == "none" || !animation && !strings.HasPrefix(s, "--") && cssKnownProperty(kw) {
		return kw
	}
	return cssEscapeIdent(s)
}

func cssTimingKeyword(kw string) string {
	switch kw {
	case "step-start":
		return "steps(1, start)"
	case "step-end":
		return "steps(1)"
	}
	return kw
}

func cssTimingFunction(v *cssValue) string {
	if v.isToken(tkIdent) {
		kw := cssLowerASCII(v.tok.value)
		if _, ok := cssEasingKeywords[kw]; ok {
			return cssTimingKeyword(kw)
		}
		return ""
	}
	if !v.fn {
		return ""
	}
	if strings.EqualFold(v.tok.value, "steps") {
		s, ok := cssParseSteps(cssSplitCommas(v.children))
		if !ok {
			return ""
		}
		return s.text()
	}
	return cssSpecifiedCurve(v)
}

// Specified lists must have the same length. A shorthand cannot express
// distinct scroll timelines or ranges, only reset them to their initial values.
func cssAnimationText(name string, values []string) (string, bool) {
	if name == "animation" {
		if values[8] != "auto" || values[9] != "normal" || values[10] != "normal" {
			return "", false
		}
		values = values[:8]
	}
	var lists [8][]string
	for j, v := range values {
		lists[j] = cssCommaParts(v)
		if len(lists[j]) != len(lists[0]) {
			return "", false
		}
	}
	out := make([]string, len(lists[0]))
	for i := range out {
		if name == "animation" {
			// Spell out the defaults to distinguish explicit 0s from auto
			// and to disambiguate names such as linear or reverse.
			var parts [8]string
			for j := range parts {
				parts[j] = lists[j][i]
			}
			out[i] = strings.Join(parts[:], " ")
		} else {
			out[i] = cssTransitionText(lists[4][i], lists[1][i], lists[2][i], lists[3][i], lists[0][i])
		}
	}
	return strings.Join(out, ", "), true
}

func cssTransitionText(prop, duration, timing, delay, behavior string) string {
	if delay == "0s" || delay == "0ms" {
		delay = ""
		if duration == "0s" || duration == "0ms" {
			duration = ""
		}
	}
	prop = cssUnless(prop, "all")
	timing = cssUnless(timing, "ease")
	behavior = cssUnless(behavior, "normal")
	// If the property is itself a timing or behavior keyword, put that
	// component first so the shorthand reparses with the same property.
	kw := cssLowerASCII(prop)
	if _, ok := cssEasingKeywords[kw]; ok {
		if timing == "" {
			timing = "ease"
		}
		return cssJoin(duration, timing, delay, behavior, prop)
	}
	if kw == "normal" || kw == "allow-discrete" {
		if behavior == "" {
			behavior = "normal"
		}
		return cssJoin(duration, timing, delay, behavior, prop)
	}
	s := cssJoin(prop, duration, timing, delay, behavior)
	if s == "" {
		return "all"
	}
	return s
}

func cssAnimationRangeText(a, b string) string {
	start, end := cssCommaParts(a), cssCommaParts(b)
	if len(start) != len(end) {
		return ""
	}
	for i, v := range start {
		first, _, _ := strings.Cut(v, " ")
		switch first {
		case "cover", "contain", "entry", "exit", "entry-crossing", "exit-crossing":
			if end[i] == first {
				continue
			}
		default:
			if end[i] == "normal" || end[i] == "100%" {
				continue
			}
		}
		start[i] += " " + end[i]
	}
	return strings.Join(start, ", ")
}

// Single-value longhands that may be repeated for each layer.
func cssAnimationList(name string, vals []cssValue) (string, bool) {
	var out strings.Builder
	parts := cssSplitCommas(vals)
	for i, part := range parts {
		part = cssTrimWS(part)
		if len(part) != 1 {
			return "", false
		}
		v := &part[0]
		var s, kw string
		if v.isToken(tkIdent) {
			kw = cssLowerASCII(v.tok.value)
		}
		switch name {
		case "animation-name", "transition-property":
			s = cssAnimationIdentifier(v, name == "animation-name")
			if name == "transition-property" && len(parts) > 1 && s == "none" {
				return "", false
			}
		case "animation-direction":
			if cssAnimationDirection(kw) {
				s = kw
			}
		case "animation-fill-mode":
			if cssAnimationFill(kw) {
				s = kw
			}
		case "animation-composition":
			if kw == "replace" || kw == "add" || kw == "accumulate" {
				s = kw
			}
		case "animation-play-state":
			if kw == "running" || kw == "paused" {
				s = kw
			}
		case "transition-behavior":
			if kw == "normal" || kw == "allow-discrete" {
				s = kw
			}
		case "animation-iteration-count":
			if kw == "infinite" {
				s = kw
			} else if v.isToken(tkNumber) && v.tok.num >= 0 {
				s = cssNumberString(v.tok.num)
			} else if v.fn && cssMathFunctions[cssLowerASCII(v.tok.value)] {
				if c, ok := cssParseCalc(v); ok && c.kind() == "number" {
					s = c.String()
				}
			}
		case "animation-timing-function", "transition-timing-function":
			s = cssTimingFunction(v)
		}
		if s == "" || len(parts) == 1 {
			return s, s != ""
		}
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(s)
	}
	return out.String(), true
}

func (c *Context) cssIterationCounts(es *cssElemStyle, spec string) string {
	if !strings.Contains(spec, "(") {
		return spec
	}
	vals := cssParseOwned(spec)
	for i := range vals {
		v := &vals[i]
		if !v.fn {
			continue
		}
		if cl, ok := cssParseCalc(v); ok && cl.kind() == "number" {
			if n, ok := cl.eval(c.cssUnitsOf(es)); ok {
				*v = cssValue{tok: cssTk{typ: tkDelim, value: cssNum(max(n, 0))}}
			}
		}
	}
	return cssSerializeValues(vals)
}
