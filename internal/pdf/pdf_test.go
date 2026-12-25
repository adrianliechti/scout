package pdf

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/adrianliechti/scout/layout"
)

func testStream(params, data string) string {
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(data), params, data)
}

// The first extra object is 5 0 R.
func onePage(resources, attrs, contents string, extra ...string) []byte {
	data, _ := buildPDF("", "", append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 240 180] /Resources << " + resources + " >> >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R " + attrs + " >>",
		testStream("", contents),
	}, extra...)...)
	return data
}

func readPage(t *testing.T, data []byte) Page {
	t.Helper()
	doc, err := Open(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("got %d pages", len(doc.Pages))
	}
	return doc.Pages[0]
}

func TestPageSpace(t *testing.T) {
	for _, tc := range []struct {
		rotate int
		w, h   float64
		rect   layout.Rect
	}{
		{0, 400, 200, layout.Rect{X: 20, Y: 120, W: 80, H: 40}},
		{90, 200, 400, layout.Rect{X: 40, Y: 20, W: 40, H: 80}},
		{180, 400, 200, layout.Rect{X: 300, Y: 40, W: 80, H: 40}},
		{-90, 200, 400, layout.Rect{X: 120, Y: 300, W: 40, H: 80}},
	} {
		attrs := fmt.Sprintf(`/Rotate %d /UserUnit 2 /CropBox [10 20 210 120]
			/Annots [<< /Subtype /Link /Rect [20 40 60 60] /A << /S /URI /URI (https://example.org/) >> >>]`, tc.rotate)
		p := readPage(t, onePage("", attrs, "1 0 .5 rg 20 40 40 20 re f"))
		if p.Width != tc.w || p.Height != tc.h || len(p.Items) != 1 || p.Items[0].Bounds != tc.rect ||
			p.Items[0].Fill != (color.NRGBA{255, 0, 128, 255}) || len(p.Links) != 1 || p.Links[0].Rect != tc.rect {
			t.Errorf("rotation %d: %+v", tc.rotate, p)
		}
	}
}

func TestFormClippingAndGraphicsState(t *testing.T) {
	resources := "/XObject << /Form 5 0 R >> /ExtGState << /Alpha << /ca 0.5 >> >>"
	form := testStream("/Type /XObject /Subtype /Form /BBox [0 0 5 6] /Matrix [2 0 0 2 1 1]",
		"/Form Do /Alpha gs 0 1 0 rg -2 -2 30 30 re f")
	p := readPage(t, onePage(resources, "", `q 1 0 0 1 4 8 cm /Form Do Q
		q 10 10 30 30 re W n 0 0 200 200 re f Q
		[3 1] 1 d 0.5 w 1 0 0 RG 50 40 m 60 50 40 80 90 75 c S`, form))
	if len(p.Items) != 3 {
		t.Fatalf("items: %+v", p.Items)
	}
	a, b, c := p.Items[0], p.Items[1], p.Items[2]
	if a.Bounds != (layout.Rect{X: 5, Y: 159, W: 10, H: 12}) || a.Fill != (color.NRGBA{0, 255, 0, 128}) {
		t.Errorf("form: %+v", a)
	}
	if b.Bounds != (layout.Rect{X: 10, Y: 140, W: 30, H: 30}) || b.Fill != (color.NRGBA{0, 0, 0, 255}) {
		t.Errorf("clip: %+v", b)
	}
	if c.Clip != nil || c.Stroke == nil || c.Stroke.Width != 0.5 || c.Stroke.Color.R != 255 || len(c.Stroke.Dash) != 2 || len(c.Path) != 2 || c.Path[1].Op != 'c' {
		t.Errorf("stroke: %+v", c)
	}
}

