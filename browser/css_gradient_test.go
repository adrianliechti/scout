package browser

import (
	"image/color"
	"testing"
)

func TestGradientInterpolation(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(101, 70)
	loadHTML(t, p, `<!doctype html><style>
		body {margin:0}
		div {height:10px}
		#geo {font-size:20px;background-image:radial-gradient(in xyz ellipse 50% 4em,red,blue)}
	</style>
	<div style="background-image:linear-gradient(to right, black, white)"></div>
	<div style="background-image:linear-gradient(in srgb-linear to right,black,white)"></div>
	<div style="background-image:linear-gradient(to right in oklab, black, white)"></div>
	<div style="background-image:linear-gradient(in hsl longer hue to right,red,blue)"></div>
	<div style="background-image:linear-gradient(to right in hsl shorter hue,red,blue)"></div>
	<div style="background-image:linear-gradient(to right,black,color(srgb 1 1 1))"></div>
	<div id=geo></div>`)
	expect(t, p, `document.getElementById("geo").style.backgroundImage`, "")
	expect(t, p, `getComputedStyle(document.getElementById("geo")).backgroundImage`, "radial-gradient(50% 80px in xyz-d65, rgb(255, 0, 0), rgb(0, 0, 255))")
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for row, want := range []color.RGBA{
		{128, 128, 128, 255},
		{188, 188, 188, 255},
		{99, 99, 99, 255},
		{0, 255, 0, 255},
		{255, 0, 255, 255},
		{99, 99, 99, 255},
	} {
		got := img.RGBAAt(50, 10*row+5)
		close := func(a, b uint8) bool { return int(a)-int(b) <= 3 && int(b)-int(a) <= 3 }
		if !close(got.R, want.R) || !close(got.G, want.G) || !close(got.B, want.B) || got.A != want.A {
			t.Errorf("gradient %d midpoint = %v, want %v", row, got, want)
		}
	}
}

func TestGradientStopLists(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"linear-gradient(red)", "linear-gradient(red)"},
		{"linear-gradient(in srgb, black 0%, 25%, white)", "linear-gradient(black 0%, 25%, white)"},
		{"linear-gradient(in hsl shorter hue to left, red, blue)", "linear-gradient(to left in hsl, red, blue)"},
		{"linear-gradient(blue, 50%)", ""},
		{"linear-gradient(red, 20%, 60%, blue)", ""},
		{"linear-gradient(in srgb longer hue, red, blue)", ""},
	} {
		got, ok := cssNormalizeValue("background-image", cssParseComponents(tc.input))
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q, %v; want %q", tc.input, got, ok, tc.want)
		}
	}
}
