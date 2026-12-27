package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestSiteCompat covers what www.blick.ch needed (found comparing it with
// Chrome through test/pagecompare): the expected values are Chrome's.
func TestSiteCompat(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
		:root { --light: initial; --dark: ; }
		#sp { color: var(--light, #121010) var(--dark, #f5f5f5); background-color: var(--dark, #f5f5f5) var(--light, #e20000) }
		#g { display: grid; grid-template-areas: 'a b' }
		</style>
		<p id=sp></p>
		<div id=g>
		<div id=d1 style="grid-area: hdr"></div><div id=d2 style="grid-area: 1 / 2"></div><div id=d3></div>
		<div id=d4 style="grid-column: 2"></div><div id=d5 style="grid-column: a / b; grid-row: span 2 / 3"></div>
		<div id=d6 style="grid-area: a / b / c"></div><div id=d7 style="grid-area: 1 / 2 / 3 / 4"></div>
		<div id=d8 style="grid-row: foo 2"></div>
		</div>
		<picture><source media="(max-width: 10px)" srcset="https://example.test/small.png">
		<source srcset="https://example.test/big.png 1x, https://example.test/big2.png 2x"><img id=pic alt=""></picture>
		<div id=cb style="position:relative;width:600px;height:400px;padding:10px">
		<div id=r2 style="position:relative;right:5%;bottom:7px"></div>
		<div id=a2 style="position:absolute;right:15px;bottom:5px;width:50px;height:30px;margin:3px"></div>
		<div id=st style="position:sticky;top:0"></div>
		<div id=m1 style="width:200px;margin:0 auto"></div>
		<div id=g1 style="display:grid;grid-template-columns:100px 1fr 2fr;gap:10px;font:16px Arial"><div>a</div><div>b</div><div>c</div><div>d</div></div>
		<div id=g3 style="display:grid;grid-template-columns:[a] 100px [b] 1fr"></div>
		</div>`); err != nil {
		t.Fatal(err)
	}
	grid := func(id string) string {
		return `(() => { const c = getComputedStyle(` + id + `); return [c.gridArea, c.gridRow, c.gridColumn, c.gridRowStart, c.gridColumnStart, c.gridRowEnd, c.gridColumnEnd].join(' | ') })()`
	}
	cases := []struct{ src, want string }{
		// The "space toggle": an empty custom property substitutes nothing
		// (only the guaranteed-invalid value takes the fallback).
		{`getComputedStyle(sp).color`, "rgb(18, 16, 16)"},
		{`getComputedStyle(sp).backgroundColor`, "rgb(226, 0, 0)"},
		// The newsletter switches themes from script. A space sets the
		// empty value, while the empty string removes the declaration.
		{`sp.style.setProperty("--light", " "); sp.style.setProperty("--dark", "initial"); sp.style.cssText`, "--light: ; --dark: initial;"},
		{`getComputedStyle(sp).color`, "rgb(245, 245, 245)"},
		{`sp.style.setProperty("--light", ""); sp.style.setProperty("--dark", ""); getComputedStyle(sp).color`, "rgb(18, 16, 16)"},
		// Grid placement shorthands: a lone <custom-ident> fills the lines
		// left out, others are auto; serialized without the lines that
		// follow from the others.
		{grid("d1"), "hdr | hdr | hdr | hdr | hdr | hdr | hdr"},
		{grid("d2"), "1 / 2 | 1 | 2 | 1 | 2 | auto | auto"},
		{grid("d3"), "auto | auto | auto | auto | auto | auto | auto"},
		{grid("d4"), "auto / 2 | auto | 2 | auto | 2 | auto | auto"},
		{grid("d5"), "span 2 / a / 3 / b | span 2 / 3 | a / b | span 2 | a | 3 | b"},
		{grid("d6"), "a / b / c | a / c | b | a | b | c | b"},
		{grid("d7"), "1 / 2 / 3 / 4 | 1 / 3 | 2 / 4 | 1 | 2 | 3 | 4"},
		{grid("d8"), "2 foo | 2 foo | auto | 2 foo | auto | auto | auto"},
		// A <picture>'s img with neither src nor srcset uses its sources.
		{`pic.currentSrc`, "https://example.test/big.png"},
		// Chrome 159 computes flex-start and flex-end to flow-start and
		// flow-end, which it also accepts.
		{`sp.style.alignItems = 'safe flex-end'; sp.style.alignItems + ' / ' + getComputedStyle(sp).alignItems`, "safe flex-end / safe flow-end"},
		{`sp.style.cssText = 'display: flex; place-content: flex-start'; getComputedStyle(sp).justifyContent`, "flow-start"},
		{`CSS.supports('justify-self', 'unsafe flow-end')`, "true"},
		// Resolved values (getComputedStyle) are used values: the insets of
		// relatively, absolutely and fixed positioned boxes, auto margins
		// and the tracks of grid containers, implicit ones included.
		{`(() => { const c = getComputedStyle(r2); return [c.top, c.right, c.bottom, c.left].join(' ') })()`, "-7px 30px 7px -30px"},
		{`(() => { const c = getComputedStyle(a2); return [c.top, c.right, c.bottom, c.left].join(' ') })()`, "379px 15px 5px 549px"},
		{`(() => { const c = getComputedStyle(st); return [c.top, c.right].join(' ') })()`, "0px auto"},
		{`getComputedStyle(m1).marginLeft`, "200px"},
		{`(() => { const c = getComputedStyle(g1); return c.gridTemplateColumns + ' / ' + c.gridTemplateRows })()`, "100px 160px 320px / 18px 18px"},
		{`getComputedStyle(g3).gridTemplateColumns`, "[a] 100px [b] 500px"},
		// Intl: formatToParts types its parts; a few locales.
		{`JSON.stringify(new Intl.DateTimeFormat('en-GB', {timeZone: 'Europe/Zurich', year: 'numeric', month: 'numeric', day: 'numeric'}).formatToParts(new Date(Date.UTC(2026, 11, 5, 8))))`,
			`[{"type":"day","value":"05"},{"type":"literal","value":"/"},{"type":"month","value":"12"},{"type":"literal","value":"/"},{"type":"year","value":"2026"}]`},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleDateString('de-CH', {timeZone: 'Europe/Zurich'})`, "5.12.2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleString('de-CH', {timeZone: 'Europe/Zurich', dateStyle: 'long'})`, "5. Dezember 2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleDateString('fr-CH', {timeZone: 'Europe/Zurich'})`, "05.12.2026"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleTimeString('de', {timeZone: 'Europe/Zurich', hour: '2-digit', minute: '2-digit'})`, "09:07"},
		{`new Date(Date.UTC(2026, 11, 5, 8, 7)).toLocaleString('en-US', {timeZone: 'Europe/Zurich', month: 'long', year: 'numeric'})`, "December 2026"},
		{`new Intl.DateTimeFormat('de', {timeZone: 'Europe/Zurich', dateStyle: 'medium'}).resolvedOptions().locale`, "de"},
		// Zone names as Chrome writes them: theverge.com renders "1:11 AM
		// UTC" on the server, and React re-renders the page when the client
		// writes anything else (hydration errors #418 and #425).
		{`(() => { const d = new Date(Date.UTC(2026, 0, 15, 13, 5)), s = new Date(Date.UTC(2026, 6, 15, 13, 5));
		   const f = (l, o, t = d) => new Intl.DateTimeFormat(l, o).format(t), hm = {hour: 'numeric', minute: '2-digit'};
		   return [
		     f('en-US', {...hm, timeZone: 'UTC', timeZoneName: 'short'}),
		     f('en-US', {...hm, timeZone: 'America/New_York', timeZoneName: 'short'}),
		     f('en-US', {...hm, timeZone: 'America/Los_Angeles', timeZoneName: 'short'}, s),
		     f('en-US', {...hm, timeZone: 'Europe/Zurich', timeZoneName: 'short'}),
		     f('en-US', {timeZone: 'Europe/Zurich', timeZoneName: 'short'}),
		     f('en-US', {timeZone: 'UTC', timeZoneName: 'long'}),
		     f('en-US', {...hm, timeZone: 'Europe/Zurich', timeZoneName: 'long'}, s),
		     f('en-US', {...hm, timeZone: 'Asia/Kolkata', timeZoneName: 'longOffset'}),
		     f('en-US', {...hm, timeZone: 'UTC', timeZoneName: 'shortOffset'}),
		     f('en-GB', {...hm, timeZone: 'Europe/London', timeZoneName: 'short'}, s),
		     f('de-CH', {...hm, timeZone: 'Europe/Zurich', timeZoneName: 'short'}),
		     f('de-CH', {...hm, timeZone: 'America/New_York'}),
		     f('fr-CH', {...hm, timeZone: 'America/New_York', timeZoneName: 'short'}),
		     f('fr-CH', {timeZone: 'Europe/Zurich', timeZoneName: 'short'}),
		     f('fr-CH', {timeZone: 'UTC', year: 'numeric', month: 'short', day: 'numeric', timeZoneName: 'short'}),
		     f('en-US', {timeZone: 'UTC', timeStyle: 'full'}),
		   ].join('|') })()`,
			"1:05 PM UTC|8:05 AM EST|6:05 AM PDT|2:05 PM GMT+1|1/15/2026, GMT+1|1/15/2026, Coordinated Universal Time|" +
				"3:05 PM Central European Summer Time|6:35 PM GMT+05:30|1:05 PM GMT+0|14:05 BST|14:05 MEZ|8:05|" +
				"08:05 UTC\u22125|15.01.2026 UTC+1|15 janv. 2026, UTC|1:05:00 PM Coordinated Universal Time"},
		// ISO dates from en-CA and sv-SE, which pages use to get
		// YYYY-MM-DD (theverge.com splits it on "-"; a day-first date
		// broke its hydration).
		{`(() => { const d = new Date(Date.UTC(2026, 11, 5, 13, 5, 9)), o = {timeZone: 'UTC'};
		   return [new Intl.DateTimeFormat('en-CA', {...o, year: 'numeric', month: '2-digit', day: '2-digit'}).format(d), d.toLocaleDateString('sv-SE', o),
		     d.toLocaleString('sv-SE', o), d.toLocaleString('en-CA', o), d.toLocaleDateString('en-CA', {...o, dateStyle: 'medium'}),
		     d.toLocaleDateString('fr-CA', o), d.toLocaleTimeString('fr-CA', o), d.toLocaleDateString('sv', {...o, month: 'short', day: 'numeric', year: 'numeric'})].join('|') })()`,
			"2026-12-05|2026-12-05|2026-12-05 13:05:09|2026-12-05, 1:05:09 p.m.|Dec 5, 2026|2026-12-05|13 h 05 min 09 s|5 dec. 2026"},
		// Relative times (numeric: 'auto' says yesterday) and compact numbers
		// (comment counts), as Chrome writes them.
		{`(() => { const r = (o, v, u) => new Intl.RelativeTimeFormat('en-US', o).format(v, u), auto = {numeric: 'auto'};
		   return [r(auto, -1, 'day'), r(auto, 0, 'second'), r(auto, 1, 'week'), r({}, -1, 'day'), r({}, 0, 'day'), r({}, -1.5, 'hours'),
		     r({style: 'short'}, -2, 'quarter'), r({style: 'narrow'}, 3, 'month'), r(auto, -1, 'hour'), r({}, -1000, 'day')].join('|') })()`,
			"yesterday|now|next week|1 day ago|in 0 days|1.5 hours ago|2 qtrs. ago|in 3mo|1 hour ago|1,000 days ago"},
		{`[999, 1234, 9950, 15300, 999999, 1250000, 3e15, -1234].map(n => new Intl.NumberFormat('en-US', {notation: 'compact'}).format(n)).join('|') + '|' +
		   new Intl.NumberFormat('en-US', {notation: 'compact', compactDisplay: 'long'}).format(1250000) + '|' +
		   new Intl.NumberFormat('en-US', {notation: 'compact', maximumFractionDigits: 1}).format(15300)`,
			"999|1.2K|10K|15K|1M|1.3M|3000T|-1.2K|1.3 million|15.3K"},
		{`JSON.stringify(new Intl.NumberFormat('en-US', {style: 'currency', currency: 'USD'}).formatToParts(-1234.5).map(p => p.type))`,
			`["minusSign","currency","integer","group","integer","decimal","fraction"]`},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestLineClamp: a vertical -webkit-box with -webkit-line-clamp is a block
// container (display computes to flow-root) whose height ends after that
// many lines, counted through its block children (Chrome's values).
func TestLineClamp(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}
		.c{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;width:200px}</style>
		<div class=c id=c1>Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore.</div>
		<div class=c id=c2 style="padding:5px">Short text</div>
		<div class=c id=c3><span>Lorem ipsum dolor sit amet, consectetur adipiscing elit</span>, sed do eiusmod tempor</div>
		<div class=c id=c4 style="display:-webkit-inline-box">Lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do</div>
		<div class=c id=c5><p style="margin:0">Para one is long enough to wrap around lines.</p><p style="margin:0">Para two</p></div>
		<div id=c6 style="display:-webkit-box;-webkit-line-clamp:2;width:200px">horizontal: no clamp</div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`getComputedStyle(c1).display`, "flow-root"},
		{`getComputedStyle(c4).display`, "inline-block"},
		{`getComputedStyle(c6).display`, "-webkit-box"},
		{`[c1, c2, c3, c4, c5].map(e => e.getBoundingClientRect().height).join(' ')`, "36 28 36 36 36"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestEmptyInlineRects: inline boxes on a line without content have no
// height; an inline split by a block spans the block; a <use> that
// references nothing has an empty box (Chrome's values).
func TestEmptyInlineRects(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}</style>
		<div id=a><span id=s1></span></div>
		<picture id=p><source id=s3 srcset="x.png"><img id=i style="display:block;width:50px;height:50px"></picture>
		<div id=c>text <source id=s4> more</div>
		<svg width=24 height=24><use id=u href="#nope"/></svg>
		<svg width=24 height=24><symbol id=sym viewBox="0 0 10 10"><rect width=10 height=10 /></symbol><use id=u2 href="#sym" width=24 height=24 /></svg>`); err != nil {
		t.Fatal(err)
	}
	const src = `["a","s1","p","s3","i","s4","u","u2"].map(id => {
		const r = document.getElementById(id).getBoundingClientRect();
		return id + " " + [r.x, r.y, r.width, r.height].map(v => Math.round(v * 10) / 10).join(",");
	}).join("; ")`
	want := "a 0,0,1920,0; s1 0,0,0,0; p 0,0,1920,50; s3 0,0,0,0; i 0,0,50,50; s4 30.2,50,0,17; u 0,68,0,0; u2 28.5,68,24,24"
	if got := eval(t, p, src); got != want {
		t.Errorf("rects:\n got %s\nwant %s", got, want)
	}
}

// TestViewportOverflow: the root's overflow, or the body's when the root's
// is visible, is the viewport's, and that element doesn't clip (neowin.net:
// body{height:100%;overflow-x:hidden} must not stop the page scrolling).
// Scripts scroll a hidden viewport; the wheel doesn't. Chrome's values.
func TestViewportOverflow(t *testing.T) {
	cases := []struct{ html, body, want string }{
		{"", "overflow-x:hidden", "sh=3000 | html visible | body hidden auto | y=300 | bst=0"},
		{"", "overflow:hidden", "sh=3000 | html visible | body hidden | y=300 | bst=0"},
		{"overflow:hidden", "", "sh=3000 | html hidden | body visible | y=300 | bst=0"},
		{"overflow:auto", "overflow:hidden", "sh=900 | html auto | body hidden | y=0 | bst=100"},
		{"overflow:clip", "overflow:auto", "sh=900 | html clip | body auto | y=0 | bst=100"},
		{"", "overflow:clip", "sh=3000 | html visible | body clip | y=300 | bst=0"},
	}
	for _, tc := range cases {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, `<!DOCTYPE html><style>html{height:100%;`+tc.html+`} body{margin:0;height:100%;`+tc.body+`} #tall{height:3000px}</style><div id=tall></div>`); err != nil {
			t.Fatal(err)
		}
		cancel()
		p.SetViewport(800, 900)
		got := eval(t, p, `(() => {
			const h = document.documentElement, b = document.body;
			const r = ["sh=" + h.scrollHeight, "html " + getComputedStyle(h).overflow, "body " + getComputedStyle(b).overflow];
			scrollBy(0, 300); r.push("y=" + scrollY);
			b.scrollTop = 100; r.push("bst=" + b.scrollTop);
			return r.join(" | ");
		})()`)
		if got != tc.want {
			t.Errorf("html{%s} body{%s}:\n got %s\nwant %s", tc.html, tc.body, got, tc.want)
		}
	}
	// the wheel scrolls the viewport unless its overflow is hidden
	for _, tc := range []struct{ body, want string }{{"overflow-x:hidden", "200"}, {"overflow:hidden", "0"}} {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;`+tc.body+`} #tall{height:3000px}</style><div id=tall></div>`); err != nil {
			t.Fatal(err)
		}
		cancel()
		_ = p.Do(func(c *Context) { c.MouseEvent("mouseWheel", MouseInit{X: 100, Y: 100, DeltaY: 200}) })
		if got := eval(t, p, "String(scrollY)"); got != tc.want {
			t.Errorf("wheel with body{%s}: scrollY = %s, want %s", tc.body, got, tc.want)
		}
	}
}

