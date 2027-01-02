package browser

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fontSite serves pages and fonts and records the font requests.
type fontSite struct {
	mu    sync.Mutex
	files map[string]siteFile
	reqs  []*http.Request
}

type siteFile struct {
	typ  string
	body []byte
	hdr  map[string]string
}

func (s *fontSite) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	f, ok := s.files[r.URL.Host+r.URL.Path]
	if strings.HasSuffix(r.URL.Path, ".ttf") || strings.HasSuffix(r.URL.Path, ".woff2") {
		s.reqs = append(s.reqs, r)
	}
	s.mu.Unlock()
	if !ok {
		return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	}
	h := http.Header{"Content-Type": {f.typ}}
	for k, v := range f.hdr {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(f.body)), Request: r}, nil
}

func (s *fontSite) fontRequests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.reqs...)
}

// testFont returns an embedded font's TrueType data.
func testFont(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../layout/font/fonts/" + name + ".ttf.gz")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newFontSite(t *testing.T, page string) *fontSite {
	mono := testFont(t, "LiberationMono-Regular")
	return &fontSite{files: map[string]siteFile{
		"a.test/index.html": {typ: "text/html", body: []byte(page)},
		"a.test/mono.ttf":   {typ: "font/ttf", body: mono},
		"b.test/cors.ttf":   {typ: "font/ttf", body: mono, hdr: map[string]string{"Access-Control-Allow-Origin": "*"}},
		"b.test/nocors.ttf": {typ: "font/ttf", body: mono},
	}}
}

func fontNavigate(t *testing.T, opts Options, site *fontSite) *Page {
	t.Helper()
	opts.Transport = site
	b := New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://a.test/index.html"); err != nil {
		t.Fatal(err)
	}
	return p
}

const fontPage = `<!doctype html>
<style>
@font-face { font-family: "Web Fixed"; src: url(missing.woff2) format("woff2"), url(mono.ttf) format("truetype"); }
@font-face { font-family: Cross; src: url(https://b.test/cors.ttf); }
@font-face { font-family: NoCors; src: url(https://b.test/nocors.ttf); }
@font-face { font-family: Caps; src: url(mono.ttf); unicode-range: U+41-5A; }
@font-face { font-family: Unused; src: url(unused.ttf); }
body { font: 20px Arial; margin: 0 }
span { white-space: pre }
</style>
<span id=a style="font-family: 'Web Fixed', sans-serif">iiiiiiiiii</span><br>
<span id=b style="font-family: Cross">iiiiiiiiii</span><br>
<span id=c style="font-family: NoCors">iiiiiiiiii</span><br>
<span id=d style="font-family: Caps">IIIIIiiiii</span><br>
<span id=e>iiiiiiiiii</span>
`

// widths returns the widths of the spans a through e.
func fontWidths(t *testing.T, p *Page) string {
	t.Helper()
	return eval(t, p, `['a','b','c','d','e'].map(id => document.getElementById(id).getBoundingClientRect().width).join(' ')`)
}

