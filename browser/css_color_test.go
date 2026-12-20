package browser

import (
	"context"
	"image/color"
	"strings"
	"testing"
	"time"
)

func parseColorValue(t *testing.T, s string) *cssValue {
	t.Helper()
	vals := cssTrimWS(cssParseComponents(s))
	if len(vals) != 1 {
		t.Fatalf("%s: %d component values", s, len(vals))
	}
	return &vals[0]
}

// TestCSSColorPaint checks the sRGB pixels painted for the color
// functions that keep a color space; the expected values are Chrome's.
func TestCSSColorPaint(t *testing.T) {
	cases := []struct {
		src  string
		want [4]int // r, g, b, alpha*255
	}{
		{"oklch(0.6 0.2 30)", [4]int{222, 62, 45, 255}},
		{"oklch(60% 50% 30deg)", [4]int{222, 62, 45, 255}},
		{"oklch(0.7 0.15 0.5turn)", [4]int{0, 188, 162, 255}},
		{"oklch(1.2 0.1 30)", [4]int{255, 230, 215, 255}},
		{"oklch(0.6 none 30)", [4]int{128, 128, 128, 255}},
		{"oklab(0.6 0.1 -0.1)", [4]int{159, 99, 186, 255}},
		{"lab(50 40 -20)", [4]int{171, 90, 154, 255}},
		{"lch(50 40 200)", [4]int{0, 136, 141, 255}},
		{"color(display-p3 1 0 0)", [4]int{255, 0, 0, 255}},
		{"color(srgb-linear 0.5 0.25 1)", [4]int{188, 137, 255, 255}},
		{"color(a98-rgb 0.4 0.6 0.2)", [4]int{67, 154, 34, 255}},
		{"color(prophoto-rgb 0.4 0.6 0.2)", [4]int{82, 178, 5, 255}},
		{"color(rec2020 0.4 0.6 0.2)", [4]int{74, 168, 41, 255}},
		{"color(xyz 0.3 0.4 0.2)", [4]int{139, 182, 107, 255}},
		{"color(xyz-d50 0.3 0.4 0.2)", [4]int{122, 184, 127, 255}},
		{"color(display-p3 none 0.5 0.5)", [4]int{0, 130, 129, 255}},
		{"color-mix(in oklch longer hue, red, blue)", [4]int{0, 147, 0, 255}},
		{"color-mix(in lch, red, blue)", [4]int{245, 0, 134, 255}},
		{"color-mix(in display-p3, red, blue)", [4]int{128, 10, 145, 255}},
		{"color-mix(in oklab, #3b82f6 50%, transparent)", [4]int{59, 130, 246, 128}},
		{"oklch(from red l c h / 0.5)", [4]int{255, 0, 0, 128}},
		{"hsl(from red calc(h + 120) s l)", [4]int{0, 255, 0, 255}},
		{"contrast-color(navy)", [4]int{255, 255, 255, 255}},
	}
	for _, tc := range cases {
		c, kw, ok := cssParseColor(parseColorValue(t, tc.src))
		if !ok || kw != "" {
			t.Errorf("%s: not parsed (%q)", tc.src, kw)
			continue
		}
		got := [4]int{int(c.r + 0.5), int(c.g + 0.5), int(c.b + 0.5), int(c.a*255 + 0.5)}
		for i := range got {
			if d := got[i] - tc.want[i]; d < -1 || d > 1 {
				t.Errorf("%s = %v, want %v", tc.src, got, tc.want)
				break
			}
		}
	}
}