// TestReplacedDefaults: Chrome's UA overflow of replaced elements and
// inline SVG (an <svg> shrinks as a flex item), the <svg> size attributes
// as CSS sizes, and the serialization of aspect-ratio.
func TestReplacedDefaults(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0}.f{display:flex;width:100px}</style>
		<div class=f><svg id=a width=200 height=20></svg></div>
		<div class=f><img id=b width=200 height=20 src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='200' height='20'/%3E"></div>
		<div class=f><svg id=c viewBox="0 0 200 20" style="height:20px"></svg></div>
		<div class=f><svg id=d width=200 height=20 style="overflow:visible"></svg></div>
		<div class=f><span>x</span><svg id=e width=200 height=20></svg></div>
		<video id=v></video><canvas id=cv></canvas><input id=i><button id=bt></button><div id=ar></div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`["a","b","c","d"].map(id => { const r = document.getElementById(id).getBoundingClientRect(); return r.width + "x" + r.height }).join(" ")`,
			"100x20 200x20 100x20 200x20"},
		{`getComputedStyle(a).width + " " + getComputedStyle(a).overflow + " " + getComputedStyle(a).overflowClipMargin`, "100px hidden content-box"},
		{`["b","v","cv","i","bt"].map(id => getComputedStyle(document.getElementById(id)).overflow).join(" ")`, "clip clip clip clip visible"},
		{`["1", "1/1", "auto 16/9", "1 / 2 auto", "2.5", "1 2", "-1"].map(v => { ar.style.aspectRatio = ""; ar.style.aspectRatio = v; return ar.style.aspectRatio || "-" }).join(", ")`,
			"1 / 1, 1 / 1, auto 16 / 9, auto 1 / 2, 2.5 / 1, -, -"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestAVIFPaint exercises an AVIF img without a picture fallback, as on
// globus.ch. The fixture is a solid red 64x64 still encoded with SVT-AV1.
func TestAVIFPaint(t *testing.T) {
	_, p := newTestPage(t)
	const src = "data:image/avif;base64," +
		"AAAAIGZ0eXBhdmlmAAAAAGF2aWZtaWYxbWlhZk1BMUIAAAD5bWV0YQAAAAAAAAAvaGRscgAAAAAAAAAA" +
		"cGljdAAAAAAAAAAAAAAAAFBpY3R1cmVIYW5kbGVyAAAAAA5waXRtAAAAAAABAAAAHmlsb2MAAAAARAAA" +
		"AQABAAAAAQAAASEAAAAeAAAAKGlpbmYAAAAAAAEAAAAaaW5mZQIAAAAAAQAAYXYwMUNvbG9yAAAAAGpp" +
		"cHJwAAAAS2lwY28AAAAUaXNwZQAAAAAAAABAAAAAQAAAABBwaXhpAAAAAAMICAgAAAAMYXYxQ4EADAAA" +
		"AAATY29scm5jbHgAAgACAAIAAAAAF2lwbWEAAAAAAAAAAQABBAECgwQAAAAmbWRhdAoGGBV//CAIMhQU" +
		"gAQQIIEEEkuqtJBfYBLB14D9DA=="
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0"><img style="display:block" src="`+src+`">`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Clip: &Rect{Width: 64, Height: 64}})
	if err != nil {
		t.Fatal(err)
	}
	if c := img.RGBAAt(32, 32); c.R < 245 || c.G > 10 || c.B > 10 || c.A != 255 {
		t.Errorf("AVIF center = %v, want opaque red", c)
	}
}

// TestAVIFSize: the natural size of an AVIF image comes from its largest
// ispe property, turned by irot.
func TestAVIFSize(t *testing.T) {
	box := func(typ string, body ...[]byte) []byte {
		var b []byte
		for _, x := range body {
			b = append(b, x...)
		}
		n := 8 + len(b)
		return append([]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n), typ[0], typ[1], typ[2], typ[3]}, b...)
	}
	u32 := func(v int) []byte { return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)} }
	ispe := func(w, h int) []byte { return box("ispe", u32(0), u32(w), u32(h)) }
	ftyp := box("ftyp", []byte("avif"), u32(0), []byte("avifmif1"))
	file := func(props ...[]byte) []byte {
		return append(append([]byte{}, ftyp...), box("meta", u32(0), box("hdlr", u32(0), u32(0), []byte("pict")), box("iprp", box("ipco", props...)))...)
	}
	for _, tc := range []struct {
		b    []byte
		w, h int
	}{
		{file(ispe(2016, 1008)), 2016, 1008},
		{file(ispe(256, 128), ispe(2016, 1008)), 2016, 1008}, // a thumbnail first
		{file(ispe(300, 200), box("irot", []byte{1})), 200, 300},
	} {
		w, h, ok := imageSize(tc.b, "image/avif")
		if !ok || w != tc.w || h != tc.h {
			t.Errorf("imageSize = %d, %d, %v; want %d, %d", w, h, ok, tc.w, tc.h)
		}
	}
}

