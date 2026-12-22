package browser

import (
	"math"
	"strings"
)

// The descriptors of @font-face rules (CSS Fonts 4 §4), read and serialized
// as Chrome does; ones it doesn't know, or cannot read, are dropped.

// isFace reports whether b is an @font-face rule's block.
func (b *cssDeclBlock) isFace() bool {
	return b.descriptors && b.rule != nil && b.rule.kind == cssRuleFontFace
}

// cssFaceProperty is the descriptor a name stands for, "" for none.
func cssFaceProperty(name string) string {
	switch name = strings.ToLower(name); name {
	case "font-width":
		return "font-stretch"
	case "ascent-override", "descent-override", "font-display", "font-family", "font-feature-settings",
		"font-stretch", "font-style", "font-variant", "font-variation-settings", "font-weight",
		"line-gap-override", "size-adjust", "src", "unicode-range":
		return name
	}
	return ""
}

// cssFaceValue normalizes a descriptor's value.
func cssFaceValue(name string, vals []cssValue) (string, bool) {
	raw := vals
	vals = cssSeparate(cssTrimWS(vals))
	if len(vals) == 0 {
		return "", false
	}
	parts := cssSplitSpaces(vals)
	var one *cssValue
	if len(parts) == 1 && len(parts[0]) == 1 {
		one = &parts[0][0]
	}
	switch name {
	case "font-family":
		if len(cssSplitCommas(vals)) != 1 {
			return "", false
		}
		if one != nil && one.isToken(tkString) {
			return cssFontFamilyName(one.tok.value), true
		}
		v, ok := cssNormalizeFontFamily(vals)
		if ok && one != nil && cssGenericFamilies[strings.ToLower(one.tok.value)] {
			return "", false
		}
		return v, ok
	case "src":
		return cssFaceSrc(vals)
	case "unicode-range":
		// <urange> is read from the tokens' text (CSS Syntax 3 §7.1),
		// which serializing the tokens would lose
		rs, ok := parseUnicodeRange(cssRawText(cssTrimWS(raw)))
		if !ok {
			return "", false
		}
		return serializeUnicodeRange(rs), true
	case "font-display":
		return cssFaceKeyword(one, "auto", "block", "swap", "fallback", "optional")
	case "ascent-override", "descent-override", "line-gap-override", "size-adjust":
		if v, ok := cssFaceKeyword(one, "normal"); ok && name != "size-adjust" {
			return v, true
		}
		if one == nil || !one.isToken(tkPercentage) || one.tok.num < 0 {
			return "", false
		}
		return cssNumberString(one.tok.num) + "%", true
	case "font-weight", "font-stretch", "font-style":
		if v, ok := cssFaceKeyword(one, "auto"); ok {
			return v, true
		}
		return cssFaceRange(name, parts)
	}
	return cssNormalizeValue(name, vals)
}

var cssGenericFamilies = map[string]bool{"serif": true, "sans-serif": true, "monospace": true, "cursive": true,
	"fantasy": true, "system-ui": true, "math": true, "emoji": true, "fangsong": true, "ui-serif": true,
	"ui-sans-serif": true, "ui-monospace": true, "ui-rounded": true, "-webkit-body": true}

func cssFaceKeyword(v *cssValue, words ...string) (string, bool) {
	if v != nil && v.isToken(tkIdent) {
		for _, w := range words {
			if strings.EqualFold(v.tok.value, w) {
				return w, true
			}
		}
	}
	return "", false
}