func TestTextLayoutAndReadingOrder(t *testing.T) {
	const resources = `/Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Courier
		/Encoding << /BaseEncoding /WinAnsiEncoding /Differences [65 /Adieresis /uni00E9 /f_i] >> >> >>`
	p := readPage(t, onePage(resources, "", `BT /F1 10 Tf 10 60 Td (A) Tj (B) Tj <43> Tj
		0 30 Td [(one) -350 (two)] TJ 14 TL (three) '
		1 0 0 1 10 140 Tm /Span << /ActualText <FEFF004800690020D83DDE00> >> BDC (abc) Tj EMC
		3 Tr 0 -30 Td (unseen ink) Tj ET`))
	want := []string{"Hi 😀", "unseen ink", "one two", "three", "Äéfi"}
	if len(p.Text) != len(want) {
		t.Fatalf("text = %+v", p.Text)
	}
	for i, l := range p.Text {
		if l.Text != want[i] || l.Size != 10 {
			t.Errorf("line %d = %+v", i, l)
		}
	}
	if len(p.Items) != 6 || math.Abs(p.Text[0].Width-18) > 0.1 ||
		p.Text[2].X != 10 || p.Text[2].Y != 90 || math.Abs(p.Text[2].Width-39.5) > 0.1 {
		t.Errorf("items=%d lines=%v", len(p.Items), p.Text)
	}
}

func TestCompositeFontCMap(t *testing.T) {
	const resources = `/Font << /F1 << /Type /Font /Subtype /Type0 /BaseFont /Custom /Encoding 5 0 R
		/DescendantFonts [<< /DW 500 /W [1 [600 700] 3 5 800] >>] /ToUnicode 6 0 R >> >>`
	cids := testStream("", `2 begincodespacerange <00> <7f> <8000> <ffff> endcodespacerange
		1 begincidchar <41> 1 endcidchar 1 begincidrange <8000> <8003> 2 endcidrange`)
	unicode := testStream("", `1 beginbfchar <41> <0061> endbfchar
		2 beginbfrange <8000> <8001> <0062> <8002> <8003> [<00660069> <D83DDE00>] endbfrange`)
	p := readPage(t, onePage(resources, "", "BT /F1 10 Tf 10 50 Td <418000800180028003> Tj ET", cids, unicode))
	if len(p.Text) != 1 || p.Text[0].Text != "abcfi😀" || math.Abs(p.Text[0].Width-37) > 0.01 {
		t.Fatalf("composite text = %+v", p.Text)
	}
}

func TestImageSamplesAndMasks(t *testing.T) {
	resources := "/XObject << /Photo 5 0 R /Icon 7 0 R >>"
	data := deflate(t, []byte{1, 255, 0, 0, 1, 0, 255}) // PNG Sub: red, blue
	photo := testStream("/Subtype /Image /Width 2 /Height 1 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /DecodeParms << /Predictor 15 /Colors 3 /Columns 2 >> /SMask 6 0 R", string(data))
	mask := testStream("/Subtype /Image /Width 2 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8", "\xff\x80")
	icon := testStream("/Subtype /Image /Width 2 /Height 1 /BitsPerComponent 1 /ColorSpace [/Indexed /DeviceRGB 1 <00ff00ff00ff>]", "\x40")
	doc := onePage(resources, "", `q 40 0 0 20 50 10 cm /Photo Do /Icon Do
		1 0 0 rg BI /W 2 /H 1 /IM true /D [1 0] /F /AHx ID 40> EI Q`, photo, mask, icon)
	ctx, cancel := context.WithCancel(t.Context())
	d, err := Open(ctx, doc)
	cancel() // paint outlives navigation
	if err != nil {
		t.Fatal(err)
	}
	p := d.Pages[0]
	if len(p.Items) != 3 {
		t.Fatalf("got %d items", len(p.Items))
	}
	for i, want := range [][2]color.RGBA{
		{{255, 0, 0, 255}, {0, 0, 128, 128}},
		{{0, 255, 0, 255}, {255, 0, 255, 255}},
		{{}, {255, 0, 0, 255}},
	} {
		it := p.Items[i]
		img := it.Image.Raster(it.Fill)
		if img == nil || it.Bounds != (layout.Rect{X: 50, Y: 150, W: 40, H: 20}) {
			t.Fatalf("image %d: %+v", i, it)
		}
		if got := [2]color.RGBA{img.RGBAAt(0, 0), img.RGBAAt(1, 0)}; got != want {
			t.Errorf("image %d: %v, want %v", i, got, want)
		}
	}
}