// TestContainerQueries: cq* units and @container rules read the size of
// the element's query container (digitec.ch sizes its cards with
// round(up, 50cqw - 24.5px, 1px)), also after a script resizes it.
// Chrome's values.
func TestContainerQueries(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetViewport(1440, 900)
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}
		.c{container-type:inline-size;width:400px}
		.c2{container:card / inline-size;width:250px}
		.s{container-type:size;width:300px;height:120px}
		.u{height:round(up, 50cqw - 24.5px, 1px)}
		.h{height:10cqh;width:50cqmin}
		.q{color:red}
		@container (min-width: 300px) { .q{color:green} }
		@container card (width < 300px) { .q{background:rgb(0, 0, 255)} }
		@container (inline-size > 350px) { .q{font-size:20px} }
		@container (orientation: landscape) { .q{text-decoration:underline} }
		@container (min-width: 100px) { @container (max-width: 500px) { .nest{color:rgb(1, 2, 3)} } }
		</style>
		<div class=c id=c1><div class=u id=u1></div><span class=q id=q1>a</span><span class=nest id=n1>n</span></div>
		<div class=c2><div class=u id=u2></div><span class=q id=q2>b</span></div>
		<div class=s><div class=h id=h1></div><span class=q id=q3>c</span></div>
		<div class=u id=u3></div><span class=q id=q4>d</span>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`["u1","u2","u3","h1"].map(id => { const r = document.getElementById(id).getBoundingClientRect(); return r.width + "x" + r.height }).join(" ")`,
			"400x176 250x101 1440x696 60x12"},
		{`["q1","q2","q3","q4","n1"].map(id => { const c = getComputedStyle(document.getElementById(id)); return [c.color, c.backgroundColor, c.fontSize, c.textDecorationLine].join(",") }).join("; ")`,
			"rgb(0, 128, 0),rgba(0, 0, 0, 0),20px,none; rgb(255, 0, 0),rgb(0, 0, 255),16px,none; " +
				"rgb(0, 128, 0),rgba(0, 0, 0, 0),16px,underline; rgb(255, 0, 0),rgba(0, 0, 0, 0),16px,none; rgb(1, 2, 3),rgba(0, 0, 0, 0),16px,none"},
		{`(() => { c1.style.width = "200px"; const r = [getComputedStyle(q1).color, u1.getBoundingClientRect().height];
			c1.style.width = "600px"; r.push(u1.getBoundingClientRect().height, getComputedStyle(q1).color); return r.join(" ") })()`,
			"rgb(255, 0, 0) 76 276 rgb(0, 128, 0)"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

// A container's size change restyles what queries it: slotted elements
// of a container in a shadow tree, siblings sharing values with cq units.
func TestContainerQueriesResize(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0}
		.q{color:red} @container (min-width: 300px) { .q{color:green} }
		.s span{display:block;width:10cqw;height:1px}
		.f{display:flex;width:400px} .sib{width:100px} .sib.w{width:300px} .fc{flex:1;container-type:inline-size}
		.fc span{display:block;width:10cqw;height:1px}</style>
		<div id=host><span class=q id=sl>slotted</span></div>
		<div id=outer style="container-type:inline-size;width:400px"><div class=s><span id=s1></span><span id=s2></span></div></div>
		<div class=f><div class=sib id=sib></div><div class=fc><span id=f1></span><span id=f2></span></div></div>
		<script>host.attachShadow({mode: 'open'}).innerHTML = '<style>div{container-type:inline-size;width:400px}</style><div id=in><slot></slot></div>'</script>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`getComputedStyle(sl).color + " " + s1.offsetWidth + " " + s2.offsetWidth`, "rgb(0, 128, 0) 40 40"},
		{`host.shadowRoot.getElementById('in').style.width = '200px'; outer.style.width = '200px';
			getComputedStyle(sl).color + " " + s1.offsetWidth + " " + s2.offsetWidth`, "rgb(255, 0, 0) 20 20"},
		{`host.shadowRoot.getElementById('in').style.width = '';
			getComputedStyle(sl).color + " " + s1.offsetWidth`, "rgb(0, 128, 0) 20"},
		// the container's own values stay: a flex sibling grows
		{`f1.offsetWidth + " " + f2.offsetWidth`, "30 30"},
		{`sib.className = 'sib w'; f1.offsetWidth + " " + f2.offsetWidth`, "10 10"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
}

