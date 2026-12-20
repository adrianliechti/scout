package font

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// Color fonts built here, small enough to read: a TrueType font of
// rectangles with COLR v0 and v1 glyphs, sbix and CBDT bitmaps and a
// 'ccmp' ligature.

// bw writes big-endian values.
type bw struct{ bytes.Buffer }

func (b *bw) u8(v ...int) *bw {
	for _, x := range v {
		b.WriteByte(byte(x))
	}
	return b
}

func (b *bw) u16(v ...int) *bw {
	for _, x := range v {
		b.Write([]byte{byte(x >> 8), byte(x)})
	}
	return b
}

func (b *bw) u24(v ...int) *bw {
	for _, x := range v {
		b.Write([]byte{byte(x >> 16), byte(x >> 8), byte(x)})
	}
	return b
}

func (b *bw) u32(v ...int) *bw {
	for _, x := range v {
		b.Write(binary.BigEndian.AppendUint32(nil, uint32(x)))
	}
	return b
}

// The test font's glyphs (1000 units per em, all 1000 wide).
const (
	tgNotdef = iota
	tgSquare // a square, 0..1000
	tgSmall  // a square, 250..750
	tgColr0  // U+E000: COLR v0: the square red, the small one the text color
	tgColr1  // U+E001: COLR v1: the square filled red to blue, left to right
	tgSbix   // U+E002: sbix: green 8×8 at 8 ppem
	tgCbdt   // U+E003: CBDT: blue 8×8 at 8 ppem, 10 px advance
	tgA      // U+E004
	tgB      // U+E005
	tgZWJ    // U+200D
	tgAB     // the ligature of tgA ZWJ tgB ('ccmp')
	tgNum
)

