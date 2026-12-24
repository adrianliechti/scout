package browser

import (
	"context"
	"image/color"
	"strings"
	"testing"
	"time"
)

// The expected values in this file are Chromium's (getComputedStyle and
// screenshots of the same pages).

const schemeTestPage = `<!DOCTYPE html><meta charset=utf-8><style>
@property --rc { syntax: '<color>'; inherits: true; initial-value: black }
@property --rn { syntax: '<color>'; inherits: false; initial-value: black }
:root { --x: light-dark(red, blue); --rc: light-dark(red, blue) }
.l { color-scheme: light } .d { color-scheme: dark } .ld { color-scheme: light dark } .dl { color-scheme: dark light }
.ol { color-scheme: only light } .od { color-scheme: dark only } .n { color-scheme: normal } .c { color-scheme: foo }
.cd { color-scheme: foo dark }
.v { color: light-dark(rgb(1, 2, 3), rgb(9, 8, 7)); background-color: light-dark(red, blue); border: 1px solid light-dark(green, yellow) }
.s { color: CanvasText; background-color: Canvas; outline: 1px solid LinkText }
</style>
<div class="v l" id=vl></div><div class="v d" id=vd></div><div class="v ld" id=vld></div><div class="v dl" id=vdl></div>
<div class="v ol" id=vol></div><div class="v od" id=vod></div><div class="v n" id=vn></div><div class="v c" id=vc></div>
<div class="v cd" id=vcd></div><div class="v" id=vnone></div>
<div class="s l" id=sl></div><div class="s d" id=sd></div><div class="s ld" id=sld></div>
<div class=d><span style="color: light-dark(#111, #eee)" id=h>x</span><div class=v id=inhv></div><div class=n><div class=v id=inhn></div></div></div>
<div class=d style="color: light-dark(#111, #eee)"><div class=l id=inhcolor></div></div>
<div class=d style="color: CanvasText"><div class=l id=inhsys></div></div>
<div class=d id=nocolor>t</div>
<div class=d style="color: red; border: 1px solid light-dark(currentcolor, blue); outline: 2px solid light-dark(blue, currentcolor)" id=cc></div>
<div class=d style="background-color: color-mix(in srgb, light-dark(red, blue) 50%, white)" id=mix></div>
<div class=d style="background-color: rgb(from light-dark(red, blue) r g b / 50%)" id=rel></div>
<div class=d style="background-color: color-mix(in srgb, Canvas 50%, CanvasText)" id=mixsys></div>
<div class=d style="background-color: light-dark(light-dark(red, green), light-dark(blue, yellow))" id=nested></div>
<div class=d style="background-color: var(--x)" id=unreg></div>
<div class=d style="background-color: var(--rc)" id=reg></div>
<div class=d style="--rc: light-dark(red, blue); background-color: var(--rc)"><div class=l style="background-color: var(--rc)" id=regchild></div></div>
<div class=d style="--x: light-dark(red, blue)"><div class=l style="background-color: var(--x)" id=unregchild></div></div>
<div class=d style="--rc: currentcolor; color: red"><div class=l style="color: blue; background-color: var(--rc)" id=regcc></div></div>
<div class=d style="--rn: Canvas; background-color: var(--rn)" id=regn></div>
<div class=d style="box-shadow: 1px 1px light-dark(red, blue); filter: drop-shadow(1px 1px light-dark(red, blue)); background-image: linear-gradient(light-dark(red, blue), Canvas)" id=sh></div>
<div class=d style="accent-color: light-dark(red, blue); text-decoration-color: light-dark(black, green); fill: light-dark(black, green)" id=props></div>
<div style="color: red; border-style: solid" id=init></div>
<div style="color: red"><div style="color: blue" id=initinh></div></div>
<div style="color: red; -webkit-text-fill-color: currentcolor; caret-color: currentcolor"><div style="color: blue" id=ccinh></div></div>
<div style="color: red; -webkit-text-fill-color: light-dark(currentcolor, green)" class=l><div style="color: blue" class=d id=ldinh></div></div>
<p class=d><a href="#x" id=link>link</a> <mark id=mark>m</mark></p>
<div class=d><input id=in><button id=btn>b</button><select id=sel><option>o</option></select><textarea id=ta></textarea>
<input disabled id=indis><button disabled id=btndis>b</button><input type=color id=col><fieldset id=fs></fieldset></div>
<dialog class=d open id=dlg>d</dialog>
<table id=tbl border=1><tr><td id=td>x</td></tr></table><hr id=hr>
<script>
window.cs = (id, p) => getComputedStyle(document.getElementById(id)).getPropertyValue(p);
window.cols = id => ['color', 'background-color', 'border-top-color', 'outline-color'].map(p => cs(id, p)).join(' / ');
</script>`