func TestJPEG(t *testing.T) {
	var buf bytes.Buffer
	src := image.NewGray(image.Rect(0, 0, 2, 1))
	src.Pix[1] = 255
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	p := readPage(t, onePage("/XObject << /X 5 0 R >>", "", "/X Do",
		testStream("/Subtype /Image /Width 2 /Height 1 /ColorSpace /DeviceGray /Filter /DCTDecode", buf.String())))
	if len(p.Items) != 1 {
		t.Fatal("missing JPEG")
	}
	img := p.Items[0].Image.Raster(color.NRGBA{})
	if img == nil || img.RGBAAt(0, 0).R > 20 || img.RGBAAt(1, 0).B < 230 {
		t.Fatal("bad JPEG samples")
	}
}

func TestInlineImageLength(t *testing.T) {
	p := readPage(t, onePage("", "", "BI /W 2 /H 1 /BPC 8 /CS /RGB ID a EI b EI 0 0 40 40 re f"))
	if len(p.Items) != 2 || p.Items[0].Image == nil || p.Items[1].Path == nil {
		t.Fatalf("inline image and following path: %+v", p.Items)
	}
	im := p.Items[0].Image.Raster(color.NRGBA{})
	if im == nil || im.RGBAAt(1, 0) != (color.RGBA{'I', ' ', 'b', 255}) {
		t.Fatal("EI in pixel data truncated the image")
	}
}

func TestConcurrentStencilPaint(t *testing.T) {
	p := readPage(t, onePage("", "", "BI /W 1 /H 1 /IM true ID \x00 EI"))
	im := p.Items[0].Image
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			fill := color.NRGBA{R: byte(i), A: 255}
			for range 10 {
				got := im.Raster(fill)
				if got == nil || got.RGBAAt(0, 0) != color.RGBA(fill) {
					t.Errorf("wrong stencil color, expected %v", fill)
					return
				}
			}
		})
	}
	wg.Wait()
	if im.cache.bytes != 4 || len(im.cache.recent) != 1 {
		t.Fatal("cached previous tints")
	}
}

func TestXRefAndObjectStreams(t *testing.T) {
	// The catalog and page tree are compressed objects. The page and
	// cross-reference stream are ordinary indirect objects.
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	catalog := "<< /Type /Catalog /Pages 2 0 R >> "
	index := fmt.Sprintf("1 0 2 %d ", len(catalog))
	container := b.Len()
	packed := deflate(t, []byte(index+catalog+"<< /Type /Pages /Kids [3 0 R] /Count 1 >>"))
	fmt.Fprintf(&b, "4 0 obj\n%s\nendobj\n", testStream(fmt.Sprintf("/Type /ObjStm /N 2 /First %d /Filter /FlateDecode", len(index)), string(packed)))
	page := b.Len()
	b.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 600] >>\nendobj\n")
	start := b.Len()
	var fields []byte
	for _, entry := range [][3]int{{0, 0, 65535}, {2, 4, 0}, {2, 4, 1}, {1, page, 0}, {1, container, 0}, {1, start, 0}} {
		fields = append(fields, byte(entry[0]))
		fields = binary.BigEndian.AppendUint32(fields, uint32(entry[1]))
		fields = binary.BigEndian.AppendUint16(fields, uint16(entry[2]))
	}
	fmt.Fprintf(&b, "5 0 obj\n%s\nendobj\nstartxref\n%d\n%%%%EOF", testStream("/Type /XRef /Root 1 0 R /Size 6 /W [1 4 2]", string(fields)), start)
	if p := readPage(t, b.Bytes()); p.Width != 400 || p.Height != 600 {
		t.Errorf("page = %+v", p)
	}
}