// TestWebFontsPainting loads the fonts of @font-face rules when a
// screenshot paints the page: until then text measures in the embedded
// fallback fonts.
func TestWebFontsPainting(t *testing.T) {
	site := newFontSite(t, fontPage)
	p := fontNavigate(t, Options{}, site)
	// Arial's i is 0.222 em, Liberation Mono's 0.6 (1229/2048: Chrome
	// rounds the width up to the layout unit, 120.03125)
	const sans, mono = "44.4375", "120.03125"
	// (Caps: Arial's I is 0.278 em)
	if got, want := fontWidths(t, p), strings.Join([]string{sans, sans, sans, "50", sans}, " "); got != want {
		t.Errorf("before painting: %s, want %s", got, want)
	}
	if n := len(site.fontRequests()); n != 0 {
		t.Errorf("%d font requests before painting", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	// NoCors: blocked. Caps: its five capitals in mono, its five i in
	// the fallback, the default serif (its i is 0.278 em)
	if got, want := fontWidths(t, p), strings.Join([]string{mono, mono, "55.578125", "87.796875", sans}, " "); got != want {
		t.Errorf("after painting: %s, want %s", got, want)
	}
	var paths []string
	for _, r := range site.fontRequests() {
		paths = append(paths, r.URL.Host+r.URL.Path)
		if r.Header.Get("Sec-Fetch-Dest") != "font" || r.Header.Get("Sec-Fetch-Mode") != "cors" {
			t.Errorf("%s: Sec-Fetch-Dest %q, Sec-Fetch-Mode %q", r.URL, r.Header.Get("Sec-Fetch-Dest"), r.Header.Get("Sec-Fetch-Mode"))
		}
		if o := r.Header.Get("Origin"); o != "https://a.test" {
			t.Errorf("%s: Origin %q", r.URL, o)
		}
	}
	// each file once (mono.ttf serves two families), none for Unused
	if got := strings.Join(paths, " "); got != "a.test/missing.woff2 a.test/mono.ttf b.test/cors.ttf b.test/nocors.ttf" &&
		!sameWords(got, "a.test/missing.woff2 a.test/mono.ttf b.test/cors.ttf b.test/nocors.ttf") {
		t.Errorf("requests: %s", got)
	}
}

func sameWords(a, b string) bool {
	x, y := strings.Fields(a), strings.Fields(b)
	if len(x) != len(y) {
		return false
	}
	seen := map[string]int{}
	for _, w := range x {
		seen[w]++
	}
	for _, w := range y {
		if seen[w]--; seen[w] < 0 {
			return false
		}
	}
	return true
}

// TestWebFontsEager loads fonts as layout asks for them with LoadFonts:
// the load event waits for them.
func TestWebFontsEager(t *testing.T) {
	site := newFontSite(t, fontPage+`<script>
document.body.offsetWidth; // (a layout before load asks for the fonts)
const widths = () => ['a','b','c','d','e'].map(id => document.getElementById(id).getBoundingClientRect().width).join(' ');
window.onload = () => { window.atLoad = widths(); };
</script>`)
	p := fontNavigate(t, Options{LoadFonts: true}, site)
	deadline := time.Now().Add(5 * time.Second)
	for eval(t, p, `String(window.atLoad)`) == "undefined" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// (Caps' lower case falls back to the default serif, as in Chrome: no
	// family follows it)
	if got, want := eval(t, p, `window.atLoad`), "120.03125 120.03125 55.578125 87.796875 44.4375"; got != want {
		t.Errorf("widths at load: %s, want %s", got, want)
	}
}

// Both faces use the same glyphs. Hide GPOS in the second face so the
// shaper uses the legacy kern table. A space and an A share the pair
// adjustment in that face, changing min-content and the final wrapping.
func TestMinContentLegacyKerning(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
		@font-face {font-family: Modern; src:url(modern.ttf)}
		@font-face {font-family: Legacy; src:url(legacy.ttf)}
		div {font:32px/40px Modern; width:min-content; overflow-wrap:break-word}
		.old {font-family:Legacy}
	</style>
	<div>x Apple</div><div class=old>x Apple</div><div class=old>TextA x</div>
	<script>
		window.R = {};
		document.body.offsetWidth;
		document.fonts.ready.then(() => R.done = true);
	</script>`)
	data := testFont(t, "LiberationSans-Regular")
	legacy := bytes.Replace(data, []byte("GPOS"), []byte("GPOT"), 1)
	site.files["a.test/modern.ttf"] = siteFile{typ: "font/ttf", body: data}
	site.files["a.test/legacy.ttf"] = siteFile{typ: "font/ttf", body: legacy}
	p := openDone(t, Options{LoadFonts: true, Transport: site}, "https://a.test/index.html")
	got := eval(t, p, `Array.from(document.querySelectorAll('div'), el => {
		const r = el.getBoundingClientRect();
		return [Math.round(r.width * 10), r.height];
	}).join()`)
	if got != "818,80,810,120,792,80" {
		t.Errorf("min-content widths in tenths of a pixel and heights = %s", got)
	}
}

func TestFontFaceDescriptors(t *testing.T) {
	_, p := newTestPage(t)
	// unicode-range keeps its ranges (css-syntax-3 §7.1) and serializes
	// as Chrome does
	if got := eval(t, p, `(() => {
		const s = document.createElement('style');
		s.textContent = '@font-face { font-family: X; src: url(a.ttf); unicode-range: U+41-5A, u+0000-00ff, U+4??, U+1F600; }' +
			'@font-face { font-family: Y; src: url(a.ttf); unicode-range: U+5A-41; }';
		document.head.append(s);
		return [...s.sheet.cssRules].map(r => r.cssText).join(' ');
	})()`); got != `@font-face { font-family: X; src: url("a.ttf"); unicode-range: U+41-5A, U+0-FF, U+400-4FF, U+1F600; } @font-face { font-family: Y; src: url("a.ttf"); }` {
		t.Errorf("cssText: %s", got)
	}
	base, _ := url.Parse("https://a.test/css/site.css")
	var srcs []string
	for _, s := range parseFontSrc(`local("Inter Regular"), url(a.eot) format("embedded-opentype"), url(b.woff2) format("woff2"),
		url("c.ttf") format(truetype) tech(variations), url(d.ttf) tech(color-COLRv1), url(g.ttf) tech(color-SVG), url(e.svg#f) format("svg"), url(/f.woff)`, base) {
		switch {
		case s.url == nil:
			srcs = append(srcs, "local")
		case fontFormatOK(s.format):
			srcs = append(srcs, s.url.String())
		}
	}
	// (local() sources and unknown formats are passed over when loading;
	// a technology scout lacks drops the source)
	if got := strings.Join(srcs, " "); got != "local https://a.test/css/b.woff2 https://a.test/css/c.ttf https://a.test/css/d.ttf https://a.test/f.woff" {
		t.Errorf("src: %s", got)
	}
}

// TestFontMatching follows css-fonts-4 §5.2's order of stretches, styles
// and weights.
func TestFontMatching(t *testing.T) {
	face := func(name string, w0, w1 int, style int, stretch float64) *webFace {
		return &webFace{family: name, wmin: w0, wmax: w1, style: style, stretch: [2]float64{stretch, stretch}}
	}
	light, regular, bold, black := face("light", 300, 300, styleNormal, 100), face("regular", 400, 400, styleNormal, 100),
		face("bold", 700, 700, styleNormal, 100), face("black", 900, 900, styleNormal, 100)
	italic, variable := face("italic", 400, 400, styleItalic, 100), face("variable", 100, 900, styleNormal, 100)
	narrow, wide := face("narrow", 400, 400, styleNormal, 75), face("wide", 400, 400, styleNormal, 125)
	fixed := []*webFace{light, regular, bold, black, italic}
	for _, tc := range []struct {
		faces   []*webFace
		weight  int
		style   int
		stretch float64
		want    string
	}{
		{fixed, 400, styleNormal, 100, "regular"},
		{fixed, 500, styleNormal, 100, "regular"}, // 400–500: lighter before heavier
		{fixed, 450, styleNormal, 100, "regular"},
		{fixed, 600, styleNormal, 100, "bold"}, // over 500: heavier first
		{fixed, 800, styleNormal, 100, "black"},
		{fixed, 950, styleNormal, 100, "black"},
		{fixed, 350, styleNormal, 100, "light"}, // under 400: lighter first
		{fixed, 200, styleNormal, 100, "light"},
		{fixed, 700, styleItalic, 100, "italic"}, // the style before the weight
		{fixed, 400, styleOblique, 100, "italic"},
		{[]*webFace{light, bold}, 450, styleNormal, 100, "light"},
		{[]*webFace{bold, black}, 400, styleNormal, 100, "bold"},
		{[]*webFace{light, variable}, 650, styleNormal, 100, "variable"},
		{[]*webFace{regular}, 700, styleItalic, 100, "regular"},
		{[]*webFace{narrow, wide, bold}, 400, styleNormal, 100, "bold"}, // the stretch before the weight
		{[]*webFace{narrow, wide}, 100, styleNormal, 90, "narrow"},      // narrower first at 100% and below
		{[]*webFace{narrow, wide}, 400, styleNormal, 110, "wide"},       // wider first above
	} {
		wf := &webFonts{}
		for _, f := range tc.faces {
			g := *f
			g.family = "f"
			wf.css = append(wf.css, &g)
		}
		var got []string
		for _, f := range wf.match("F", tc.weight, tc.style, tc.stretch) {
			for _, o := range tc.faces {
				if o.wmin == f.wmin && o.wmax == f.wmax && o.style == f.style && o.stretch == f.stretch {
					got = append(got, o.family)
				}
			}
		}
		if strings.Join(got, ",") != tc.want {
			t.Errorf("weight %v style %d stretch %v: %v, want %s", tc.weight, tc.style, tc.stretch, got, tc.want)
		}
	}
}

// TestFontSynthesis slants and emboldens faces that lack the style or
// weight, unless font-synthesis says not to.
func TestFontSynthesis(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
@font-face { font-family: W; src: url(mono.ttf); }
@font-face { font-family: W; src: url(mono.ttf); font-weight: 600 900; }
</style><p style="font-family: W">x</p>`)
	p := fontNavigate(t, Options{}, site)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		for _, tc := range []struct {
			weight        int
			style, synth  string
			bold, oblique bool
		}{
			{400, "normal", "", false, false},
			{700, "normal", "", false, false}, // the 600–900 face
			{400, "italic", "", false, true},
			{400, "oblique 10deg", "none", false, false},
			{700, "italic", "weight", false, false},
		} {
			f := c.webFont([]string{"W"}, "", tc.weight, tc.style, "100%", tc.synth, fontAxes{}, fontFeatures{})
			if f == nil {
				t.Fatalf("%+v: no web font", tc)
			}
			run := f.NewRun(16)
			g, _, _ := run.Glyph('x')
			if g.ID == 0 || g.Bold != tc.bold || g.Oblique != tc.oblique {
				t.Errorf("%+v: glyph %+v", tc, g)
			}
		}
	})
	site = newFontSite(t, `<!doctype html><style>
@font-face { font-family: R; src: url(mono.ttf); }
</style><p style="font-family: R">x</p>`)
	p = fontNavigate(t, Options{}, site)
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) {
		run := c.webFont([]string{"R"}, "", 700, "normal", "100%", "", fontAxes{}, fontFeatures{}).NewRun(16)
		if g, _, _ := run.Glyph('x'); !g.Bold {
			t.Errorf("bold not synthesized: %+v", g)
		}
	})
}

// TestWebFontsCompositor loads the fonts a compositor's frame lays out
// text in, and asks for a frame when they have loaded.
func TestWebFontsCompositor(t *testing.T) {
	site := newFontSite(t, fontPage)
	p := fontNavigate(t, Options{}, site)
	changed := make(chan struct{}, 8)
	cp := p.NewCompositor(func() { changed <- struct{}{} })
	if _, err := cp.Frame(CompositeOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no change after the fonts loaded")
	}
	f, err := cp.Frame(CompositeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !f.LayersChanged && len(f.Tiles) == 0 {
		t.Errorf("the frame after the fonts loaded painted nothing")
	}
	if got := fontWidths(t, p); !strings.HasPrefix(got, "120.03125 120.03125 ") {
		t.Errorf("widths after loading: %s", got)
	}
}

func TestGlyphTextFont(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
		@font-face {font-family:Glyph;src:url(mono.ttf)}
		body {margin:0; background:white}
		span {font:20px/1 Glyph,sans-serif; color:black}
	</style><span id=text>iiiiiiiiii</span>`)
	p := fontNavigate(t, Options{}, site)
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expect(t, p, "text.getBoundingClientRect().width", "120.03125")
	// A missing ligature would leave the entire word blank.
	for y := 0; y < 20; y++ {
		for x := 80; x < 120; x++ {
			if img.RGBAAt(x, y).R < 128 {
				return
			}
		}
	}
	t.Fatal("text missing from the end of the word")
}

// TestIconFonts paints icon fonts: a ligature (Material Icons' "home")
// and a private-use character, once the font has loaded.
func TestIconFonts(t *testing.T) {
	icons, err := os.ReadFile("../layout/font/testdata/icons/MaterialIcons-subset.ttf")
	if err != nil {
		t.Fatal(err)
	}
	site := newFontSite(t, `<!doctype html><style>
@font-face { font-family: 'Material Icons'; src: url(icons.ttf) format('truetype'); }
body { margin: 0; background: white }
span { font-family: 'Material Icons'; font-size: 48px; line-height: 1; position: absolute; top: 0; color: black }
#marker::before { content: "\e88a" }
</style><span id=marker style="left:300px">&#x200b;</span><span id=lig style="left: 0">home</span><span id=pua style="left: 100px">&#xe88a;</span><span id=none style="left: 200px">nosuchicon</span>`)
	site.files["a.test/icons.ttf"] = siteFile{typ: "font/ttf", body: icons}
	p := fontNavigate(t, Options{}, site)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ink := func(x0 int) int {
		n := 0
		for y := 0; y < 48; y++ {
			for x := x0; x < x0+48; x++ {
				if c := img.RGBAAt(x, y); c.R < 128 {
					n++
				}
			}
		}
		return n
	}
	// the house fills a good part of its 48px square; an unknown name
	// stays blank
	if a, b, c := ink(0), ink(100), ink(200); a < 300 || a != b || c != 0 {
		t.Errorf("ink: ligature %d, private use %d, unknown %d", a, b, c)
	}
	if got := eval(t, p, `['lig','pua','none','marker'].map(id => document.getElementById(id).getBoundingClientRect().width).join(' ')`); got != "48 48 48 48" {
		t.Errorf("widths: %s", got)
	}
}

// TestWebFontsRelayout lays out again only the text a font that loads
// sets: other elements keep their boxes.
func TestWebFontsRelayout(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
@font-face { font-family: Web; src: url(mono.ttf); }
body { font: 20px Arial; margin: 0 }
</style>
<div id=web style="font-family: Web, sans-serif; white-space: pre; width: max-content">iiiiiiiiii</div>
<div id=plain style="width: max-content">iiiiiiiiii</div>`)
	p := fontNavigate(t, Options{}, site)
	type boxes struct {
		web, plain any
		width      float64
	}
	measure := func() (b boxes) {
		_ = p.Do(func(c *Context) {
			web, _ := c.QuerySelector(c.doc, "#web")
			plain, _ := c.QuerySelector(c.doc, "#plain")
			b.web, b.plain = c.lyBox(web), c.lyBox(plain)
			b.width = c.box(web).w
		})
		return b
	}
	before := measure()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil { // (loads the font)
		t.Fatal(err)
	}
	after := measure()
	if after.width == before.width || after.web == before.web {
		t.Errorf("the web font's text: width %v, then %v", before.width, after.width)
	}
	if after.plain != before.plain {
		t.Error("an element in Arial was laid out anew when the web font loaded")
	}
}

// TestWebFontUnitsAndLocal resolves ch (and ex, cap) against a web font
// once it loads, and local() sources to the fonts the embedded faces
// stand in for.
func TestWebFontUnitsAndLocal(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
@font-face { font-family: Web; src: url(mono.ttf); }
@font-face { font-family: Loc; src: local("Courier New"), url(missing.ttf); }
body { font: 20px Arial; margin: 0 }
</style>
<div id=ch style="font-family: Web, Arial; width: 10ch">x</div>
<span id=loc style="font-family: Loc, Arial; white-space: pre">iiiiiiiiii</span>
<script>
window.before = document.getElementById('ch').getBoundingClientRect().width;
document.fonts.ready.then(() => {
  window.after = ['ch', 'loc'].map((id) => document.getElementById(id).getBoundingClientRect().width).join(' ');
});
</script>`)
	p := fontNavigate(t, Options{}, site)
	deadline := time.Now().Add(5 * time.Second)
	for eval(t, p, `String(window.after)`) == "undefined" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// Arial's 0 is 0.556 em, Liberation Mono's (Courier New's) 0.6
	if got := eval(t, p, `window.before`); got != "111.21875" {
		t.Errorf("10ch before the font loaded: %s, want Arial's 111.21875", got)
	}
	if got, want := eval(t, p, `window.after`), "120.015625 120.03125"; got != want {
		t.Errorf("10ch in the web font, and text in local(\"Courier New\"): %s, want %s", got, want)
	}
	for _, r := range site.fontRequests() {
		if strings.Contains(r.URL.Path, "missing") {
			t.Errorf("requested %s, past a local() source scout has", r.URL.Path)
		}
	}
}