// TestIntrinsicSizes: an image with a percentage height in a fixed-height
// box is as wide as its ratio makes it (watson.ch's logo, a flex item);
// spaces before the end of an inline box still hang at the end of an
// inline-block's line; ::before and ::after compute like children.
// Chrome's values.
func TestIntrinsicSizes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:14px Arial} li{display:inline-block}
		.a li::after{content:" | ";margin-right:3px} .f{display:flex} .g{display:grid}
		.f::before,.g::after{content:"x"} .ab::before{content:"y";position:absolute}</style>
		<div class=f style="height:48px"><a id=logo style="display:block;height:28px"><img style="height:100%;width:auto;max-width:100%;display:block"
			width=610 height=164 src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='610' height='164'/%3E"></a></div>
		<ul class=a><li id=a1>Auto</li></ul>
		<ul><li id=d1>Auto<span> | </span></li></ul>
		<ul><li id=e1>Auto | </li></ul>
		<div class=g id=g></div><div class=ab id=ab></div><div id=e></div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`logo.getBoundingClientRect().width.toFixed(1)`, "104.1"},
		{`[a1, d1, e1].map(e => e.getBoundingClientRect().width.toFixed(1)).join(" ")`, "39.3 36.3 36.3"},
		{`[[logo.parentElement, "::before"], [g, "::after"], [ab, "::before"], [e, "::before"], [e, ""]].map(([n, ps]) => {
			const c = getComputedStyle(n, ps); return c.display + "/" + c.content }).join(" ")`,
			`block/"x" block/"x" block/"y" inline/none block/normal`},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestLogicalBorders: the logical border shorthands Tailwind v4 emits
// (watson.ch: border-inline-width in a media query) and border widths
// that default to medium. Chrome's values.
func TestLogicalBorders(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
		.a{border-style:solid;border-inline-width:0}
		@media (width >= 768px){.a{border-inline-width:1rem}}
		</style><div class=a id=a></div><div id=d></div>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `getComputedStyle(a).borderLeftWidth + " " + getComputedStyle(a).borderRightWidth + " " + getComputedStyle(a).borderTopWidth`); got != "16px 16px 3px" {
		t.Errorf("media border-inline-width: %s", got)
	}
	cases := map[string]string{
		"border-style:solid":                "3px,3px,3px,3px,solid,solid,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-inline:1rem solid":          "0px,16px,0px,16px,none,solid,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-block:2px dashed red":       "2px,0px,2px,0px,dashed,none,none,rgb(0, 0, 0),rgb(0, 0, 0),rgb(255, 0, 0)",
		"border-inline-start:1rem solid":    "0px,0px,0px,16px,none,none,solid,rgb(0, 0, 0),rgb(0, 0, 0),rgb(0, 0, 0)",
		"border-inline-end:4px dotted blue": "0px,4px,0px,0px,none,dotted,none,rgb(0, 0, 0),rgb(0, 0, 255),rgb(0, 0, 0)",
		"border-inline-width:1rem 2px;border-inline-style:dashed dotted;border-inline-color:red blue": "0px,2px,0px,16px,none,dotted,dashed,rgb(255, 0, 0),rgb(0, 0, 255),rgb(0, 0, 0)",
	}
	for css, want := range cases {
		got := eval(t, p, `(() => { d.style.cssText = `+strconv.Quote(css)+`; const c = getComputedStyle(d);
			return [c.borderTopWidth, c.borderRightWidth, c.borderBottomWidth, c.borderLeftWidth, c.borderTopStyle, c.borderRightStyle,
				c.borderLeftStyle, c.borderLeftColor, c.borderRightColor, c.borderTopColor].join(",") })()`)
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", css, got, want)
		}
	}
}