func solidPNG(c color.NRGBA, w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

// testColorFont returns the font; withOutlines false leaves out glyf and
// loca (a bitmap-only font).
func testColorFont(t *testing.T, withOutlines bool) *Font {
	t.Helper()
	var tables []sfntTable
	add := func(tag string, b []byte) { tables = append(tables, sfntTable{sfntTag(tag), b}) }
	// glyf, loca: rectangles
	rect := func(x0, y0, x1, y1 int) []byte {
		var g bw
		g.u16(1, x0, y0, x1, y1) // one contour, bbox
		g.u16(3, 0)              // its last point, no instructions
		g.u8(1, 1, 1, 1)         // on-curve, long coordinates
		g.u16(x0, x1-x0, 0, x0-x1)
		g.u16(y0, 0, y1-y0, 0)
		for g.Len()%4 != 0 {
			g.u8(0)
		}
		return g.Bytes()
	}
	var glyf, loca bw
	for g := 0; g < tgNum; g++ {
		loca.u32(glyf.Len())
		switch g {
		case tgSquare, tgSbix, tgCbdt, tgA, tgB, tgAB, tgColr0, tgColr1:
			glyf.Write(rect(0, 0, 1000, 1000))
		case tgSmall:
			glyf.Write(rect(250, 250, 750, 750))
		}
	}
	loca.u32(glyf.Len())
	if withOutlines {
		add("glyf", glyf.Bytes())
		add("loca", loca.Bytes())
	}
	var head bw
	head.u32(0x10000, 0x10000, 0, 0x5F0F3CF5).u16(0, 1000).u32(0, 0, 0, 0)
	head.u16(0, 0, 1000, 1000, 0, 8, 2, 1, 0) // bbox, macStyle, lowest ppem, direction, long loca
	add("head", head.Bytes())
	var hhea bw
	hhea.u32(0x10000).u16(800, 0x10000-200, 0, 1000, 0, 0, 1000, 1, 0, 0, 0, 0, 0, 0, 0, tgNum)
	add("hhea", hhea.Bytes())
	var maxp bw
	maxp.u32(0x10000).u16(tgNum, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0)
	add("maxp", maxp.Bytes())
	var hmtx bw
	for g := 0; g < tgNum; g++ {
		hmtx.u16(1000, 0)
	}
	add("hmtx", hmtx.Bytes())
	// cmap: format 12
	cmap := map[rune]int{0xe000: tgColr0, 0xe001: tgColr1, 0xe002: tgSbix, 0xe003: tgCbdt, 0xe004: tgA, 0xe005: tgB, 0x200d: tgZWJ}
	var cm bw
	cm.u16(0, 1).u16(3, 10).u32(12)
	cm.u16(12, 0).u32(16+12*len(cmap), 0, len(cmap))
	for _, r := range []rune{0x200d, 0xe000, 0xe001, 0xe002, 0xe003, 0xe004, 0xe005} {
		cm.u32(int(r), int(r), cmap[r])
	}
	add("cmap", cm.Bytes())
	var post bw
	post.u32(0x30000, 0, 0, 0, 0, 0, 0, 0)
	add("post", post.Bytes())
	var name bw
	name.u16(0, 0, 6)
	add("name", name.Bytes())
	// CPAL: red, blue
	var cpal bw
	cpal.u16(0, 2, 1, 2).u32(14).u16(0)
	cpal.u8(0, 0, 255, 255, 255, 0, 0, 255)
	add("CPAL", cpal.Bytes())
	// COLR v1 with a v0 glyph
	var colr bw
	const hdr = 34
	colr.u16(1, 1).u32(hdr).u32(hdr+6).u16(2).u32(hdr+6+8).u32(0, 0, 0, 0)
	colr.u16(tgColr0, 0, 2)                        // base glyph record
	colr.u16(tgSquare, 0, tgSmall, 0xffff)         // layers
	colr.u32(1).u16(tgColr1).u32(10)               // BaseGlyphList, its paint at +10
	colr.u8(10).u24(6).u16(tgSquare)               // PaintGlyph
	colr.u8(4).u24(16).u16(0, 0, 1000, 0, 0, 1000) // PaintLinearGradient
	colr.u8(0).u16(2).u16(0, 0, 0x4000).u16(0x4000, 1, 0x4000)
	add("COLR", colr.Bytes())
	// sbix: one strike of 8 ppem
	pngG := solidPNG(color.NRGBA{0, 255, 0, 255}, 8, 8)
	var sbix bw
	sbix.u16(1, 1).u32(1, 12)
	strike := bw{}
	strike.u16(8, 72)
	off := 4 + 4*(tgNum+1)
	for g := 0; g <= tgNum; g++ {
		strike.u32(off)
		if g == tgSbix {
			off += 8 + len(pngG)
		}
	}
	strike.u16(0, 0).Write([]byte("png "))
	strike.Write(pngG)
	sbix.Write(strike.Bytes())
	add("sbix", sbix.Bytes())
	// CBLC, CBDT: one strike of 8 ppem, format 17
	pngB := solidPNG(color.NRGBA{0, 0, 255, 255}, 8, 8)
	var cbdt bw
	cbdt.u16(3, 0)
	cbdt.u8(8, 8, 0, 8, 10).u32(len(pngB))
	cbdt.Write(pngB)
	add("CBDT", cbdt.Bytes())
	var cblc bw
	cblc.u16(3, 0).u32(1)
	cblc.u32(56, 24, 1, 0)
	cblc.u8(8, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0) // hori
	cblc.u8(8, 0, 8, 0, 0, 0, 0, 0, 0, 0, 0, 0) // vert
	cblc.u16(tgCbdt, tgCbdt).u8(8, 8, 32, 1)
	cblc.u16(tgCbdt, tgCbdt).u32(8)
	cblc.u16(1, 17).u32(4).u32(0, 9+len(pngB))
	add("CBLC", cblc.Bytes())
	// GSUB: 'ccmp' for DFLT, a ligature lookup: A ZWJ B
	var gsub bw
	gsub.u16(1, 0, 10, 30, 44)
	gsub.u16(1).Write([]byte("DFLT"))
	gsub.u16(8).u16(4, 0).u16(0, 0xffff, 1, 0) // Script, its LangSys
	gsub.u16(1).Write([]byte("ccmp"))
	gsub.u16(8).u16(0, 1, 0) // FeatureList, Feature
	gsub.u16(1, 4)           // LookupList
	gsub.u16(4, 0, 1, 8)     // Lookup: type 4, its subtable
	gsub.u16(1, 8, 1, 14)    // LigatureSubst: coverage, a set
	gsub.u16(1, 1, tgA)      // Coverage
	gsub.u16(1, 4)           // LigatureSet
	gsub.u16(tgAB, 3, tgZWJ, tgB)
	add("GSUB", gsub.Bytes())

	data := buildSFNT(0x10000, tables)
	f, err := Parse(data, "Test")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func pixel(cg ColorGlyph, x, y int) color.RGBA {
	return cg.Img.RGBAAt(x-cg.Off.X, y-cg.Off.Y)
}

func TestColorGlyphs(t *testing.T) {
	f := testColorFont(t, true)
	if !f.IsColor() {
		t.Fatal("no color tables")
	}
	fg := color.NRGBA{0, 128, 0, 255}
	// COLR v0: the red square, the small one in the text color
	cg, ok := f.ColorGlyph(tgColr0, 40, 0, fg, false)
	if !ok || cg.Off != image.Pt(0, -40) || cg.Img.Bounds().Size() != image.Pt(40, 40) {
		t.Fatalf("COLR v0: %v %v", ok, cg.Off)
	}
	if c := pixel(cg, 2, -2); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("COLR v0 corner %v", c)
	}
	if c := pixel(cg, 20, -20); c != (color.RGBA{0, 128, 0, 255}) {
		t.Errorf("COLR v0 center %v", c)
	}
	// COLR v1: a linear gradient, red to blue
	cg, ok = f.ColorGlyph(tgColr1, 40, 0, fg, false)
	if !ok {
		t.Fatal("COLR v1")
	}
	l, r := pixel(cg, 0, -20), pixel(cg, 39, -20)
	if l.R < 240 || l.B > 15 || r.B < 240 || r.R > 15 {
		t.Errorf("COLR v1 gradient: %v .. %v", l, r)
	}
	if m := pixel(cg, 20, -20); m.R < 100 || m.R > 155 || m.B < 100 || m.B > 155 {
		t.Errorf("COLR v1 middle %v", m)
	}
	// sbix: the 8 px bitmap scaled to 16 px, bottom left on the baseline
	cg, ok = f.ColorGlyph(tgSbix, 16, 0, fg, false)
	if !ok || cg.Off != image.Pt(0, -16) || cg.Img.Bounds().Size() != image.Pt(16, 16) {
		t.Fatalf("sbix: %v %v %v", ok, cg.Off, cg.Img.Bounds())
	}
	if c := pixel(cg, 8, -8); c != (color.RGBA{0, 255, 0, 255}) {
		t.Errorf("sbix %v", c)
	}
	// CBDT: the same, at a quarter pixel's offset and slanted: wider
	cg, ok = f.ColorGlyph(tgCbdt, 16, 0, fg, false)
	if !ok || cg.Off != image.Pt(0, -16) || pixel(cg, 8, -8) != (color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("CBDT: %v %v", ok, cg.Off)
	}
	if cg, _ := f.ColorGlyph(tgCbdt, 16, 2, fg, true); cg.Img.Bounds().Dx() != 21 {
		t.Errorf("oblique CBDT %v wide, want 21 (16 + 16/4 + the half pixel)", cg.Img.Bounds().Dx())
	}
	if _, ok := f.ColorGlyph(tgSquare, 16, 0, fg, false); ok {
		t.Error("an outline glyph in color")
	}
	if x0, y0, x1, y1, ok := f.ColorBounds(tgCbdt, 12); !ok || x0 != 0 || y0 != -12 || x1 != 12 || y1 != 0 {
		t.Errorf("CBDT bounds %v %v %v %v", x0, y0, x1, y1)
	}
	// with outlines, advances are hmtx's
	if a := f.Advance(0xe003, 16); a != 16 {
		t.Errorf("CBDT advance %v, want hmtx's 16", a)
	}
}

func TestBitmapOnlyFont(t *testing.T) {
	// without outlines, advances are the strike's, scaled: 10/8 em
	f := testColorFont(t, false)
	if a := f.Advance(0xe003, 16); a != 20 {
		t.Errorf("CBDT advance %v, want the strike's 20", a)
	}
	if m := f.Metrics(16); m.Ascent != 13 || m.Descent != 3 {
		t.Errorf("metrics %+v, want hhea's", m)
	}
	// a face a font-family list names advances by whole pixels
	c := NewComposite([]Part{{Font: f, Hinted: true}}, faces[Sans][0], false)
	r := c.NewRun(13)
	if _, w := r.Cluster("\ue003"); w != 16 {
		t.Errorf("hinted advance %v, want round(16.25)", w)
	}
}

func TestClusterLigature(t *testing.T) {
	f := testColorFont(t, true)
	for _, tc := range []struct {
		s    string
		want []uint16
	}{
		{"\ue004\u200d\ue005", []uint16{tgAB}},
		// a variation selector: consumed by the character before
		{"\ue004\ufe0f\u200d\ue005", []uint16{tgAB}},
		// no ligature: the joiner stays, hidden by the run
		{"\ue005\u200d\ue004", []uint16{tgB, tgZWJ, tgA}},
	} {
		u := f.shapeCluster(tc.s, DefaultFeatures, nil)
		var got []uint16
		n := 0
		for _, x := range u {
			got = append(got, x.g)
			n += x.n
		}
		if !equal16(got, tc.want) || n != len(tc.s) {
			t.Errorf("%q: %v (%d bytes), want %v", tc.s, got, n, tc.want)
		}
	}
}

func equal16(a, b []uint16) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestEmojiSequences(t *testing.T) {
	for _, tc := range []struct {
		s string
		v EmojiVariant
		n int // EmojiSequence's length, 0: text
	}{
		{"😀x", EmojiNormal, 4},
		{"👍🏽x", EmojiNormal, 8},
		{"👨‍👩‍👧", EmojiNormal, 18},
		{"🇨🇭🇩", EmojiNormal, 8},
		{"🇨", EmojiNormal, 0}, // a lone regional indicator
		{"🏽", EmojiNormal, 0}, // a lone modifier
		{"🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", EmojiNormal, 28},
		{"1️⃣", EmojiNormal, 7},
		{"1⃣", EmojiNormal, 0}, // a keycap without VS16: text in Chrome
		{"12", EmojiNormal, 0},
		{"☺", EmojiNormal, 0}, // text presentation
		{"☺️", EmojiNormal, 6},
		{"⌚︎", EmojiNormal, 0}, // VS15
		{"✌", EmojiNormal, 3},  // a modifier base: emoji in Blink
		{"✌", EmojiUnicode, 0},
		{"😀", EmojiText, 0},
		{"☺️", EmojiText, 6}, // VS16 wins
		{"☺", EmojiEmoji, 3},
		{"🇨", EmojiEmoji, 4},
		{"©", EmojiNormal, 0},
		{"a", EmojiEmoji, 0},
	} {
		if n := EmojiSequence(tc.s, tc.v); n != tc.n {
			t.Errorf("%q (variant %d): %d, want %d", tc.s, tc.v, n, tc.n)
		}
	}
	for c, want := range map[rune]bool{'😀': true, '☺': true, '©': false, '↔': false, 'a': false, 0x1fadd: true} {
		if got := IsPictograph(c); got != want {
			t.Errorf("IsPictograph(%U) = %v", c, got)
		}
	}
}

func TestEmojiFont(t *testing.T) {
	resetSystemFonts(nil)
	defer resetSystemFonts([]string{})
	e := EmojiFont()
	if e == nil || e.Name() != "NotoColorEmoji" {
		t.Skip("Noto Color Emoji is not installed")
	}
	if EmojiFamily("Noto Color Emoji") != e || EmojiFamily("emoji") != e || EmojiFamily("Apple Color Emoji") != nil {
		t.Error("EmojiFamily")
	}
	// widths measured in Chromium 158 (Linux, Noto Color Emoji 2.047):
	// the strike's 136/109 em by fallback, rounded where the list names
	// the font
	arial := LookupFamilies([]string{"Arial"}, 400, false)
	named := LookupFamilies([]string{"Arial", "emoji"}, 400, false)
	for _, tc := range []struct {
		s            string
		size         float64
		want, wantNm float64
	}{
		{"😀", 12, 14.972477, 15},
		{"😀", 16, 19.963303, 20},
		{"😀", 100, 124.770642, 125},
		{"👨‍👩‍👧", 16, 19.963303, 20},
		{"👍🏽", 24, 29.944954, 30},
		{"🇨🇭", 48, 59.889908, 60},
		{"🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", 16, 19.963303, 20},
		{"1️⃣", 16, 19.963303, 20},
		{"😀\u200d😀", 16, 39.926606, 40}, // no ligature: two emoji
		{"a😀b", 16, 37.760178, 37.797},
		{"☺", 16, 16.335938, 16.335938}, // Liberation's, text presentation
		{"☺️", 16, 19.963303, 20},
	} {
		for i, f := range []*Font{arial, named} {
			want := tc.want
			if i == 1 {
				want = tc.wantNm
			}
			if got := f.Measure(tc.s, tc.size); got < want-0.001 || got > want+0.001 {
				t.Errorf("%q at %g (%d): %.6f, want %.6f", tc.s, tc.size, i, got, want)
			}
		}
	}
	// a sequence is one glyph of the emoji font
	r := arial.NewRun(16)
	if gs, n, _, _ := r.Glyphs("👨‍👩‍👧x", nil); len(gs) != 1 || gs[0].Font != e || n != 18 {
		t.Errorf("ZWJ sequence: %d glyphs, %d bytes", len(gs), n)
	}
	// line metrics: hhea's, rounded
	if m := e.Metrics(16); m.Ascent != 15 || m.Descent != 4 {
		t.Errorf("metrics %+v", m)
	}
	// the faces a run used besides the primary one
	r = arial.NewRun(16)
	r.TrackFaces()
	r.Cluster("a")
	r.Cluster("😀")
	if u := r.UsedFaces(); len(u) != 1 || u[0] != e {
		t.Errorf("used faces %v", u)
	}
	// Chrome's ink bounds of 😀 at 16 px (TextMetrics)
	g := e.Glyph(0x1f600)
	if x0, y0, x1, y1, ok := e.ColorBounds(uint16(g), 16); !ok || x0 != 0 || y0 != -15 || x1 != 20 || y1 != 4 {
		t.Errorf("bounds %v %v %v %v", x0, y0, x1, y1)
	}
}