// A font download changes lengths computed with its metrics, including
// those inherited from a style that has already computed the length.
func TestWebFontUnitsKept(t *testing.T) {
	site := newFontSite(t, `<!doctype html>
<style id=face>@font-face { font-family: Web; src: url(mono.ttf); }</style>
<style>
body { font: 20px Arial }
#parent { font-family: Web, Arial; width: 10ch }
#child { width: inherit }
#mixed { width: calc(10ch + 10vw) }
#fixed { width: 200px }
#view { width: 20vw }
</style>
<div id=parent><div id=child>x</div><div id=mixed>x</div></div>
<div id=fixed></div><div id=view></div>`)
	p := fontNavigate(t, Options{ViewportWidth: 800}, site)
	var fixed, view *cssElemStyle
	measure := func(want string) {
		t.Helper()
		const sizes = `["parent", "child", "mixed", "fixed", "view"].map(id => document.getElementById(id).offsetWidth).join()`
		if got := eval(t, p, sizes); got != want {
			t.Errorf("widths %s, want %s", got, want)
		}
		if err := p.Do(func(c *Context) {
			f := c.cssStyleOf(findByID(c.doc, "fixed"), "")
			v := c.cssStyleOf(findByID(c.doc, "view"), "")
			if fixed != nil && fixed != f {
				t.Error("an unrelated style was discarded")
			}
			if view != nil && view != v {
				t.Error("a viewport-dependent style was discarded after a font change")
			}
			fixed, view = f, v
		}); err != nil {
			t.Fatal(err)
		}
	}
	measure("111,111,191,200,160")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	measure("120,120,200,200,160")
	view = nil
	p.SetViewport(900, 600)
	measure("120,120,210,200,180")
	eval(t, p, `document.getElementById("face").remove()`)
	measure("111,111,201,200,180")
}