func TestColorScheme(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, schemeTestPage); err != nil {
		t.Fatal(err)
	}
	const (
		light = "rgb(1, 2, 3) / rgb(255, 0, 0) / rgb(0, 128, 0) / rgb(1, 2, 3)"
		dark  = "rgb(9, 8, 7) / rgb(0, 0, 255) / rgb(255, 255, 0) / rgb(9, 8, 7)"
	)
	common := []struct{ src, want string }{
		// color-scheme: dark has the dark colors; a list with both the
		// preferred one; one with neither light
		{`cols('vl')`, light}, {`cols('vd')`, dark}, {`cols('vol')`, light}, {`cols('vod')`, dark},
		{`cols('vn')`, light}, {`cols('vc')`, light}, {`cols('vcd')`, dark}, {`cols('vnone')`, light},
		{`['vld', 'vol', 'vod', 'vn', 'vc', 'vcd'].map(id => cs(id, 'color-scheme')).join(', ')`,
			"light dark, light only, dark only, normal, foo, foo dark"},
		// system colors
		{`cols('sl')`, "rgb(0, 0, 0) / rgb(255, 255, 255) / rgb(0, 0, 0) / rgb(0, 0, 238)"},
		{`cols('sd')`, "rgb(255, 255, 255) / rgb(18, 18, 18) / rgb(255, 255, 255) / rgb(158, 158, 255)"},
		// inherited, and computed where declared
		{`cols('h')`, "rgb(238, 238, 238) / rgba(0, 0, 0, 0) / rgb(238, 238, 238) / rgb(238, 238, 238)"},
		{`cols('inhv')`, dark}, {`cols('inhn')`, light},
		{`cs('inhcolor', 'color') + ' ' + cs('inhsys', 'color')`, "rgb(238, 238, 238) rgb(255, 255, 255)"},
		{`cs('nocolor', 'color')`, "rgb(0, 0, 0)"},
		{`cols('cc')`, "rgb(255, 0, 0) / rgba(0, 0, 0, 0) / rgb(0, 0, 255) / rgb(255, 0, 0)"},
		// in other color functions
		{`cs('mix', 'background-color')`, "color(srgb 0.5 0.5 1)"},
		{`cs('rel', 'background-color')`, "color(srgb 0 0 1 / 0.5)"},
		{`cs('mixsys', 'background-color')`, "color(srgb 0.535294 0.535294 0.535294)"},
		{`cs('nested', 'background-color')`, "rgb(255, 255, 0)"},
		// custom properties: unregistered ones are substituted where used,
		// registered colors compute where declared
		{`cs('unreg', 'background-color') + ' ' + cs('unregchild', 'background-color')`, "rgb(0, 0, 255) rgb(255, 0, 0)"},
		{`cs('reg', 'background-color') + ' ' + cs('reg', '--rc') + ' ' + cs('reg', '--x')`, "rgb(255, 0, 0) rgb(255, 0, 0) light-dark(red, blue)"},
		{`cs('regchild', 'background-color') + ' ' + cs('regchild', '--rc')`, "rgb(0, 0, 255) rgb(0, 0, 255)"},
		{`cs('regcc', 'background-color') + ' ' + cs('regcc', '--rc')`, "rgb(0, 0, 255) currentcolor"},
		{`cs('regn', 'background-color') + ' ' + cs('regn', '--rn') + ' ' + cs('vl', '--rn')`, "rgb(18, 18, 18) rgb(18, 18, 18) rgb(0, 0, 0)"},
		// colors in shadows, filters and gradients
		{`cs('sh', 'box-shadow').includes('blue') || cs('sh', 'box-shadow').includes('rgb(0, 0, 255)')`, "true"},
		{`cs('sh', 'filter')`, "drop-shadow(rgb(0, 0, 255) 1px 1px 0px)"},
		{`cs('sh', 'background-image')`, "linear-gradient(rgb(0, 0, 255), rgb(18, 18, 18))"},
		{`['accent-color', 'text-decoration-color', 'fill'].map(p => cs('props', p)).join(' ')`, "rgb(0, 0, 255) rgb(0, 128, 0) rgb(0, 128, 0)"},
		// currentcolor initial values: the element's color
		{`['border-top-color', 'outline-color', 'text-decoration-color', 'column-rule-color', 'text-emphasis-color',
			'-webkit-text-fill-color', '-webkit-text-stroke-color', 'caret-color'].map(p => cs('init', p)).join(' ')`,
			strings.Repeat("rgb(255, 0, 0) ", 7) + "rgb(255, 0, 0)"},
		{`['text-emphasis-color', '-webkit-text-fill-color', '-webkit-text-stroke-color'].map(p => cs('initinh', p)).join(' ')`,
			"rgb(0, 0, 255) rgb(0, 0, 255) rgb(0, 0, 255)"},
		{`cs('ccinh', '-webkit-text-fill-color') + ' ' + cs('ccinh', 'caret-color') + ' ' + cs('ldinh', '-webkit-text-fill-color')`,
			"rgb(0, 0, 255) rgb(0, 0, 255) rgb(0, 0, 255)"},
		{`getComputedStyle(document.getElementById('init')).borderColor`, "rgb(255, 0, 0)"},
		// the UA style sheet
		{`cols('link') + ' | ' + cols('mark')`, "rgb(158, 158, 255) / rgba(0, 0, 0, 0) / rgb(158, 158, 255) / rgb(158, 158, 255) | " +
			"rgb(0, 0, 0) / rgb(255, 255, 0) / rgb(0, 0, 0) / rgb(0, 0, 0)"},
		{`cols('in')`, "rgb(255, 255, 255) / rgb(59, 59, 59) / rgb(133, 133, 133) / rgb(255, 255, 255)"},
		{`cols('btn')`, "rgb(255, 255, 255) / rgb(107, 107, 107) / rgb(255, 255, 255) / rgb(255, 255, 255)"},
		{`cols('ta')`, "rgb(255, 255, 255) / rgb(59, 59, 59) / rgb(133, 133, 133) / rgb(255, 255, 255)"},
		{`cs('sel', 'color') + ' ' + cs('sel', 'border-top-color')`, "rgb(255, 255, 255) rgb(133, 133, 133)"},
		{`cols('indis')`, "rgb(170, 170, 170) / rgba(59, 59, 59, 0.3) / rgba(118, 118, 118, 0.3) / rgb(170, 170, 170)"},
		{`cols('btndis')`, "rgba(255, 255, 255, 0.3) / rgba(19, 1, 1, 0.3) / rgba(195, 195, 195, 0.3) / rgba(255, 255, 255, 0.3)"},
		{`cols('col')`, "rgb(255, 255, 255) / rgb(107, 107, 107) / rgb(255, 255, 255) / rgb(255, 255, 255)"},
		{`cs('fs', 'border-top-color')`, "rgb(107, 107, 107)"},
		{`cols('dlg')`, "rgb(255, 255, 255) / rgb(18, 18, 18) / rgb(255, 255, 255) / rgb(255, 255, 255)"},
		{`cs('tbl', 'border-top-color') + ' ' + cs('td', 'border-top-color') + ' ' + cs('hr', 'border-top-color')`,
			"rgb(0, 0, 0) rgb(0, 0, 0) rgb(128, 128, 128)"},
	}
	for _, tc := range common {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
	prefers := []struct{ src, light, dark string }{
		{`cols('vld')`, light, dark},
		{`cols('vdl')`, light, dark},
		{`cols('sld')`, "rgb(0, 0, 0) / rgb(255, 255, 255) / rgb(0, 0, 0) / rgb(0, 0, 238)",
			"rgb(255, 255, 255) / rgb(18, 18, 18) / rgb(255, 255, 255) / rgb(158, 158, 255)"},
		{`matchMedia('(prefers-color-scheme: dark)').matches`, "false", "true"},
		{`cols('vd') + ' | ' + cols('vol')`, dark + " | " + light, dark + " | " + light},
	}
	for _, dark := range []bool{false, true} {
		p.SetPrefersDark(dark)
		for _, tc := range prefers {
			want := tc.light
			if dark {
				want = tc.dark
			}
			if got := eval(t, p, tc.src); got != want {
				t.Errorf("prefers dark %v: %s = %q, want %q", dark, tc.src, got, want)
			}
		}
	}
}