// TestFlexSingleLine: a nowrap flex container's one line fills its
// definite cross size, or is clamped by its min and max cross sizes; a
// wrapping one leaves that to align-content (github.com's header bar).
// Chrome's values.
func TestFlexSingleLine(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0}.f{display:flex;align-items:center;width:300px;background:#eee;margin-bottom:10px}.f>i{display:block;width:40px;background:red}.a{height:32px}.b{height:36px}</style>
<div class=f id=c1 style="min-height:68px"><i class=a></i><i class=b></i></div>
<div class=f id=c2 style="flex-wrap:wrap;height:100px;align-content:flex-start"><i class=a></i><i class=b></i></div>
<div class=f id=c3 style="flex-wrap:wrap;min-height:100px"><i class=a></i><i class=b></i></div>
<div class=f id=c4 style="max-height:20px"><i class=a></i><i class=b></i></div>
<div class=f id=c5 style="flex-wrap:wrap;height:100px;align-content:center"><i class=a></i><i class=b></i></div>
<div class=f id=c6 style="min-height:68px;align-items:stretch"><i></i><i class=b></i></div>
<div class=f id=c7 style="flex-wrap:wrap;min-height:68px;align-content:flex-end;align-items:stretch"><i></i><i class=b></i></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[...document.querySelectorAll(".f")].map(f => { const r = f.getBoundingClientRect();
		return f.id + " h=" + r.height + " " + [...f.children].map(i => { const q = i.getBoundingClientRect(); return (q.y - r.y) + "/" + q.height }).join(" ") }).join("; ")`)
	if want := "c1 h=68 18/32 16/36; c2 h=100 2/32 0/36; c3 h=100 34/32 32/36; c4 h=20 -6/32 -8/36; c5 h=100 34/32 32/36; c6 h=68 0/68 0/36; c7 h=68 32/36 32/36"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestLegacyWebkitBox: display: -webkit-box lays out like Chrome's: a flex
// container whose direction, packing and alignment come from the
// -webkit-box-* properties, its items' flexibility and order from
// -webkit-box-flex and -webkit-box-ordinal-group, align-self ignored, and
// inline-level children not blockified but grouped into anonymous items
// (amazon.com's header links). Chrome's values.
func TestLegacyWebkitBox(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:14px Arial}.b{display:-webkit-box;width:300px;height:60px;background:#eee;margin-bottom:6px}.b>*{background:#fcc}</style>
<div class=b id=c1><div>a</div><div>bb</div><div>ccc</div></div>
<div class=b id=c2 style="-webkit-box-orient:vertical"><div>a</div><div>bb</div></div>
<div class=b id=c3 style="-webkit-box-pack:justify;-webkit-box-align:end"><div>a</div><div>bb</div><div>c</div></div>
<div class=b id=c4><div style="-webkit-box-flex:1">a</div><div style="-webkit-box-flex:2">bb</div><div style="flex-grow:5">c</div></div>
<div class=b id=c5 style="-webkit-box-direction:reverse"><div>a</div><div style="-webkit-box-ordinal-group:2">first?</div><div>c</div></div>
<div class=b id=c6><div style="-webkit-box-flex:1;width:400px">shrinks</div><div style="width:200px">stays</div></div>
<div class=b id=c7 style="-webkit-box-orient:vertical;-webkit-box-pack:end"><div>a</div><div style="-webkit-box-flex:1">grow</div></div>
<div class=b id=c8><div style="align-self:flex-end">a</div><div style="width:50px;flex-shrink:0">bb</div></div>
<div class=b id=c9><span>a</span><div>block</div><span>b</span>text</div>
<div class=b id=c10><span style="float:left">f</span><i style="position:absolute">abs</i><div style="display:inline-block;width:20px">ib</div></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[...document.querySelectorAll("[id^=c]")].map(f => { const r = f.getBoundingClientRect();
		return f.id + " " + r.width + "x" + r.height + ": " + [...f.children].map(i => { const q = i.getBoundingClientRect();
			return getComputedStyle(i).display + " " + Math.round((q.x - r.x) * 10) / 10 + "," + Math.round((q.y - r.y) * 10) / 10 + " " +
				Math.round(q.width * 10) / 10 + "x" + Math.round(q.height * 10) / 10 }).join(" | ") }).join("\n")`)
	want := `c1 300x60: block 0,0 7.8x60 | block 7.8,0 15.6x60 | block 23.4,0 21x60
c2 300x60: block 0,0 300x16 | block 0,16 300x16
c3 300x60: block 0,44 7.8x16 | block 142.6,44 15.6x16 | block 293,44 7x16
c4 300x60: block 0,0 97.7x60 | block 97.7,0 195.3x60 | block 293,0 7x60
c5 300x60: block 292.2,0 7.8x60 | block 254.9,0 30.3x60 | block 285.2,0 7x60
c6 300x60: block 0,0 100x60 | block 100,0 200x60
c7 300x60: block 0,0 300x16 | block 0,16 300x44
c8 300x60: block 0,0 7.8x60 | block 7.8,0 50x60
c9 300x60: inline 0,0 7.8x16 | block 7.8,0 32.7x60 | inline 40.5,0 7.8x16
c10 300x60: block 0,0 3.9x60 | block 0,0 22.6x16 | inline-block 3.9,0 20x16`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// TestNoscript: with scripting disabled <noscript> content parses as
// markup and renders, its style sheets apply, and (scripting: none)
// matches; with scripting enabled it is raw text and hidden.
func TestNoscript(t *testing.T) {
	const page = `<!DOCTYPE html><style>@media (scripting: none) { #m { height: 30px } } @media (scripting: enabled) { #m { height: 60px } }</style>
<p id=m>media</p><noscript><style>#a { display: none }</style><p id=n style="height: 40px">no script</p></noscript>
<div id=a style="height: 50px">A</div><span>in <noscript id=ns>inline</noscript> text</span>`
	const probe = `[document.getElementById("m").offsetHeight, document.getElementById("a").offsetHeight,
		document.getElementById("n") ? document.getElementById("n").offsetHeight : "-", getComputedStyle(ns).display,
		document.querySelector("noscript").firstElementChild ? "elements" : "text", ns.innerHTML].join(" ")`
	for _, tc := range []struct {
		scripts bool
		want    string
	}{
		{true, "60 50 - none text inline"},
		{false, "30 0 40 inline elements inline"},
	} {
		_, p := newTestPage(t)
		p.SetScriptsEnabled(tc.scripts)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := p.SetContent(ctx, page); err != nil {
			t.Fatal(err)
		}
		cancel()
		if got := eval(t, p, probe); got != tc.want {
			t.Errorf("scripts %v: %s, want %s", tc.scripts, got, tc.want)
		}
	}
}

// TestSelectSizes: Mac Chrome's drop-down and list box sizes, its locked
// menu list line height, and appearance: none (amazon.com's search
// scope). Chrome's values.
func TestSelectSizes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>select { font: 14px Arial }</style>
<select id=a><option>xxxx</select><select id=b style="line-height:35px"><option>xxxx</select><select id=c style="appearance:none"><option>xxxx</select><select id=d style="appearance:none;line-height:35px"><option>xxxx</select><select id=e style="appearance:none;line-height:35px;padding:3px"><option>xxxx</select><select id=f style="border:1px solid;line-height:35px"><option>xxxx</select><select id=g multiple style="line-height:35px"><option>xxxx<option>y</select><select id=h size=3><option>xxxx</select>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[..."abcdefgh"].map(i => { const e = document.getElementById(i); const r = e.getBoundingClientRect();
		return i + " " + r.width + "x" + r.height + " " + getComputedStyle(e).lineHeight + "/" + getComputedStyle(e.options[0]).lineHeight }).join("; ")`)
	want := "a 46x20 normal/normal; b 46x20 normal/normal; c 30x18 normal/normal; d 30x37 35px/35px; e 36x43 35px/35px; " +
		"f 46x20 normal/normal; g 34x73.1875 35px/normal; h 34x55.390625 normal/normal"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := eval(t, p, `getComputedStyle(a).backgroundColor`); got != "rgb(255, 255, 255)" {
		t.Errorf("select background: %s", got)
	}
}

// TestPreservedSpaceWidths: preserved trailing spaces count in max-content
// widths (pre, pre-wrap, break-spaces), and in min-content ones when
// nothing wraps (pre) or after one space each (break-spaces); collapsible
// ones never (blick.ch's ticker items). Chrome's values.
func TestPreservedSpaceWidths(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{font:16px Arial}div>span{display:inline-block;background:#ddd}.m{width:min-content}</style>
<div><span id=a style="white-space:pre-wrap">abc   </span></div>
<div><span id=b style="white-space:pre">abc   </span></div>
<div><span id=c style="white-space:break-spaces">abc   </span></div>
<div><span id=d style="white-space:pre-line">abc   </span></div>
<div><span id=e>abc   </span></div>
<div><span id=f class=m style="white-space:pre-wrap">abc   de </span></div>
<div><span id=g class=m style="white-space:pre">abc   de </span></div>
<div><span id=h class=m style="white-space:break-spaces">abc   de </span></div>
<div><span id=i style="white-space:pre-wrap"><b>abc </b><i>de  </i></span></div>
<div style="display:flex;white-space:pre-wrap"><span id=j>Breaking +++ </span><span>x </span></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[..."abcdefghij"].map(i => i + "=" + document.getElementById(i).getBoundingClientRect().width).join(" ")`)
	if want := "a=39.140625 b=39.140625 c=39.140625 d=25.796875 e=25.796875 f=25.796875 g=61.375 h=30.25 i=58.703125 j=100.078125"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestTextBoxTrim: text-box-trim and text-box-edge on block containers
