package paint

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/pdf"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/font"
)

func TestPDFClippingAndScale(t *testing.T) {
	rect := layout.Rect{W: 72, H: 36}
	clip := &pdf.Clip{
		Transform: layout.Identity, Bounds: rect,
		Path: []pdf.Segment{
			{Op: 'm'}, {Op: 'l', P: [6]float64{72, 0}}, {Op: 'l', P: [6]float64{0, 36}}, {Op: 'h'},
		},
	}
	sheet := &pdf.Page{Width: 72, Height: 36, Items: []pdf.Item{
		{Bounds: rect, Transform: layout.Identity, Clip: clip, Fill: color.NRGBA{R: 255, A: 255}, Path: []pdf.Segment{
			{Op: 'm'}, {Op: 'l', P: [6]float64{72, 0}}, {Op: 'l', P: [6]float64{72, 36}}, {Op: 'l', P: [6]float64{0, 36}}, {Op: 'h'},
		}},
		{Bounds: rect, Transform: layout.Identity, Stroke: &pdf.Stroke{Width: 2, Color: color.NRGBA{B: 255, A: 255}},
			Path: []pdf.Segment{{Op: 'm', P: [6]float64{0, 18}}, {Op: 'l', P: [6]float64{72, 18}}}},
	}}
	im := PDFPage(sheet)
	if got := im.Bounds(); got != image.Rect(0, 0, 96, 48) {
		t.Fatalf("intrinsic size: %v", got)
	}
	red := color.RGBA{255, 0, 0, 255}
	blue := color.RGBA{0, 0, 255, 255}
	if im.At(5, 5) != red || im.At(-1, 0) != (color.RGBA{}) {
		t.Fatal("unexpected At")
	}
	// Paint only a band of an enlarged sheet translated by (10, 15).
	p := painter{alpha: 1, s: 1, sh: &shared{}}
	dst := image.NewRGBA(image.Rect(20, 46, 190, 80))
	p.drawImage(dst, im, frect{10, 15, 202, 111}, true)
	for pt, want := range map[image.Point]color.RGBA{
		{26, 50}:  red,
		{170, 50}: {255, 255, 255, 255},
		{170, 63}: blue,
	} {
		if got := dst.RGBAAt(pt.X, pt.Y); got != want {
			t.Errorf("pixel %v: %v, want %v", pt, got, want)
		}
	}
}

