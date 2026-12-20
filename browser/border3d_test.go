package browser

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"
)

// TestBorder3DShades checks the shades of groove, ridge, inset and outset
// borders and outlines against Chromium's pixels: a border whose color is
// currentcolor (however it gets there) is painted in the shades of
// #eeeeee whatever the text's color, an explicit color in its own; a
// collapsed table border draws inset as ridge.
func TestBorder3DShades(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g := func(v uint8) color.RGBA { return color.RGBA{v, v, v, 255} }
	red := func(v uint8) color.RGBA { return color.RGBA{v, 0, 0, 255} }
	cases := []struct {
		style    string
		top, bot color.RGBA // the top and bottom border's middles
	}{
		{"border:10px inset", g(154), g(238)},
		{"color:red;border:10px inset", g(154), g(238)},
		{"color:rgba(0,0,0,0.5);border:10px outset", g(238), g(154)},
		{"border:10px ridge", g(154), g(154)},
		{"border:10px inset black", g(84), g(168)},
		{"border:10px inset #808080", g(44), g(212)},
		{"border:10px inset red", red(171), red(255)},
		{"border:10px inset light-dark(red, currentcolor)", red(171), red(255)},
		{"border:10px inset light-dark(currentcolor, red)", g(154), g(238)},
		{"border:10px inset red;border-color:initial", g(154), g(238)},
		{"border:10px inset;border-top-color:red", red(171), g(238)},
		{"--c:currentcolor;border:10px inset;border-color:var(--c)", g(154), g(238)},
		{"color:black;border:10px inset color-mix(in srgb, currentcolor, currentcolor)", g(154), g(238)},
		{"border:10px solid", g(0), g(0)},
	}
	var b strings.Builder
	b.WriteString(`<body style="margin:0;background:#fff">`)
	for i, c := range cases {
		fmt.Fprintf(&b, `<div style="position:absolute;left:20px;top:%dpx;width:100px;height:10px;%s"></div>`, 20+i*40, c.style)
	}
	n := len(cases)
	// an outline (no currentcolor quirk), an inherited currentcolor border
	// and a collapsed table cell
	fmt.Fprintf(&b, `<div style="position:absolute;left:20px;top:%dpx;width:100px;height:10px;outline:10px inset"></div>`, 20+n*40)
	fmt.Fprintf(&b, `<div style="position:absolute;left:20px;top:%dpx;border:10px inset currentcolor;width:200px;height:40px"><div style="border:10px inset;border-color:inherit;width:100px;height:10px;color:red"></div></div>`, 20+(n+1)*40)
	fmt.Fprintf(&b, `<table style="position:absolute;left:20px;top:%dpx;border-collapse:collapse"><tr><td style="border:10px inset;width:60px;height:10px"></td></tr></table>`, 100+(n+1)*40)
	if err := p.SetContent(ctx, b.String()); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, x, y int, want color.RGBA) {
		t.Helper()
		if got := img.RGBAAt(x, y); !nearRGBA(got, want) {
			t.Errorf("%s: pixel (%d,%d) = %v, want %v", name, x, y, got, want)
		}
	}
	for i, c := range cases {
		y := 20 + i*40
		check(c.style+" (top)", 70, y+5, c.top)
		check(c.style+" (bottom)", 70, y+25, c.bot)
	}
	y := 20 + n*40
	check("outline:10px inset (top)", 70, y-5, g(84))
	check("outline:10px inset (bottom)", 70, y+15, g(168))
	y = 20 + (n+1)*40
	check("border-color:inherit (top)", 70, y+15, g(154))
	check("border-color:inherit (bottom)", 70, y+35, g(238))
	y = 100 + (n+1)*40
	check("collapsed inset (outer half)", 50, y+2, g(168))
	check("collapsed inset (inner half)", 50, y+6, g(84))
}

// TestUnicodeBidiDefaults checks unicode-bidi's initial value and the UA
// rules against Chromium's computed values: normal for inline and other
// elements, isolate for the block-level ones, bdi, output and any [dir],
// isolate-override for bdo, plaintext for pre and textarea with dir=auto.
func TestUnicodeBidiDefaults(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<body>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
		const out = [];
		for (const [t, dir] of [['span'], ['a'], ['input'], ['textarea'], ['button'], ['fieldset'], ['details'], ['div'], ['p'], ['li'], ['td'], ['section'], ['h1'], ['bdi'], ['output'], ['bdo'], ['bdo', 'rtl'], ['span', 'ltr'], ['pre', 'auto'], ['textarea', 'auto'], ['div', 'auto']]) {
			const e = document.createElement(t);
			if (dir) e.setAttribute('dir', dir);
			document.body.appendChild(e);
			out.push(getComputedStyle(e).unicodeBidi);
		}
		return out.join();
	})()`)
	want := "normal,normal,normal,normal,normal,normal,normal,isolate,isolate,isolate,isolate,isolate,isolate,isolate,isolate,isolate-override,isolate-override,isolate,plaintext,plaintext,isolate"
	if got != want {
		t.Errorf("unicode-bidi:\n got %s\nwant %s", got, want)
	}
}
