package paint

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/layout"
)

// Compare with the full winding buffer and a separate gradient sample
// for every pixel. Clip all four sides and use a nonzero origin.
func TestSVGFillRows(t *testing.T) {
	const w, h = 643, 417
	area := image.Rect(7, 9, w-11, h-13)
	box := frect{0, 0, w, h}
	for _, tc := range []struct {
		name                   string
		path                   string
		m                      svgMatrix
		rect, vertical, banded bool
	}{
		{"rectangle", "M0 0H643V417H0Z", svgIdentity, true, true, false},
		{"transposed", "M0 0V417H643V0", svgMatrix{0, 1, 1, 0, 0, 0}, true, false, false},
		{"grid", "M0 0H643V417H0Z M6.25 32.75H642V214.25H6.25Z M70.2 0V417H72V0Z", svgIdentity, false, true, true},
		{"fractional", "M9.5 0H643V417H9.5Z", svgIdentity, false, true, true},
		{"crossing", "M0 0L643 417H0L643 0Z", svgMatrix{1, .005, 0, 1, 0, 0}, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := parsePathData(tc.path)
			ls := path.lines(svgIdentity, svgTolerance, 0)
			g := &svgGradient{at: [6]float64{0, 0, 0, 181}, m: tc.m, spread: spreadReflect,
				stops: []layout.GradientStop{
					{Pos: 0, Color: color.NRGBA{R: 211, A: 255}},
					{Pos: .45, Color: color.NRGBA{G: 170, A: 93}},
					{Pos: 1, Color: color.NRGBA{B: 255}},
				}}
			sh := g.shader(box, true, svgIdentity).(*gradientShader)
			bounds, _ := ls.extent()
			if ls.pixelRect(bounds, bounds.out()) != tc.rect || sh.vertical() != tc.vertical {
				t.Fatal("incorrect fast path")
			}
			got, want := image.NewRGBA(area), image.NewRGBA(area)
			for i := range got.Pix {
				got.Pix[i] = 71
			}
			copy(want.Pix, got.Pix)
			var p svgPainter
			p.fill(got, ls, true, svgPaint{c: color.NRGBA{A: 255}, grad: g}, &svgNode{path: &path}, svgIdentity, 1)
			if (tc.rect || tc.banded) && cap(p.z.acc) >= area.Dx()*area.Dy() {
				t.Fatal("allocated a full winding buffer")
			}
			var z coverage
			z.reset(area)
			z.add(ls)
			span := make([]byte, 4*area.Dx())
			z.rows(true, func(x, y int, cov []uint8) {
				sh.colors(x, y, span[:4*len(cov)])
				blendSpan(want.Pix[want.PixOffset(x, y):], span, cov, 255)
			})
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatal("fill differs from full rasterization")
			}
		})
	}
}

func TestSVGTransparentFillLeavesNoWinding(t *testing.T) {
	path := parsePathData("M0 0H8L0 8Z")
	ls := path.lines(svgIdentity, svgTolerance, 0)
	dst := image.NewRGBA(image.Rect(0, 0, 8, 8))
	c := color.NRGBA{R: 255, A: 255}
	var p svgPainter
	for _, a := range []float64{.0001, 1} {
		p.fill(dst, ls, true, svgPaint{c: c}, &svgNode{path: &path}, svgIdentity, a)
	}
	if got := dst.RGBAAt(1, 1); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("second fill is %v", got)
	}
}

// BenchmarkSVGBackdrop redraws a grid under a fading vertical gradient
// at two device pixels per CSS pixel, as an animation in the SVG does.
func BenchmarkSVGBackdrop(b *testing.B) {
	var grid strings.Builder
	for x := 0; x < 130; x++ {
		fmt.Fprintf(&grid, "M%d 0V84", x)
	}
	for y := 0; y < 84; y++ {
		fmt.Fprintf(&grid, "M0 %dH130", y)
	}
	s := ParseSVG([]byte(`<svg viewBox="0 0 130 84" xmlns="http://www.w3.org/2000/svg">
		<defs><linearGradient id="fade" x1="0" x2="0" y1="0" y2="1">
			<stop offset="0" stop-color="white"/>
			<stop offset=".5" stop-color="white" stop-opacity="0"/>
		</linearGradient></defs>
		<rect width="130" height="84" fill="white"/>
		<path d="` + grid.String() + `" stroke="gray" stroke-width=".05" fill="none"/>
		<rect width="130" height="84" fill="url(#fade)"/>
	</svg>`))
	b.ReportAllocs()
	for b.Loop() {
		s.Render(2600, 1680)
	}
}
