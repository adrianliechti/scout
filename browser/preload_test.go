package browser

import (
	"context"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Only the scanner can start these requests while the script is blocked.
// The link and the eventual consumer must use the same resource.
func TestResponsiveImagePreload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	var mu sync.Mutex
	requests := map[string]int{}
	ready := make(chan struct{})
	png := solidPNG(t, color.RGBA{B: 255, A: 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		if requests["/assets/app.css"] > 0 && requests["/assets/m.png"] > 0 {
			select {
			case <-ready:
			default:
				close(ready)
			}
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script src="/wait.js"></script>
<base href="/assets/">
<link rel=preload as=image href="fallback.png" imagesrcset="s.png 200w, m.png 400w, l.png 800w" imagesizes="(min-width: 700px) 200px, 100vw" referrerpolicy=no-referrer onload="log.push('image')">
<link rel=preload as=image imagesrcset="m.png 2x" referrerpolicy=no-referrer onload="log.push('set')">
<link rel=preload as=image href="unsupported" type="image/unsupported">
<link rel=preload as=image href="print" media=print>
<link rel=preload as=style href="app.css">
<link rel=stylesheet href="app.css">
<script>
const img = new Image();
img.referrerPolicy = 'no-referrer';
img.sizes = '(min-width: 700px) 200px, 100vw';
img.onload = () => log.push('loaded');
img.srcset = 's.png 200w, m.png 400w, l.png 800w';
</script>`)
		case "/wait.js":
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, "window.log=[]")
		case "/assets/app.css":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, "body{color:blue}")
		case "/assets/m.png":
			if r.Referer() != "" {
				t.Error("unexpected referrer")
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(800, 600)
	p.SetDeviceScaleFactor(2)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("%v, requests %v", err, requests)
	}
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `log.sort().join() + '|' + new URL(img.currentSrc).pathname + '|' + getComputedStyle(document.body).color`); got != "image,loaded,set|/assets/m.png|rgb(0, 0, 255)" {
		t.Error(got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"m.png", "app.css", "s.png", "l.png", "unsupported", "print", "fallback.png"} {
		want := 0
		if path == "m.png" || path == "app.css" {
			want = 1
		}
		if n := requests["/assets/"+path]; n != want {
			t.Errorf("%s requested %d times, want %d", path, n, want)
		}
	}
}

func TestImagePreloadEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	arrive := make(chan struct{})
	png := solidPNG(t, color.RGBA{G: 255, A: 255})
	var mu sync.Mutex
	cors := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script>
window.log=[]
const hint = (path, name, cors) => {
 const el = document.createElement('link')
 el.rel='preload'; el.as='image'; el.href=path
 if(cors) el.crossOrigin='anonymous'
 el.onload=()=>log.push(name)
 el.onerror=()=>log.push('failed:'+name)
 document.head.appendChild(el)
 return el
}
const a = hint('/delayed','a')
const b = hint('/delayed','b')
const c = hint('/delayed','c',true)
const d = hint('/delayed','d')
b.remove()
d.imageSrcset = '/broken 1x'
hint('/missing','http')
</script>`)
		case "/broken":
			panic(http.ErrAbortHandler)
		case "/delayed":
			mu.Lock()
			cors[r.Header.Get("Origin")]++
			mu.Unlock()
			select {
			case <-arrive:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "log.filter(x=>!x.startsWith('failed:') && x!=='http').join()"); got != "" {
		t.Errorf("premature load: %s", got)
	}
	close(arrive)
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "log.sort().join()"); got != "a,c,failed:d,http" {
		t.Error(got)
	}
	mu.Lock()
	defer mu.Unlock()
	if cors[""] != 1 || cors[srv.URL] != 1 {
		t.Errorf("requests by origin %v", cors)
	}
}

// The script blocks until the scanner finds the font. An unused hint
// never blocks load, and a face and two links share one download.
func TestFontPreload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	data := testFont(t, "LiberationMono-Regular")
	started := make(chan struct{}, 4)
	unblock := make(chan struct{})
	var mu sync.Mutex
	seen := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script src=/wait.js></script>
				<link rel=preload as=font href=/mono.ttf type=font/ttf crossorigin referrerpolicy=no-referrer onload="log.push(1)">
				<link rel=preload as=font href=/mono.ttf crossorigin=anonymous onload="log.push(2)">
				<link rel=preload as=font href=/slow.ttf crossorigin onload="log.push(3)">
				<link rel=preload as=font href=/print.ttf media=print crossorigin>
				<link rel=preload as=font href=/bad.ttf type=font/unknown crossorigin>
				<script>new FontFace('test', 'url(/mono.ttf)').load().then(()=>log.push(4))</script>`)
		case "/wait.js":
			select {
			case <-started:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, "window.log=[]")
		case "/mono.ttf":
			if r.Header.Get("Origin") == "" || r.Referer() != "" {
				t.Errorf("unexpected headers %v", r.Header)
			}
			started <- struct{}{}
			w.Header().Set("Content-Type", "font/ttf")
			w.Write(data)
		case "/slow.ttf":
			select {
			case <-unblock:
			case <-ctx.Done():
				return
			}
			w.Header().Set("Content-Type", "font/ttf")
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{LoadFonts: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "log.includes(4)"); got != "true" {
		t.Errorf("window.load did not wait for the face")
	}
	close(unblock)
	waitFor(t, p, "log.sort().join()", "1,2,3,4")
	mu.Lock()
	defer mu.Unlock()
	if seen["/mono.ttf"] != 1 || seen["/slow.ttf"] != 1 || seen["/bad.ttf"] != 0 || seen["/print.ttf"] != 0 {
		t.Errorf("unexpected requests %v", seen)
	}
}

// Blick preloads its headline and body fonts in the Link header. If a
// frame gets through in either fallback face, the text wraps again.
func TestFontPreloadFirstFrame(t *testing.T) {
	const doc = `<!doctype html><style>
		@font-face { font-family: Web; src: url(/mono.ttf); font-display: swap }
		body { margin:0 }
		#label { font:20px Web,Arial; color:transparent; background:blue }
		</style><span id=label></span>`
	data := testFont(t, "LiberationMono-Regular")
	release := make(chan struct{})
	b := New(Options{LoadFonts: true, Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(doc), "Link", "</mono.ttf>; rel=preload; as=font; crossorigin")
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return siteResponse(r, 200, "font/ttf", data)
	})})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(160, 40)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	cp := p.NewCompositor(nil)
	opts := CompositeOptions{Live: true, Scale: 1}
	if f, err := cp.Frame(opts); err != nil || !f.Deferred {
		t.Fatalf("frame while preloading: deferred=%t err=%v", f.Deferred, err)
	}
	close(release)
	// The first layout to need the font can be after its download.
	eval(t, p, `requestAnimationFrame(() => { window.ready = true })`)
	waitFor(t, p, "window.ready", "true")
	opts.Before = func(c *Context) {
		v, err := c.Evaluate(`label.textContent = "iiiiiiiiii"; label.offsetWidth`)
		if err != nil || v.String() != "120" {
			t.Errorf("first width = %v, want 120 (err %v)", v, err)
		}
	}
	f, err := cp.Frame(opts)
	if err != nil || f.Deferred {
		t.Fatalf("first frame: deferred=%t err=%v", f.Deferred, err)
	}
	w := newTestWindow(t)
	w.apply(f)
	// 120px in the web font, 44px in Arial.
	if got := w.compose(0, 0).RGBAAt(100, 10); got != (color.RGBA{B: 255, A: 255}) {
		t.Errorf("first frame used fallback metrics: %v", got)
	}
}

// A slow or late preload must not keep a page from rendering.
func TestFontPreloadRenderTimeout(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>text")
	start := time.Now()
	if err := p.Do(func(c *Context) {
		c.webFontState().preloads = 1
		if !c.renderBlocked() {
			t.Error("initial preload did not defer rendering")
		}
	}); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `requestAnimationFrame(() => { window.ready = true })`)
	waitFor(t, p, "window.ready", "true")
	if elapsed := time.Since(start); elapsed < fontBlockTimeout {
		t.Errorf("frame ran before the timeout after %v", elapsed)
	}
	if err := p.Do(func(c *Context) {
		if c.renderBlocked() {
			t.Error("still waiting for a slow font")
		}
		wf := c.webFontState()
		wf.preloads = 0
		c.renderBlocked()
		wf.preloads = 1
		if c.renderBlocked() {
			t.Error("late preload blocked an already rendered page")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFontPreloadOrigins(t *testing.T) {
	const doc = `<!doctype html><link rel=preload as=font href=https://a.test/mono.ttf crossorigin
		onload="window.result='loaded'" onerror="window.result='error'">`
	site := newFontSite(t, doc)
	site.files["b.test/index.html"] = siteFile{typ: "text/html", body: []byte(doc)}
	p := fontNavigate(t, Options{LoadFonts: true}, site)
	waitFor(t, p, "window.result", "loaded")
	if err := p.Navigate(t.Context(), "https://b.test/index.html"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, "window.result", "error")
	if got := len(site.fontRequests()); got != 2 {
		t.Errorf("font downloaded %d times, want 2", got)
	}
}

// Resources still in flight when a document goes away must not compete
// with the next document, even though the tab remains open.
func TestNavigationCancelsDocumentLoads(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	started, stopped := make(chan string, 8), make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/next":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<!doctype html><title>ok</title>")
		case "/late.js", "/late.css", "/late.png", "/late.ttf":
			started <- r.URL.Path
			select {
			case <-r.Context().Done():
				stopped <- r.URL.Path
			case <-ctx.Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{LoadImages: true, LoadFonts: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `(() => {
		const link = document.createElement("link")
		link.rel = "preload"; link.as = "style"; link.href = "/late.css"; document.head.appendChild(link)
		const script = document.createElement("script")
		script.src = "/late.js"; document.head.appendChild(script)
		window.img = new Image(); img.src = "/late.png"
		new FontFace("Late", "url(/late.ttf)").load().catch(()=>{})
	})()`)
	wait := func(what string, events <-chan string) {
		t.Helper()
		want := map[string]bool{"/late.js": true, "/late.css": true, "/late.png": true, "/late.ttf": true}
		for len(want) > 0 {
			select {
			case k := <-events:
				delete(want, k)
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v", what, want)
			}
		}
	}
	wait("requests", started)
	if err := p.Navigate(ctx, srv.URL+"/next"); err != nil {
		t.Fatal(err)
	}
	wait("cancellations", stopped)
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

// A prepared source has no side effects before its turn. A charset that
// changes the source selected by the script bypasses the speculative tree.
func TestPreparedScriptOrder(t *testing.T) {
	pad := "/*" + strings.Repeat("x", 160<<10) + "*/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html>
<script>window.log=[]</script>
<script defer src="/a" id="first"></script>
<script defer src="/b"></script>
<script>log.push("inline")</script>
<script charset="windows-1252" src="/latin"></script>
<script type=module src="/m"></script>`)
		case "/a":
			fmt.Fprint(w, pad+`log.push(document.currentScript.id,document.readyState)`)
		case "/b":
			fmt.Fprint(w, pad+`log.push("next")`)
		case "/latin":
			fmt.Fprint(w, pad+"log.push('Stra\xdfe')")
		case "/m":
			fmt.Fprint(w, pad+`export const m=42; log.push(m)`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		if err := p.Navigate(ctx, srv.URL); err != nil {
			t.Fatal(err)
		}
		if got := eval(t, p, "log.join()"); got != "inline,Straße,first,interactive,next,42" {
			t.Error(got)
		}
	}
}