func TestOpenLimits(t *testing.T) {
	for _, data := range [][]byte{
		onePage("", "/UserUnit 999999999", ""),
		onePage("", "", strings.Repeat("q ", 513)),
		onePage("", "", strings.Repeat("0 0 m 1 1 l W n ", 66)),
	} {
		if _, err := Open(t.Context(), data); !errors.Is(err, ErrLimit) {
			t.Errorf("got %v, want ErrLimit", err)
		}
	}
	p := readPage(t, onePage("", "", "BI /W 99999999 /H 99999999 /CS /RGB /BPC 8 ID a EI"))
	if !p.Unreadable || len(p.Items) != 0 {
		t.Fatal("oversize image not rejected")
	}
}

func TestDestinations(t *testing.T) {
	data, _ := buildPDF("", "",
		"<< /Type /Catalog /Pages 2 0 R /Dests << /Top [4 0 R /Fit] >> /Names << /Dests 5 0 R >> >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 400 600] >>",
		`<< /Type /Page /Parent 2 0 R /Annots [
			<< /Subtype /Link /Rect [0 100 90 120] /Dest /Top >>
			<< /Subtype /Link /Rect [0 150 90 170] /A << /S /GoTo /D (section) >> >>
			<< /Subtype /Link /Rect [0 250 90 270] /Dest [4 0 R /XYZ null 50 null] >>
			<< /Subtype /Link /Rect [0 300 90 320] /A << /S /Launch /F (file) >> >>
		] >>`,
		"<< /Type /Page /Parent 2 0 R /CropBox [0 0 400 500] /UserUnit 2 >>",
		"<< /Kids [5 0 R 6 0 R] >>",
		"<< /Names [(section) << /D [4 0 R /FitH 200] >>] >>")
	doc, err := Open(t.Context(), data)
	if err != nil {
		t.Fatal(err)
	}
	links := doc.Pages[0].Links
	if len(links) != 3 {
		t.Fatalf("links: %+v", links)
	}
	for i, want := range []float64{0, 600, 900} {
		if links[i].Page != 2 || links[i].Top != want {
			t.Errorf("link %d: %+v, want top %v", i, links[i], want)
		}
	}
}

