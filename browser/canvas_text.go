package browser

// Text in the 2D canvas: the font attribute (a CSS font shorthand resolved
// like element text, plus the document's web fonts), measureText's
// TextMetrics and fillText/strokeText, which draw glyph outlines through
// the canvas's path rasterizer and drawing model (canvas2d.go). Positions
// and metrics follow Chrome's: kerning word by word unless fontKerning
// asks for more, glyph ink bounds rounded out to whole pixels, baselines
// from the font's line and typographic metrics.

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/bidi"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout/font"
)

// cvFontSpec is a parsed font attribute.
type cvFontSpec struct {
	css       string // its serialization, what the font attribute returns
	size      float64
	weight    int
	style     int
	smallCaps bool
	stretch   string   // the font-stretch keyword, for fontStretch
	families  []string // names unquoted, generic families in lower case
	famCSS    string   // the families serialized
	key       string   // the families, weight and style, for cvResolved
}

type cvFontKey struct {
	s              string
	parent, root   float64
	parentWeight   int
	viewW, viewH   float64
	parentDocument bool
}

// canvasDefaultFont is the font of a context nothing set one for, and
// the parent of relative values in a canvas outside a document.
const canvasDefaultFont = "10px sans-serif"

// canvasStateFont parses a font as the font attribute serializes it (in
// px, with numeric weights: nothing relative), cached by its text.
func (c *Context) canvasStateFont(s string) *cvFontSpec {
	key := cvFontKey{s: s, parent: -1}
	if spec, ok := c.cvFonts[key]; ok && spec != nil {
		return spec
	}
	spec := c.parseFontShorthand(s, nil, 10, 400, 16)
	if spec == nil {
		spec = c.parseFontShorthand(canvasDefaultFont, nil, 10, 400, 16)
	}
	if c.cvFonts == nil || len(c.cvFonts) > 512 {
		c.cvFonts = map[cvFontKey]*cvFontSpec{}
	}
	c.cvFonts[key] = spec
	return spec
}

// canvasParseFont parses a value of the font attribute: a CSS font
// shorthand whose relative sizes and weights resolve against the canvas
// element's style when it is in a document, else against 10px sans-serif.
func (c *Context) canvasParseFont(s string, canvas *html.Node) (*cvFontSpec, bool) {
	parent, parentWeight, root := 10.0, 400, 16.0
	var es *cssElemStyle
	if canvas != nil && c.isConnected(canvas) && c.doc != nil {
		es = c.cssStyleOf(canvas, "")
		parent = c.cssFontSize(es)
		if w, err := strconv.Atoi(c.cssGet(es, "font-weight")); err == nil {
			parentWeight = w
		}
	}
	if strings.Contains(strings.ToLower(s), "rem") {
		if r := c.documentElementStyle(); r != nil {
			root = c.cssFontSize(r)
		}
	}
	vw, vh := c.viewport()
	key := cvFontKey{s: s, parent: parent, root: root, parentWeight: parentWeight, viewW: vw, viewH: vh, parentDocument: es != nil}
	if spec, ok := c.cvFonts[key]; ok {
		return spec, spec != nil
	}
	spec := c.parseFontShorthand(s, es, parent, parentWeight, root)
	if c.cvFonts == nil || len(c.cvFonts) > 512 {
		c.cvFonts = map[cvFontKey]*cvFontSpec{}
	}
	c.cvFonts[key] = spec
	return spec, spec != nil
}

func (c *Context) documentElementStyle() *cssElemStyle {
	if c.doc == nil || c.css == nil {
		return nil
	}
	if de := documentElement(c.doc); de != nil {
		return c.cssStyleOf(de, "")
	}
	return nil
}

func (c *Context) parseFontShorthand(s string, es *cssElemStyle, parent float64, parentWeight int, root float64) *cvFontSpec {
	exp, ok := cssExpandFont(cssTrimWS(cssParseComponents(s)))
	if !ok {
		return nil
	}
	m := make(map[string]string, len(exp))
	for _, kv := range exp {
		m[kv[0]] = kv[1]
	}
	spec := &cvFontSpec{weight: 400, stretch: "normal"}
	// font-size
	size, ok := c.canvasFontSize(m["font-size"], es, parent, root)
	if !ok || size < 0 || math.IsNaN(size) || math.IsInf(size, 0) {
		return nil
	}
	spec.size = size
	// font-weight
	switch w := m["font-weight"]; w {
	case "normal":
	case "bold":
		spec.weight = 700
	case "bolder", "lighter":
		v, _ := strconv.Atoi(c.cssComputeFontWeightFrom(float64(parentWeight), w))
		spec.weight = v
	default:
		f, err := strconv.ParseFloat(w, 64)
		if err != nil || f < 1 || f > 1000 {
			return nil
		}
		spec.weight = int(f)
	}
	switch m["font-style"] {
	case "italic", "oblique":
		spec.style = styleItalic
	}
	spec.smallCaps = m["font-variant-caps"] == "small-caps"
	for _, k := range []string{"ultra-condensed", "extra-condensed", "condensed", "semi-condensed", "semi-expanded", "expanded", "extra-expanded", "ultra-expanded"} {
		if m["font-stretch"] == k || m["font-stretch"] == cssFontStretchKeyword(k) {
			spec.stretch = k
		}
	}
	// font-family: names, quoted on serializing unless an identifier
	var fams, ser []string
	for _, part := range cssSplitCommas(cssParseComponents(m["font-family"])) {
		part = cssTrimWS(part)
		if len(part) == 0 {
			return nil
		}
		var name string
		generic := false
		if len(part) == 1 && part[0].isToken(tkString) {
			name = part[0].tok.value
		} else {
			var words []string
			for _, w := range cssSplitSpaces(part) {
				if len(w) != 1 || !w[0].isToken(tkIdent) {
					return nil
				}
				words = append(words, w[0].tok.value)
			}
			name = strings.Join(words, " ")
			if len(words) == 1 {
				switch l := strings.ToLower(name); l {
				case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "math", "emoji", "fangsong",
					"ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded":
					name, generic = l, true
				}
			}
		}
		fams = append(fams, name)
		switch {
		case generic:
			ser = append(ser, name)
		case cssIsFontFamilyIdent(name):
			ser = append(ser, name)
		default:
			ser = append(ser, cssQuoteString(name))
		}
	}
	spec.families = fams
	spec.key = strconv.Itoa(spec.weight) + "/" + strconv.Itoa(spec.style) + "/" + strings.Join(fams, "\x00")
	spec.famCSS = strings.Join(ser, ", ")
	spec.css = canvasSerializeFont(spec)
	return spec
}

