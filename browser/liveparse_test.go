package browser

import (
	"context"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// loadHTML sets the page's content and waits for its load event.
func loadHTML(t *testing.T, p *Page, src string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
}

func TestFragmentContext(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<form><div id=here></div></form>`)
	got := eval(t, p, `(() => {
		const ns = "http://www.w3.org/1998/Math/MathML";
		const m = document.createElementNS(ns, "m:mn");
		const a = document.createElementNS(ns, "m:annotation-xml");
		a.setAttribute("encoding", "text/html");
		m.innerHTML = "x<![CDATA[y]]><figure></figure><mglyph/>";
		a.innerHTML = "<figure></figure>";
		const div = document.getElementById("here");
		div.innerHTML = "<form><input></form>";
		return [m.textContent, m.childNodes.length, m.firstElementChild instanceof HTMLElement,
			m.lastElementChild.namespaceURI === ns, a.firstChild instanceof HTMLElement,
			div.firstChild.localName].join();
	})()`)
	if got != "xy,3,true,true,true,input" {
		t.Errorf("fragment context = %s", got)
	}
}

// The document's source is parsed incrementally: a script sees the nodes
// before it only, and document.write() feeds the same input stream at the
// insertion point after the script.
func TestParserScriptsSeePartialTree(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><body><p id=a>a</p>
<script>window.seen = [!!document.getElementById('a'), !!document.getElementById('b')].join()</script>
<p id=b>b</p>
<p><script>document.write("<b id=w>")</script>X</p>
<table><tr><td><script>document.write("<i>")</script>Y</td></tr></table>`)
	if got := eval(t, p, `seen`); got != "true,false" {
		t.Errorf("nodes seen by a script = %s, want true,false", got)
	}
	// The written <b> is still open when the parser reaches X.
	if got := eval(t, p, `document.getElementById('w').outerHTML`); got != "<b id=\"w\">X</b>" {
		t.Errorf("written element = %s", got)
	}
	if got := eval(t, p, `document.querySelector('td').innerHTML`); got != "<script>document.write(\"<i>\")</script><i>Y</i>" {
		t.Errorf("table cell = %s", got)
	}
}

func TestParserSVGScript(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<script>window.order = "start"</script>
		<svg>
		  <script href="data:text/javascript,order+='A'"/>
		  <script xlink:href="data:text/javascript,order+='B'"></script>
		  <script xlink:href="data:text/javascript,order+='X'" href="data:text/javascript,order+='C'"/>
		  <script src="data:text/javascript,order+='X'"/>
		</svg>
		<script>order += "end"</script>`)
	if got := eval(t, p, "order"); got != "startABCend" {
		t.Errorf("SVG script order = %s", got)
	}
	loadHTML(t, p, `<meta http-equiv="Content-Security-Policy" content="script-src 'none'">
		<svg><script href="data:text/javascript,window.blocked=true"/></svg>`)
	if got := eval(t, p, "typeof window.blocked"); got != "undefined" {
		t.Errorf("SVG script ran despite CSP")
	}
}

func TestParserTextMutationBoundaries(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body><script>
		window.changes = [];
		new MutationObserver(records => changes.push(...records.map(r=>r.oldValue)))
			.observe(document.body, {characterData:true, characterDataOldValue:true, subtree:true});
	</script>a</ignored>b</>c</ignored>d`)
	if got := eval(t, p, `[document.body.lastChild.data, ...changes].join()`); got != "abcd,a,abc" {
		t.Errorf("text and mutation old values = %s", got)
	}
}

// Mutation observers see the parser's insertions, delivered at microtask
// checkpoints (the next script end tag), not one record at a time.
func TestParserMutationRecords(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><body><div id=t><script>
window.batches = [];
new MutationObserver(recs => batches.push(recs.map(r => [...r.addedNodes].map(n => n.nodeName).join('+')).join(' ')))
  .observe(document.getElementById('t'), {childList: true, subtree: true});
</script>text<span>s</span><!--c--></div><script>window.atScript = batches.length</script>`)
	if got := eval(t, p, `atScript + ':' + JSON.stringify(batches)`); got != `1:["#text SPAN #text #comment"]` {
		t.Errorf("mutation batches = %s", got)
	}
}

// A <template for> patch applies where the parser meets it: scripts before
// it run against the unpatched content.
func TestParserTemplateForScripting(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><body>
<section id=s><?start name="c"><script>window.state = "init";</script><?end></section>
<template for="c"><template><script>window.state = "patched";</script></template></template>
<script>window.after = document.getElementById('s').firstElementChild.localName</script>`)
	if got := eval(t, p, `state + ' ' + after`); got != "init template" {
		t.Errorf("state = %s, want init template", got)
	}
}

