package paint

import (
	"image"
	"image/color"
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