// cssIsFontFamilyIdent reports whether a family name serializes without
// quotes: a single identifier that is no keyword.
func cssIsFontFamilyIdent(name string) bool {
	if name == "" || strings.ContainsAny(name, " \t\n") || cssEscapeIdent(name) != name {
		return false
	}
	switch strings.ToLower(name) {
	case "inherit", "initial", "unset", "default", "revert", "revert-layer", "serif", "sans-serif", "monospace",
		"cursive", "fantasy", "system-ui", "math", "emoji", "fangsong", "ui-serif", "ui-sans-serif", "ui-monospace", "ui-rounded":
		return false
	}
	return true
}

// canvasSerializeFont writes a font as Chrome's font attribute returns it:
// style, weight, small-caps, the size in px and the families, without
// line-height or stretch.
func canvasSerializeFont(spec *cvFontSpec) string {
	var sb strings.Builder
	if spec.style != styleNormal {
		sb.WriteString("italic ")
	}
	switch spec.weight {
	case 400:
	case 700:
		sb.WriteString("bold ")
	default:
		sb.WriteString(strconv.Itoa(spec.weight) + " ")
	}
	if spec.smallCaps {
		sb.WriteString("small-caps ")
	}
	sb.WriteString(cssNum(float64(float32(spec.size))) + "px ")
	sb.WriteString(spec.famCSS)
	return sb.String()
}

