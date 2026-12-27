package font

import (
	"fmt"
	"math"
	"os"
	"testing"
)

func TestFontsParse(t *testing.T) {
	for c := Sans; c <= Mono; c++ {
		for _, w := range []int{400, 700} {
			for _, it := range []bool{false, true} {
				f, _ := Face(c, w, it)
				if err := f.Err(); err != nil {
					t.Fatal(f.Name(), err)
				}
				if f.SFNT().NumGlyphs() < 500 || !f.HasGlyph('A') || !f.HasGlyph('é') {
					t.Errorf("%s: %d glyphs", f.Name(), f.SFNT().NumGlyphs())
				}
			}
		}
	}
}

// Widths and line heights Chrome reports for the same fonts (loaded as web
// fonts) and strings: kerning is on, line metrics are rounded.
func TestChromeMetrics(t *testing.T) {
	const s = "Hello, World! AVATAR Te"
	sans, _ := Face(Sans, 400, false)
	bold, _ := Face(Sans, 700, false)
	serif, _ := Face(Serif, 400, false)
	mono, _ := Face(Mono, 400, false)
	for _, tc := range []struct {
		f    *Font
		text string
		size float64
		want float64
	}{
		{sans, s, 16, 175.171875},
		{sans, s, 10, 109.484375},
		{sans, s, 32, 350.34375},
		{bold, s, 16, 186.0625},
		{serif, s, 16, 170.25},
		{mono, s, 16, 220.84375},
		{sans, "AV", 100, 125.984375},
		{sans, "To", 100, 105.625},
		{sans, "A", 100, 66.703125},
	} {
		got := tc.f.Measure(tc.text, tc.size)
		if math.Abs(got-tc.want) > 1.0/64 {
			t.Errorf("%s %q @%v: %v, want %v", tc.f.Name(), tc.text, tc.size, got, tc.want)
		}
	}
	for _, tc := range []struct {
		f           *Font
		size        float64
		line, ascDe float64
	}{
		{sans, 16, 18, 17}, {sans, 18, 21, 20}, {sans, 10, 11, 11}, {sans, 12, 14, 14}, {sans, 32, 37, 36},
		{serif, 16, 18, 17}, {serif, 12, 15, 14}, {mono, 16, 18, 18}, {mono, 18, 20, 20},
	} {
		m := tc.f.Metrics(tc.size)
		if m.LineHeight != tc.line || m.Ascent+m.Descent != tc.ascDe {
			t.Errorf("%s @%v: line %v (%v+%v), want %v / %v", tc.f.Name(), tc.size, m.LineHeight, m.Ascent, m.Descent, tc.line, tc.ascDe)
		}
	}
}

func TestClassOf(t *testing.T) {
	for _, tc := range []struct {
		fams []string
		want Class
	}{
		{nil, Serif},
		{[]string{"Arial"}, Sans},
		{[]string{"\"Segoe UI\"", "Roboto"}, Sans},
		{[]string{"Georgia", "serif"}, Serif},
		{[]string{"Menlo", "monospace"}, Mono},
		{[]string{"SomeWebFont"}, Serif},
		{[]string{"SomeWebFont", "serif"}, Serif},
		{[]string{"Source Serif Pro"}, Serif},
		{[]string{"IBM Plex Mono"}, Mono},
	} {
		if got := ClassOf(tc.fams); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.fams, got, tc.want)
		}
	}
}

func BenchmarkMeasure(b *testing.B) {
	f, _ := Face(Sans, 400, false)
	const s = "The quick brown fox jumps over the lazy dog. AVATAR To"
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		f.Measure(s, 16)
	}
}