// The parser waits for a parsing-blocking script without blocking the
// event loop: a timer set before it fires while it downloads, and the
// content after it is parsed once it ran.
func TestParserBlockingScriptYields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow.js":
			time.Sleep(300 * time.Millisecond)
			w.Header().Set("Content-Type", "text/javascript")
			w.Write([]byte(`log.push("blocking:" + document.querySelectorAll("p").length)`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><script>
window.log = [];
setTimeout(() => log.push("timer:" + document.readyState), 0);
</script><p>1</p><script src="/slow.js"></script><p>2</p><script>log.push("after:" + document.querySelectorAll("p").length)</script>`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `log.join()`); got != "timer:loading,blocking:1,after:2" {
		t.Errorf("order = %s", got)
	}
}

// A long document is parsed over several tasks: mutation observers get the
// parser's insertions in batches while the document is still loading.
func TestParserYieldsInLongDocuments(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><script>
window.batches = [];
window.count = 0;
new MutationObserver(recs => {
  batches.push(document.readyState);
  for (const r of recs) for (const n of r.addedNodes) if (n.nodeName === 'I') count++;
}).observe(document, {childList: true, subtree: true});
</script><div>`+strings.Repeat("<i></i>", 3000)+`</div>`)
	if got := eval(t, p, `count`); got != "3000" {
		t.Errorf("elements observed = %s, want 3000", got)
	}
	if got := eval(t, p, `batches.length > 2 && batches.every(s => s === 'loading')`); got != "true" {
		t.Errorf("batches = %s, want several while loading", eval(t, p, `JSON.stringify(batches)`))
	}
}

// A script waiting for a style sheet runs before the sheet's load event,
// and the link takes the preload scanner's download.
func TestParserStyleSheetBlocksScript(t *testing.T) {
	var mu sync.Mutex
	served := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow.css":
			mu.Lock()
			served++
			mu.Unlock()
			time.Sleep(200 * time.Millisecond)
			w.Header().Set("Content-Type", "text/css")
			w.Write([]byte(`p { color: rgb(1, 2, 3) }`))
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><link rel=stylesheet href="/slow.css"><p>x</p><script>
window.log = [getComputedStyle(document.querySelector('p')).color];
document.querySelector('link').onload = () => log.push('load');
</script>`))
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `log.join()`); got != "rgb(1, 2, 3),load" {
		t.Errorf("log = %s", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if served != 1 {
		t.Errorf("style sheet served %d times, want 1", served)
	}
}

// Inline scripts report errors at their place in the document's source.
func TestParserScriptPositions(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html>\n<p>x</p>\n<script>\nwindow.where = new Error().stack.split('\\n')[1].trim()</script>\n<button onclick=\"x\">b</button>")
	if got := eval(t, p, `where`); got != "at about:blank:4:16" {
		t.Errorf("stack frame = %q", got)
	}
}

// While the parser waits for a script, the speculative parser fetches what
// follows ahead, once: also what the parser never reaches (after a
// written <plaintext>), but not template contents or foreign scripts.
func TestParserSpeculativeFetches(t *testing.T) {
	var mu sync.Mutex
	served := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		served[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><script src="/slow.js"></script><script src="/e.js"></script>
<script>document.write('<plaintext>')</script>
<img src="/a.png"><script src="/b.js"></script><link rel=stylesheet href="/c.css">
<template><img src="/t.png"></template><math><script src="/m.js"></script></math>
<div><template shadowrootmode=open><img src="/d.png"></template></div>`))
		case "/slow.js":
			time.Sleep(300 * time.Millisecond)
			w.Header().Set("Content-Type", "text/javascript")
			w.Write([]byte(`window.log = ['slow']`))
		case "/e.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write([]byte(`log.push('e')`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `log.join()`); got != "slow,e" {
		t.Errorf("log = %s", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]int{"/e.js": 1, "/a.png": 1, "/b.js": 1, "/c.css": 1, "/d.png": 1, "/t.png": 0, "/m.js": 0} {
		if served[path] != want {
			t.Errorf("%s served %d times, want %d", path, served[path], want)
		}
	}
}

