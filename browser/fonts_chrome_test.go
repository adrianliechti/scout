package browser

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Element text in web fonts compared with Chrome 158 (ported from
// claude/epic-fermat-syy4tk).

// webFontSite serves page at / and the fonts scout embeds as web fonts
// (fonts maps a path to an embedded face, a .woff path is served as WOFF),
// recording the paths fetched.
type webFontSite struct {
	*httptest.Server
	mu      sync.Mutex
	fetched []string
}

func newWebFontSite(t *testing.T, page string, fonts map[string]string) *webFontSite {
	t.Helper()
	data := map[string][]byte{}
	for path, name := range fonts {
		b := fontFile(t, name)
		if strings.HasSuffix(path, ".woff") {
			b = woffEncode(b)
		}
		data[path] = b
	}
	s := &webFontSite{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, page)
			return
		}
		body, ok := data[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		s.fetched = append(s.fetched, r.URL.Path)
		s.mu.Unlock()
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *webFontSite) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.fetched)
}

// openDone navigates to url with opts and waits for its script to set
// R.done.
func openDone(t *testing.T, opts Options, url string) *Page {
	t.Helper()
	b := New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, url); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); eval(t, p, `!!(window.R && R.done)`) != "true"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the script did not finish: %s", eval(t, p, `JSON.stringify(window.R)`))
		}
	}
	return p
}