// cssFaceRange reads a font-weight, font-stretch or font-style: a keyword,
// a value, or two values, the range the face covers.
func cssFaceRange(name string, parts [][]cssValue) (string, bool) {
	var words []string
	switch name {
	case "font-weight":
		words = []string{"normal", "bold"}
	case "font-stretch":
		words = []string{"normal", "ultra-condensed", "extra-condensed", "condensed", "semi-condensed",
			"semi-expanded", "expanded", "extra-expanded", "ultra-expanded"}
	case "font-style":
		words = []string{"normal", "italic", "oblique"}
	}
	first := func() *cssValue {
		if len(parts) == 0 || len(parts[0]) != 1 {
			return nil
		}
		return &parts[0][0]
	}
	out := ""
	if v, ok := cssFaceKeyword(first(), words...); ok {
		if len(parts) == 1 || v != "oblique" {
			return v, len(parts) == 1
		}
		out, parts = v, parts[1:]
	} else if name == "font-style" {
		return "", false
	}
	if len(parts) == 0 || len(parts) > 2 {
		return "", false
	}
	for ; len(parts) > 0; parts = parts[1:] {
		v := first()
		if v == nil {
			return "", false
		}
		s := ""
		switch {
		case name == "font-weight" && v.isToken(tkNumber) && v.tok.num >= 1 && v.tok.num <= 1000:
			s = cssNumberString(v.tok.num)
		case name == "font-stretch" && v.isToken(tkPercentage) && v.tok.num >= 0:
			s = cssNumberString(v.tok.num) + "%"
		case name == "font-style" && v.isToken(tkDimension) && strings.EqualFold(v.tok.value, "deg") && math.Abs(v.tok.num) <= 90:
			s = cssNumberString(v.tok.num) + "deg"
		default:
			return "", false
		}
		if out != "" {
			out += " "
		}
		out += s
	}
	return out, true
}

// cssFaceSrc reads a src descriptor: the sources in formats and with
// technologies the browser knows, others are left out.
func cssFaceSrc(vals []cssValue) (string, bool) {
	var out []string
	for _, part := range cssSplitCommas(vals) {
		part = cssTrimWS(part)
		if len(part) == 0 {
			return "", false
		}
		head, args := &part[0], cssTrimWS(part[0].children)
		if head.fn && strings.EqualFold(head.tok.value, "local") {
			name := ""
			for i, w := range args {
				switch {
				case w.isToken(tkString) && len(args) == 1, w.isToken(tkIdent):
					name += w.tok.value
				case w.isWS() && i > 0:
					name += " "
				default:
					return "", false
				}
			}
			if name == "" || len(part) != 1 {
				return "", false
			}
			out = append(out, "local("+cssQuoteString(name)+")")
			continue
		}
		u := ""
		switch {
		case head.isToken(tkURL):
			u = head.tok.value
		case head.fn && strings.EqualFold(head.tok.value, "url") && len(args) == 1 && args[0].isToken(tkString):
			u = args[0].tok.value
		default:
			continue // (one it cannot read costs that source only)
		}
		s, ok := "url("+cssQuoteString(u)+")", true
		for _, m := range part[1:] {
			args := cssTrimWS(m.children)
			switch {
			case m.isWS():
			case m.fn && strings.EqualFold(m.tok.value, "format") && len(args) == 1 && (args[0].isToken(tkString) || args[0].isToken(tkIdent)):
				f := args[0].tok.value
				s += " format(" + cssQuoteString(f) + ")"
				f = strings.ToLower(f)
				ok = ok && (fontFormats[f] || args[0].isToken(tkString) && f != "" && fontFormatOK(f))
			case m.fn && strings.EqualFold(m.tok.value, "tech"):
				var techs []string
				for _, a := range cssSplitCommas(args) {
					if a = cssTrimWS(a); len(a) != 1 || !a[0].isToken(tkIdent) {
						ok = false
						break
					}
					t := strings.ToLower(a[0].tok.value)
					techs = append(techs, t)
					ok = ok && fontTechs[t]
				}
				s += " tech(" + strings.Join(techs, ", ") + ")"
			default:
				ok = false
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", "), len(out) > 0
}

// fontTechs are the font technologies scout reads.
var fontTechs = map[string]bool{"variations": true, "features-opentype": true, "color-colrv0": true, "color-colrv1": true,
	"color-cbdt": true, "color-sbix": true, "palettes": true}