// The speculative parser also reads a long document ahead when the parser
// yields to the event loop between its tasks, as Chrome's preload scanner
// reads all the input received: what the parser reaches later is fetched
// before it does. A painted page's images are fetched ahead too, for
// painting; lazy ones are not.
func TestParserSpeculatesLongDocuments(t *testing.T) {
	var mu sync.Mutex
	served := map[string]int{}
	requested := map[string]time.Time{}
	png := solidPNG(t, color.RGBA{0, 0, 255, 255})
	var doc strings.Builder
	doc.WriteString(`<!doctype html>`)
	for i := range 60 * parserBudget {
		fmt.Fprintf(&doc, "<p>%d</p>", i)
	}
	doc.WriteString(`<script>window.reached = performance.timeOrigin + performance.now()</script>
<script defer src="/late.js"></script><script type=module src="/late.mjs"></script>
<link rel=stylesheet href="/late.css"><img src="/late.png"><img loading=lazy src="/lazy.png">`)
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		mu.Lock()
		served[r.URL.Path]++
		requested[r.URL.Path] = time.Now()
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(doc.String()))
		case "/late.js", "/late.mjs":
			return siteResponse(r, 200, "text/javascript", nil)
		case "/late.css":
			return siteResponse(r, 200, "text/css", nil)
		case "/late.png":
			return siteResponse(r, 200, "image/png", png)
		}
		return siteResponse(r, 404, "text/plain", nil)
	})})
	defer b.Close()
	p := b.NewPage()
	changed := make(chan struct{}, 1)
	cp := p.NewCompositor(func() { // (painted)
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "http://site.test/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	reached, err := strconv.ParseFloat(eval(t, p, `String(window.reached)`), 64)
	if err != nil {
		t.Fatal(err)
	}
	// painting takes the speculative download of the image
	for loaded := false; !loaded; {
		if _, err := cp.Frame(CompositeOptions{Scale: 1}); err != nil {
			t.Fatal(err)
		}
		_ = p.Do(func(c *Context) { loaded = c.lyState().paintable("http://site.test/late.png") != nil })
		if !loaded {
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal("the image was not painted")
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]int{"/late.js": 1, "/late.mjs": 1, "/late.css": 1, "/late.png": 1, "/lazy.png": 0} {
		if served[path] != want {
			t.Errorf("%s served %d times, want %d", path, served[path], want)
		}
		if want > 0 && float64(requested[path].UnixMicro())/1000 >= reached {
			t.Errorf("%s requested %.0fms after the parser reached it", path, float64(requested[path].UnixMicro())/1000-reached)
		}
	}
}

func TestDocumentScriptColumns(t *testing.T) {
	_, p := newTestPage(t)
	src := "<!doctype html>\n" + `<p>ä🙂</p><script id=a>document.write('<script id=added>void 0<\/script>')</script>` +
		`<button id=b onclick="void 0">🎨</button><script id=c>void 0</script>` +
		"\r\n" + strings.Repeat(" ", 10000) + `<script id=d>void 0</script>`
	loadHTML(t, p, src)
	if err := p.Do(func(c *Context) {
		for _, id := range []string{"a", "b", "c", "d"} {
			n := c.elementByID(c.doc, id)
			got, ok := c.scriptPos.lookup(n)
			if id == "b" {
				got, ok = c.handlerPos.lookup(n)
			}
			start := strings.Index(src, "id="+id)
			prefix := src[:start+strings.IndexByte(src[start:], '>')+1]
			want := [2]int{1 + strings.Count(prefix, "\n"), 1 + utf16Len(prefix[strings.LastIndexByte(prefix, '\n')+1:])}
			if !ok || got != want {
				t.Errorf("%s: got %v, want %v", id, got, want)
			}
		}
		added := c.elementByID(c.doc, "added")
		if _, ok := c.scriptPos.lookup(added); ok || added == nil {
			t.Error("expected a written script without a document position")
		}
	}); err != nil {
		t.Fatal(err)
	}
}