// (github.com's menus), the text-box shorthand's grammar and
// serialization, and ex and cap units from the font's metrics. Chrome's
// values (heights to 0.1px: Chrome rounds cap heights to 1/64px).
func TestTextBoxTrim(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}div{background:#cde;margin:4px 0}</style>
<div id=a style="text-box:trim-both cap alphabetic;line-height:24px">Hello</div>
<div id=b style="text-box:trim-both cap alphabetic">Hello</div>
<div id=c style="text-box:trim-start cap;line-height:30px">Hello</div>
<div id=d style="text-box:trim-end ex alphabetic;line-height:30px">Hello</div>
<div id=e style="text-box:trim-both ex alphabetic;line-height:20px;font-size:30px">Two<br>lines</div>
<div id=f style="text-box-trim:trim-both;line-height:40px">text edges</div>
<div id=g style="text-box:trim-both cap alphabetic;line-height:24px;padding:5px">pad</div>
<div style="display:flex;align-items:center;gap:4px;line-height:20px"><span id=h style="display:block;text-box:trim-both cap alphabetic">Flex item</span><i>x</i></div>
<div id=i style="text-box:normal">n</div>

<div style="font:100px Arial"><i id=a1 style="display:block;width:10ex"></i><i id=a2 style="display:block;width:10cap"></i></div>
<div style="font:bold 100px Arial"><i id=a3 style="display:block;width:10ex"></i><i id=a4 style="display:block;width:10cap"></i></div>
<div style="font:100px 'Times New Roman'"><i id=t1 style="display:block;width:10ex"></i><i id=t2 style="display:block;width:10cap"></i></div>
<div style="font:100px 'Courier New'"><i id=c1 style="display:block;width:10ex"></i><i id=c2 style="display:block;width:10cap"></i></div>
<div style="font:100px sans-serif"><i id=s1 style="display:block;width:10ex"></i><i id=s2 style="display:block;width:10cap"></i></div>
<div style="font:100px Helvetica"><i id=h1 style="display:block;width:10ex"></i><i id=h2 style="display:block;width:10cap"></i></div>
<div style="font:100px serif"><i id=r1 style="display:block;width:10ex"></i><i id=r2 style="display:block;width:10cap"></i></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[..."abcdefghi"].map(i => Math.round(document.getElementById(i).getBoundingClientRect().height * 10) / 10).join(" ")`)
	if want := "11.5 11.5 30 20 35.6 17 21.5 11.5 18"; got != want {
		t.Errorf("heights: %s, want %s", got, want)
	}
	got = eval(t, p, `(() => { const d = document.createElement("div"); const out = [];
		for (const v of ["cap", "text", "auto", "cap text", "cap alphabetic", "text text", "ideographic"])
			out.push(CSS.supports("text-box-edge", v) ? (d.style.cssText = "text-box-edge:" + v, d.style.textBoxEdge) : "X");
		for (const v of ["trim-start cap", "trim-both", "cap alphabetic trim-end", "trim-both text", "none", "normal", "trim-end auto", "auto"])
			out.push(CSS.supports("text-box", v) ? (d.style.cssText = "text-box:" + v, d.style.textBox) : "X");
		return out.join(",") })()`)
	if want := "X,text,auto,cap text,cap alphabetic,text,X,X,trim-both,trim-end cap alphabetic,text,normal,normal,trim-end,trim-both"; got != want {
		t.Errorf("grammar: %s\nwant      %s", got, want)
	}
	got = eval(t, p, `["a1", "a2", "a3", "a4", "t1", "t2", "c1", "c2"].map(i => Math.round(document.getElementById(i).getBoundingClientRect().width)).join(" ")`)
	if want := "519 716 519 715 442 662 423 571"; got != want {
		t.Errorf("ex and cap: %s, want %s", got, want)
	}
}

// TestTablePercentColumns: an auto-layout table's percentage columns widen
// its max-content width and take their share first, the other columns
// interpolating between Chrome's guesses (amazon.com's footer).
// Chrome's widths, rounded.
func TestTablePercentColumns(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:14px Arial}.t{display:table;margin:0 auto 8px}.t>div{display:table-cell;padding:0 10px;background:#eee}.s{width:10%}table{margin-bottom:8px}td{background:#ddd}</style>
<div class=t id=t1 style="max-width:1000px"><div>Get to Know Us</div><div class=s></div><div>Make Money with Us and more words here</div><div class=s></div><div>Amazon Payment Products long text</div><div class=s></div><div>Let Us Help You</div></div>
<div class=t id=t2><div>short</div><div class=s></div><div>also short</div></div>
<table id=t3><tr><td style="width:30%">a</td><td>bb bb bb</td><td>c</td></tr></table>
<table id=t4 style="width:600px"><tr><td style="width:50%">a</td><td style="width:100px">b</td><td>c c c</td></tr></table>
<table id=t5 style="width:300px"><tr><td style="width:60%">a</td><td style="width:60%">b</td><td>longer text cell</td></tr></table>
<table id=t6><tr><td style="width:25%">x</td><td style="width:25%">y</td></tr></table>
<div style="width:400px"><table id=t7><tr><td style="width:20%">a</td><td>The quick brown fox jumps over the lazy dog again and again</td></tr></table></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `[...document.querySelectorAll("[id^=t]")].map(t => { const cells = t.tagName == "TABLE" ? [...t.rows[0].cells] : [...t.children];
		return t.id + " " + Math.round(t.getBoundingClientRect().width) + ": " + cells.map(c => Math.round(c.getBoundingClientRect().width)).join(" ") }).join("\n")`)
	want := `t1 1000: 110 100 256 100 224 100 111
t2 200: 70 20 110
t3 102: 28 57 9
t4 600: 296 102 194
t5 300: 150 101 41
t6 42: 18 18
t7 400: 79 315`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTablePercentageMinWidth(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
	table { border-spacing:0; width:300px } td { padding:0 }
	b { display:inline-block; width:100px } td:first-child b { width:25px }
	</style>
	<table><tr><td style="min-width:40%"><b></b></td><td><b></b></td></tr></table>
	<table><col style="width:10%; min-width:40%"><col>
		<tr><td><b></b></td><td><b></b></td></tr></table>
	<table style="table-layout:fixed"><tr><td style="min-width:40%"></td><td></td></tr></table>
	<table style="table-layout:fixed"><tr><td style="width:90%; max-width:20%; min-width:40%"></td><td></td></tr></table>`)
	got := eval(t, p, `Array.from(document.querySelectorAll('td:first-child'), e => e.offsetWidth).join()`)
	if got != "60,30,150,60" {
		t.Errorf("first column widths = %s, want 60,30,150,60", got)
	}
}

// TestButtonContentMargins: a block button lays out its content in its
// own formatting context, so its children's margins stay inside it
// (amazon.com's "Back to top"). Chrome's values.
func TestButtonContentMargins(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:14px Arial}button{border:0;padding:0;margin:0;font:inherit}</style>
<button id=a style="display:block;width:100%"><div style="padding:15px 0;line-height:19px;margin-bottom:40px;background:#ccc">Back to top</div></button>
<button id=b><div style="margin:10px 0">m</div></button>
<button id=c style="display:block"><div style="margin-top:12px">x</div></button>
<div id=d><button style="display:block"><div style="margin-top:12px">x</div></button></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `["a", "b", "c", "d"].map(i => { const r = document.getElementById(i).getBoundingClientRect(); return i + " " + r.y + " " + r.height }).join("; ")`)
	if want := "a 0 89; b 89 36; c 125 28; d 153 28"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// Icons that <use> a symbol of a separate, hidden sprite <svg> paint it
// (www.hermes.com's logo and header icons), sized by the <svg> when the
// <use> has no size.
func TestSVGSpriteUse(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0">
		<svg style="display:none"><symbol id="sq" viewBox="0 0 10 10"><rect width="10" height="10" fill="#ff0000"/></symbol></svg>
		<div style="width:100px;height:50px"><svg width="100%" height="100%" preserveAspectRatio="none"><use href="#sq"/></svg></div>`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// a square symbol, centred in the 100×50 box (meet)
	for _, pt := range [][2]int{{50, 25}, {30, 5}, {70, 45}} {
		if c := img.RGBAAt(pt[0], pt[1]); c != (color.RGBA{0xff, 0, 0, 0xff}) {
			t.Errorf("%v: %v, want red", pt, c)
		}
	}
	if c := img.RGBAAt(10, 25); c != (color.RGBA{0xff, 0xff, 0xff, 0xff}) {
		t.Errorf("left of the square: %v, want white", c)
	}

	// Paint inherits from the HTML around the <svg> (fill set on the icon's
	// wrapper), and a used symbol inherits from the <use>, not from where
	// the sprite is: currentColor is the <use>'s color, not the sprite's.
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0">
		<span id=w style="display:block;width:20px;height:20px;fill:#0000ff"><svg width=20 height=20><use href="#a"/></svg></span>
		<span id=c style="display:block;width:20px;height:20px;color:#00ff00"><svg width=20 height=20><use href="#b"/></svg></span>
		<div style="color:#ff0000;fill:#ff0000"><svg style="display:none">
		<symbol id="a" viewBox="0 0 10 10"><rect width="10" height="10"/></symbol>
		<symbol id="b" viewBox="0 0 10 10"><rect width="10" height="10" fill="currentColor"/></symbol></svg></div>`); err != nil {
		t.Fatal(err)
	}
	if img, err = p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	if c := img.RGBAAt(10, 10); c != (color.RGBA{0, 0, 0xff, 0xff}) {
		t.Errorf("fill from the wrapper: %v, want blue", c)
	}
	if c := img.RGBAAt(10, 30); c != (color.RGBA{0, 0xff, 0, 0xff}) {
		t.Errorf("currentColor from the <use>: %v, want green", c)
	}
}