// A hint's load or error belongs to the link. It does not delay the
// window load event. Two hints sharing a failed fetch must both fail.
func TestScriptPreloadEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	release := make(chan struct{})
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script>window.events=[];window.onload=()=>events.push("window")</script>
<link rel=modulepreload href="/module" referrerpolicy=no-referrer onload="events.push('module')" onerror="events.push('wrong')">
<link rel=preload as=script href="/classic" referrerpolicy=no-referrer onload="events.push('classic')">
<link rel=modulepreload href="/module" id=change onload="events.push('changed')">
<link rel=modulepreload href="/missing" onerror="events.push('a')" onload="events.push('wrong')">
<link rel=modulepreload href="/missing" onerror="events.push('b')" onload="events.push('wrong')">
<link rel=modulepreload href="/skipped" media=print>
<link rel=preload as=script href="/skipped" type="image/png">
<link rel=modulepreload href="/skipped" as=image onerror="events.push('invalid')">
<script>document.getElementById("change").href="/later"</script>`)
		case "/module", "/classic":
			if r.Referer() != "" {
				t.Errorf("unexpected referrer on %s", r.URL.Path)
			}
			select {
			case <-ctx.Done():
				return
			case <-release:
			}
			fmt.Fprint(w, "events.push('executed')")
		case "/later":
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	_, p := newTestPage(t)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `events.includes("window") && !events.includes("module") && !events.includes("classic")`); got != "true" {
		t.Error("unexpected load order", eval(t, p, "events.join()"))
	}
	close(release)
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "events.sort().join()"); got != "a,b,changed,classic,invalid,module,window" {
		t.Error(got)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]int{"/skipped": 0, "/module": 1, "/classic": 1, "/missing": 1, "/later": 1} {
		if hits[path] != want {
			t.Errorf("%s: got %d requests, want %d", path, hits[path], want)
		}
	}
}

// The blocking script is released only once the scanner has reached
// all three images. The script policy must still block the next script.
func TestSpeculativeImagePolicies(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	png := solidPNG(t, color.RGBA{R: 64, A: 255})
	ready := make(chan struct{})
	var mu sync.Mutex
	requests := map[string]int{}
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<script src="/wait.js"></script>
				<meta name=referrer content=no-referrer>
				<meta http-equiv="content-security-policy" content="script-src 'none'; img-src *">
				<script src="/blocked.js"></script>
				<link rel=stylesheet disabled href="/disabled.css">
				<video crossorigin poster="/cover.png"></video>
				<svg><image href="/vector.png"></image><image href="#local"></image></svg>
				<img src="/normal.png"><template><img src="/inert.png"></template>`))
		case "/wait.js":
			select {
			case <-ready:
			case <-ctx.Done():
				t.Error("parser reached no image while blocked")
			}
			return siteResponse(r, 200, "text/javascript", nil)
		}
		mu.Lock()
		defer mu.Unlock()
		requests[r.URL.Path]++
		if r.Referer() != "" || r.URL.Path == "/cover.png" && r.Header.Get("Origin") != "" {
			t.Errorf("incorrect image headers on %s", r.URL.Path)
		}
		if requests["/normal.png"] == 1 && requests["/cover.png"] == 1 && requests["/vector.png"] == 1 {
			select {
			case <-ready:
			default:
				close(ready)
			}
		}
		return siteResponse(r, 200, "image/png", png)
	})
	p := openStream(t, Options{Transport: site, LoadImages: true}, "https://shop.test/")
	if err := p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 3 || requests["/cover.png"] != 1 || requests["/vector.png"] != 1 || requests["/normal.png"] != 1 {
		t.Fatal(requests)
	}
}