// Element text in web fonts: until a face loads, text falls back to the
// families after it; once it has, text is laid out in it again (kerned
// across spaces), per character among faces split by unicode-range,
// with the weight and style matched or synthesized. A face loads when
// text set in it is laid out, and document.fonts.ready waits for it.
// The widths and heights of getBoundingClientRect are Chrome 158's, which
// measured the same font files served as web fonts (Arial, Times New
// Roman and Courier New among them, as the faces scout embeds for them).
// LoadFonts loads faces as layout asks for them, as Chrome does.
func TestElementWebFonts(t *testing.T) {
	const page = `<!DOCTYPE html><meta charset=utf-8>
<style>
@font-face { font-family: Webby; src: url(missing.woff2) format("woff2"), url(mono.woff) format("woff"); }
@font-face { font-family: Kerny; src: url(sans.ttf); }
@font-face { font-family: Ranged; src: url(serif-r.ttf); unicode-range: U+0-7F; }
@font-face { font-family: Ranged; src: url(mono-r.ttf); unicode-range: U+80-24F; }
@font-face { font-family: Synth; src: url(serif-s.ttf); }
@font-face { font-family: Duo; src: url(sans-d.ttf); }
@font-face { font-family: Duo; font-weight: 700; src: url(serif-bold.ttf); }
@font-face { font-family: Unused; src: url(unused.ttf); }
@font-face { font-family: Roboto; src: url(serif-rb.ttf); }
@font-face { font-family: Late; src: url(serif-l.ttf); }
@font-face { font-family: Spaceless; src: url(mono-sp.ttf); unicode-range: U+41-5A; }
body { margin: 0; font: 16px Arial }
div { white-space: nowrap }
</style>
<div><span id=a style="font: 16px Webby, Arial">Hello, world!</span></div>
<div id=ablock style="font: 16px Webby, Arial; display: inline-block">Hello, world!</div>
<div><span id=k style="font: 32px Kerny, 'Courier New'">AVATAR Ta. Yo A Y LT 'A' Ty, W. Av</span></div>
<div><span id=r style="font: 16px Ranged, Arial">aé</span><span id=r2 style="font: 16px Ranged, Arial">Hello</span></div>
<div><span id=sb style="font: bold 16px Synth, Arial">Hello, world!</span><span id=si style="font: italic 16px Synth, Arial">Hello, world!</span></div>
<div><span id=d4 style="font: 300 16px Duo, Arial">Hello</span><span id=d6 style="font: 600 16px Duo, Arial">Hello</span></div>
<div id=u style="font: 16px Unused, Arial"></div>
<div><span id=rb style="font: 16px Roboto, 'Courier New'">Hello</span></div>
<div><span id=sp style="font: 16px Spaceless, 'Times New Roman'">AB CD ab</span></div>
<div id=wrap style="width: 100px; font: 16px Webby, Arial; white-space: normal">Hello world foo bar baz qux</div>
<div><span id=late style="font: 16px Arial">Hello, world!</span></div>
<div><span id=buffy style="font: 16px Buffy, 'Courier New'">Hello</span></div>
<script>
const R = window.R = {};
const box = (id) => { const r = document.getElementById(id).getBoundingClientRect(); return [r.width, r.height]; };
const ids = ['a', 'ablock', 'k', 'r', 'r2', 'sb', 'si', 'd4', 'd6', 'rb', 'sp', 'wrap'];
const all = () => Object.fromEntries(ids.map((id) => [id, box(id)]));
(async () => {
  R.checkBefore = document.fonts.check('16px Webby');
  R.before = all();
  R.statusBefore = document.fonts.status;
  late.style.fontFamily = 'Late, Arial';
  await document.fonts.ready;
  R.late = box('late');
  R.after = all();
  R.checkAfter = document.fonts.check('16px Webby');
  R.status = document.fonts.status;
  const buf = await (await fetch('serif-buf.ttf')).arrayBuffer();
  R.buffyBefore = box('buffy');
  document.fonts.add(new FontFace('Buffy', buf));
  R.buffy = box('buffy');
  R.done = true;
})().catch((e) => { R.error = String(e); R.done = true; });
</script>`
	site := newWebFontSite(t, page, map[string]string{
		"/mono.woff": "LiberationMono-Regular", "/mono-r.ttf": "LiberationMono-Regular", "/mono-sp.ttf": "LiberationMono-Regular",
		"/sans.ttf": "LiberationSans-Regular", "/sans-d.ttf": "LiberationSans-Regular",
		"/serif-r.ttf": "LiberationSerif-Regular", "/serif-s.ttf": "LiberationSerif-Regular", "/serif-rb.ttf": "LiberationSerif-Regular",
		"/serif-l.ttf": "LiberationSerif-Regular", "/serif-buf.ttf": "LiberationSerif-Regular", "/unused.ttf": "LiberationSerif-Regular",
		"/serif-bold.ttf": "LiberationSerif-Bold",
	})
	p := openDone(t, Options{LoadFonts: true}, site.URL)
	var r struct {
		Error                    string
		CheckBefore, CheckAfter  bool
		StatusBefore, Status     string
		Before, After            map[string][2]float64
		Late, BuffyBefore, Buffy [2]float64
	}
	jsonEval(t, p, `JSON.stringify(R)`, &r)
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	// Chrome 158: [width, height] before the fonts loaded and after
	want := map[string][2][2]float64{
		"a":      {{88.03125, 17}, {124.828125, 18}}, // Arial, then Courier New's metrics
		"ablock": {{88.03125, 18}, {124.828125, 18}}, // (an inline-block: shrink-to-fit, line-height normal)
		"k":      {{652.90625, 37}, {494.28125, 36}}, // kerned across spaces
		"r":      {{17.796875, 17}, {16.703125, 17}}, // a serif "a", a monospace "é"
		"r2":     {{36.46875, 17}, {35.546875, 17}},  // (only the serif face loads for it)
		"sb":     {{96, 17}, {86.203125, 17}},        // synthesized bold: regular advances
		"si":     {{88.03125, 17}, {86.203125, 17}},  // synthesized italic
		"d4":     {{36.46875, 17}, {36.46875, 17}},   // 300: the regular face
		"d6":     {{39.125, 17}, {36.4375, 17}},      // 600: the bold face
		"rb":     {{48.015625, 18}, {35.546875, 17}}, // a web font of a family scout knows
		"sp":     {{67.5625, 17}, {61.515625, 17}},   // a face without a space is not primary
		"wrap":   {{100, 54}, {100, 72}},             // three lines, then four
	}
	for id, w := range want {
		if got := r.Before[id]; !near(got[0], w[0][0]) || !near(got[1], w[0][1]) {
			t.Errorf("#%s before the fonts loaded: %v, want %v", id, got, w[0])
		}
		if got := r.After[id]; !near(got[0], w[1][0]) || !near(got[1], w[1][1]) {
			t.Errorf("#%s after the fonts loaded: %v, want %v", id, got, w[1])
		}
	}
	if r.CheckBefore || !r.CheckAfter || r.StatusBefore != "loading" || r.Status != "loaded" {
		t.Errorf("document.fonts check %v, status %q before; check %v, status %q after; want false loading, true loaded",
			r.CheckBefore, r.StatusBefore, r.CheckAfter, r.Status)
	}
	// document.fonts.ready laid out the restyled element first, and so
	// waited for its font
	if !near(r.Late[0], 86.203125) || !near(r.Late[1], 17) {
		t.Errorf("text in a font first used just before document.fonts.ready: %v once ready, want [86.203125 17]", r.Late)
	}
	// a FontFace added to document.fonts applies at once
	if !near(r.BuffyBefore[0], 48.015625) || !near(r.Buffy[0], 35.546875) || !near(r.Buffy[1], 17) {
		t.Errorf("text in a FontFace added from a buffer: %v before, %v after; want width 48.015625, then [35.546875 17]", r.BuffyBefore, r.Buffy)
	}
	got := site.requests()
	for _, f := range []string{"/mono.woff", "/sans.ttf", "/serif-r.ttf", "/mono-r.ttf", "/serif-s.ttf", "/sans-d.ttf", "/serif-bold.ttf",
		"/serif-rb.ttf", "/serif-l.ttf", "/mono-sp.ttf"} {
		if !slices.Contains(got, f) {
			t.Errorf("requests %v lack %s", got, f)
		}
	}
	// no text is set in Unused
	if slices.Contains(got, "/unused.ttf") {
		t.Errorf("requests %v include /unused.ttf, a font no text uses", got)
	}
}