// Multi-column containers (zalando.ch's footer lists are
// <ul style="columns:4 200px">): children balance into columns; positions
// are Chrome's. scout keeps each child whole, where Chrome may split one
// across columns.
func TestMultiColumn(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial} ul{margin:0;padding:0;list-style:none} li{line-height:20px}</style>
		<ul id=a style="columns:4 200px;width:1000px">`+strings.Repeat("<li>item</li>", 22)+`</ul>
		<div id=b style="column-count:3;column-gap:40px;width:900px">`+strings.Repeat(`<p style="margin:10px 0">p</p>`, 7)+`</div>
		<div id=c style="column-width:150px;width:700px">`+strings.Repeat("<div>x</div>", 9)+`</div>
		<div id=n style="column-count:1;width:300px"><div>one</div><div>two</div></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `['a', 'b', 'c', 'n'].map(id => { const c = document.getElementById(id), cr = c.getBoundingClientRect();
		return id + ' h=' + Math.round(cr.height) + ': ' + [...c.children].map(e => { const b = e.getBoundingClientRect(); return Math.round(b.left - cr.left) + ',' + Math.round(b.top - cr.top) }).join(' ') }).join('\n')`)
	want := "a h=120: 0,0 0,20 0,40 0,60 0,80 0,100 254,0 254,20 254,40 254,60 254,80 254,100 508,0 508,20 508,40 508,60 508,80 508,100 762,0 762,20 762,40 762,60\n" +
		"b h=74: 0,10 0,38 313,0 313,28 313,56 627,0 627,28\n" +
		"c h=54: 0,0 0,18 0,36 179,0 179,18 179,36 358,0 358,18 358,36\n" +
		"n h=36: 0,0 0,18"
	if got != want {
		t.Errorf("columns:\n%s\nwant\n%s", got, want)
	}
}

// object-position takes one to four values (hermes.com's hero is
// object-position: center; scout drew it from the left edge), and computes
// as Chrome writes it.
func TestObjectPosition(t *testing.T) {
	// a 40×10 image, red on the left half and blue on the right
	img := image.NewRGBA(image.Rect(0, 0, 40, 10))
	for x := 0; x < 40; x++ {
		for y := 0; y < 10; y++ {
			c := color.RGBA{0xff, 0, 0, 0xff}
			if x >= 20 {
				c = color.RGBA{0, 0, 0xff, 0xff}
			}
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	vals := []string{"center", "left", "right", "right 5px top 0", "bottom"}
	html := `<!DOCTYPE html><body style="margin:0">`
	for _, v := range vals {
		// cover scales it to 80×20 in a 20×20 box: 60px of it is cut off
		html += `<img src="` + src + `" style="display:block;width:20px;height:20px;object-fit:cover;object-position:` + v + `">`
	}
	if err := p.SetContent(ctx, html); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `[...document.images].map(i => getComputedStyle(i).objectPosition).join(' | ')`); got != "50% 50% | 0% 50% | 100% 50% | calc(100% - 5px) 0px | 50% 100%" {
		t.Errorf("computed object-position: %q", got)
	}
	shot, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	red, blue, white := color.RGBA{0xff, 0, 0, 0xff}, color.RGBA{0, 0, 0xff, 0xff}, color.RGBA{0xff, 0xff, 0xff, 0xff}
	// the two pixel columns sampled in each box, and the colors Chrome
	// shows there (5px from the right edge, the image has ended)
	for i, want := range [][2]color.RGBA{{red, blue}, {red, red}, {blue, blue}, {blue, white}, {red, blue}} {
		y := i*20 + 10
		if a, b := shot.RGBAAt(2, y), shot.RGBAAt(17, y); a != want[0] || b != want[1] {
			t.Errorf("object-position: %s: %v %v, want %v %v", vals[i], a, b, want[0], want[1])
		}
	}
}

// mask-image masks a box's background (chloe.com's icons are spans with a
// background color and mask-image: url(icon.svg); scout drew them as
// squares). Chrome's pixels for a circle, contained and centred, and a
// gradient.
func TestMaskImage(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	circle := `data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 10 10'%3E%3Ccircle cx='5' cy='5' r='5'/%3E%3C/svg%3E`
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>#c { mask-image: url("`+circle+`") }</style><body style="margin:0;background:#fff">
		<span id=c style="display:block;width:96px;height:48px;background-color:#c00;mask-size:contain;mask-repeat:no-repeat;mask-position:50%"></span>
		<span style="display:block;width:96px;height:48px;background-color:#000;mask-image:linear-gradient(to right, #000, transparent)"></span>`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	white, red := color.RGBA{0xff, 0xff, 0xff, 0xff}, color.RGBA{0xcc, 0, 0, 0xff}
	for _, c := range []struct {
		x, y int
		want color.RGBA
	}{{48, 24, red}, {30, 24, red}, {10, 24, white}, {88, 24, white}, {48, 2, red}, {28, 3, white}} {
		if got := img.RGBAAt(c.x, c.y); got != c.want {
			t.Errorf("circle mask at %d,%d: %v, want %v", c.x, c.y, got, c.want)
		}
	}
	// the gradient mask fades the black from left to right
	if l, r := img.RGBAAt(4, 72).R, img.RGBAAt(92, 72).R; l > 20 || r < 230 {
		t.Errorf("gradient mask: left %d, right %d", l, r)
	}
}

// Edge masks use positions measured back from the end of the gradient.
// Distributing these stops evenly fades the whole scrollport.
func TestGradientEdgeMask(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(160, 160)
	loadHTML(t, p, `<!doctype html><style>
body { margin: 0; background: white }
div { width: 120px; height: 120px; background: black; --fade: 20px;
      mask-image: linear-gradient(black calc(100% - var(--fade)),
          #0008 calc(100% - var(--fade) * .5), transparent) }
aside { width: 120px; height: 20px; font-size: 10px;
        background: linear-gradient(to right, black 0 calc(100% - 2em), white calc(100% - 2em)) }
footer { width: 120px; height: 20px;
         background: linear-gradient(to right, black calc(0% - 20px), white min(50%, 20px)) }
</style><div></div><aside></aside><footer></footer>`)
	for _, scale := range []int{1, 2} {
		p.SetDeviceScaleFactor(float64(scale))
		img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: float64(scale)})
		if err != nil {
			t.Fatal(err)
		}
		for _, pt := range [][4]int{{50, 95, 0, 0}, {50, 110, 115, 145}, {50, 119, 235, 255},
			{99, 130, 0, 0}, {101, 130, 255, 255}, {0, 150, 126, 134}, {20, 150, 255, 255}} {
			if r := int(img.RGBAAt(pt[0]*scale, pt[1]*scale).R); r < pt[2] || r > pt[3] {
				t.Errorf("scale %d at (%d,%d): red %d, want %d..%d", scale, pt[0], pt[1], r, pt[2], pt[3])
			}
		}
	}
}

// currentColor, both alone and inside color-mix(), is the element's
// color. A floating header needs an opaque start over scrolling content.
func TestGradientCurrentColor(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(180, 100)
	loadHTML(t, p, `<!doctype html><style>
body { margin:0; background: white }
header { width: 80px; height: 80px; float: left; color: black;
  background-image: linear-gradient(currentColor 24%, color-mix(in oklab, currentColor 95%, transparent) 38%,
      color-mix(in oklab, currentColor 75%, transparent) 52%, transparent) }
aside { float: left; color: white; background: black }
aside header { color: inherit }
</style><header></header><aside><header></header></aside>`)
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, pt := range [][2]int{{5, 0}, {30, 13}, {41, 64}, {79, 252}} {
		for _, x := range []int{20, 100} {
			want := pt[1]
			if x == 100 {
				want = 255 - want
			}
			if got := int(img.RGBAAt(x, pt[0]).R); got < want-3 || got > want+3 {
				t.Errorf("gradient at %d,%d: red %d, want about %d", x, pt[0], got, want)
			}
		}
	}
}

// filter's color functions apply to images (chloe.com whitens its black
// logo with filter: invert(1) brightness(2)); values are Chrome's.
func TestImageFilter(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = []uint8{200, 100, 50, 255}[i%4]
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	filters := []string{"invert(1)", "invert(1) brightness(2)", "grayscale(1)", "sepia(100%)", "brightness(0.5)", "opacity(.5)", "hue-rotate(180deg)", "contrast(2)"}
	html := `<!DOCTYPE html><body style="margin:0;background:#fff">`
	for _, f := range filters {
		html += `<img src="` + src + `" style="display:block;width:4px;height:4px;filter:` + f + `">`
	}
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, html); err != nil {
		t.Fatal(err)
	}
	shot, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := [][3]uint8{{55, 155, 205}, {110, 255, 255}, {118, 118, 118}, {165, 147, 114}, {100, 50, 25}, {228, 178, 152}, {35, 135, 185}, {255, 73, 0}}
	for i, w := range want {
		c := shot.RGBAAt(2, i*4+2)
		if d := max(absDiff(c.R, w[0]), absDiff(c.G, w[1]), absDiff(c.B, w[2])); d > 2 {
			t.Errorf("filter: %s: %v, want %v", filters[i], c, w)
		}
	}
}

func absDiff(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

// TestGridTemplateAreasDots checks grid-template-areas strings whose cells
// are separated by "." without spaces, as minified CSS writes them
// (learn.microsoft.com): "menu.main.aside" is five cells in Chrome.
func TestGridTemplateAreasDots(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<!doctype html><style>
body { margin: 0; width: 1000px; display: grid; grid-template-columns: 100px 10px 1fr 10px 100px;
  grid-template-areas: "header header header header header" "menu.main.aside" }
#h { grid-area: header; height: 10px } #m { grid-area: menu } #c { grid-area: main } #a { grid-area: aside }
</style><div id=h></div><div id=m>m</div><div id=c>c</div><div id=a>a</div>`)
	if err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`getComputedStyle(document.body).gridTemplateAreas`, `"header header header header header" "menu . main . aside"`},
		{`[m, c, a].map(e => { const r = e.getBoundingClientRect(); return r.x + ':' + r.width }).join(' ')`, "0:100 110:780 900:100"},
		{`document.documentElement.scrollWidth === innerWidth`, "true"},
	})
}