func roboto(t testing.TB) *Font {
	t.Helper()
	data, err := os.ReadFile("testdata/Roboto-Ligatures.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Widths Chrome 158 reports for spans of the same font (loaded as a web
// font, 16px; rounded to 1/64 px): HarfBuzz joins fi, fl, ffi and ffl
// ('liga'), and nothing with the feature off (font-variant-ligatures:
// none); letter spacing is added once to a ligature.
func TestLigatureMetrics(t *testing.T) {
	f := roboto(t)
	if f.Name() != "Roboto-Regular" || f.Bold() || f.Italic() {
		t.Errorf("parsed %q bold %v italic %v", f.Name(), f.Bold(), f.Italic())
	}
	measure := func(s string, feats Features, spacing float64) float64 {
		r := f.NewRun(16)
		r.Ligatures = feats
		r.LetterSpacing = spacing
		w := 0.0
		for i := 0; i < len(s); {
			n, cw := r.Cluster(s[i:])
			w += cw
			i += n
		}
		return w
	}
	for _, tc := range []struct {
		text    string
		feats   Features
		spacing float64
		want    float64
	}{
		{"difficult", DefaultFeatures, 0, 52.890625},
		{"difficult", 0, 0, 54.25},
		{"difficult", Rlig, 0, 54.25},
		{"difficult", Liga, 0, 52.890625},
		{"difficult", Rlig, 1, 63.25},                // letter-spacing: 1px
		{"difficult", DefaultFeatures, 1, 59.890625}, // and font-feature-settings: "liga" 1
		{"office flow", DefaultFeatures, 0, 73.84375},
		{"ffl fi ff fl ffi", DefaultFeatures, 0, 72.265625},
		{"Hello, World", DefaultFeatures, 0, 85.34375},
		{"AVATAR To", DefaultFeatures, 0, 79.578125},
		{"Tofficial Vaffle", DefaultFeatures, 0, 101.0625},
	} {
		if got := measure(tc.text, tc.feats, tc.spacing); math.Round(got*64)/64 != tc.want {
			t.Errorf("%q %b spacing %v: %v, want %v", tc.text, tc.feats, tc.spacing, got, tc.want)
		}
	}
	if got := f.Measure("difficult", 16); math.Abs(got-52.890625) > 1.0/128 {
		t.Errorf("Measure: %v", got)
	}
	// clusters and glyphs: d i ffi c u l t
	r := f.NewRun(16)
	s := "difficult"
	var got []string
	var glyphs []uint16
	for i := 0; i < len(s); {
		g, n, _, _ := r.GlyphCluster(s[i:])
		got = append(got, s[i:i+n])
		glyphs = append(glyphs, g.ID)
		i += n
	}
	if fmt.Sprint(got) != "[d i ffi c u l t]" || glyphs[2] != 59 || glyphs[0] != uint16(f.Glyph('d')) {
		t.Errorf("clusters %q, glyphs %v", got, glyphs)
	}
	// a ligature ends where its text does
	r = f.NewRun(16)
	if n, _ := r.Cluster("ffi"[:2]); n != 1 {
		t.Errorf("cluster of ff: %d bytes", n)
	}
	if n, _ := r.Cluster("fl"); n != 2 {
		t.Errorf("cluster of fl: %d bytes", n)
	}
	if n, _ := r.Cluster("f i"); n != 1 {
		t.Errorf("cluster of \"f i\": %d bytes", n)
	}
}

// The ligature lookups are those of the text's script: Roboto enables
// 'liga' only under 'latn'; DFLT and cyrl (no default language system)
// have none.
func TestLigatureScripts(t *testing.T) {
	f := roboto(t)
	if f.lig == nil || len(f.lig.lookups) != 2 {
		t.Fatalf("lookups: %+v", f.lig)
	}
	for _, lk := range f.lig.lookups {
		if lk.feats[scLatin] != Liga || lk.feats[scOther] != 0 || lk.feats[scCyrillic] != 0 || lk.feats[scGreek] != 0 {
			t.Errorf("features by script %v", lk.feats)
		}
	}
	for c, want := range map[rune]int{'f': scLatin, '1': scLatin, '–': scLatin, 'я': scCyrillic, 'λ': scGreek,
		'ل': scArabic, 'ש': scHebrew, '中': scOther} {
		if got := scriptOf(c); got != want {
			t.Errorf("script of %c: %d, want %d", c, got, want)
		}
	}
	// the embedded fonts have only 'dlig' ligatures, off by default
	for c := Sans; c <= Mono; c++ {
		ff, _ := Face(c, 400, false)
		if r := ff.NewRun(16); ff.lig != nil || r.Ligating() {
			t.Errorf("%s ligates", ff.Name())
		}
	}
	if r := f.NewRun(16); !r.Ligating() {
		t.Error("Roboto doesn't ligate")
	}
}

func BenchmarkMeasureLigatures(b *testing.B) {
	f := roboto(b)
	const s = "The quick brown fox jumps over the lazy dog. office affluent flow difficult"
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		f.Measure(s, 16)
	}
}

// At the same nominal half-pixel, a metric can fall just below or
// above the tie after conversion to 16.16 em on macOS.
func TestMacLineMetrics(t *testing.T) {
	for _, tc := range []struct{ units, em, size, want float64 }{
		{950, 1000, 10, 9},
		{850, 1000, 10, 9},
		{1025, 1000, 20, 20},
		{275, 1000, 20, 5},
		{1984, 2048, 16, 16},
	} {
		if got := round(macLineMetric(tc.units, tc.em) * tc.size / tc.em); got != tc.want {
			t.Errorf("%g/%g at %gpx: %g, want %g", tc.units, tc.em, tc.size, got, tc.want)
		}
	}
}

func TestAdjustedGlyphSize(t *testing.T) {
	base, _ := Face(Sans, 400, false)
	f := base.Adjusted(Overrides{Size: .5, Ascent: .7, Descent: .2, LineGap: .1})
	g := Glyph{Font: f, ID: uint16(f.Glyph('A'))}
	if size := g.At(40); size != 20 || f.VerticalAdvance(g.ID, size) != 18 || f.VerticalOrigin(g.ID, size) != 14 {
		t.Errorf("vertical metrics at %vpx scaled twice", size)
	}
	if f.Scaled(2).Metrics(40).LineHeight != 40 || f.Metrics(40).LineHeight != 20 {
		t.Error("font aspect changed the original face or lost its overrides")
	}
}