// Element text paints in its web fonts: a web font of the file scout
// embeds for Times New Roman paints the pixels that face paints, and a
// face lacking a weight or style is emboldened or slanted, its advances
// kept. Without LoadFonts, document.fonts.ready loads the faces layout
// asks for.
func TestElementWebFontPaint(t *testing.T) {
	const page = `<!DOCTYPE html><meta charset=utf-8>
<style>
@font-face { font-family: Webby; src: url(serif.ttf); }
body { margin: 0 }
div { height: 50px; font-size: 32px; line-height: 50px; white-space: nowrap }
span { font-family: inherit }
</style>
<div style="font-family: Webby"><span id=w>AVATAR Ty, xo</span></div>
<div style="font-family: 'Times New Roman'"><span>AVATAR Ty, xo</span></div>
<div style="font-family: Webby; font-weight: bold"><span id=b>AVATAR Ty, xo</span></div>
<div style="font-family: Webby; font-style: italic"><span id=i>AVATAR Ty, xo</span></div>
<script>
const R = window.R = {};
document.fonts.ready.then(() => {
  R.widths = ['w', 'b', 'i'].map((id) => document.getElementById(id).getBoundingClientRect().width);
  R.done = true;
});
</script>`
	site := newWebFontSite(t, page, map[string]string{"/serif.ttf": "LiberationSerif-Regular"})
	p := openDone(t, Options{}, site.URL)
	var r struct{ Widths []float64 }
	jsonEval(t, p, `JSON.stringify(R)`, &r)
	if len(r.Widths) != 3 || r.Widths[0] != r.Widths[1] || r.Widths[0] != r.Widths[2] {
		t.Errorf("widths of the regular, synthesized bold and italic text: %v, want equal ones", r.Widths)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1, Clip: &Rect{Width: 400, Height: 200}})
	if err != nil {
		t.Fatal(err)
	}
	// ink is the darkness of each pixel of a row of text
	ink := func(row int) (sum int, px []uint8) {
		for y := row * 50; y < row*50+50; y++ {
			for x := 0; x < 400; x++ {
				v := 255 - img.RGBAAt(x, y).G
				sum += int(v)
				px = append(px, v)
			}
		}
		return
	}
	web, webPx := ink(0)
	embedded, embeddedPx := ink(1)
	bold, _ := ink(2)
	italic, italicPx := ink(3)
	if web == 0 || !slices.Equal(webPx, embeddedPx) {
		t.Errorf("text in the web font (ink %d) paints other pixels than in the same embedded face (ink %d)", web, embedded)
	}
	if float64(bold) < 1.15*float64(web) {
		t.Errorf("synthesized bold: ink %d, regular %d; want at least 15%% more", bold, web)
	}
	if slices.Equal(italicPx, webPx) || math.Abs(float64(italic-web)) > 0.1*float64(web) {
		t.Errorf("synthesized italic: ink %d, regular %d; want the regular glyphs slanted", italic, web)
	}
}
