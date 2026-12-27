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

	"github.com/adrianliechti/scout/layout"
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

// fontVariantFeatures are the OpenType features the keywords of the
// font-variant longhands turn on (css-fonts-4 §6). (Those of the common
// and contextual ligatures and of kerning are in layout.ParseLigatures,
// those of the small capitals in capsFeatures.)
var fontVariantFeatures = map[string]string{
	"discretionary-ligatures": "dlig", "historical-ligatures": "hlig",
	"lining-nums": "lnum", "oldstyle-nums": "onum", "proportional-nums": "pnum", "tabular-nums": "tnum",
	"diagonal-fractions": "frac", "stacked-fractions": "afrc", "ordinal": "ordn", "slashed-zero": "zero",
	"jis78": "jp78", "jis83": "jp83", "jis90": "jp90", "jis04": "jp04", "simplified": "smpl", "traditional": "trad",
	"full-width": "fwid", "proportional-width": "pwid", "ruby": "ruby",
	"sub": "subs", "super": "sups", "historical-forms": "hist",
}

// fontFeatures are the OpenType features a style sets that its fonts
// apply (font.Font.Featured).
type fontFeatures struct {
	adjust               sizeAdjustment
	values               *featureValues
	alternates, settings string
	set                  string // font.FeatureSet
	caps                 string // font-variant-caps, which only fonts with such glyphs do; "" for normal
}

// cssIsZeroSpacing reports whether a computed letter-spacing is none.
func cssIsZeroSpacing(v string) bool { return v == "normal" || v == "0px" }

// fontFeaturesOf returns those of a style; get returns its computed
// values.
func fontFeaturesOf(get func(string) string) fontFeatures {
	var fs []font.Feature
	for _, p := range [...]string{"font-variant-ligatures", "font-variant-numeric", "font-variant-east-asian",
		"font-variant-position", "font-variant-alternates"} {
		if v := get(p); v != "normal" {
			if p == "font-variant-ligatures" && !cssIsZeroSpacing(get("letter-spacing")) {
				continue // (Blink: text with letter spacing has no optional ligatures)
			}
			for _, k := range strings.Fields(v) {
				if t := fontVariantFeatures[k]; t != "" {
					fs = append(fs, font.Feature{Tag: t, Value: 1})
				}
			}
		}
	}
	if v := get("font-feature-settings"); v != "normal" {
		for _, f := range layout.ParseFeatures(v) {
			switch f.Tag {
			case "liga", "clig", "rlig", "calt", "kern":
				// (the run's: layout.ParseLigatures)
			default:
				fs = append(fs, f)
			}
		}
	}
	var f fontFeatures
	if len(fs) > 0 {
		f.set = font.FeatureSet(fs)
	}
	if v := get("font-variant-caps"); v != "normal" {
		f.caps = v
	}
	return f
}

// capsOf returns the small capitals a font-variant-caps value has
// synthesized for a font without them.
func capsOf(v string) font.Caps {
	switch v {
	case "small-caps", "petite-caps":
		return font.SmallCaps
	case "all-small-caps", "all-petite-caps":
		return font.AllSmallCaps
	case "unicase":
		return font.Unicase
	}
	return font.NoCaps
}

// capsFeatures returns the features a font sets font-variant-caps with, ok
// false when it has no such glyphs: the capitals are synthesized then
// (Blink's OpenTypeCapsSupport).
func capsFeatures(f *font.Font, caps string) (tags []string, ok bool) {
	has := func(tags ...string) bool {
		return !slices.ContainsFunc(tags, func(t string) bool { return !f.HasFeature(t) })
	}
	try := [][]string{}
	switch caps {
	case "small-caps":
		try = [][]string{{"smcp"}}
	case "all-small-caps":
		try = [][]string{{"smcp", "c2sc"}}
	case "petite-caps":
		try = [][]string{{"pcap"}, {"smcp"}}
	case "all-petite-caps":
		try = [][]string{{"pcap", "c2pc"}, {"smcp", "c2sc"}}
	case "unicase":
		try = [][]string{{"unic"}}
	case "titling-caps":
		try = [][]string{{"titl"}}
	}
	for _, t := range try {
		if has(t...) {
			return t, true
		}
	}
	return nil, false
}

// featured returns f with the features set, those of its capitals too.
func (ff fontFeatures) featured(f *font.Font) (g *font.Font, caps bool) {
	if f == nil || ff == (fontFeatures{}) {
		return f, false
	}
	f = ff.adjust.apply(f)
	set := ff.set
	if ff.caps != "" {
		var tags []string
		if tags, caps = capsFeatures(f, ff.caps); caps {
			fs := make([]font.Feature, len(tags))
			for i, t := range tags {
				fs[i] = font.Feature{Tag: t, Value: 1}
			}
			set = font.JoinFeatureSets(font.FeatureSet(fs), set)
		}
	}
	return f.Featured(set), caps
}

// font-size-adjust sets the ratio of a face's x height (or another
// chosen metric) to the specified size, including on fallback faces.
// The CSS font size itself, and lengths in em, remain unchanged.
type sizeAdjustment struct {
	metric string
	ratio  float64
}

func parseSizeAdjustment(v string) sizeAdjustment {
	if v == "none" || v == "" {
		return sizeAdjustment{}
	}
	parts := strings.Fields(v)
	metric := "ex-height"
	switch len(parts) {
	case 2:
		metric = parts[0]
		switch metric {
		case "ex-height", "cap-height", "ch-width", "ic-width", "ic-height":
		default:
			return sizeAdjustment{}
		}
	case 1:
	default:
		return sizeAdjustment{}
	}
	value := parts[len(parts)-1]
	if value == "from-font" {
		return sizeAdjustment{metric, -1}
	}
	ratio, err := strconv.ParseFloat(value, 64)
	if err != nil || ratio < 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return sizeAdjustment{}
	}
	return sizeAdjustment{metric, ratio}
}

func (a sizeAdjustment) aspect(f *font.Font) float64 {
	switch a.metric {
	case "cap-height":
		return f.Metrics(1).CapHeight
	case "ch-width":
		return f.UntrackedAdvance('0', 1)
	case "ic-width":
		return f.UntrackedAdvance('水', 1)
	case "ic-height":
		const em = 1024
		return f.VerticalAdvance(uint16(f.Glyph('水')), em) / em
	}
	return f.Metrics(1).XHeight
}

func (a sizeAdjustment) apply(f *font.Font) *font.Font {
	if a.metric != "" && a.ratio >= 0 {
		if actual := a.aspect(f); actual > 0 {
			return f.Scaled(a.ratio / actual)
		}
	}
	return f
}