func TestPosterReplacementReleasesLoadDelay(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	png := solidPNG(t, color.RGBA{A: 255})
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<video id="player" poster="/pending.png"></video>
				<script>
					window.log = [];
					player.onload = () => log.push("video");
					player.poster = "/next.png";
					window.onload = () => log.push("window");
				</script>`))
		case "/pending.png":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		return siteResponse(r, 200, "image/png", png)
	})
	p := openStream(t, Options{Transport: site, LoadImages: true, NavigationTimeout: 3 * time.Second}, "https://shop.test/")
	if got := eval(t, p, "log.join()"); got != "window" {
		t.Fatal(got)
	}
}

// A redirect discovered by the preload scanner can finish before the
// blocking script which registers the document's event listener. The
// report belongs to the eventual script element, once it exists.
func TestFrameSpeculativeRedirectReport(t *testing.T) {
	unblock := make(chan struct{})
	var once sync.Once
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html><iframe src="/child"></iframe>`))
		case "/child":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<script src="/listen.js"></script>
				<script id=late src="/next.js"></script>`), "Content-Security-Policy", "script-src 'self'")
		case "/listen.js":
			select {
			case <-unblock:
			case <-r.Context().Done():
			}
			return siteResponse(r, 200, "text/javascript", []byte(`window.seen = [];
				addEventListener("securitypolicyviolation", e => seen.push(e.target.id + ":" + e.blockedURI));`))
		case "/next.js":
			return siteResponse(r, 302, "text/javascript", nil, "Location", "https://b.test/final.js")
		case "/final.js":
			t.Error("blocked redirect was fetched")
		}
		return siteResponse(r, 404, "text/plain", nil)
	})})
	defer b.Close()
	p := b.NewPage()
	p.Subscribe(func(e Event) {
		if done, ok := e.(RequestFinishedEvent); ok && done.Err != nil {
			once.Do(func() { close(unblock) })
		}
	})
	policyLoad(t, p, "https://a.test/")
	expect(t, p, `frames[0].seen.join()`, "late:https://a.test/next.js")
}