// TestCSSColorSerialize checks specified and computed values against
// Chrome's. Colors converted between spaces differ from Chrome's in the
// fifth significant digit (Chrome goes through skcms' float matrices), so
// those cases mix in sRGB or within one space.
func TestCSSColorSerialize(t *testing.T) {
	cases := []struct{ src, spec, comp string }{
		{"oklch(60% 0.2 30)", "oklch(0.6 0.2 30)", "oklch(0.6 0.2 30)"},
		{"OKLCH(0.6 0.2 30 / 50%)", "oklch(0.6 0.2 30 / 0.5)", "oklch(0.6 0.2 30 / 0.5)"},
		{"oklch(0.6 0.2 400)", "oklch(0.6 0.2 40)", "oklch(0.6 0.2 40)"},
		{"oklch(0.6 0.2 -30)", "oklch(0.6 0.2 330)", "oklch(0.6 0.2 330)"},
		{"oklch(1.2 0.1 30)", "oklch(1 0.1 30)", "oklch(1 0.1 30)"},
		{"oklch(0.5 -0.1 30)", "oklch(0.5 0 30)", "oklch(0.5 0 30)"},
		{"oklch(0.6 none 30)", "oklch(0.6 none 30)", "oklch(0.6 none 30)"},
		{"oklch(0.6 0.2 30 / none)", "oklch(0.6 0.2 30 / none)", "oklch(0.6 0.2 30 / none)"},
		{"oklch(0.6 0.2 30 / 120%)", "oklch(0.6 0.2 30)", "oklch(0.6 0.2 30)"},
		{"oklch(0.6 0.2 30 / 0.12345678)", "oklch(0.6 0.2 30 / 0.123457)", "oklch(0.6 0.2 30 / 0.123457)"},
		{"oklch(calc(0.5 + 0.1) 0.2 30)", "oklch(calc(0.6) 0.2 30)", "oklch(0.6 0.2 30)"},
		{"lch(50 40 3.14159rad)", "lch(50 40 180)", "lch(50 40 180)"},
		{"oklab(60% 25% -25%)", "oklab(0.6 0.1 -0.1)", "oklab(0.6 0.1 -0.1)"},
		{"lab(50% 40 -20 / 0.25)", "lab(50 40 -20 / 0.25)", "lab(50 40 -20 / 0.25)"},
		{"lab(120 0 0)", "lab(100 0 0)", "lab(100 0 0)"},
		{"color(xyz 0.3 0.4 0.2)", "color(xyz-d65 0.3 0.4 0.2)", "color(xyz-d65 0.3 0.4 0.2)"},
		{"color(srgb 50% 25% 100%)", "color(srgb 0.5 0.25 1)", "color(srgb 0.5 0.25 1)"},
		{"color(srgb 1.5 -0.5 0.5)", "color(srgb 1.5 -0.5 0.5)", "color(srgb 1.5 -0.5 0.5)"},
		{"color(display-p3 1 0 0 / 1)", "color(display-p3 1 0 0)", "color(display-p3 1 0 0)"},
		{"color(srgb none none none / none)", "color(srgb none none none / none)", "color(srgb none none none / none)"},
		{"color-mix(in srgb, red 50%, blue)", "color-mix(in srgb, red, blue)", "color(srgb 0.5 0 0.5)"},
		{"color-mix(in oklab, red 30%, blue)", "color-mix(red 30%, blue 70%)", ""},
		{"color-mix(in oklab, #3b82f6 50%, transparent)", "color-mix(rgb(59, 130, 246), transparent)", ""},
		{"color-mix(in xyz, red, blue)", "color-mix(in xyz-d65, red, blue)", ""},
		{"color-mix(in hsl shorter hue, red, blue)", "color-mix(in hsl, red, blue)", "color(srgb 1 0 1)"},
		{"color-mix(in hsl increasing hue, red, blue)", "color-mix(in hsl increasing hue, red, blue)", "color(srgb 0 1 0)"},
		{"color-mix(in hwb, red, blue)", "color-mix(in hwb, red, blue)", "color(srgb 1 0 1)"},
		{"color-mix(in hsl, white, blue)", "color-mix(in hsl, white, blue)", "color(srgb 0.625 0.625 0.875)"},
		{"color-mix(in srgb, red 20%, blue 20%)", "color-mix(in srgb, red 20%, blue 20%)", "color(srgb 0.5 0 0.5 / 0.4)"},
		{"color-mix(in srgb, red 80%, blue 80%)", "", "color(srgb 0.5 0 0.5)"},
		{"color-mix(in srgb, rgb(255 0 0 / 0.5), blue)", "color-mix(in srgb, rgba(255, 0, 0, 0.5), blue)", "color(srgb 0.333333 0 0.666667 / 0.75)"},
		{"color-mix(in srgb, red, transparent)", "", "color(srgb 1 0 0 / 0.5)"},
		{"color-mix(in oklch, oklch(0.6 0.2 30), oklch(0.8 0.1 200))", "", "oklch(0.7 0.15 115)"},
		{"color-mix(in oklab, oklab(0.5 none 0.1), oklab(0.7 0.2 none))", "color-mix(oklab(0.5 none 0.1), oklab(0.7 0.2 none))", "oklab(0.6 0.2 0.1)"},
		{"color-mix(in srgb, currentcolor 50%, transparent)", "color-mix(in srgb, currentcolor, transparent)", "color(srgb 0 0.501961 0 / 0.5)"},
		{"rgb(from red r g b / 50%)", "rgb(from red r g b / 50%)", "color(srgb 1 0 0 / 0.5)"},
		{"rgb(from #3b82f6 r g b / 0.5)", "rgb(from rgb(59, 130, 246) r g b / 0.5)", "color(srgb 0.231373 0.509804 0.964706 / 0.5)"},
		{"rgb(from red calc(r / 2) g b)", "", "color(srgb 0.5 0 0)"},
		{"hsl(from red calc(h + 120) s l)", "", "color(srgb 0 1 0)"},
		{"color(from red srgb r g b)", "color(from red srgb r g b)", "color(srgb 1 0 0)"},
		{"color(from red xyz x y z)", "color(from red xyz-d65 x y z)", ""},
		{"oklch(from oklch(0.6 0.2 30) calc(l + 0.1) c h)", "", "oklch(0.7 0.2 30)"},
		{"contrast-color(red)", "contrast-color(red)", "rgb(0, 0, 0)"},
		{"light-dark(oklch(0.6 0.2 30), blue)", "light-dark(oklch(0.6 0.2 30), blue)", "oklch(0.6 0.2 30)"},
	}
	for _, tc := range cases {
		spec, ok := cssColorSpecified(parseColorValue(t, tc.src))
		if !ok {
			t.Errorf("%s: invalid", tc.src)
			continue
		}
		if tc.spec != "" && spec != tc.spec {
			t.Errorf("%s: specified %q, want %q", tc.src, spec, tc.spec)
		}
		if got := cssColorComputed(spec, "rgb(0, 128, 0)", false); tc.comp != "" && got != tc.comp {
			t.Errorf("%s: computed %q, want %q", tc.src, got, tc.comp)
		}
	}
	for _, src := range []string{
		"oklch(0.6 0.2)", "lab(50 40)", "oklch(0.6, 0.2, 30)", "color(foo 1 0 0)", "color(lab 1 0 0)",
		"device-cmyk(0 0.5 1 0)", "color-mix(in srgb, red)", "color-mix(in srgb, red, blue, green)",
		"color-mix(in srgb, red -10%, blue)", "color-mix(in srgb, red 150%, blue)", "color-mix(in srgb longer hue, red, blue)",
		"color-mix(in foo, red, blue)", "color-mix(in srgb, red 10% 20%, blue)", "oklch(from red l c)",
		"rgb(from red r g x)",
	} {
		if s, ok := cssColorSpecified(parseColorValue(t, src)); ok {
			t.Errorf("%s: accepted as %q", src, s)
		}
	}
}

