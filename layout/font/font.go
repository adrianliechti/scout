// Package font measures and outlines text for layout and painting.
//
// It embeds the Liberation fonts (SIL OFL 1.1, see fonts/LICENSE-Liberation),
// which are metric-compatible with Arial/Helvetica (Liberation Sans), Times
// New Roman (Liberation Serif) and Courier New (Liberation Mono), so text set
// in those common families measures as in a real browser. Every CSS family
// name maps to one of the three (Lookup); glyphs the fonts lack get
// approximate advances (an em for East Asian wide characters).
//
// Web fonts load from TrueType, OpenType, WOFF and WOFF2 data (Parse),
// variable ones instanced at axis coordinates (Instance). A composite font
// (NewComposite) sets each character in the first of its faces that has
// it, falling back to an embedded font.
//
// Measurement shapes only what browsers do by default to Latin-like text:
// glyph advances, the GSUB ligatures of 'liga', 'clig' and 'rlig' (gsub.go)
// and GPOS pair kerning. Text of the complex scripts (the Indic scripts,
// Sinhala, Thai, Lao, Khmer, Myanmar, Tibetan and other Brahmic ones) is
// shaped as HarfBuzz shapes it, by an OpenType layout engine (otl.go,
// otshape.go) and the scripts' shapers (indic.go, thai.go, khmer.go,
// use.go), a word at a time (complex.go). Line metrics are rounded like
// Chrome's (ascent, descent and line gap each to a whole pixel). glyph.go
// has the outlines and ink bounds text drawn as shapes needs.
//
// Emoji (emoji.go) are set as Chrome sets them: an emoji presentation
// sequence is one cluster, in the system's color emoji font (sysemoji.go)
// unless the font-family list has it, joined by the font's 'ccmp'
// ligatures. Color glyphs (CBDT, sbix, COLR; color.go, colr.go) are drawn
// as images (colorglyph.go).
package font

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/*.ttf.gz
var files embed.FS

// Class is a generic font family.
type Class uint8

const (
	Sans Class = iota
	Serif
	Mono
)

func (c Class) String() string {
	switch c {
	case Serif:
		return "serif"
	case Mono:
		return "monospace"
	}
	return "sans-serif"
}

// Font is a face: one of the embedded fonts (Face, Lookup), a font loaded
// from data (Parse) or an instance of a variable one (Instance). A
// composite font (NewComposite) is a list of faces, each character set in
// the first that has it.
type Font struct {
	file     string
	class    Class
	bold     bool
	ital     bool
	embedded bool // one of the package's Liberation faces

	// a font loaded from data: its variation axes, and its instances by
	// their coordinates
	axes      []Axis
	instMu    sync.Mutex
	instances map[string]*Font
	scaled    map[float64]*Font // font-size-adjust before feature selection

	// a font with features set (features.go): the font it is of, the
	// features and the glyphs they replace; and the fonts made so of it
	base     *Font
	feats    string
	subst    map[uint16]uint16
	featured map[string]*Font
	// the glyphs whose words the layout engine shapes (context.go)
	ctxMu  sync.Mutex
	ctxs   map[ctxKey]*context
	ctxHas ctxFlag

	comp *composite

	once sync.Once
	err  error
	sf   *sfnt.Font
	data []byte

	upem                     float64
	ascent, descent, lineGap float64 // font units, positive
	xHeight, capHeight       float64
	avgCharWidth             float64
	maxCharWidth             float64 // the head table's bounding box width
	// the OS/2 table's typographic ascender and descender (positive),
	// whatever USE_TYPO_METRICS says; zero without the table
	typoAscent, typoDescent float64
	// tall adds 15% of the font's height to its ascent (tallenMac)
	tall      bool
	trak      []trackPoint
	overrides *Overrides

	// advUpem is the units per em of glyph advances: upem, or the ppem of
	// the bitmap strike a font without outlines takes them from (color.go)
	advUpem       float64
	advanceDeltas []float32 // HVAR fractions lost in the static instance's hmtx

	// dense rune table for runes < denseRunes: glyph index and advance
	dense []glyphInfo
	mu    sync.Mutex
	other map[rune]glyphInfo

	kern kernTable
	lig  *ligTable // GSUB ligatures (gsub.go), nil: none
	ccmp *ligTable // GSUB 'ccmp' ligatures, nil: none

	color *colorFont // color glyphs (color.go), nil: none
	uvs   *uvsTable  // variation sequences (cmap format 14), nil: none
	// lazy are tables read from the font's file when needed (a large
	// system emoji font's bitmaps, sysemoji.go)
	lazy map[string]blob

	glyphs glyphCache // outlines and their bounds (glyph.go)

	// the layout tables the shaper of complex scripts reads (otl.go);
	// complex: the face has glyphs of such scripts (complex.go)
	otOnce  sync.Once
	otData  *otFace
	complex bool
}

type glyphInfo struct {
	g   uint16
	adv uint16 // font units
}

const denseRunes = 0x3000

// emulatedHeights are the OS/2 x height and cap height (2048 units per em)
// of Arial, Times New Roman and Courier New, by the Liberation face that
// replaces each.
var emulatedHeights = map[string][2]float64{
	"LiberationSans-Regular":     {1062, 1466},
	"LiberationSans-Bold":        {1062, 1465},
	"LiberationSans-Italic":      {1062, 1466},
	"LiberationSans-BoldItalic":  {1062, 1465},
	"LiberationSerif-Regular":    {905, 1356},
	"LiberationSerif-Bold":       {905, 1356},
	"LiberationSerif-Italic":     {905, 1356},
	"LiberationSerif-BoldItalic": {905, 1356},
	"LiberationMono-Regular":     {866, 1170},
	"LiberationMono-Bold":        {866, 1170},
}

func init() {
	for _, fs := range faces {
		for _, f := range fs {
			if f != nil {
				f.embedded = true
			}
		}
	}
}

var faces = [3][4]*Font{ // class, [regular, bold, italic, bold italic]
	Sans: {
		{file: "LiberationSans-Regular", class: Sans},
		{file: "LiberationSans-Bold", class: Sans, bold: true},
		{file: "LiberationSans-Italic", class: Sans, ital: true},
		{file: "LiberationSans-BoldItalic", class: Sans, bold: true, ital: true},
	},
	Serif: {
		{file: "LiberationSerif-Regular", class: Serif},
		{file: "LiberationSerif-Bold", class: Serif, bold: true},
		{file: "LiberationSerif-Italic", class: Serif, ital: true},
		{file: "LiberationSerif-BoldItalic", class: Serif, bold: true, ital: true},
	},
	Mono: {
		{file: "LiberationMono-Regular", class: Mono},
		{file: "LiberationMono-Bold", class: Mono, bold: true},
		nil, nil, // synthesized oblique
	},
}

// Face returns the font of a class, weight (100-900) and slant. synthOblique
// reports that no italic face exists and the regular one should be slanted.
func Face(c Class, weight int, italic bool) (f *Font, synthOblique bool) {
	i := 0
	if weight >= 600 {
		i = 1
	}
	if italic {
		if faces[c][i+2] != nil {
			i += 2
		} else {
			synthOblique = true
		}
	}
	f = faces[c][i]
	f.load()
	return f, synthOblique
}

// Lookup returns the font for a CSS font-family list, weight and style.
func Lookup(families []string, weight int, italic bool) (f *Font, synthOblique bool) {
	return Face(ClassOf(families), weight, italic)
}

// ClassOf maps a font-family list to the class of its first family the
// package knows. Without one it is serif, browsers' standard font.
func ClassOf(families []string) Class {
	for _, name := range families {
		if c, ok := classOfName(name); ok {
			return c
		}
	}
	return Serif
}

// Known returns the class of a family name the package stands in for: a
// generic family or a common installed font (Arial, Times New Roman).
// ok is false for other names, web fonts among them.
func Known(name string) (c Class, ok bool) { return classOfName(name) }

var cache sync.Map // family name → Class (or -1: unknown)

func classOfName(name string) (Class, bool) {
	if v, ok := cache.Load(name); ok {
		c := v.(int)
		return Class(c), c >= 0
	}
	c := -1
	n := strings.ToLower(strings.Trim(strings.TrimSpace(name), `"'`))
	switch n {
	case "sans-serif", "arial", "helvetica", "helvetica neue", "system-ui", "-apple-system", "blinkmacsystemfont",
		"segoe ui", "roboto", "ui-sans-serif", "liberation sans", "arimo", "verdana", "tahoma", "trebuchet ms",
		"open sans", "noto sans", "ubuntu", "cantarell", "fira sans", "inter", "lucida grande", "lucida sans",
		"lucida sans unicode", "geneva", "calibri", "dejavu sans", "source sans pro", "lato", "montserrat",
		"helvetica neue for number", "pingfang sc", "microsoft yahei", "hiragino sans", "oxygen", "oxygen-sans",
		"arial nova", "nimbus sans", "nimbus sans l", "freesans", "sans", "android emoji",
		// (installed with macOS or Windows)
		"arial black", "arial narrow", "avenir", "avenir next", "gill sans", "gill sans mt", "futura", "optima",
		"century gothic", "franklin gothic medium", "candara", "corbel", "impact", "segoe", "sf pro text", "sf pro display",
		"hiragino sans gb", "hiragino kaku gothic pro", "hiragino kaku gothic pron", "microsoft jhenghei", "meiryo",
		"yu gothic", "ms gothic", "ms pgothic", "malgun gothic", "apple sd gothic neo", "pingfang tc", "pingfang hk",
		"heiti sc", "heiti tc", "simhei":
		c = int(Sans)
	case "serif", "times", "times new roman", "georgia", "liberation serif", "tinos", "cambria", "garamond",
		"palatino", "palatino linotype", "book antiqua", "ui-serif", "noto serif", "dejavu serif", "droid serif",
		"nimbus roman", "freeserif", "constantia", "baskerville", "hoefler text":
		c = int(Serif)
	case "monospace", "courier", "courier new", "menlo", "monaco", "consolas", "liberation mono", "cousine",
		"dejavu sans mono", "ui-monospace", "sfmono-regular", "sf mono", "lucida console", "source code pro",
		"fira code", "fira mono", "roboto mono", "jetbrains mono", "ubuntu mono", "andale mono", "nimbus mono",
		"freemono", "cascadia code", "cascadia mono":
		c = int(Mono)
	case "apple color emoji", "segoe ui emoji", "segoe ui symbol", "noto color emoji", "emoji", "math", "fangsong":
	default:
		switch {
		case strings.Contains(n, "mono") || strings.Contains(n, "courier") || strings.Contains(n, "consol") ||
			strings.HasSuffix(n, " code"):
			c = int(Mono)
		case strings.Contains(n, "serif") && !strings.Contains(n, "sans"):
			c = int(Serif)
		}
	}
	cache.Store(name, c)
	return Class(c), c >= 0
}

// Class returns the font's generic family (a composite's fallback's).
func (f *Font) Class() Class { return f.class }

// Bold reports whether the face is bold (a composite's primary face).
func (f *Font) Bold() bool { return f.primary().bold }

// Italic reports whether the face is italic (a composite's primary face).
func (f *Font) Italic() bool { return f.primary().ital }

// Name returns the face's name, such as "LiberationSans-Bold" (a
// composite's primary face's).
func (f *Font) Name() string { return f.primary().file }

// SFNT returns the parsed font, for outlines (a composite's primary
// face's).
func (f *Font) SFNT() *sfnt.Font { p := f.primary(); p.load(); return p.sf }

// UnitsPerEm returns the font's design units per em (a composite's
// primary face's).
func (f *Font) UnitsPerEm() float64 { p := f.primary(); p.load(); return p.upem }

func (f *Font) load() {
	f.once.Do(func() {
		if f.err = f.parse(); f.err != nil {
			panic("font: embedded " + f.file + ": " + f.err.Error())
		}
	})
}

// Err reports an error loading the font (embedded fonts don't fail).
func (f *Font) Err() error { f.load(); return f.err }

func (f *Font) parse() error {
	gz, err := files.Open("fonts/" + f.file + ".ttf.gz")
	if err != nil {
		return err
	}
	defer gz.Close()
	zr, err := gzip.NewReader(gz)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if _, err := io.Copy(&b, zr); err != nil {
		return err
	}
	return f.parseData(b.Bytes())
}

// parseData reads the tables of an OpenType font.
func (f *Font) parseData(data []byte) error {
	f.data = data
	if f.sf == nil {
		var err error
		if f.sf, err = sfnt.Parse(f.data); err != nil {
			return err
		}
	}
	f.upem = float64(f.sf.UnitsPerEm())
	f.advUpem = f.upem
	tables := tableDir(f.data)
	f.color = parseColor(tables, f.lazy, f.sf.NumGlyphs())
	if c := f.color; c != nil && c.bitmapOnly {
		f.advUpem = float64(c.strikes[len(c.strikes)-1].ppem)
	}
	f.uvs = parseUVS(tables["cmap"])
	if t := tables["hhea"]; len(t) >= 36 {
		f.ascent = float64(i16(t, 4))
		f.descent = -float64(i16(t, 6))
		f.lineGap = float64(i16(t, 8))
	}
	if t := tables["head"]; len(t) >= 44 {
		f.maxCharWidth = float64(i16(t, 40)) - float64(i16(t, 36)) // xMax - xMin
	}
	if t := tables["OS/2"]; len(t) >= 78 {
		f.avgCharWidth = float64(i16(t, 2))
		f.typoAscent, f.typoDescent = float64(i16(t, 68)), -float64(i16(t, 70))
		if u16(t, 62)&(1<<7) != 0 && len(t) >= 74 { // USE_TYPO_METRICS
			f.ascent = float64(i16(t, 68))
			f.descent = -float64(i16(t, 70))
			f.lineGap = float64(i16(t, 72))
		}
		if u16(t, 0) >= 2 && len(t) >= 90 {
			f.xHeight = float64(i16(t, 86))
			f.capHeight = float64(i16(t, 88))
		}
	}
	if runtime.GOOS == "darwin" {
		// Core Text uses 16.16 em values for line metrics. Rounding in
		// font units alone can add one pixel per line at half-pixel ties.
		f.ascent = macLineMetric(f.ascent, f.upem)
		f.descent = macLineMetric(f.descent, f.upem)
		f.lineGap = macLineMetric(f.lineGap, f.upem)
	}
	if f.xHeight == 0 {
		f.xHeight = f.upem * 0.52
	}
	if f.capHeight == 0 {
		f.capHeight = f.upem * 0.72
	}
	// Liberation matches its fonts' widths and line metrics, not their x and
	// cap heights: take those of the font it stands in for (OS/2, in 2048
	// units), as Chrome reads them for ex, cap and text-box-edge
	if m, ok := emulatedHeights[f.file]; ok && f.embedded && f.upem > 0 {
		f.xHeight, f.capHeight = m[0]*f.upem/2048, m[1]*f.upem/2048
	}
	var buf sfnt.Buffer
	f.dense = make([]glyphInfo, denseRunes)
	for r := rune(0); r < denseRunes; r++ {
		f.dense[r] = f.lookupGlyph(&buf, r)
	}
	f.other = map[rune]glyphInfo{}
	for _, rg := range [...][2]rune{{0x0900, 0x109f}, {0x1700, 0x1c4f}} {
		for r := rg[0]; r <= rg[1] && !f.complex; r++ {
			f.complex = f.dense[r].g != 0
		}
	}
	// (and a letter of each script shaped beyond the dense table)
	for _, r := range [...]rune{0x0628, 0x0712, 0xa800, 0xa882, 0xa90a, 0xa930, 0xa984, 0xaa00, 0xaa80, 0xabc0, 0x11005,
		0x11083, 0x11103, 0x11183, 0x11200, 0x112b0, 0x11305, 0x11400, 0x11481, 0x11580, 0x11600, 0x11680,
		0x11700} {
		if f.complex {
			break
		}
		f.complex = f.glyph(r).g != 0
	}
	f.kern = f.kernOf(tables["kern"])
	advance := func(g uint16) uint16 {
		adv, _ := f.glyphAdvance(&buf, sfnt.GlyphIndex(g))
		return adv
	}
	f.lig = parseGSUBLigatures(tables["GSUB"], f.sf.NumGlyphs(), Liga|Clig|Rlig, advance)
	f.ccmp = parseGSUBLigatures(tables["GSUB"], f.sf.NumGlyphs(), Ccmp, advance)
	if f.color != nil && f.color.bitmapOnly {
		f.kern = kernTable{} // (its units would be the strike's)
	}
	return nil
}

func (f *Font) advanceDelta(g uint16) float64 {
	if int(g) < len(f.advanceDeltas) {
		return float64(f.advanceDeltas[g])
	}
	return 0
}

// glyphAdvance returns the advance of glyph g in the units of advUpem: a
// bitmap-only font's from its strike, where the glyph has a bitmap, else
// from hmtx.
func (f *Font) glyphAdvance(buf *sfnt.Buffer, g sfnt.GlyphIndex) (uint16, bool) {
	if f.color != nil && f.color.bitmapOnly {
		if a, ok := f.color.bitmapAdvance(uint16(g)); ok {
			return uint16(a), true
		}
	}
	adv, err := f.sf.GlyphAdvance(buf, g, fixed.Int26_6(f.upem*64), 0)
	if err != nil {
		return 0, false
	}
	a := float64(adv) / 64
	if f.advUpem != f.upem {
		a *= f.advUpem / f.upem
	}
	return uint16(math.Round(a)), true
}

func (f *Font) lookupGlyph(buf *sfnt.Buffer, r rune) glyphInfo {
	if r >= 0xad && (r == 0xad || r == 0x200b || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2064 || r == 0xfeff) {
		return glyphInfo{} // (whatever the font has, nothing shows them in a line)
	}
	g, err := f.sf.GlyphIndex(buf, r)
	if err != nil || g == 0 {
		return glyphInfo{}
	}
	adv, ok := f.glyphAdvance(buf, g)
	if !ok {
		return glyphInfo{}
	}
	return glyphInfo{g: uint16(g), adv: adv}
}

func (f *Font) glyph(r rune) glyphInfo {
	if uint32(r) < denseRunes { // (inlined)
		return f.dense[r]
	}
	return f.otherGlyph(r)
}

func (f *Font) otherGlyph(r rune) glyphInfo {
	f.mu.Lock()
	gi, ok := f.other[r]
	if !ok {
		var buf sfnt.Buffer
		if f.base != nil {
			gi = f.substituted(&buf, f.base.glyph(r))
		} else {
			gi = f.lookupGlyph(&buf, r)
		}
		f.other[r] = gi
	}
	f.mu.Unlock()
	return gi
}

// Glyph returns the glyph index of r, 0 if the font lacks it (in a
// composite, the index in the face that has it).
func (f *Font) Glyph(r rune) sfnt.GlyphIndex {
	if f.comp != nil {
		face, _ := f.comp.pick(r)
		return sfnt.GlyphIndex(face.glyph(r).g)
	}
	f.load()
	return sfnt.GlyphIndex(f.glyph(r).g)
}

// HasGlyph reports whether the font has a glyph for r.
func (f *Font) HasGlyph(r rune) bool { return f.Glyph(r) != 0 }

// Metrics are a font's line metrics at a size, in px, rounded like Chrome.
type Metrics struct {
	Ascent, Descent, LineGap float64
	// LineHeight is line-height: normal (ascent + descent + line gap).
	LineHeight float64
	XHeight    float64
	CapHeight  float64
	// AvgCharWidth is the OS/2 average character width; MaxCharWidth the
	// width of the font's bounding box (Skia's fMaxCharWidth). Text fields
	// size by them.
	AvgCharWidth, MaxCharWidth float64
}

func macLineMetric(units, upem float64) float64 {
	return math.Round(units*65536/upem) * upem / 65536
}

func round(x float64) float64 {
	if x < 0 {
		return -round(-x)
	}
	return float64(int64(x + 0.5))
}

// Metrics returns the line metrics at size px: a composite's are its
// primary face's.
func (f *Font) Metrics(size float64) Metrics {
	if f.comp != nil {
		f = f.comp.primaryFace()
	}
	f.load()
	return f.metricsAt(f.adjustedSize(size))
}

// metricsAt takes a glyph size that already includes face adjustments.
func (f *Font) metricsAt(size float64) Metrics {
	s := size / f.upem
	m := Metrics{
		Ascent:       round(f.ascent * s),
		Descent:      round(f.descent * s),
		LineGap:      round(f.lineGap * s),
		XHeight:      f.xHeight * s,
		CapHeight:    f.capHeight * s,
		AvgCharWidth: f.avgCharWidth * s,
		MaxCharWidth: f.maxCharWidth * s,
	}
	if f.tall {
		m.Ascent += math.Floor((m.Ascent+m.Descent)*0.15 + 0.5)
	}
	m.LineHeight = m.Ascent + m.Descent + m.LineGap
	return m
}

// Descent returns how far the font reaches below the baseline at size px,
// which Metrics rounds.
func (f *Font) Descent(size float64) float64 {
	if f.comp != nil {
		f = f.comp.primaryFace()
	}
	f.load()
	return f.descent * f.adjustedSize(size) / f.upem
}

// Underline returns where the font's underline starts below the baseline
// and how thick it is at size px; 0, 0 if it doesn't say.
func (f *Font) Underline(size float64) (pos, thick float64) {
	if f.comp != nil {
		f = f.comp.primaryFace()
	}
	f.load()
	if f.sf == nil || f.upem <= 0 {
		return 0, 0
	}
	post := f.sf.PostTable()
	if post == nil {
		return 0, 0
	}
	s := f.adjustedSize(size) / f.upem
	return -float64(post.UnderlinePosition) * s, float64(post.UnderlineThickness) * s
}

func u16(b []byte, i int) uint16 { return uint16(b[i])<<8 | uint16(b[i+1]) }
func i16(b []byte, i int) int16  { return int16(u16(b, i)) }
func u32(b []byte, i int) uint32 {
	return uint32(b[i])<<24 | uint32(b[i+1])<<16 | uint32(b[i+2])<<8 | uint32(b[i+3])
}

// tableDir returns the font's tables by tag.
func tableDir(b []byte) map[string][]byte {
	t := map[string][]byte{}
	if len(b) < 12 {
		return t
	}
	n := int(u16(b, 4))
	for i := 0; i < n; i++ {
		rec := 12 + 16*i
		if rec+16 > len(b) {
			break
		}
		off, ln := int(u32(b, rec+8)), int(u32(b, rec+12))
		if off < 0 || ln < 0 || off > len(b)-ln {
			continue
		}
		t[string(b[rec:rec+4])] = b[off : off+ln]
	}
	return t
}