// TestGridTemplateShorthand checks the grid-template and grid shorthands,
// with var() too (learn.microsoft.com lays its page out with them).
func TestGridTemplateShorthand(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<!doctype html><style>
div { display: grid; width: 600px; --w: 100px }
#a { grid-template: auto / var(--w) minmax(0, 1fr) }
#b { grid-template: [top] "x y" 30px [mid] "z w" 40px [bottom] / 1fr 2fr }
#c { grid-template: "header"minmax(auto,max-content)"hero"/minmax(0,1fr) }
#d { grid: auto-flow dense 25px / 200px 1fr }
#e { grid: 50px / auto-flow 60px }
#f { grid-template: none }
</style><div id=a><i>1</i><i>2</i></div><div id=b><i>1</i><i>2</i><i>3</i><i>4</i></div><div id=c><i>1</i></div>
<div id=d><i>1</i><i>2</i><i>3</i></div><div id=e><i>1</i><i>2</i></div><div id=f></div>`)
	if err != nil {
		t.Fatal(err)
	}
	cs := func(id, prop string) string { return `getComputedStyle(` + id + `).` + prop }
	expectEval(t, p, [][2]string{
		{cs("a", "gridTemplateColumns"), "100px 500px"},
		{cs("b", "gridTemplateColumns") + " + ' | ' + " + cs("b", "gridTemplateRows") + " + ' | ' + " + cs("b", "gridTemplateAreas"),
			`200px 400px | [top] 30px [mid] 40px [bottom] | "x y" "z w"`},
		{cs("c", "gridTemplateColumns") + " + ' | ' + " + cs("c", "gridTemplateAreas"), `600px | "header" "hero"`},
		{cs("d", "gridAutoFlow") + " + ' | ' + " + cs("d", "gridAutoRows") + " + ' | ' + " + cs("d", "gridTemplateColumns"), "dense | 25px | 200px 400px"},
		{cs("e", "gridAutoFlow") + " + ' | ' + " + cs("e", "gridAutoColumns") + " + ' | ' + " + cs("e", "gridTemplateRows"), "column | 60px | 50px"},
		{cs("f", "gridTemplateAreas") + " + ' | ' + " + cs("f", "gridTemplateColumns"), "none | none"},
	})
}

// TestMaskShorthand checks that the mask shorthand (and -webkit-mask) sets
// the mask longhands as in Chrome: icons drawn as mask: url(...)
// no-repeat center / contain (cnn.com, lemonde.fr) need mask-image.
func TestMaskShorthand(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.SetContent(ctx, `<div id=a style="mask: url(https://a.test/x.svg) no-repeat center / contain; width:10px;height:10px"></div>`+
		`<div id=b style="-webkit-mask: linear-gradient(red, transparent) 0 0 / 10px 20px repeat-x content-box padding-box subtract alpha"></div>`+
		`<div id=c style="mask: url(x.svg) red"></div>`)
	if err != nil {
		t.Fatal(err)
	}
	q := func(id string) string {
		return `(() => { const e = document.getElementById('` + id + `'), s = getComputedStyle(e);
  return ['mask-image', 'mask-position', 'mask-size', 'mask-repeat', 'mask-origin', 'mask-clip', 'mask-composite', 'mask-mode']
    .map(k => s.getPropertyValue(k)).join('; ') + ' | ' + e.style.maskImage })()`
	}
	expectEval(t, p, [][2]string{
		{q("a"), `url("https://a.test/x.svg"); 50% 50%; contain; no-repeat; border-box; border-box; add; match-source | url("https://a.test/x.svg")`},
		{q("b"), `linear-gradient(rgb(255, 0, 0), rgba(0, 0, 0, 0)); 0px 0px; 10px 20px; repeat-x; content-box; padding-box; subtract; alpha | linear-gradient(red, transparent)`},
		{q("c"), `none; 0% 0%; auto; repeat; border-box; border-box; add; match-source | `},
	})
}

// TestLegacyBreaksAndSVGNumbers checks -webkit-column-break-* (Chrome's
// shorthands of break-*) and SVG's unitless stroke-width and
// stroke-dashoffset, with Chrome's values.
func TestLegacyBreaksAndSVGNumbers(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => { const out = [];
  for (const v of ['-webkit-column-break-inside: avoid', '-webkit-column-break-before: always', '-webkit-column-break-after: avoid', '-webkit-column-break-after: left',
                   'stroke-width: 2', 'stroke-dashoffset: 5', 'stroke-width: 1.5em']) {
    const d = document.createElement('div'); d.style.cssText = v; document.body.append(d);
    out.push(d.style.cssText + ' ' + ['break-inside', 'break-before', 'break-after', 'stroke-width', 'stroke-dashoffset'].map(k => getComputedStyle(d).getPropertyValue(k)).join(','));
  }
  return out.join('\n'); })()`, `break-inside: avoid; avoid,auto,auto,1px,0px
break-before: column; auto,column,auto,1px,0px
break-after: avoid; auto,auto,avoid,1px,0px
 auto,auto,auto,1px,0px
stroke-width: 2; auto,auto,auto,2px,0px
stroke-dashoffset: 5; auto,auto,auto,1px,5px
stroke-width: 1.5em; auto,auto,auto,24px,0px`}})
}

// TestChromeUAStyles checks user-agent styles and number serialization
// against Chrome: inputs (not checkboxes, radios, ranges or images) clip
// their overflow whatever the page says (an !important UA rule), SVG text
// does not wrap, and numbers keep six significant digits.
func TestChromeUAStyles(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  document.body.innerHTML = '<style>input { overflow: visible }</style><input id=i><input type=checkbox id=c><input type=range id=r>' +
    '<svg><text id=x>hi</text></svg><div id=d style="flex-basis: 66.666667%; width: 33.3333333%"></div>';
  const s = (id) => getComputedStyle(document.getElementById(id));
  return [s('i').overflowX, s('c').overflowX, s('r').overflowX, s('x').whiteSpace, d.style.flexBasis, d.style.width].join(' ');
})()`, "clip visible visible nowrap 66.6667% 33.3333%"}})
}

// TestBackgroundPositionLayers checks background-position with one
// position per layer (Bootstrap's validated .form-select draws two icons
// with right 0.75rem center, center right 2.25rem), as Chrome computes it.
func TestBackgroundPositionLayers(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => { const out = [];
  for (const v of ['background-image: url(a.png), url(b.png); background-position: right 0.75rem center, center right 2.25rem',
                   'background-image: url(a.png), url(b.png); background-position: 0 0, 100% 0', 'background-position: center bottom 10px', 'background-position: center center 5px']) {
    const d = document.createElement('div'); d.style.cssText = v; document.body.append(d);
    out.push(getComputedStyle(d).backgroundPosition);
  }
  return out.join(' | '); })()`, "calc(100% - 12px) 50%, calc(100% - 36px) 50% | 0px 0px, 100% 0px | 50% calc(100% - 10px) | 0% 0%"}})
}