func TestPDFRotatedGlyph(t *testing.T) {
	face, _ := font.Face(font.Sans, 400, false)
	item := pdf.Item{
		Transform: layout.Xform{B: 24, C: -24, E: 10, F: 12},
		Bounds:    layout.Rect{W: 50, H: 50},
		Glyphs:    []pdf.Glyph{{Face: face, ID: uint16(face.Glyph('L'))}},
		Fill:      color.NRGBA{A: 255},
	}
	dst := image.NewRGBA(image.Rect(0, 0, 50, 50))
	p := painter{alpha: 1, s: 1, sh: &shared{}}
	p.drawPDF(dst, dst.Rect, &pdf.Page{Width: 50, Height: 50, Items: []pdf.Item{item}})
	var ink image.Rectangle
	for y := range 50 {
		for x := range 50 {
			if dst.RGBAAt(x, y).R < 128 {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if ink.Min.X != 10 || ink.Min.Y < 12 || ink.Dx() <= ink.Dy() || ink.Dy() < 8 {
		t.Errorf("rotated glyph bounds %v", ink)
	}
}

// The first extra object is 5 0 R. Exercise the reader and the painter
// together so changes of coordinate systems are visible in the pixels.
func paintPDFProgram(t *testing.T, resources, program string, extra ...string) *image.RGBA {
	t.Helper()
	var b strings.Builder
	b.WriteString("%PDF-1.7\n1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n2 0 obj << /Type /Pages /Count 1 /Kids [3 0 R] >> endobj\n")
	fmt.Fprintf(&b, "3 0 obj << /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << %s >> /Contents 4 0 R >> endobj\n", resources)
	fmt.Fprintf(&b, "4 0 obj << >>\nstream\n%s\nendstream\nendobj\n", program)
	for i, obj := range extra {
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", 5+i, obj)
	}
	b.WriteString("trailer << /Root 1 0 R >>\n%%EOF")
	doc, err := pdf.Open(t.Context(), []byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	dst := image.NewRGBA(image.Rect(0, 0, 100, 100))
	p := painter{alpha: 1, s: 1, sh: &shared{}}
	p.drawPDF(dst, dst.Rect, &doc.Pages[0])
	// A repaint at another origin must use the same gradient and mask.
	clip := image.NewRGBA(image.Rect(21, 29, 81, 84))
	p.drawPDF(clip, dst.Rect, &doc.Pages[0])
	for y := clip.Rect.Min.Y; y < clip.Rect.Max.Y; y++ {
		for x := clip.Rect.Min.X; x < clip.Rect.Max.X; x++ {
			if clip.RGBAAt(x, y) != dst.RGBAAt(x, y) {
				t.Fatalf("different color in a tile at %d,%d", x, y)
			}
		}
	}
	return dst
}

func TestPDFSoftMask(t *testing.T) {
	const resources = `/ExtGState << /Fade << /SMask << /S /Luminosity /G 5 0 R /TR 6 0 R >> >> >>`
	const mask = `<< /Type /XObject /Subtype /Form /Group << /S /Transparency >> /BBox [0 0 100 100]
	/Resources << /Shading << /Ramp << /ShadingType 2 /Coords [20 0 80 0] /Extend [true true] /ColorSpace /DeviceGray
	/Function << /FunctionType 2 /Domain [0 1] /N 1 >> >> >> >> >>
stream
/Ramp sh
endstream`
	const invert = `<< /FunctionType 4 /Domain [0 1] /Range [0 1] >>
stream
{1 exch sub}
endstream`
	im := paintPDFProgram(t, resources, "/Fade gs 1 0 0 rg 0 0 100 100 re f", mask, invert)
	if im.RGBAAt(10, 40) != (color.RGBA{255, 0, 0, 255}) || im.RGBAAt(90, 40) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatal("mask should reveal red at the left only")
	}
	if g := im.RGBAAt(50, 40).G; g < 125 || g > 132 {
		t.Fatalf("midpoint: %d", g)
	}
}

func TestPDFTransparencyGroup(t *testing.T) {
	const resources = `/ExtGState << /Half << /ca .5 >> >> /XObject << /Squares 5 0 R >>`
	const squares = `<< /Type /XObject /Subtype /Form /Group << /S /Transparency >> /BBox [0 0 100 100] >>
stream
0 g 10 10 60 60 re f 30 30 60 60 re f
endstream`
	im := paintPDFProgram(t, resources, "/Half gs /Squares Do", squares)
	if one, both := im.RGBAAt(20, 60), im.RGBAAt(50, 50); one.R < 126 || one.R > 129 || one != both {
		t.Errorf("group opacity applied more than once: %v vs %v", one, both)
	}
}

func TestPDFPatternsAndType3(t *testing.T) {
	const res = `/Pattern << /Tile 5 0 R >> /Font << /F << /Subtype /Type3 /FontMatrix [.001 0 0 .001 0 0]
	/FirstChar 65 /LastChar 65 /Widths [500] /Encoding << /Differences [65 /A] >> /CharProcs << /A 6 0 R >> >> >>`
	const tile = `<< /Type /Pattern /PatternType 1 /PaintType 1 /TilingType 1 /XStep 20 /YStep 20 /BBox [0 0 10 10] >>
stream
0 0 1 rg 0 0 10 10 re f
endstream`
	const glyph = `<< >>
stream
500 0 0 0 400 800 d1 0 0 400 800 re 100 100 200 600 re f*
endstream`
	im := paintPDFProgram(t, res, "q /Pattern cs /Tile scn 0 0 55 40 re f Q 1 0 0 rg BT /F 20 Tf 20 60 Td (AA) Tj ET", tile, glyph)
	blue := color.RGBA{0, 0, 255, 255}
	red := color.RGBA{255, 0, 0, 255}
	white := color.RGBA{255, 255, 255, 255}
	for pt, want := range map[image.Point]color.RGBA{{5, 95}: blue, {25, 75}: blue, {15, 95}: white, {65, 95}: white, {21, 32}: red, {24, 32}: white, {31, 32}: red} {
		if got := im.RGBAAt(pt.X, pt.Y); got != want {
			t.Errorf("%v: %v want %v", pt, got, want)
		}
	}
}

func TestPDFShadingClip(t *testing.T) {
	const res = `/Pattern << /P << /PatternType 2 /Shading << /ShadingType 3 /ColorSpace /DeviceRGB
	/Coords [50 50 0 50 50 40] /Extend [true false]
	/Function << /FunctionType 2 /Domain [0 1] /N 1 /C0 [1 0 0] /C1 [0 0 1] >> >> >> >>`
	im := paintPDFProgram(t, res, "/Pattern cs /P scn 50 0 50 100 re f")
	if c := im.RGBAAt(51, 50); c.R < 230 || c.B > 25 || c.G != 0 {
		t.Errorf("radial center: %v", c)
	}
	if c := im.RGBAAt(88, 50); c.B < 230 || c.R > 25 || c.G != 0 {
		t.Errorf("radial edge: %v", c)
	}
	for _, x := range []int{15, 45, 95} {
		if c := im.RGBAAt(x, 50); c != (color.RGBA{255, 255, 255, 255}) {
			t.Errorf("outside shading or clip at %d: %v", x, c)
		}
	}
}

func TestPDFMaskSeparatedByOffscreenDrawing(t *testing.T) {
	// The two squares reuse the mask, but they are not in the same
	// consecutive run. A clipped paint can skip the intervening item.
	im := paintPDFProgram(t, `/ExtGState << /X << /SMask /None >> /M << /SMask << /S /Alpha /G 5 0 R >> >> >>`,
		"/M gs 0 0 1 rg 22 20 15 40 re f q /X gs 0 92 20 5 re f Q 60 20 15 40 re f",
		`<< /Type /XObject /Subtype /Form /BBox [0 0 100 100] >>
stream
0 0 100 100 re f
endstream`)
	if im.RGBAAt(70, 60) != (color.RGBA{0, 0, 255, 255}) {
		t.Fatal("second masked square missing")
	}
}