// TestCSSColorInterpolationSpaces checks color-mix() in every space
// against Chrome's values, to five significant digits.
func TestCSSColorInterpolationSpaces(t *testing.T) {
	cases := []struct{ src, want string }{
		{"color-mix(in oklch, red, blue)", "oklch(0.53997 0.28546 326.64)"},
		{"color-mix(in lab, red, blue)", "lab(41.928 74.56 -21.068)"},
		{"color-mix(in lch, red, blue)", "lch(41.928 119.03 351.11)"},
		{"color-mix(in xyz, red, blue)", "color(xyz-d65 0.29644 0.14241 0.48486)"},
		{"color-mix(in display-p3, red, blue)", "color(display-p3 0.45873 0.10006 0.54902)"},
		{"color-mix(red, blue)", "oklab(0.53997 0.096209 -0.092832)"},
		{"color-mix(in oklch, red, transparent)", "oklch(0.62797 0.2577 29.234 / 0.5)"},
		{"color-mix(in lch, white, black)", "lch(50 0 none)"},
	}
	close := func(a, b string) bool {
		fa, fb := strings.Fields(strings.NewReplacer("(", " ", ")", " ", "/", " ").Replace(a)), strings.Fields(strings.NewReplacer("(", " ", ")", " ", "/", " ").Replace(b))
		if len(fa) != len(fb) {
			return false
		}
		for i := range fa {
			x, ex := parseFloatOK(fa[i])
			y, ey := parseFloatOK(fb[i])
			if ex != ey || !ex && fa[i] != fb[i] {
				return false
			}
			if ex {
				d := x - y
				if d < 0 {
					d = -d
				}
				if d > 0.0005*maxAbs(1, y) {
					return false
				}
			}
		}
		return true
	}
	for _, tc := range cases {
		got := cssColorComputed(tc.src, "rgb(0, 0, 0)", false)
		if !close(got, tc.want) {
			t.Errorf("%s = %q, want about %q", tc.src, got, tc.want)
		}
	}
}

