package browser

// The font-family, font-variation-settings and font-feature-settings
// values, and the axes of variable fonts that they and optical sizing set
// (css-fonts-4 §7, §8).

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/layout/font"
)

// cssFontFamilyName serializes a family name: a string where the
// identifier would not do.
func cssFontFamilyName(name string) string {
	if cssIsFontFamilyIdent(name) && !strings.HasPrefix(name, "--") {
		return name
	}
	return cssQuoteString(name)
}

// cssFontTag reads the string of an OpenType tag: four characters of ASCII.
func cssFontTag(v *cssValue) (string, bool) {
	if !v.isToken(tkString) || len(v.tok.value) != 4 {
		return "", false
	}
	for i := range 4 {
		if ch := v.tok.value[i]; ch < 0x20 || ch > 0x7e {
			return "", false
		}
	}
	return v.tok.value, true
}

// cssNormalizeFontSettings validates font-variation-settings (a number for
// each axis) or font-feature-settings (an integer, on or off for each
// feature; none is on).
func cssNormalizeFontSettings(vals []cssValue, features bool) (string, bool) {
	if len(vals) == 1 && vals[0].isToken(tkIdent) && strings.EqualFold(vals[0].tok.value, "normal") {
		return "normal", true
	}
	var out []string
	for _, part := range cssSplitCommas(vals) {
		words := cssSplitSpaces(cssTrimWS(part))
		if len(words) == 0 || len(words) > 2 || len(words[0]) != 1 || !features && len(words) != 2 {
			return "", false
		}
		tag, ok := cssFontTag(&words[0][0])
		if !ok {
			return "", false
		}
		s := cssQuoteString(tag)
		if len(words) == 2 {
			if len(words[1]) != 1 {
				return "", false
			}
			v := &words[1][0]
			switch {
			case features && v.isToken(tkIdent):
				switch strings.ToLower(v.tok.value) {
				case "on":
				case "off":
					s += " 0"
				default:
					return "", false
				}
			case v.isToken(tkNumber):
				if features && v.tok.num != math.Trunc(v.tok.num) {
					return "", false
				}
				if !features || v.tok.num != 1 {
					s += " " + cssNumberString(v.tok.num)
				}
			case v.fn:
				cl, ok := cssParseCalc(v)
				if !ok || cl.kind() != "number" {
					return "", false
				}
				s += " " + cssSerializeValues(cssNormalizeMath(words[1]))
			default:
				return "", false
			}
		}
		out = append(out, s)
	}
	return strings.Join(out, ", "), len(out) > 0
}

// fontVariations reads a font-variation-settings value: the last setting
// of each axis counts.
func fontVariations(v string) map[string]float64 {
	if v == "" || v == "normal" {
		return nil
	}
	out := map[string]float64{}
	for _, part := range cssSplitCommas(cssParseComponents(v)) {
		words := cssSplitSpaces(cssTrimWS(part))
		if len(words) != 2 || len(words[0]) != 1 || len(words[1]) != 1 {
			continue
		}
		tag, ok := cssFontTag(&words[0][0])
		if !ok {
			continue
		}
		if x := &words[1][0]; x.isToken(tkNumber) {
			out[tag] = x.tok.num
		} else if cl, ok := cssParseCalc(x); ok {
			if n, ok := cl.eval(func(float64, string) (float64, bool) { return 0, false }); ok {
				out[tag] = n
			}
		}
	}
	return out
}

// cssComputeFontVariations sorts the settings by axis.
func cssComputeFontVariations(v string) string {
	set := fontVariations(v)
	if len(set) == 0 {
		return "normal"
	}
	type axis struct {
		tag string
		v   float64
	}
	var l []axis
	for t, x := range set {
		l = append(l, axis{t, x})
	}
	slices.SortFunc(l, func(a, b axis) int { return cmp.Compare(a.tag, b.tag) })
	out := make([]string, len(l))
	for i, a := range l {
		out[i] = cssQuoteString(a.tag) + " " + cssNumberString(a.v)
	}
	return strings.Join(out, ", ")
}

// fontAxes is what sets the axes of a variable font besides its weight and
// width.
type fontAxes struct {
	size   float64 // of the text with optical sizing, 0 without
	values string  // font-variation-settings, computed
}

// fontAxesOf returns those of a style with the font size.
func (c *Context) fontAxesOf(es *cssElemStyle, size float64) fontAxes {
	var a fontAxes
	if c.cssGet(es, "font-optical-sizing") != "none" {
		a.size = size
	}
	if v := c.cssGet(es, "font-variation-settings"); v != "normal" {
		a.values = v
	}
	return a
}

// opticalSizes notes the families whose fonts have an axis for the optical
// size, as a face's font has loaded.
func (wf *webFonts) opticalSizes(f *webFace) {
	if f.font == nil || !slices.ContainsFunc(f.font.Axes(), func(a font.Axis) bool { return a.Tag == "opsz" }) {
		return
	}
	if wf.optical == nil {
		wf.optical = map[string]bool{}
	}
	wf.optical[f.family] = true
}

// sized reports whether the size of the text makes a difference to the
// fonts of families, or could once they have loaded.
func (wf *webFonts) sized(families []string) bool {
	if wf.system && slices.ContainsFunc(families, wf.systemSized) {
		return true
	}
	return len(wf.optical) > 0 && slices.ContainsFunc(families, func(name string) bool { return wf.optical[strings.ToLower(name)] })
}

// systemSized is sized for a family of the computer's fonts.
func (wf *webFonts) systemSized(name string) bool {
	sized, ok := wf.sysOptical[name]
	if !ok {
		names, generic := font.GenericFamilies(name)
		if !generic {
			names = []string{name}
		}
		for _, n := range names {
			sized = sized || slices.ContainsFunc(font.Installed(n), func(f *font.InstalledFace) bool { return f.Optical })
		}
		if wf.sysOptical == nil {
			wf.sysOptical = map[string]bool{}
		}
		wf.sysOptical[name] = sized
	}
	return sized
}

// key makes a out of the axes for a cache of fonts.
func (a fontAxes) key() string { return strconv.FormatFloat(a.size, 'g', -1, 64) + "/" + a.values }