// TestColorSchemeSystemColors checks every system color in both schemes.
func TestColorSchemeSystemColors(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><div id=l style="color-scheme: light"></div><div id=d style="color-scheme: dark"></div>`); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"Canvas": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "CanvasText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"LinkText": {"rgb(0, 0, 238)", "rgb(158, 158, 255)"}, "VisitedText": {"rgb(85, 26, 139)", "rgb(208, 173, 240)"},
		"ActiveText": {"rgb(255, 0, 0)", "rgb(255, 0, 0)"}, "ButtonFace": {"rgb(239, 239, 239)", "rgb(107, 107, 107)"},
		"ButtonText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"}, "ButtonBorder": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"Field": {"rgb(255, 255, 255)", "rgb(59, 59, 59)"}, "FieldText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"SelectedItemText": {"rgb(255, 255, 255)", "rgb(59, 59, 59)"}, "Mark": {"rgb(255, 255, 0)", "rgb(255, 255, 0)"},
		"MarkText": {"rgb(0, 0, 0)", "rgb(0, 0, 0)"}, "GrayText": {"rgb(128, 128, 128)", "rgb(128, 128, 128)"},
		"AccentColor": {"rgb(0, 117, 255)", "rgb(0, 117, 255)"}, "AccentColorText": {"rgb(255, 255, 255)", "rgb(255, 255, 255)"},
		"ActiveBorder": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"}, "ActiveCaption": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"},
		"AppWorkspace": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "Background": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"},
		"ButtonHighlight": {"rgb(239, 239, 239)", "rgb(107, 107, 107)"}, "ButtonShadow": {"rgb(239, 239, 239)", "rgb(107, 107, 107)"},
		"CaptionText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"}, "InactiveBorder": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"InactiveCaption": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "InactiveCaptionText": {"rgb(128, 128, 128)", "rgb(128, 128, 128)"},
		"InfoBackground": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "InfoText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"Menu": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "MenuText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"Scrollbar": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "ThreeDDarkShadow": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"ThreeDFace": {"rgb(239, 239, 239)", "rgb(107, 107, 107)"}, "ThreeDHighlight": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"ThreeDLightShadow": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"}, "ThreeDShadow": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"Window": {"rgb(255, 255, 255)", "rgb(18, 18, 18)"}, "WindowFrame": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"},
		"WindowText": {"rgb(0, 0, 0)", "rgb(255, 255, 255)"}, "-webkit-link": {"rgb(0, 0, 238)", "rgb(158, 158, 255)"},
		"-webkit-activelink": {"rgb(255, 0, 0)", "rgb(255, 158, 158)"},
	}
	for name, w := range want {
		for i, id := range []string{"l", "d"} {
			src := `(() => { const e = document.getElementById('` + id + `'); e.style.backgroundColor = '` + name +
				`'; return getComputedStyle(e).backgroundColor })()`
			if got := eval(t, p, src); got != w[i] {
				t.Errorf("%s in %s = %q, want %q", name, []string{"light", "dark"}[i], got, w[i])
			}
		}
	}
}