// cssComputeFontWeightFrom resolves bolder and lighter against a parent
// weight (CSS Fonts 4 §2.2).
func (c *Context) cssComputeFontWeightFrom(p float64, spec string) string {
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

// canvasFontSize resolves a font-size value against the parent font size.
func (c *Context) canvasFontSize(spec string, es *cssElemStyle, parent, root float64) (float64, bool) {
	if k, ok := cssFontSizeKeywords[spec]; ok {
		px := cssFontSizes[k]
		return px, true
	}
	switch spec {
	case "larger":
		return parent * 1.2, true
	case "smaller":
		return parent / 1.2, true
	case "math":
		return parent, true
	}
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) != 1 {
		return 0, false
	}
	if es != nil {
		return c.cssLengthPx(es, &vals[0], parent, parent)
	}
	// a canvas outside a document: relative to 10px sans-serif
	sans, _ := font.Face(font.Sans, 400, false)
	unit := func(n float64, u string) (float64, bool) {
		vw, vh := c.viewport()
		switch strings.ToLower(u) {
		case "px":
			return n, true
		case "em":
			return n * parent, true
		case "%":
			return n * parent / 100, true
		case "rem":
			return n * root, true
		case "ex":
			return n * sans.Metrics(parent).XHeight, true
		case "cap":
			return n * sans.Metrics(parent).CapHeight, true
		case "ch":
			return n * sans.Advance('0', parent), true
		case "ic", "lh":
			return n * parent, true
		case "vw", "svw", "lvw", "dvw", "vi":
			return n * vw / 100, true
		case "vh", "svh", "lvh", "dvh", "vb":
			return n * vh / 100, true
		case "vmin":
			return n * math.Min(vw, vh) / 100, true
		case "vmax":
			return n * math.Max(vw, vh) / 100, true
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
		return 0, false
	}
	v := &vals[0]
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
		return cl.eval(unit)
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Faces

// cvFace is a face text is set in: an embedded font or a web font, with
// the styles it lacks synthesized.
type cvFace struct {
	f       *font.Font
	ranges  [][2]rune // a web font's unicode-range
	oblique bool      // synthesized italic: slanted
	bold    bool      // synthesized bold: emboldened
	hinted  bool      // advances in whole pixels (font.Part's Hinted)
}

func (fc *cvFace) covers(r rune) bool {
	if fc.ranges == nil {
		return true
	}
	for _, rg := range fc.ranges {
		if r >= rg[0] && r <= rg[1] {
			return true
		}
	}
	return false
}

// cvTextFont is a font's faces, in the order characters fall back
// through: of its families in order, the web fonts that have loaded and
// the fonts scout embeds for known families; last, the face element text
// in the same font uses.
type cvTextFont struct {
	faces []cvFace
	gen   int
	// the faces of other scripts characters fall back to (font.FallbackFace)
	bold, italic bool
	fallback     map[*font.Font]*cvFace
	emoji        *cvFace // the system's emoji font, by fallback
}

// canvasFaces resolves a font's families to faces. A web font not loaded
// yet starts loading; text falls back past it meanwhile.
func (c *Context) canvasFaces(spec *cvFontSpec) *cvTextFont {
	wf := c.webFaces()
	key := spec.key
	var axes fontAxes
	if wf.sized(spec.families) {
		axes.size = spec.size
		key += "/" + axes.key()
	}
	if tf := c.cvResolved[key]; tf != nil && tf.gen == wf.gen {
		return tf
	}
	italic := spec.style != styleNormal
	var faces []cvFace
	add := func(fc cvFace) {
		for _, x := range faces {
			if x.f == fc.f && x.ranges == nil && fc.ranges == nil && x.oblique == fc.oblique && x.bold == fc.bold {
				return
			}
		}
		faces = append(faces, fc)
	}
	want := sysFontKey{weight: spec.weight, style: spec.style, stretch: 100, axes: axes}
	for _, fam := range spec.families {
		if ws := wf.matchFaces(fam, spec.weight, spec.style); ws != nil {
			for _, w := range ws {
				switch w.status {
				case faceLoaded:
					add(cvFace{f: c.fontInstance(w, float64(spec.weight), 100, axes), ranges: w.ranges,
						oblique: italic && w.style == styleNormal && !w.font.Italic(),
						bold:    spec.weight >= 600 && !fontReaches(w, 600) && !w.font.Bold()})
				case faceUnloaded:
					c.loadFace(w, nil)
				}
			}
			continue
		}
		if wf.system {
			if s := c.systemFace(fam, want); s != nil {
				add(cvFace{f: s.font(), bold: s.bold, oblique: s.oblique})
			} else if p, ok := font.EmojiPart(fam, false); ok {
				add(cvFace{f: p.Font, hinted: p.Hinted})
			}
		} else if cl, ok := font.Known(fam); ok {
			f, obl := font.Face(cl, spec.weight, italic)
			add(cvFace{f: f, oblique: obl})
		} else if p, ok := font.EmojiPart(fam, false); ok {
			// an installed emoji font ("Noto Color Emoji", emoji)
			add(cvFace{f: p.Font, hinted: p.Hinted})
		}
	}
	if wf.system {
		s := c.systemFace("", want)
		add(cvFace{f: s.font(), bold: s.bold, oblique: s.oblique})
	} else {
		f, obl := font.Lookup(spec.families, spec.weight, italic)
		add(cvFace{f: f, oblique: obl})
	}
	tf := &cvTextFont{faces: faces, gen: wf.gen, bold: spec.weight >= 600, italic: italic}
	if c.cvResolved == nil || len(c.cvResolved) > 256 {
		c.cvResolved = map[string]*cvTextFont{}
	}
	c.cvResolved[key] = tf
	return tf
}

// primary is the face whose metrics the text's line takes: the first
// that has a space, as Chrome's primary font.
func (tf *cvTextFont) primary() *cvFace {
	for i := range tf.faces {
		if tf.faces[i].covers(' ') && tf.faces[i].f.HasGlyph(' ') {
			return &tf.faces[i]
		}
	}
	return &tf.faces[len(tf.faces)-1]
}

// faceFor picks the face of a character: the first that has it, else the
// last (whose advance for it is an estimate).
func (tf *cvTextFont) faceFor(r rune) *cvFace {
	for i := range tf.faces {
		if fc := &tf.faces[i]; fc.covers(r) && fc.f.HasGlyph(r) {
			return fc
		}
	}
	// an installed font of another script (Arabic, CJK, ...), as text in
	// documents
	if f := font.FallbackFace(r); f != nil {
		fc := tf.fallback[f]
		if fc == nil {
			fc = &cvFace{f: f, oblique: tf.italic && !f.Italic(), bold: tf.bold && !f.Bold()}
			if tf.fallback == nil {
				tf.fallback = map[*font.Font]*cvFace{}
			}
			tf.fallback[f] = fc
		}
		return fc
	}
	return &tf.faces[len(tf.faces)-1]
}

// emojiFace picks the face of an emoji presentation sequence seq that
// starts with base (font.EmojiSequence): the first that sets it, else the
// system's emoji font; nil for none.
func (tf *cvTextFont) emojiFace(seq string, base rune) *cvFace {
	for i := range tf.faces {
		if fc := &tf.faces[i]; fc.covers(base) && fc.f.SetsEmoji(seq) {
			return fc
		}
	}
	if tf.emoji == nil {
		f := font.EmojiFont()
		if f == nil || !f.HasGlyph(base) {
			return nil
		}
		tf.emoji = &cvFace{f: f, oblique: tf.italic}
	}
	if !tf.emoji.f.HasGlyph(base) {
		return nil
	}
	return tf.emoji
}

// ---------------------------------------------------------------------------
// Shaping

// cvTextStyle is the text state of a context.
type cvTextStyle struct {
	spec      *cvFontSpec
	kerning   string // auto, normal, none
	caps      string // fontVariantCaps
	letter    float64
	word      float64
	align     string
	baseline  string
	rtl       bool
	rendering string
}

// cvGlyph is a glyph placed on the text's baseline.
type cvGlyph struct {
	face *cvFace
	g    uint16
	r    rune
	x    float64 // pen position from the text's left end, in px
	y    float64 // offset below the baseline (a mark shaping placed), in px
	size float64 // a synthesized small capital's is smaller
}

// smallCapsScale is the size of synthesized small capitals (Chrome's).
const smallCapsScale = 0.7

// cvPrepareText replaces ASCII whitespace with spaces (HTML's text
// preparation algorithm).
func cvPrepareText(s string) string {
	if !strings.ContainsAny(s, "\t\n\f\r") {
		return s
	}
	return strings.Map(func(r rune) rune {
		switch r {
		case '\t', '\n', '\f', '\r':
			return ' '
		}
		return r
	}, s)
}

// shape places text's glyphs in visual order and returns them with the
// text's advance width.
func (tf *cvTextFont) shape(text string, ts *cvTextStyle) ([]cvGlyph, float64) {
	text = cvPrepareText(text)
	size := ts.spec.size
	kerning := ts.kerning
	if kerning == "auto" && (ts.rendering == "optimizeLegibility" || ts.rendering == "geometricPrecision") {
		kerning = "normal"
	}
	type logical struct {
		cvGlyph   // (x from its cluster's pen position)
		kern, adv float64
		more      bool // of the cluster of the glyph before
	}
	var out []cvGlyph
	pen := 0.0
	for _, run := range cvBidiRuns(text, ts.rtl) {
		var gs []logical
		var cur *cvFace
		var curSize float64
		var fr font.Run
		rt := string(run.text)
		// cluster sets the cluster that starts s, and returns its length
		cluster := func(fr *font.Run, fc *cvFace, s string) int {
			glyphs := fr.Glyphs
			if run.rtl {
				glyphs = fr.GlyphsRTL
			}
			cgs, n, kern, adv := glyphs(s, nil)
			c0, _ := utf8.DecodeRuneInString(s)
			for m, g := range cgs {
				lg := logical{cvGlyph: cvGlyph{face: fc, g: g.ID, r: c0, x: g.X, y: g.Y, size: size}, more: m > 0}
				if m == 0 {
					lg.kern, lg.adv = kern, adv
				}
				gs = append(gs, lg)
			}
			return n
		}
		for i := 0; i < len(rt); {
			r, rn := utf8.DecodeRuneInString(rt[i:])
			// an emoji sequence: one cluster, in the face that sets it
			if n := font.EmojiSequence(rt[i:], font.EmojiNormal); n > 0 {
				if fc := tf.emojiFace(rt[i:i+n], r); fc != nil {
					er := fc.f.NewRun(size)
					er.LetterSpacing, er.Hinted = ts.letter, fc.hinted
					egs, _, _, adv := er.Glyphs(rt[i:i+n], nil)
					for k, g := range egs {
						lg := logical{cvGlyph: cvGlyph{face: fc, g: g.ID, r: r, x: g.X, size: size}, more: k > 0}
						if k == 0 {
							lg.adv = adv
						}
						gs = append(gs, lg)
					}
					cur = nil
					i += n
					continue
				}
			}
			// complex-script text (Indic), with the digits and punctuation
			// before it in a word: the characters of a word one face sets,
			// shaped together cluster by cluster (Chrome's canvas shapes
			// text word by word, and spaces alone)
			if font.IsComplex(r) || r > ' ' && r < 0x80 && cvLeadsComplex(rt[i:]) {
				fc := tf.faceFor(r)
				j := i + rn
				for j < len(rt) {
					d, dn := utf8.DecodeRuneInString(rt[j:])
					// (a character the faces lack stays in a fallback face
					// that has it, as in element text)
					if d == ' ' || d != 0x200c && d != 0x200d && tf.faceFor(d) != fc &&
						!(fc.f.HasGlyph(d) && tf.fallback[fc.f] == fc && tf.fallback[tf.faceFor(d).f] != nil) {
						break
					}
					j += dn
				}
				cr := fc.f.NewRun(size)
				cr.LetterSpacing, cr.WordSpacing, cr.Hinted = ts.letter, ts.word, fc.hinted
				for k := i; k < j; {
					k += cluster(&cr, fc, rt[k:j])
				}
				cur = nil
				i = j
				continue
			}
			i += rn
			gr, gsize := r, size
			if run.rtl {
				gr, _ = font.Mirrored(r)
			}
			if small, upper := cvSmallCap(r, ts.caps); small {
				gr, gsize = upper, size*smallCapsScale
			}
			fc := tf.faceFor(gr)
			if fc != cur || gsize != curSize {
				cur, curSize = fc, gsize
				fr = fc.f.NewRun(gsize)
				fr.LetterSpacing, fr.WordSpacing, fr.Hinted = ts.letter, ts.word, fc.hinted
			}
			space := gr == ' ' || gr == 0xa0
			if kerning == "none" || kerning == "auto" && space {
				fr.Break()
			}
			if !space && gr == r && gsize == size && fr.Ligating() {
				i += cluster(&fr, fc, rt[i-rn:]) - rn
				continue
			}
			g, kern, adv := fr.Glyph(gr)
			if kerning == "auto" && space {
				fr.Break()
			}
			gs = append(gs, logical{cvGlyph: cvGlyph{face: fc, g: g.ID, r: gr, size: gsize}, kern: kern, adv: adv})
		}
		// the clusters from left to right
		for a := range gs {
			i := a
			if run.rtl {
				i = len(gs) - 1 - a
			}
			if gs[i].more {
				continue
			}
			c := &gs[i]
			if !run.rtl {
				pen += c.kern
			}
			for k := i; k < len(gs) && (k == i || gs[k].more); k++ {
				g := gs[k].cvGlyph
				g.x += pen
				out = append(out, g)
			}
			pen += c.adv
			if run.rtl && i > 0 {
				pen += c.kern
			}
		}
	}
	return out, pen
}

// cvLeadsComplex reports whether the ASCII digits and punctuation that
// start s precede complex-script text in a word.
func cvLeadsComplex(s string) bool {
	for _, c := range s {
		switch {
		case font.IsComplex(c):
			return true
		case c <= ' ' || c >= 0x80 || unicode.IsLetter(c):
			return false
		}
	}
	return false
}

// cvSmallCap reports whether fontVariantCaps sets r as a synthesized
// small capital, and the capital.
func cvSmallCap(r rune, caps string) (bool, rune) {
	switch caps {
	case "small-caps", "petite-caps":
		if u := unicode.ToUpper(r); u != r && unicode.IsLower(r) {
			return true, u
		}
	case "all-small-caps", "all-petite-caps":
		if u := unicode.ToUpper(r); u != r && unicode.IsLower(r) {
			return true, u
		}
		if unicode.IsUpper(r) {
			return true, r
		}
	case "unicase":
		if unicode.IsUpper(r) {
			return true, r
		}
	}
	return false, r
}

type cvBidiRun struct {
	text []rune
	rtl  bool
}

// cvBidiRuns splits text into runs of one direction in visual order (the
// Unicode bidirectional algorithm, with the paragraph's direction given),
// for text with right-to-left characters or a right-to-left direction.
func cvBidiRuns(text string, rtl bool) (runs []cvBidiRun) {
	needs := rtl
	for _, r := range text {
		if r >= 0x590 && cvStrongRTL(r) {
			needs = true
			break
		}
	}
	if !needs {
		return []cvBidiRun{{text: []rune(text)}}
	}
	defer func() {
		if recover() != nil {
			runs = []cvBidiRun{{text: []rune(text), rtl: rtl}}
		}
	}()
	var p bidi.Paragraph
	src := text
	if rtl {
		_, _ = p.SetString(src, bidi.DefaultDirection(bidi.RightToLeft))
	} else {
		src = "\u200e" + text // an LRM: the paragraph is left to right
		_, _ = p.SetString(src)
	}
	o, err := p.Order()
	if err != nil || o.NumRuns() == 0 {
		return []cvBidiRun{{text: []rune(text), rtl: rtl}}
	}
	total := 0
	for i := 0; i < o.NumRuns(); i++ {
		r := o.Run(i)
		rs := []rune(r.String())
		if i == 0 && !rtl && len(rs) > 0 && rs[0] == 0x200e {
			rs = rs[1:]
		}
		total += len(rs)
		if len(rs) > 0 {
			runs = append(runs, cvBidiRun{text: rs, rtl: r.Direction() == bidi.RightToLeft})
		}
	}
	if total != len([]rune(text)) { // a paragraph separator ended it
		return []cvBidiRun{{text: []rune(text), rtl: rtl}}
	}
	if rtl {
		for i, j := 0, len(runs)-1; i < j; i, j = i+1, j-1 {
			runs[i], runs[j] = runs[j], runs[i]
		}
	}
	return runs
}

func cvStrongRTL(r rune) bool {
	p, _ := bidi.LookupRune(r)
	switch p.Class() {
	case bidi.R, bidi.AL, bidi.RLE, bidi.RLO, bidi.RLI:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Ink and metrics

// fakeBoldWidth is the stroke that emboldens a synthesized bold glyph at
// size px: Skia's, 1/24 of the size at 9px and below to 1/32 at 36px.
func fakeBoldWidth(size float64) float64 {
	t := math.Max(0, math.Min(1, (size-9)/27))
	return size * (1.0/24 + t*(1.0/32-1.0/24))
}

// obliqueSkew is the slant of synthesized italics (Chrome's: x += y/4,
// y up).
const obliqueSkew = 0.25

// glyphInk returns a glyph's ink bounds relative to its pen position
// (whole pixels, y down).
func (fc *cvFace) glyphInk(g uint16, size float64) (x0, y0, x1, y1 float64, ok bool) {
	if fc.f.IsColor() {
		if x0, y0, x1, y1, ok := fc.f.ColorBounds(g, size); ok {
			return x0, y0, x1, y1, true
		}
	}
	if !fc.oblique && !fc.bold {
		return fc.f.GlyphBounds(g, size)
	}
	segs := fc.f.Outline(g)
	if len(segs) == 0 {
		return 0, 0, 0, 0, false
	}
	k := size / fc.f.UnitsPerEm()
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i := range segs {
		for j := 0; j < cvSegPoints(&segs[i]); j++ {
			x, y := float64(segs[i].P[j][0])*k, float64(segs[i].P[j][1])*k
			if fc.oblique {
				x -= y * obliqueSkew
			}
			x0, y0, x1, y1 = math.Min(x0, x), math.Min(y0, y), math.Max(x1, x), math.Max(y1, y)
		}
	}
	if fc.bold {
		e := fakeBoldWidth(size) / 2
		x0, y0, x1, y1 = x0-e, y0-e, x1+e, y1+e
	}
	return math.Floor(x0), math.Floor(y0), math.Ceil(x1), math.Ceil(y1), true
}

func cvSegPoints(s *font.Segment) int {
	switch s.Op {
	case font.QuadTo:
		return 2
	case font.CubicTo:
		return 3
	}
	return 1
}

// cvLayout is text shaped for measuring or drawing.
type cvLayout struct {
	glyphs  []cvGlyph
	width   float64
	primary *cvFace
	size    float64
}

func (c *Context) canvasLayout(text string, ts *cvTextStyle) *cvLayout {
	tf := c.canvasFaces(ts.spec)
	gs, w := tf.shape(text, ts)
	return &cvLayout{glyphs: gs, width: w, primary: tf.primary(), size: ts.spec.size}
}

// alignOffset is how far left of the anchor the text starts, in units of
// its width (textAlign with direction).
func (ts *cvTextStyle) alignOffset() float64 {
	switch ts.align {
	case "center":
		return 0.5
	case "right":
		return 1
	case "start":
		if ts.rtl {
			return 1
		}
	case "end":
		if !ts.rtl {
			return 1
		}
	}
	return 0
}

// baselineOffset is how far below the anchor the alphabetic baseline lies
// for textBaseline (Chrome's TextMetrics::GetFontBaseline).
func (l *cvLayout) baselineOffset(baseline string) float64 {
	f := l.primary.f
	switch baseline {
	case "top":
		a, _ := f.EmBox(l.size)
		return a
	case "hanging":
		return f.Metrics(l.size).Ascent * 0.8
	case "middle":
		a, d := f.EmBox(l.size)
		return (a - d) / 2
	case "ideographic":
		return -f.Metrics(l.size).Descent
	case "bottom":
		_, d := f.EmBox(l.size)
		return -d
	}
	return 0
}

// ink returns the union of the glyphs' ink bounds, relative to the text's
// left end on the baseline; ok is false when nothing has ink.
func (l *cvLayout) ink() (x0, y0, x1, y1 float64, ok bool) {
	for _, g := range l.glyphs {
		if g.g == 0 && !g.face.f.HasGlyph(g.r) {
			continue // no glyph: nothing drawn
		}
		gx0, gy0, gx1, gy1, has := g.face.glyphInk(g.g, g.size)
		if !has {
			continue
		}
		gx0, gx1 = gx0+g.x, gx1+g.x
		gy0, gy1 = gy0+g.y, gy1+g.y
		if !ok {
			x0, y0, x1, y1, ok = gx0, gy0, gx1, gy1, true
			continue
		}
		x0, y0, x1, y1 = math.Min(x0, gx0), math.Min(y0, gy0), math.Max(x1, gx1), math.Max(y1, gy1)
	}
	return
}

// cvMetrics computes TextMetrics as Chrome does (TextMetrics::Update):
// width, actualBoundingBoxLeft/Right, fontBoundingBoxAscent/Descent,
// actualBoundingBoxAscent/Descent, emHeightAscent/Descent, hanging,
// alphabetic and ideographic baselines.
func (c *Context) cvMetrics(text string, ts *cvTextStyle) [12]float64 {
	l := c.canvasLayout(text, ts)
	x0, y0, x1, y1, _ := l.ink()
	dx := l.width * ts.alignOffset()
	m := l.primary.f.Metrics(l.size)
	emA, emD := l.primary.f.EmBox(l.size)
	by := l.baselineOffset(ts.baseline)
	return [12]float64{
		l.width,
		-x0 + dx, x1 - dx,
		m.Ascent - by, m.Descent + by,
		-y0 - by, y1 + by,
		emA - by, emD + by,
		m.Ascent*0.8 - by, -by, -m.Descent - by,
	}
}

// ---------------------------------------------------------------------------
// Drawing

// textSubs returns the outlines of the glyphs as paths in text space: x
// from the text's left end, y down from its baseline. bold has the
// outlines of synthesized bold glyphs.
func (l *cvLayout) textSubs() (all, bold []cvSub, boldWidth float64) {
	for _, g := range l.glyphs {
		if g.g == 0 && !g.face.f.HasGlyph(g.r) || g.face.f.IsColor() && g.face.f.HasColorGlyph(g.g) {
			continue
		}
		segs := g.face.f.Outline(g.g)
		if len(segs) == 0 {
			continue
		}
		k := g.size / g.face.f.UnitsPerEm()
		pt := func(p [2]float32) vec {
			x, y := float64(p[0])*k, float64(p[1])*k
			if g.face.oblique {
				x -= y * obliqueSkew
			}
			return vec{g.x + x, g.y + y}
		}
		var subs []cvSub
		cur := -1
		var last vec
		for i := range segs {
			s := &segs[i]
			switch s.Op {
			case font.MoveTo:
				last = pt(s.P[0])
				subs = append(subs, cvSub{start: last, closed: true})
				cur = len(subs) - 1
			case font.LineTo:
				if cur < 0 {
					continue
				}
				last = pt(s.P[0])
				subs[cur].segs = append(subs[cur].segs, cvSeg{p: [3]vec{last}})
			case font.QuadTo:
				if cur < 0 {
					continue
				}
				q, e := pt(s.P[0]), pt(s.P[1])
				subs[cur].segs = append(subs[cur].segs, cvSeg{cubic: true, p: [3]vec{
					last.add(q.sub(last).mul(2.0 / 3)), e.add(q.sub(e).mul(2.0 / 3)), e}})
				last = e
			case font.CubicTo:
				if cur < 0 {
					continue
				}
				e := pt(s.P[2])
				subs[cur].segs = append(subs[cur].segs, cvSeg{cubic: true, p: [3]vec{pt(s.P[0]), pt(s.P[1]), e}})
				last = e
			}
		}
		all = append(all, subs...)
		if g.face.bold {
			bold = append(bold, subs...)
			boldWidth = math.Max(boldWidth, fakeBoldWidth(g.size))
		}
	}
	return
}

// fillText draws text (stroke: its outlines' strokes) at (x, y): the
// anchor textAlign and textBaseline place the text at, condensed to
// maxWidth (< 0: none).
func (c *Context) fillText(s *cvSurface, text string, x, y, maxWidth float64, ts *cvTextStyle, p *cvPaint, st *cvState, stroke bool) {
	if !s.alloc() {
		return
	}
	l := c.canvasLayout(text, ts)
	width, scale := l.width, 1.0
	if maxWidth >= 0 && maxWidth < l.width {
		width = maxWidth
		scale = 0
		if l.width > 0 {
			scale = maxWidth / l.width
		}
	}
	// text space to device space: the anchor, the condensing, the
	// context's transform
	ax := x - width*ts.alignOffset()
	ay := y + l.baselineOffset(ts.baseline)
	m := st.m.mul(mat6{scale, 0, 0, 1, ax, ay})
	all, bold, boldWidth := l.textSubs()
	defer l.drawColorGlyphs(s, m, p, st)
	if stroke {
		ss := *st
		ss.m = m
		s.fillPolys(strokePolys(all, m, &ss), false, p, st)
		return
	}
	polys := devicePolys(all, m)
	if len(bold) == 0 {
		s.fillPolys(polys, false, p, st)
		return
	}
	// synthesized bold: the outlines filled and stroked
	bs := *st
	bs.m = m
	bs.stroke = cvStrokeStyle{width: boldWidth, cap: "butt", join: "miter", miterLimit: 4}
	s.fillPolysUnion([][][]vec{polys, strokePolys(bold, m, &bs)}, p, st)
}

// colorGlyph returns g's color glyph (an emoji's bitmap or COLR layers)
// drawn at size px, ok false for an outline glyph.
func (g *cvGlyph) colorGlyph(size float64, fg [4]float32) (font.ColorGlyph, bool) {
	if g.g == 0 || !g.face.f.IsColor() {
		return font.ColorGlyph{}, false
	}
	c := color.NRGBA{A: 255}
	if fg[3] > 0 {
		c.R = uint8(math.Round(float64(min(1, fg[0]/fg[3])) * 255))
		c.G = uint8(math.Round(float64(min(1, fg[1]/fg[3])) * 255))
		c.B = uint8(math.Round(float64(min(1, fg[2]/fg[3])) * 255))
	}
	return g.face.f.ColorGlyph(g.g, size, 0, c, g.face.oblique)
}

// drawColorGlyphs draws the text's color glyphs (emoji), which have no
// outlines, as images through text-to-device transform m, in their own
// colors at the paint's alpha (Skia draws color glyphs with the paint's
// alpha) and the context's global alpha, compositing and shadow. A color
// glyph is drawn at its device size: the transform's scale.
func (l *cvLayout) drawColorGlyphs(s *cvSurface, m mat6, p *cvPaint, st *cvState) {
	k := math.Sqrt(math.Abs(m[0]*m[3] - m[1]*m[2]))
	if !(k > 0) {
		return
	}
	var fg [4]float32
	alpha := 1.0
	if p.kind == 0 {
		fg = p.col
		alpha = float64(p.col[3])
	}
	for i := range l.glyphs {
		g := &l.glyphs[i]
		cg, ok := g.colorGlyph(g.size*k, fg)
		if !ok {
			continue
		}
		b := cg.Img.Bounds()
		img := cg.Img
		if alpha < 1 {
			img = image.NewRGBA(b)
			for j, v := range cg.Img.Pix {
				img.Pix[j] = uint8(math.Round(float64(v) * alpha))
			}
		}
		gs := *st
		gs.m = m
		s.drawImage(cvPix{w: b.Dx(), h: b.Dy(), img: img}, 0, 0, float64(b.Dx()), float64(b.Dy()),
			g.x+float64(cg.Off.X)/k, g.y+float64(cg.Off.Y)/k, float64(b.Dx())/k, float64(b.Dy())/k, &gs)
	}
}

// fillPolysUnion paints the union of polygon sets (each nonzero), one
// layer for all, as fillPolys paints one set.
func (s *cvSurface) fillPolysUnion(sets [][][]vec, p *cvPaint, st *cvState) {
	if !s.alloc() || p.kind == 5 && !cvUnbounded(st.op) {
		return
	}
	var all [][]vec
	for _, set := range sets {
		all = append(all, set...)
	}
	r := s.layerRect(polysBounds(all), st)
	if r.Empty() {
		if cvUnbounded(st.op) {
			s.draw(newLayer(r), st)
		}
		return
	}
	var cov []float32
	for _, set := range sets {
		cv := rasterize(set, false, r)
		if cov == nil {
			cov = cv
			continue
		}
		for i, v := range cv {
			cov[i] = max(cov[i], v)
		}
		putF32(cv)
	}
	l := paintLayer(r, cov, p)
	putF32(cov)
	s.draw(l, st)
	l.release()
}

// ---------------------------------------------------------------------------
// Natives

// cvTextState reads a context's text state from its state object.
func (c *Context) cvTextState(v js.Value, canvas *html.Node) (*cvTextStyle, bool) {
	o, ok := asObj(v)
	if !ok {
		return nil, false
	}
	spec := c.canvasStateFont(toStr(jsGet(o, "font")))
	ts := &cvTextStyle{spec: spec, kerning: toStr(jsGet(o, "fontKerning")), caps: toStr(jsGet(o, "fontVariantCaps")),
		align: toStr(jsGet(o, "textAlign")), baseline: toStr(jsGet(o, "textBaseline")), rendering: toStr(jsGet(o, "textRendering"))}
	ts.letter = cvSpacing(toStr(jsGet(o, "letterSpacing")), spec.size)
	ts.word = cvSpacing(toStr(jsGet(o, "wordSpacing")), spec.size)
	switch toStr(jsGet(o, "direction")) {
	case "rtl":
		ts.rtl = true
	case "inherit":
		if canvas != nil && c.isConnected(canvas) && c.doc != nil {
			ts.rtl = c.cssGet(c.cssStyleOf(canvas, ""), "direction") == "rtl"
		}
	}
	return ts, true
}

// cvSpacing converts letterSpacing or wordSpacing (a length as the
// attribute keeps it) to px; em is the font size.
func cvSpacing(s string, em float64) float64 {
	s = strings.TrimSpace(s)
	i := strings.IndexFunc(s, func(r rune) bool { return r != '-' && r != '+' && r != '.' && (r < '0' || r > '9') })
	if i < 0 {
		i = len(s)
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(s[i:]) {
	case "px", "":
		return n
	case "em":
		return n * em
	case "rem":
		return n * 16
	case "pt":
		return n * 96 / 72
	case "pc":
		return n * 16
	case "in":
		return n * 96
	case "cm":
		return n * 96 / 2.54
	case "mm":
		return n * 96 / 25.4
	}
	return 0
}

func (c *Context) installCanvasText(n *js.Object) {
	vm := c.realm()
	def := func(name string, f func(call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) { return f(call), nil }))
	}
	// cvFont(value, canvas, smallCaps): a font attribute value parsed:
	// [serialization, size in px, font-stretch keyword, small-caps], null
	// when invalid. smallCaps, a boolean, overrides the value's.
	def("cvFont", func(call *js.Call) js.Value {
		spec, ok := c.canvasParseFont(call.String(0), c.nodeArg(call.Arg(1)))
		if !ok {
			return js.Null
		}
		if v := call.Arg(2); v.IsBool() && v.Truthy() != spec.smallCaps {
			cp := *spec
			cp.smallCaps = v.Truthy()
			cp.css = canvasSerializeFont(&cp)
			spec = &cp
		}
		return c.array([]js.Value{js.Str(spec.css), js.Number(spec.size), js.Str(spec.stretch), js.Bool(spec.smallCaps)}).Value()
	})
	// cvMeasureText(text, state, canvas): the TextMetrics values (cvMetrics).
	def("cvMeasureText", func(call *js.Call) js.Value {
		ts, ok := c.cvTextState(call.Arg(1), c.nodeArg(call.Arg(2)))
		if !ok {
			return js.Null
		}
		m := c.cvMetrics(call.String(0), ts)
		out := make([]js.Value, len(m))
		for i, v := range m {
			out[i] = js.Number(v)
		}
		return c.array(out).Value()
	})
	// cvFillText(surface, text, x, y, maxWidth, state, paint, stroke, canvas)
	// draws text; maxWidth is null for none.
	def("cvFillText", func(call *js.Call) js.Value {
		s := c.cvSurfaceArg(call.Arg(0))
		if s == nil {
			return js.Undefined
		}
		x, y := call.Float(2), call.Float(3)
		maxWidth := -1.0
		if v := call.Arg(4); !isNullish(v) {
			maxWidth = toNum(v)
			if !(maxWidth > 0) || math.IsInf(maxWidth, 0) {
				return js.Undefined // nothing to draw in (Chrome: nor in an infinite width)
			}
		}
		if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
			return js.Undefined
		}
		ts, ok := c.cvTextState(call.Arg(5), c.nodeArg(call.Arg(8)))
		if !ok {
			return js.Undefined
		}
		st := c.cvReadState(call.Arg(5), s)
		c.fillText(s, call.String(1), x, y, maxWidth, ts, c.cvReadPaint(call.Arg(6), &st), &st, call.Bool(7))
		return js.Undefined
	})
}