func TestLoadPageOnDemand(t *testing.T) {
	data, _ := buildPDF("", "",
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 400 600] >>",
		`<< /Type /Page /Parent 2 0 R /Contents 5 0 R /Annots [
			<< /Subtype /Link /Rect [0 100 90 120] /Dest [4 0 R /FitH 200] >>] >>`,
		"<< /Type /Page /Parent 2 0 R /Contents 6 0 R /UserUnit 2 >>",
		testStream("", "BT 10 100 Td (First) Tj ET"),
		testStream("", "BT 10 100 Td (Last) Tj ET"))
	ctx, cancel := context.WithCancel(t.Context())
	doc, err := Index(ctx, data)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	a, b := &doc.Pages[0], &doc.Pages[1]
	if a.Width != 400 || b.Height != 1200 || len(a.Links) != 1 || a.Links[0].Top != 800 ||
		len(a.Text)+len(b.Text) != 0 || doc.pending.parsed != 0 {
		t.Fatal("index must have geometry and links without reading content streams")
	}
	if err := doc.LoadPage(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for range 2 {
		if err := doc.LoadPage(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if len(a.Items) != 0 || len(b.Text) != 1 || b.Text[0].Text != "Last" || doc.pending.glyphs != 4 {
			t.Fatalf("expected only the second page once: %v, %v", a.Text, b.Text)
		}
	}
	if err := doc.LoadPage(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if len(a.Text) != 1 || a.Text[0].Text != "First" || doc.pending != nil {
		t.Fatal("expected both pages and no retained reader")
	}
}

// Keep the container well-formed so mutations reach the graphics and
// text interpreters, including operands that look like image data.
func FuzzContent(f *testing.F) {
	f.Add("BT /F 10 Tf 10 90 Td [(Office) -250 (PDF)] TJ ET")
	f.Add("q 1 0 0 1 1 2 cm 0 0 10 10 re W n 1 0 0 rg 0 0 m 1 1 l S Q")
	f.Add("BI /W 2 /H 1 /IM true /D [1 0] /F /AHx ID 40> EI")
	f.Fuzz(func(t *testing.T, content string) {
		if len(content) > 64<<10 {
			t.Skip()
		}
		doc, err := Open(t.Context(), onePage("", "", content))
		if err != nil {
			return
		}
		for _, item := range doc.Pages[0].Items {
			if item.Image != nil && item.Image.w*item.Image.h <= 4096 {
				item.Image.Raster(item.Fill)
			}
		}
	})
}

func TestColumnOrder(t *testing.T) {
	p := Page{Width: 600, Text: []Line{
		{X: 10, Y: 10, Width: 430, Size: 14, Text: "Title"},
	}}
	for i := range 3 {
		for col, x := range []float64{50, 310} {
			p.Text = append(p.Text, Line{X: x, Y: 40 + float64(i)*12, Width: 215, Size: 10, Text: fmt.Sprintf("Column %d on line %d", col, i)})
		}
	}
	p.Text = append(p.Text, Line{X: 280, Y: 80, Width: 40, Size: 12, Text: "Table"})
	for i := range 3 {
		for col, x := range []float64{50, 310} {
			p.Text = append(p.Text, Line{X: x, Y: 100 + float64(i)*12, Width: 60, Size: 10, Text: fmt.Sprintf("Cell %d/%d", i, col)})
		}
	}
	p.readingOrder()
	if p.Text[0].Text != "Title" || p.Text[3].Text != "Column 0 on line 2" || p.Text[4].Text != "Column 1 on line 0" ||
		p.Text[7].Text != "Table" || p.Text[9].Text != "Cell 0/1" {
		t.Fatalf("reading order = %+v", p.Text)
	}
}

func TestSimpleFontEncodings(t *testing.T) {
	for _, enc := range []name{"StandardEncoding", "WinAnsiEncoding", "MacRomanEncoding", "Symbol", "ZapfDingbats"} {
		for c := range 256 {
			_ = simpleRune(enc, byte(c))
		}
	}
	const fonts = `/Font <<
	  /F1 << /Subtype /Type1 /BaseFont /Helvetica >>
	  /F2 << /Subtype /Type1 /BaseFont /Symbol >>
	  /F3 << /Subtype /Type1 /BaseFont /ZapfDingbats >>
	  /F4 << /Subtype /TrueType /Encoding /WinAnsiEncoding >>
	  /F5 << /Subtype /TrueType /Encoding /MacRomanEncoding >>
	>>`
	p := readPage(t, onePage(fonts, "", `BT 10 160 Td 18 TL
	/F1 12 Tf <27aeafea> Tj /F2 12 Tf (abgW) ' /F3 12 Tf (34) '
	/F4 12 Tf <809399> ' /F5 12 Tf <808ea4dedeff> ' ET`))
	want := []string{"’fiflŒ", "αβγΩ", "✓✔", "€“™", "Äé§fifiˇ"}
	if len(p.Text) != len(want) {
		t.Fatalf("got %+v", p.Text)
	}
	for i, l := range p.Text {
		if l.Text != want[i] {
			t.Errorf("line %d = %q, want %q", i, l.Text, want[i])
		}
	}
}

func TestSymbolicSubsetGlyph(t *testing.T) {
	// Quartz subsets may assign 'A' the code 33 and a different
	// character the code 65. Both keys exist in the embedded cmap.
	d := decoder{file: &file{ctx: t.Context()}}
	for _, tc := range []struct {
		flags int64
		want  rune
	}{{4, '!'}, {32, 'A'}} {
		f := d.readFont(dict{"Subtype": name("TrueType"), "FontDescriptor": dict{"Flags": tc.flags}})
		f.embedded = f.fallback
		f.unicode = map[code]string{{33, 1}: "A"}
		_, cid, text := f.decode([]byte{33})
		g := f.glyph(cid, text)
		if text != "A" || g.ID == 0 || g.ID != uint16(f.embedded.Glyph(tc.want)) {
			t.Errorf("flags %d: text %q glyph %d, want outline at %q", tc.flags, text, g.ID, tc.want)
		}
	}
}

func TestStrokedTextMatrix(t *testing.T) {
	const resources = "/Font << /F << /Subtype /Type1 /BaseFont /Helvetica >> >>"
	p := readPage(t, onePage(resources, "", `1 w [2 4] 1 d BT /F 1 Tf 2 Tr
		40 0 0 40 100 70 Tm (A) Tj /F 40 Tf 1 0 0 1 100 70 Tm (A) Tj ET`))
	if len(p.Items) != 2 || p.Items[0].Bounds != p.Items[1].Bounds {
		t.Fatalf("two equivalent text matrices: %+v", p.Items)
	}
	for _, it := range p.Items {
		s := it.Stroke
		if s == nil || s.Width != 0.025 || s.Offset != 0.025 || len(s.Dash) != 2 || s.Dash[1] != 0.1 {
			t.Errorf("stroke in ems = %+v", s)
		}
		if it.Bounds.X < 80 || it.Bounds.Y < 60 {
			t.Errorf("text bounds extend to page origin: %+v", it.Bounds)
		}
	}
}

func TestType3GlyphsAndSelection(t *testing.T) {
	font := `/Font << /F << /Subtype /Type3 /FontMatrix [.002 0 0 .002 0 0]
		/FirstChar 65 /LastChar 66 /Widths [300 250]
		/Encoding << /Differences [65 /A /B] >> /CharProcs << /A 5 0 R /B 6 0 R >> >> >>`
	p := readPage(t, onePage(font, "", "BT /F 20 Tf 20 60 Td (AAB) Tj ET",
		testStream("", "300 0 0 0 200 400 d1 0 0 200 400 re 50 50 100 300 re f*"),
		testStream("", "250 0 d0 /Unknown Do")))
	if len(p.Text) != 1 || p.Text[0].Text != "AAB" || math.Abs(p.Text[0].Width-34) > 0.01 {
		t.Fatalf("selection: %+v", p.Text)
	}
	if len(p.Items) != 1 || len(p.Items[0].Glyphs) != 3 {
		t.Fatalf("glyphs: %+v", p.Items)
	}
	g := p.Items[0].Glyphs
	if o := g[0].Outline; o == nil || !o.EvenOdd || o.Bounds != (layout.Rect{Y: -.8, W: .4, H: .8}) || o != g[1].Outline {
		t.Fatalf("shared glyph outline: %+v", o)
	}
	if g[2].Outline != nil || g[2].Face == nil {
		t.Error("expected fallback for unsupported Type 3 operations")
	}
}

func TestPDFShadingFunctions(t *testing.T) {
	p := readPage(t, onePage(`/Shading << /S << /ShadingType 2 /ColorSpace /DeviceRGB /Coords [0 0 100 0] /Extend [true false]
		/Function << /FunctionType 3 /Domain [0 1] /Bounds [.5] /Encode [0 1 1 0] /Functions [
		<< /FunctionType 2 /Domain [0 1] /N 2 /C0 [1 0 0] /C1 [0 1 0] >>
		<< /FunctionType 2 /Domain [0 1] /N 1 /C0 [0 0 1] /C1 [0 1 0] >> ] >> >> >>`,
		"", "/S sh"))
	if len(p.Items) != 1 || p.Items[0].Shading == nil {
		t.Fatal("missing axial shading")
	}
	g := p.Items[0].Shading
	if g.Extend != [2]bool{true, false} || g.Colors[64] != (color.NRGBA{191, 64, 0, 255}) || g.Colors[128] != (color.NRGBA{0, 255, 0, 255}) || g.Colors[256] != (color.NRGBA{0, 0, 255, 255}) {
		t.Fatalf("ramp: %v %v %v", g.Colors[64], g.Colors[128], g.Colors[256])
	}
}

func TestPDFCalculator(t *testing.T) {
	d := &decoder{file: &file{ctx: t.Context()}}
	eval := func(body string) (float64, bool) {
		s := &stream{dict: dict{"FunctionType": int64(4), "Domain": array{int64(0), int64(1)}}, raw: []byte(body)}
		f := d.function(s, 1, 0)
		if f == nil {
			return 0, false
		}
		v, ok := f(0.25)
		return v[0], ok
	}
	for _, body := range []string{"{1 exch sub}", "{dup .5 lt {1 exch sub} {pop 0} ifelse}", "{1 2 1 roll sub}"} {
		if v, ok := eval(body); !ok || v != .75 {
			t.Errorf("%q: %v %v", body, v, ok)
		}
	}
	for _, body := range []string{"{1 0 div}", "{dup}", "{1 add} trailing", "{exec}", "{pop pop}", "{0 0 roll}", "{" + strings.Repeat("dup ", 64) + "}", "{" + strings.Repeat("abs ", 513) + "}", strings.Repeat("{", 14) + strings.Repeat("} if ", 13) + "}"} {
		if _, ok := eval(body); ok {
			t.Errorf("invalid calculator accepted: %q", body)
		}
	}
}

func TestPDFSampledFunction(t *testing.T) {
	const sh = `/Shading << /S << /ShadingType 2 /ColorSpace /DeviceRGB /Coords [0 0 100 0] /Function 5 0 R >> >>`
	const params = `/FunctionType 0 /Domain [0 1] /Range [0 1 0 1 0 1] /Size [2] /BitsPerSample 4 /Encode [1 0]`
	p := readPage(t, onePage(sh, "", "/S sh", testStream(params, "\xf0\x00\x0f")))
	if len(p.Items) != 1 || p.Items[0].Shading == nil {
		t.Fatal("missing sampled shading")
	}
	g := p.Items[0].Shading
	if g.Colors[0] != (color.NRGBA{0, 0, 255, 255}) || g.Colors[128] != (color.NRGBA{128, 0, 128, 255}) || g.Colors[256] != (color.NRGBA{255, 0, 0, 255}) {
		t.Fatalf("reversed ramp: %v %v %v", g.Colors[0], g.Colors[128], g.Colors[256])
	}
	p = readPage(t, onePage(sh, "", "/S sh", testStream(params, "\xf0")))
	if len(p.Items) != 0 {
		t.Fatal("truncated sample table accepted")
	}
}

func TestPDFSidebarOrder(t *testing.T) {
	for _, left := range []bool{false, true} {
		article, aside := 60., 390.
		if left {
			article, aside = 250, 60
		}
		page := Page{Width: 600, Text: []Line{{X: 60, Y: 80, Size: 30, Width: 330, Text: "Full width heading"}}}
		for i := range 5 {
			page.Text = append(page.Text, Line{X: article, Y: 200 + float64(i)*14, Size: 10, Width: 280, Text: fmt.Sprintf("A line of the article %d", i)})
			page.Text = append(page.Text, Line{X: aside, Y: 206 + float64(i)*15, Size: 14, Width: 133, Text: fmt.Sprintf("A quote %d", i)})
		}
		page.Text = append(page.Text, Line{X: 400, Y: 780, Size: 9, Width: 100, Text: "Page number"})
		page.readingOrder()
		if page.Text[0].Text != "Full width heading" || page.Text[11].Text != "Page number" {
			t.Fatalf("out of order: %+v", page.Text)
		}
		for i, l := range page.Text[1:11] {
			if strings.HasPrefix(l.Text, "A quote") != (left == (i < 5)) {
				t.Fatalf("interleaved columns: %+v", page.Text)
			}
		}
	}
}