// TestColorSchemeMeta covers <meta name=color-scheme>: the page's schemes,
// which color-scheme: normal uses (the root's computed value stays normal).
func TestColorSchemeMeta(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	probe := `[getComputedStyle(document.documentElement).colorScheme, getComputedStyle(document.body).color,
		getComputedStyle(document.getElementById('d')).color].join(' | ')`
	cases := []struct{ head, light, dark string }{
		{`<meta name=color-scheme content=dark>`, "normal | rgb(255, 255, 255) | rgb(0, 0, 255)", ""},
		{`<meta name=color-scheme content="light dark">`, "normal | rgb(0, 0, 0) | rgb(255, 0, 0)", "normal | rgb(255, 255, 255) | rgb(0, 0, 255)"},
		{`<meta name=color-scheme content="only light">`, "normal | rgb(0, 0, 0) | rgb(255, 0, 0)", "normal | rgb(0, 0, 0) | rgb(255, 0, 0)"},
		{`<meta name=COLOR-SCHEME content="  DARK  ">`, "normal | rgb(255, 255, 255) | rgb(0, 0, 255)", ""},
		{`<meta name=color-scheme content="dark, light">`, "normal | rgb(0, 0, 0) | rgb(255, 0, 0)", ""},
		// the first valid one in tree order
		{`<meta name=color-scheme content="dark, x"><meta name=color-scheme content=dark><meta name=color-scheme content=light>`,
			"normal | rgb(255, 255, 255) | rgb(0, 0, 255)", ""},
		{`<meta name=color-scheme content=dark><style>:root { color-scheme: light }</style>`, "light | rgb(0, 0, 0) | rgb(255, 0, 0)", ""},
		// added, and changed, by a script
		{`<script>document.head.append(Object.assign(document.createElement('meta'), {name: 'color-scheme', content: 'dark'}))</script>`,
			"normal | rgb(255, 255, 255) | rgb(0, 0, 255)", ""},
		{`<meta id=m name=color-scheme content=light><script>document.addEventListener('DOMContentLoaded', () => m.content = 'dark')</script>`,
			"normal | rgb(255, 255, 255) | rgb(0, 0, 255)", ""},
		// not in a shadow tree
		{`<template shadowrootmode=open><meta name=color-scheme content=dark></template>`, "normal | rgb(0, 0, 0) | rgb(255, 0, 0)", ""},
	}
	for _, tc := range cases {
		for _, dark := range []bool{false, true} {
			want := tc.light
			if dark && tc.dark != "" {
				want = tc.dark
			}
			p.SetPrefersDark(dark)
			if err := p.SetContent(ctx, `<!DOCTYPE html><head>`+tc.head+`</head><body><div id=d style="color: light-dark(red, blue)">x</div>`); err != nil {
				t.Fatal(err)
			}
			if got := eval(t, p, probe); got != want {
				t.Errorf("%s (prefers dark %v) = %q, want %q", tc.head, dark, got, want)
			}
		}
	}
}

