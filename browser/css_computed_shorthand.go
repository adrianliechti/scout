package browser

import "strings"

// Shorthands of computed values (getComputedStyle), in the shortest form
// Chrome gives them: without what is at its initial value.

// cssCommaParts splits a computed list into its serialized items.
func cssCommaParts(v string) []string {
	if !strings.Contains(v, ",") {
		return []string{v}
	}
	var out []string
	for _, p := range cssSplitCommas(cssParseComponents(v)) {
		out = append(out, cssSerializeValues(cssTrimWS(p)))
	}
	return out
}

// cssJoin joins the values that are not empty.
func cssJoin(vals ...string) string {
	var parts [8]string
	out := parts[:0]
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, " ")
}

// cssUnless returns v, or "" for the initial value.
func cssUnless(v, initial string) string {
	if v == initial {
		return ""
	}
	return v
}

// cssComputedFont serializes font; "" for a font it can not express.
func cssComputedFont(get func(string) string) string {
	for _, l := range [...][2]string{
		{"font-variant-ligatures", "normal"}, {"font-variant-numeric", "normal"}, {"font-variant-east-asian", "normal"},
		{"font-variant-alternates", "normal"}, {"font-variant-position", "normal"}, {"font-variant-emoji", "normal"},
		{"font-kerning", "auto"}, {"font-optical-sizing", "auto"}, {"font-feature-settings", "normal"},
		{"font-variation-settings", "normal"}, {"font-size-adjust", "none"},
	} {
		if v := get(l[0]); v != l[1] && v != "" {
			return ""
		}
	}
	caps := get("font-variant-caps")
	if caps != "normal" && caps != "small-caps" {
		return ""
	}
	stretch, ok := map[string]string{
		"50%": "ultra-condensed", "62.5%": "extra-condensed", "75%": "condensed", "87.5%": "semi-condensed", "100%": "",
		"112.5%": "semi-expanded", "125%": "expanded", "150%": "extra-expanded", "200%": "ultra-expanded",
	}[get("font-stretch")]
	if !ok {
		return ""
	}
	size := get("font-size")
	if lh := get("line-height"); lh != "normal" {
		size += " / " + lh
	}
	return cssJoin(cssUnless(get("font-style"), "normal"), cssUnless(caps, "normal"), cssUnless(get("font-weight"), "400"),
		stretch, size, get("font-family"))
}

// cssComputedFontVariant serializes font-variant.
func cssComputedFontVariant(get func(string) string) string {
	lig := get("font-variant-ligatures")
	rest := cssJoin(cssUnless(get("font-variant-caps"), "normal"), cssUnless(get("font-variant-alternates"), "normal"),
		cssUnless(get("font-variant-numeric"), "normal"), cssUnless(get("font-variant-east-asian"), "normal"),
		cssUnless(get("font-variant-position"), "normal"), cssUnless(get("font-variant-emoji"), "normal"))
	switch {
	case lig == "none" && rest != "":
		return ""
	case lig != "normal":
		return cssJoin(lig, rest)
	case rest == "":
		return "normal"
	}
	return rest
}

// cssComputedDecoration serializes text-decoration.
func cssComputedDecoration(get func(string) string) string {
	v := cssJoin(cssUnless(get("text-decoration-line"), "none"), cssUnless(get("text-decoration-thickness"), "auto"),
		cssUnless(get("text-decoration-style"), "solid"), cssUnless(get("text-decoration-color"), get("color")))
	if v == "" {
		return "none"
	}
	return v
}

// cssComputedRadius serializes border-radius: horizontal / vertical radii.
func cssComputedRadius(get func(string) string) string {
	var h, v [4]string
	for i, corner := range [4]string{"top-left", "top-right", "bottom-right", "bottom-left"} {
		f := lyFields(get("border-" + corner + "-radius"))
		if len(f) == 0 {
			return ""
		}
		h[i], v[i] = f[0], f[len(f)-1]
	}
	four := func(r [4]string) string {
		switch {
		case r[3] != r[1]:
			return strings.Join(r[:], " ")
		case r[2] != r[0]:
			return strings.Join(r[:3], " ")
		case r[1] != r[0]:
			return r[0] + " " + r[1]
		}
		return r[0]
	}
	if h == v {
		return four(h)
	}
	return four(h) + " / " + four(v)
}

// cssComputedLayers serializes a shorthand of lists: the longhands, in
// their order in the shorthand, with their initial values.
func cssComputedLayers(get func(string) string, item func(at func(string) string) string, first string, longs ...string) string {
	cols := map[string][]string{}
	for _, l := range append([]string{first}, longs...) {
		cols[l] = cssCommaParts(get(l))
	}
	var out []string
	for i := range cols[first] {
		out = append(out, item(func(l string) string { return cols[l][i%len(cols[l])] }))
	}
	return strings.Join(out, ", ")
}

func cssComputedTransition(get func(string) string) string {
	return cssComputedLayers(get, func(at func(string) string) string {
		dur, delay := at("transition-duration"), at("transition-delay")
		v := cssJoin(cssUnless(at("transition-property"), "all"), "", cssUnless(at("transition-behavior"), "normal"))
		if dur != "0s" || delay != "0s" {
			v = cssJoin(cssUnless(at("transition-property"), "all"), dur, cssUnless(at("transition-timing-function"), "ease"),
				cssUnless(delay, "0s"), cssUnless(at("transition-behavior"), "normal"))
		} else {
			v = cssJoin(cssUnless(at("transition-property"), "all"), cssUnless(at("transition-timing-function"), "ease"),
				cssUnless(at("transition-behavior"), "normal"))
		}
		if v == "" {
			return "all"
		}
		return v
	}, "transition-property", "transition-duration", "transition-timing-function", "transition-delay", "transition-behavior")
}

func cssComputedAnimation(get func(string) string) string {
	return cssComputedLayers(get, func(at func(string) string) string {
		dur, delay := at("animation-duration"), at("animation-delay")
		if delay == "0s" {
			delay = ""
		}
		if (dur == "0s" || dur == "auto") && delay == "" {
			dur = ""
		}
		v := cssJoin(dur, cssUnless(at("animation-timing-function"), "ease"), delay, cssUnless(at("animation-iteration-count"), "1"),
			cssUnless(at("animation-direction"), "normal"), cssUnless(at("animation-fill-mode"), "none"),
			cssUnless(at("animation-play-state"), "running"), cssUnless(at("animation-name"), "none"))
		if v == "" {
			return "none"
		}
		return v
	}, "animation-name", "animation-duration", "animation-timing-function", "animation-delay", "animation-iteration-count",
		"animation-direction", "animation-fill-mode", "animation-play-state")
}

// cssComputedBackground serializes background: its color goes with the
// last layer.
func (c *Context) cssComputedBackground(es *cssElemStyle, get func(string) string) string {
	n := len(cssCommaParts(get("background-image")))
	i := 0
	return cssComputedLayers(func(l string) string {
		if l == "background-position" {
			return c.cssComputedShorthand(es, l)
		}
		return get(l)
	}, func(at func(string) string) string {
		col := ""
		if i++; i == n {
			col = get("background-color")
		}
		return cssJoin(col, at("background-image"), at("background-repeat"), at("background-attachment"),
			at("background-position"), "/", at("background-size"), at("background-origin"), at("background-clip"))
	}, "background-image", "background-repeat", "background-attachment", "background-position", "background-size",
		"background-origin", "background-clip")
}