// The same source can supply several faces with distinct sizes and
// baselines. Only its own text scales, including on a canvas.
func TestFontFaceMetricOverrides(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
@font-face { font-family: Base; src: url(mono.ttf) }
@font-face { font-family: Small; src: url(mono.ttf); size-adjust: 50% }
@font-face { font-family: Altered; src: url(mono.ttf); size-adjust: 50%; ascent-override: 70%; descent-override: 20%; line-gap-override: 10% }
@font-face { font-family: Zero; src: url(mono.ttf); size-adjust: 0% }
div { font: 40px Base; width:max-content }
span { display:inline-block }
</style><div>Testing<span></span></div><div style="font:20px Base">Testing<span></span></div>
<div style="font-family:Small">Testing<span></span></div><div style="font-family:Altered">Testing<span></span></div>
<div style="font-family:Zero">Testing<span></span></div><canvas></canvas>`)
	p := fontNavigate(t, Options{}, site)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
		const c = document.querySelector('canvas').getContext('2d');
		const metrics = [...document.querySelectorAll('div')].map(el => {
			const r = el.getBoundingClientRect(), s = getComputedStyle(el);
			c.font = s.fontSize + ' ' + s.fontFamily;
			return [Math.round(r.width), Math.round(c.measureText('Testing').width), r.height, el.firstChild.nextSibling.getBoundingClientRect().y-r.y];
		});
		return [metrics[0].slice(0,2), String(metrics[1]) === String(metrics[2]), metrics[3], metrics[4]].join('/');
	})()`)
	if got != "168,168/true/84,84,20,15/0,0,0,0" {
		t.Fatalf("face metrics = %s", got)
	}
}