// TestCSSColorMemo covers the memo of computed colors: currentcolor and
// relative colors from it compute from the color given, whichever was
// asked before.
func TestCSSColorMemo(t *testing.T) {
	for _, cur := range []string{"rgb(0, 128, 0)", "rgb(1, 2, 3)", "rgb(0, 128, 0)"} {
		for _, src := range []string{"currentcolor", "CurrentColor"} {
			if got := cssColorComputed(src, cur, false); got != cur {
				t.Errorf("%s with %s = %q", src, cur, got)
			}
		}
		src := "rgb(from currentcolor r g b)"
		if got, want := cssColorComputed(src, cur, false), cssColorCompute(src, cur, false); got != want || !strings.Contains(got, "srgb") {
			t.Errorf("%s with %s = %q, want %q", src, cur, got, want)
		}
		if got, want := lyColor(cur), lyParseColor(cur); got != want {
			t.Errorf("lyColor(%s) = %v, want %v", cur, got, want)
		}
	}
}

func parseFloatOK(s string) (float64, bool) {
	f := cssParseFloat(s)
	if f == 0 && strings.Trim(s, "0.-") != "" {
		return 0, false
	}
	return f, true
}

func maxAbs(a, b float64) float64 {
	if b < 0 {
		b = -b
	}
	if a > b {
		return a
	}
	return b
}

func TestCanvasColorModern(t *testing.T) {
	cases := []struct{ src, want string }{
		{"oklch(60% 0.2 30)", "oklch(0.6 0.2 30)"},
		{"color-mix(in srgb, red, blue)", "color(srgb 0.5 0 0.5)"},
		{"color-mix(in srgb, currentcolor 50%, transparent)", "color(srgb 0 0 0 / 0.5)"},
		{"contrast-color(white)", "#000000"},
		{"light-dark(red, blue)", ""},
		{"device-cmyk(0 0.5 1 0)", ""},
	}
	for _, tc := range cases {
		got, ok := canvasColor(tc.src)
		if !ok {
			got = ""
		}
		if got != tc.want {
			t.Errorf("canvasColor(%q) = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestCSSColorScreenshot paints boxes in modern colors, with currentcolor
// resolved against the element's color, and an inline SVG fill.
func TestCSSColorScreenshot(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	content := `<body style="margin:0;color:rgb(0,0,255)"><style>
		div { width: 10px; height: 10px }
		:root { --c: #3b82f6 }
		.a { background: oklch(0.6 0.2 30) }
		.b { background: color-mix(in oklab, var(--c) 50%, transparent) }
		.c { color: red; background-color: color-mix(in srgb, currentcolor 50%, white) }
		.d { border-top: 10px solid lab(50 40 -20); height: 0 }
	</style><div class=a></div><div class=b></div><div class=c></div><div class=d></div>
	<svg width="10" height="10" style="display:block"><rect width="10" height="10" fill="oklch(0.7 0.15 180)"/></svg>`
	if err := p.SetContent(ctx, content); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `getComputedStyle(document.querySelector('.c')).backgroundColor`); got != "color(srgb 1 0.5 0.5)" {
		t.Errorf("currentcolor in color-mix() computed as %q", got)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		y    int
		want color.RGBA
	}{
		{5, color.RGBA{222, 62, 45, 255}},
		{15, color.RGBA{157, 192, 250, 255}},
		{25, color.RGBA{255, 128, 128, 255}},
		{35, color.RGBA{171, 90, 154, 255}},
		{45, color.RGBA{0, 188, 162, 255}},
	} {
		if got := img.RGBAAt(5, tc.y); !nearRGBA(got, tc.want) {
			t.Errorf("pixel (5,%d) = %v, want %v", tc.y, got, tc.want)
		}
	}
}

func nearRGBA(a, b color.RGBA) bool {
	d := func(x, y uint8) bool { return int(x)+1 >= int(y) && int(y)+1 >= int(x) }
	return d(a.R, b.R) && d(a.G, b.G) && d(a.B, b.B) && d(a.A, b.A)
}