// Both the initial document and an explicit about:blank should follow
// the window, including the pixels covering the canvas.
func TestBlankPageColorScheme(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(80, 60)
	cp := p.NewCompositor(nil)
	dark := color.NRGBA{0x12, 0x12, 0x12, 0xff}
	light := color.NRGBA{255, 255, 255, 255}
	check := func(want color.NRGBA) {
		t.Helper()
		f, err := cp.Frame(CompositeOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		if f.Background != want || len(f.Tiles) != 1 {
			t.Fatalf("canvas %v, %d tiles, want %v and one tile", f.Background, len(f.Tiles), want)
		}
		if got := f.Tiles[0].Image.RGBAAt(0, 0); got != color.RGBA(want) {
			t.Fatalf("painted %v, want %v", got, want)
		}
	}
	p.SetPrefersDark(true)
	check(dark)
	if err := p.Navigate(t.Context(), "about:blank"); err != nil {
		t.Fatal(err)
	}
	check(dark)
	p.SetPrefersDark(false)
	check(light)
	p.SetPrefersDark(true)
	check(dark)

	// Content at the same URL keeps the usual light default.
	eval(t, p, `document.body.textContent = "Text"`)
	check(light)
	eval(t, p, `document.body.textContent = ""; document.documentElement.append("Text")`)
	check(light)
	if err := p.SetContent(t.Context(), `<body style="background:light-dark(white, black)">`); err != nil {
		t.Fatal(err)
	}
	check(light)
	if err := p.Navigate(t.Context(), "data:text/html,"); err != nil {
		t.Fatal(err)
	}
	check(light)
}

// TestColorSchemePaint checks the colors painted in the dark scheme: the
// canvas, the native look of form controls, frames whose scheme differs
// from their element's, and borders and outlines without a color.
func TestColorSchemePaint(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><html style="color-scheme: dark"><body style="margin: 0">
<div style="position: absolute; left: 10px; top: 10px; width: 30px; height: 20px; border: 4px solid; color: red"></div>
<div style="position: absolute; left: 60px; top: 10px; width: 30px; height: 20px; outline: 4px solid; color: lime"></div>
<input type=checkbox style="position: absolute; left: 110px; top: 10px; margin: 0; width: 20px; height: 20px">
<input type=checkbox checked style="position: absolute; left: 140px; top: 10px; margin: 0; width: 20px; height: 20px">
<select style="position: absolute; left: 200px; top: 10px; width: 60px"><option></option></select>
<iframe style="position: absolute; left: 10px; top: 60px; width: 60px; height: 40px; border: 0" srcdoc="<body>"></iframe>
<iframe style="position: absolute; left: 100px; top: 60px; width: 60px; height: 40px; border: 0" srcdoc="<html style='color-scheme: dark'>"></iframe>
<svg style="position: absolute; left: 200px; top: 60px" width=60 height=40><rect width=20 height=40 style="fill: light-dark(red, blue)"/><rect x=30 width=20 height=40 fill=CanvasText /></svg>
</body></html>`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Clip: &Rect{Width: 300, Height: 120}})
	if err != nil {
		t.Fatal(err)
	}
	at := func(x, y int) color.NRGBA {
		r, g, b, a := img.At(x, y).RGBA()
		return color.NRGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
	}
	for _, tc := range []struct {
		what string
		x, y int
		want color.NRGBA
	}{
		{"canvas", 280, 110, color.NRGBA{0x12, 0x12, 0x12, 0xff}},
		{"border without a color", 11, 11, color.NRGBA{0xff, 0, 0, 0xff}},
		{"outline without a color", 58, 20, color.NRGBA{0, 0xff, 0, 0xff}},
		{"checkbox", 120, 20, color.NRGBA{0x3b, 0x3b, 0x3b, 0xff}},
		{"checked checkbox", 143, 13, color.NRGBA{0x99, 0xc8, 0xff, 0xff}},
		{"menu list", 205, 20, color.NRGBA{0x3b, 0x3b, 0x3b, 0xff}},
		{"light frame in a dark page", 40, 80, color.NRGBA{0xff, 0xff, 0xff, 0xff}},
		{"dark frame in a dark page", 130, 80, color.NRGBA{0x12, 0x12, 0x12, 0xff}},
		{"SVG fill: light-dark()", 210, 80, color.NRGBA{0, 0, 0xff, 0xff}},
		{"SVG fill=CanvasText", 240, 80, color.NRGBA{0xff, 0xff, 0xff, 0xff}},
	} {
		if got := at(tc.x, tc.y); got != tc.want {
			t.Errorf("%s at %d,%d: %v, want %v", tc.what, tc.x, tc.y, got, tc.want)
		}
	}
}
