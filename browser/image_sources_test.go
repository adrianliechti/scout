package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// imageServer serves the HTML given at / and images named by their size and
// anything else: /100x50-a.png, /600x300-b.svg. A name with "slow" takes
// 100 ms, one with "missing" gives a 404. It counts the requests of each.
type imageServer struct {
	*httptest.Server
	mu   sync.Mutex
	html string
	got  map[string]int
}

func newImageServer(t *testing.T, html string) *imageServer {
	s := &imageServer{html: html, got: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, s.html)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		s.mu.Lock()
		s.got[name]++
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "max-age=600")
		if strings.Contains(name, "slow") {
			time.Sleep(100 * time.Millisecond)
		}
		var iw, ih int
		if n, _ := fmt.Sscanf(name, "%dx%d", &iw, &ih); n != 2 {
			iw, ih = 600, 300
		}
		switch {
		case strings.Contains(name, "missing"):
			w.WriteHeader(404)
		case strings.HasSuffix(name, ".svg"):
			w.Header().Set("Content-Type", "image/svg+xml")
			fmt.Fprintf(w, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d"/>`, iw, ih)
		default:
			w.Header().Set("Content-Type", "image/png")
			im := image.NewPaletted(image.Rect(0, 0, iw, ih), color.Palette{color.RGBA{200, 0, 0, 255}})
			_ = png.Encode(w, im)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// open loads the page in a viewport of 1000 by 600.
func (s *imageServer) open(t *testing.T, dpr float64) *Page {
	b := New(Options{LoadImages: true, Cache: MemoryCache(), ViewportWidth: 1000, ViewportHeight: 600})
	t.Cleanup(func() { b.Close() })
	p := b.NewPage()
	p.SetDeviceScaleFactor(dpr)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, s.URL); err != nil {
		t.Fatal(err)
	}
	return p
}

func (s *imageServer) requests(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got[name]
}

func TestCachedImageDelaysWindowLoad(t *testing.T) {
	s := newImageServer(t, `<!doctype html><script>
		window.events = [];
		window.onload = () => events.push("window");
		function reuse() {
			const img = new Image();
			img.hidden = true;
			img.onload = () => events.push("image");
			img.src = "/10x10.png";
			document.body.append(img);
		}
	</script><img src="/10x10.png" onload="reuse()">`)
	p := s.open(t, 1)
	if got := eval(t, p, "events.join()"); got != "image,window" || s.requests("10x10.png") != 1 {
		t.Fatalf("load events %q, requests %d", got, s.requests("10x10.png"))
	}
}

func TestImageLazyRequest(t *testing.T) {
	s := newImageServer(t, `<!doctype html><img id=ready src=/24x12.png><div style="height:9000px"></div>`)
	p := s.open(t, 1)
	got := evalAsync(t, p, `
		const cached = new Image();
		cached.loading = 'lazy';
		cached.src = ready.src;
		document.body.append(cached);
		const size = cached.naturalWidth;

		const a = new Image(), b = new Image();
		a.src = '/22x11.png';
		a.loading = 'lazy';
		document.body.append(a, b);
		b.srcset = '/20x10.png 1x';
		b.loading = 'lazy';

		const slow = new Image();
		slow.src = '/16x8-slow.png';
		await Promise.resolve();
		const pending = new Image();
		pending.loading = 'lazy';
		pending.src = slow.src;
		document.body.append(pending);
		await slow.decode();
		[size, cached.complete, a.complete, b.complete, pending.complete].join()`)
	if got != "24,true,false,false,false" {
		t.Fatalf("lazy requests: %s", got)
	}
	if s.requests("24x12.png") != 1 || s.requests("16x8-slow.png") != 1 ||
		s.requests("22x11.png") != 0 || s.requests("20x10.png") != 0 {
		t.Fatal("downloaded a deferred or duplicate image")
	}
}

func TestImageDecodeRequest(t *testing.T) {
	s := newImageServer(t, `<!doctype html><img id=ready src=/24x12.png>`)
	p := s.open(t, 1)
	got := evalAsync(t, p, `
		const same = ready.decode();
		ready.src = ready.src;
		let checkpoint = true;
		const order = same.then(() => checkpoint ? 'microtask' : 'task');
		await Promise.resolve();
		await Promise.resolve();
		checkpoint = false;

		const other = document.implementation.createHTMLDocument();
		const moved = new Image();
		moved.src = '/16x8.png';
		const decode = moved.decode().then(() => 'decoded', e => e.name);
		other.body.append(moved);
		[await order, await decode].join()`)
	if got != "task,EncodingError" {
		t.Fatalf("decode promises: %s", got)
	}
}

// TestImageSources compares the sources picked from random source sets for
// displays of several densities, and the images' sizes, with Chrome's.
func TestImageSources(t *testing.T) {
	var cases []struct {
		Srcset     string
		Sizes, Src *string
		Want       []string // image, naturalWidth and -Height, width and height, for each density
	}
	data, err := os.ReadFile("testdata/srcset.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	doc := "<!DOCTYPE html>"
	for _, tc := range cases {
		doc += `<img srcset="` + tc.Srcset + `"`
		if tc.Sizes != nil {
			doc += ` sizes="` + *tc.Sizes + `"`
		}
		if tc.Src != nil {
			doc += ` src="` + *tc.Src + `"`
		}
		doc += ">\n"
	}
	srv := newImageServer(t, doc)
	for i, dpr := range []float64{1, 1.25, 1.5, 2, 3} {
		t.Run(fmt.Sprint(dpr), func(t *testing.T) {
			t.Parallel()
			p := srv.open(t, dpr)
			got := strings.Split(eval(t, p, `[...document.images].map(i => { const r = i.getBoundingClientRect();
				return [i.currentSrc.split('/').pop(), i.naturalWidth, i.naturalHeight, r.width, r.height].join(' ') }).join('\n')`), "\n")
			parse := func(s string) (name string, nw, nh int, w, h float64) {
				fmt.Sscan(s, &name, &nw, &nh, &w, &h)
				return
			}
			for j, tc := range cases {
				name, nw, nh, w, h := parse(got[j])
				name2, nw2, nh2, w2, h2 := parse(tc.Want[i])
				if name != name2 || nw != nw2 || nh != nh2 || math.Abs(w-w2) > 0.02 || math.Abs(h-h2) > 0.02 {
					t.Errorf("%s sizes=%v src=%v: got %s, want %s", tc.Srcset, deref(tc.Sizes), deref(tc.Src), got[j], tc.Want[i])
				}
			}
		})
	}
}

func deref(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// TestImageLoading runs pages' images through a few situations. The results
// are Chrome's. A step is a script, whose last expression counts, or a
// width for the viewport.
func TestImageLoading(t *testing.T) {
	const sum = `window.sleep = t => new Promise(r => setTimeout(r, t));
		window.S = () => [...document.images].map(i => { const r = i.getBoundingClientRect();
			return [i.id, i.complete, i.currentSrc.split('/').pop().slice(0, 13) || '-', i.naturalWidth, r.width, r.height].join(' ') }).join('; ');
		window.E = () => log.splice(0).sort().join(' ')`
	const events = `<script>window.log = []; addEventListener('load', () => log.push('window')); addEventListener('resize', () => log.push('resize'));
		for (const t of ['load', 'error']) document.addEventListener(t, e => log.push(e.target.id + ':' + t), true)</script>`
	for _, tc := range []struct {
		name, html string
		steps      []any // script, result
		requests   string
	}{
		{"lazy", `<body style="margin:0">` + events + `<img id=a loading=lazy src=/100x50-a.png><img id=b src=/100x50-slowb.png>
			<div style="height:900px"></div><img id=c loading=lazy src=/100x50-c.png><div style="height:4000px"></div>
			<img id=d loading=lazy src=/100x50-d.png><img id=e loading=lazy style="display:none" src=/100x50-e.png>
			<img id=f loading=lazy src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">
			<div style="overflow:auto;width:300px;height:80px"><div style="width:9000px"><img id=g loading=lazy src=/100x50-g.png style="margin-left:8000px"></div></div>`,
			[]any{
				"S()", "a true 100x50-a.png 100 100 50; b true 100x50-slowb. 100 100 50; c true 100x50-c.png 100 100 50; d false - 0 0 0; e false - 0 0 0; f false - 0 0 0; g false - 0 0 0",
				"E()", "a:load b:load c:load window",
				"scrollTo(0, 4500); await sleep(150); S()", "a true 100x50-a.png 100 100 50; b true 100x50-slowb. 100 100 50; c true 100x50-c.png 100 100 50; d true 100x50-d.png 100 100 50; e false - 0 0 0; f true gif;base64,R0 1 1 1; g false - 0 0 0",
				"E()", "d:load f:load",
				"e.style.display = ''; await sleep(150); E() + e.complete", "e:loadtrue",
				"g.parentNode.parentNode.scrollLeft = 7000; await sleep(150); E() + g.complete", "g:loadtrue",
			}, "100x50-a.png:1 100x50-c.png:1 100x50-d.png:1 100x50-e.png:1 100x50-g.png:1 100x50-slowb.png:1"},
		{"eager", `<div style="height:9000px"></div><img id=a loading=lazy src=/100x50-a.png><img id=b loading=LAZY src=/100x50-b.png>`,
			[]any{
				"S()", "a false - 0 0 0; b false - 0 0 0",
				"a.loading = 'eager'; await sleep(100); S()", "a true 100x50-a.png 100 100 50; b false - 0 0 0",
				"b.src = '/50x50-b.png'; await sleep(100); S()", "a true 100x50-a.png 100 100 50; b false - 0 0 0",
				"window.B = b; B.remove(); document.body.prepend(B); await sleep(150); S()", "b true 50x50-b.png 50 50 50; a true 100x50-a.png 100 100 50",
				"B.src = '/40x40-b.png'; document.body.append(B); await sleep(100); S()", "a true 100x50-a.png 100 100 50; b true 40x40-b.png 40 40 40", // (visible at the change)
				"B.src = '/18x9-offscreen.png'; await sleep(100); [B.complete, B.currentSrc].join()", "false,",
			}, "100x50-a.png:1 40x40-b.png:1 50x50-b.png:1"},
		{"again", events + `<img id=a src=/100x50-a.png><img src=/100x50-a.png><img src=/100x50-a.png><img id=m src=/missing.png>`,
			[]any{
				"[m.complete, m.naturalWidth, E()].join()", "true,0,:load :load a:load m:error window",
				"window.l = []; window.i = new Image(); i.onload = () => l.push('load'); i.onerror = () => l.push('error'); i.src = '/100x50-a.png'; const now = [i.complete, i.naturalWidth, i.width].join(); await sleep(30); now + ' ' + l.join()", "true,100,100 load",
				"i.src = '/60x30-b.png'; const now = [i.complete, i.naturalWidth].join(); await sleep(100); now + ' ' + [i.complete, i.naturalWidth, l].join()", "false,100 true,60,load,load",
				"i.src = '/missing.png'; const now = i.complete; await sleep(100); now + ' ' + [i.complete, i.naturalWidth, l].join()", "false true,0,load,load,error",
				"i.src = '/100x50-slow.png'; const p = i.decode(), now = i.complete; await p; [now, i.complete, i.naturalWidth].join()", "false,true,100",
				"i.src = '/missing2.png'; let r = 'ok'; try { await i.decode() } catch (e) { r = e.name }; r", "EncodingError",
			}, "100x50-a.png:1 100x50-slow.png:1 60x30-b.png:1 missing.png:1 missing2.png:1"},
		{"resize", `<body style="margin:0">` + events + `<img id=a srcset="/40x20-a.png 400w, /80x40-a.png 800w, /160x80-a.png 1600w">
			<picture><source media="(min-width:700px)" srcset=/70x10-p.png><img id=p src=/30x10-p.png></picture><img id=q src=/20x10-q.png>`,
			[]any{
				500, "", "E(); S()", "a true 160x80-a.png 50 50 25; p true 30x10-p.png 30 30 10; q true 20x10-q.png 20 20 10",
				1000, "", "S()", "a true 160x80-a.png 100 100 50; p true 70x10-p.png 70 70 10; q true 20x10-q.png 20 20 10",
				"E()", "p:load resize",
				390, "", "S()", "a true 160x80-a.png 39 39 19.5; p true 30x10-p.png 30 30 10; q true 20x10-q.png 20 20 10",
				"E()", "p:load resize",
				2000, "", "S()", "a true 160x80-a.png 200 200 100; p true 70x10-p.png 70 70 10; q true 20x10-q.png 20 20 10",
			}, "160x80-a.png:1 20x10-q.png:1 30x10-p.png:1 70x10-p.png:1"},
		{"auto", `<body style="margin:0"><div style="width:300px"><img id=a loading=lazy sizes="auto, 100vw" srcset="/200x100-a.png 200w, /400x200-a.png 400w, /1200x600-a.png 1200w" style="width:100%"></div>
			<img id=b loading=lazy sizes=auto srcset="/200x100-b.png 200w, /400x200-b.png 400w, /1200x600-b.png 1200w" width=150 height=75>
			<img id=c sizes="auto, 390px" srcset="/200x100-c.png 200w, /400x200-c.png 400w, /1200x600-c.png 1200w">`,
			[]any{
				"await sleep(100); S()", "a true 400x200-a.png 300 300 150; b true 200x100-b.png 150 150 75; c true 400x200-c.png 390 300 150",
			}, "200x100-b.png:1 400x200-a.png:1 400x200-c.png:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := newImageServer(t, tc.html)
			p := srv.open(t, 1)
			eval(t, p, sum+"; 0")
			for i := 0; i < len(tc.steps); i += 2 {
				src, want := tc.steps[i], tc.steps[i+1].(string)
				if w, ok := src.(int); ok {
					p.SetViewport(w, 600)
					time.Sleep(150 * time.Millisecond)
					continue
				}
				if got := evalAsync(t, p, src.(string)); got != want {
					t.Errorf("%s:\n got %s\nwant %s", src, got, want)
				}
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			var got []string
			for k, n := range srv.got {
				got = append(got, fmt.Sprintf("%s:%d", k, n))
			}
			slices.Sort(got)
			if g := strings.Join(got, " "); g != tc.requests {
				t.Errorf("requests:\n got %s\nwant %s", g, tc.requests)
			}
		})
	}
}

// evalAsync runs a script that may await, and gives its last expression.
func evalAsync(t *testing.T, p *Page, src string) string {
	i := strings.LastIndex(src, ";")
	eval(t, p, `window.result = undefined; (async () => { `+src[:i+1]+` return `+strings.TrimSpace(src[i+1:])+` })().then(v => { window.result = String(v) }, e => { window.result = 'failed: ' + e }); 0`)
	for range 500 {
		if r := eval(t, p, "String(window.result)"); r != "undefined" {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	return "timeout"
}

// TestContainedReplacedSize lays out replaced elements with size
// containment. The sizes are Chrome's.
func TestContainedReplacedSize(t *testing.T) {
	_, p := newTestPage(t)
	const img = ` src="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='200' height='80'/>">`
	loadHTML(t, p, `<!DOCTYPE html><body style="margin:0"><style>body > * { display: block } img { contain: size; contain-intrinsic-size: 300px 150px }</style>
		<img style="contain-intrinsic-size:none"`+img+`<img`+img+`<img style="width:100px"`+img+`<img style="height:50px"`+img+`
		<img width=400 height=200 style="max-width:120px;height:auto"`+img+`<img style="width:100px;aspect-ratio:auto 1/2"`+img+`
		<img style="contain:inline-size;contain-intrinsic-size:none"`+img+`<img style="contain:inline-size;contain-intrinsic-width:70px"`+img+`
		<canvas style="contain:size" width=50 height=40></canvas><canvas style="contain:size;width:100px" width=50 height=40></canvas>
		<svg style="contain:size" width=50 height=40></svg><svg style="contain:size" viewBox="0 0 10 20"></svg><iframe style="contain:size;border:0"></iframe>`)
	want := "0x0 300x150 100x150 300x50 120x60 100x200 0x80 70x80 0x0 100x80 50x40 0x0 0x0"
	if got := eval(t, p, `[...document.querySelectorAll('img,canvas,svg,iframe')].map(e => { const r = e.getBoundingClientRect(); return r.width + 'x' + r.height }).join(' ')`); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func BenchmarkPictureSelection(b *testing.B) {
	br := New(Options{ViewportWidth: 1200, ViewportHeight: 800})
	defer br.Close()
	p := br.NewPage()
	c := &Context{page: p, docState: &docState{}}
	picture, source, img := newElement("picture", ""), newElement("source", ""), newElement("img", "")
	picture.AppendChild(source)
	picture.AppendChild(img)
	for _, tc := range []struct{ name, set, sizes string }{
		{"Density", "small.jpg 1x, medium.jpg 2x, large.jpg 3x", ""},
		{"Width", "a.jpg 320w, b.jpg 640w, c.jpg 960w, d.jpg 1280w, e.jpg 1920w", "(min-width: 800px) 50vw, 100vw"},
	} {
		setAttrRaw(source, "srcset", tc.set)
		setAttrRaw(source, "sizes", tc.sizes)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, ok := c.imgSelectSource(img); !ok {
					b.Fatal("missing source")
				}
			}
		})
	}
}