func TestNamedFontAlternates(t *testing.T) {
	data, err := os.ReadFile("../layout/font/testdata/ot/WorkSans-Subset.ttf")
	if err != nil {
		t.Fatal(err)
	}
	site := newFontSite(t, `<!doctype html><style>
	@font-face { font-family: Work; src: url(work.ttf) }
	@font-face { font-family: Other; src: url(work.ttf) }
	@font-feature-values "wOrK", Third { @styleset { Tall: 1; invalid: -1 } }
	@media (max-width: 5px) { @font-feature-values Work { @styleset { Tall: 2 } } }
	span {font:100px Work; font-variant-alternates:styleset(Tall)}
	</style>
	<span>g</span><span style="font-family:Other">g</span><span style="font-feature-settings:'ss01' 0">g</span>
	<span style="font-variant-alternates:styleset(tall)">g</span><span style="font-variant-alternates:styleset(invalid)">g</span>`)
	site.files["a.test/work.ttf"] = siteFile{typ: "font/ttf", body: data}
	p := fontNavigate(t, Options{}, site)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	const widths = `[...document.querySelectorAll("span")].map(el=>Math.round(el.getBoundingClientRect().width)).join(" ")`
	if got := eval(t, p, widths); got != "63 53 53 53 53" {
		t.Errorf("widths: %s", got)
	}
	if got := eval(t, p, `document.styleSheets[0].cssRules[2].fontFamily='Other';`+widths); got != "53 63 53 53 53" {
		t.Errorf("after changing family: %s", got)
	}
}

func TestSizeAdjustWithMetricOverrides(t *testing.T) {
	site := newFontSite(t, `<!doctype html><style>
		@font-face {font-family: Adjust; src: url(mono.ttf);
			ascent-override: 70%; descent-override: 20%; line-gap-override: 10% }
		div {font: 40px Adjust; width: max-content}
		#larger {font-size-adjust: ch-width 1}
		#smaller {font-size-adjust: ch-width .5}
		#control {font-size-adjust: from-font}
	</style><div id=larger>0</div><div id=smaller>0</div><div id=control>0</div><div>0</div>`)
	p := fontNavigate(t, Options{}, site)
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	const sizes = `[...document.querySelectorAll("div")].map(el =>
		[el.offsetWidth, el.offsetHeight, getComputedStyle(el).fontSize].join(",")).join("/")`
	if got := eval(t, p, sizes); got != "40,67,40px/20,33,40px/24,40,40px/24,40,40px" {
		t.Errorf("adjusted and unadjusted: %s", got)
	}
	if got := eval(t, p, `larger.style.fontSizeAdjust="none";`+sizes); got != "24,40,40px/20,33,40px/24,40,40px/24,40,40px" {
		t.Errorf("removed adjustment: %s", got)
	}
}

// An optional face that missed the first paint of its text may still
// load successfully. It must not change the widths already on screen.
func TestOptionalFontFirstPaint(t *testing.T) {
	const html = `<!doctype html><style>
 @font-face {font-family: Maybe; src:url(mono.ttf); font-display:optional}
 @font-face {font-family: Always; src:url(mono.ttf); font-display:swap}
 @font-face {font-family: Later; src:url(mono.ttf); font-display:optional}
 body{margin:0; font:20px Arial}
 </style>
 <script>document.fonts.add(new FontFace('Scripted','url(mono.ttf)',{display:'optional'}))</script>
 <span id=a style="font-family:Maybe,Arial">iiiiiiiiii</span>
 <span id=b style="font-family:Always,Arial">iiiiiiiiii</span>
 <span id=c>iiiiiiiiii</span>
 <span id=d style="font-family:Scripted,Arial">iiiiiiiiii</span>
 <span id=e style="font-family:Later,Arial;position:absolute;top:3000px">iiiiiiiiii</span>`
	for _, early := range []bool{false, true} {
		t.Run(map[bool]string{false: "late", true: "early"}[early], func(t *testing.T) {
			p := fontNavigate(t, Options{LoadFonts: early}, newFontSite(t, html))
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if early {
				// Complete the downloads after layout but before painting.
				var pending []<-chan struct{}
				if err := p.Do(func(c *Context) {
					c.layoutTree()
					pending = c.fontsPending()
				}); err != nil {
					t.Fatal(err)
				}
				waitFonts(ctx, pending)
			}
			cp := p.NewCompositor(nil)
			frame, err := cp.Frame(CompositeOptions{Live: true})
			if err != nil {
				t.Fatal(err)
			}
			cp.ReleaseFrame(frame)
			if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
				t.Fatal(err)
			}
			got := strings.Fields(fontWidths(t, p))
			if len(got) != 5 || got[1] == got[2] || got[4] != got[1] {
				t.Fatalf("swap, plain and previously offscreen widths: %v", got)
			}
			want := got[2]
			if early {
				want = got[1]
			}
			if got[0] != want || got[3] != want {
				t.Errorf("CSS and FontFace widths %s and %s, want %s (all widths %v)", got[0], got[3], want, got)
			}
			if s := eval(t, p, `Array.from(document.fonts, f => f.status).sort().join(' ')`); s != "loaded loaded loaded loaded" {
				t.Errorf("font status %s", s)
			}
		})
	}
}

// An idle set starts ready. Once loading, it remains pending until the
// document is loaded and layout has had a chance to start any other faces.
func TestFontReadyThroughLoad(t *testing.T) {
	site := newFontSite(t, `<!doctype html><script>
        window.log = [];
        const idle = document.fonts.ready;
        idle.then(() => log.push("idle " + document.readyState));
        onload = () => log.push("load");
    </script>
    <style>@font-face {font-family: Web; src: url(mono.ttf)}</style>
    <p style="font: 16px Web">test</p>
    <script>
        const pending = document.fonts.ready;
        pending.then(() => log.push("ready " + document.readyState));
    </script>`)
	p := fontNavigate(t, Options{}, site)
	waitEval(t, p, `log.join()`, "idle loading,load,ready complete")
	expect(t, p, `idle !== pending && pending === document.fonts.ready`, "true")
}
