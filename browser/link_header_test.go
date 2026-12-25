package browser

import (
	"context"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
)

func TestParseResponseLinks(t *testing.T) {
	links := parseResponseLinks(http.Header{"Link": {
		`<skip>; rel=canonical, <a,b>; REL="preload"; As=image; imagesrcset="a 1x,b 2x"; media="(min-width: 3px)"; crossorigin`,
		`<app>; rel=modulepreload; nonce="a\"b"; rel=stylesheet, <other>; rel=preload; as=script; anchor="remote"`,
		`<bad>; rel=preload; type="unterminated`,
	}})
	if links == nil || len(links.nodes) != 2 {
		t.Fatalf("unexpected links: %#v", links)
	}
	a, b := links.nodes[0], links.nodes[1]
	if attr(a, "href") != "a,b" || attr(a, "imagesrcset") != "a 1x,b 2x" || scriptCORS(a) != "anonymous" ||
		attr(b, "nonce") != `a"b` || !linkRel(b).modulepreload {
		t.Errorf("attributes %v, %v", a.Attr, b.Attr)
	}
}

// No HTML can arrive until the server has seen all five hinted requests.
// A navigation with caching enabled must not buffer the body first. The
// parser reuses all of the downloads, without creating link DOM nodes.
func TestPreloadBeforeDocumentBody(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	face := testFont(t, "LiberationMono-Regular")
	png := solidPNG(t, color.RGBA{G: 255, A: 255})
	seen := map[string]int{}
	var mu sync.Mutex
	ready := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/dir/page", 302)
			return
		case "/dir/page":
			h := w.Header()
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "max-age=60")
			h.Set("Referrer-Policy", "unknown, no-referrer")
			h.Set("Set-Cookie", "page=yes; Path=/")
			h.Add("Link", `<a.js>; rel=preload; as=script, <b.css>; rel=preload; as=style; crossorigin`)
			h.Add("Link", `<c.js>; rel=modulepreload, <d.ttf>; rel="preload"; as="font"; crossorigin; type="font/ttf"`)
			h.Add("Link", `<unused>; rel=preload; as=image; imagesrcset="e.png 1x, unused 2x", <skip>; rel=preload; as=style; media=print`)
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(w, `<!doctype html><base href="/other/">
<link rel=stylesheet crossorigin href=/dir/b.css>
<script src=/dir/a.js></script><script type=module src=/dir/c.js></script>
<script>new FontFace('mono','url(/dir/d.ttf)').load().then(()=>log.push('d'))</script>
<body><img src=/dir/e.png onload="log.push('e')">`)
			return
		}
		if r.Referer() != "" || r.Header.Get("Cookie") != "page=yes" {
			t.Errorf("%s, wrong referrer or cookies", r.URL)
		}
		mu.Lock()
		seen[r.URL.Path]++
		if len(seen) == 5 && seen[r.URL.Path] == 1 {
			close(ready)
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/dir/a.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `window.log=['a']`)
		case "/dir/b.css":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `body {color:blue}`)
		case "/dir/c.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, `log.push('c')`)
		case "/dir/d.ttf":
			w.Header().Set("Content-Type", "font/ttf")
			w.Write(face)
		case "/dir/e.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{LoadImages: true, LoadFonts: true, Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	p.SetDeviceScaleFactor(1)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("waiting for early hints %v: %v", seen, err)
	}
	waitEval(t, p, `log.sort().join('')+'|'+getComputedStyle(document.body).color+'|'+document.querySelectorAll('link').length`, "acde|rgb(0, 0, 255)|1")
	if err := p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for path, count := range seen {
		if count != 1 {
			t.Errorf("%s requested %d times", path, count)
		}
	}
	if got := eval(t, p, `performance.getEntriesByType('resource').filter(e=>e.name.includes("/dir/")).map(e=>new URL(e.name).pathname).sort().join()`); got != "/dir/a.js,/dir/b.css,/dir/c.js,/dir/d.ttf,/dir/e.png" {
		t.Errorf("resource timing: %q", got)
	}
}

func TestCancelResponseLinks(t *testing.T) {
	for _, which := range []string{"header", "head"} {
		for _, action := range []string{"stop", "replace", "failed-body"} {
			t.Run(which+"/"+action, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				hint, aborted, finish := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/nav":
						w.Header().Set("Content-Type", "text/html;charset=utf-8")
						w.Header().Set("Content-Length", "1024")
						if which == "header" {
							w.Header().Add("Link", "</hint>;rel=preload;as=script")
						} else {
							fmt.Fprint(w, "<!doctype html><script src=/hint></script>")
						}
						w.(http.Flusher).Flush()
						select {
						case <-ctx.Done():
						case <-r.Context().Done():
						case <-finish: // truncate the body
						}
					case "/hint":
						hint <- struct{}{}
						select {
						case <-r.Context().Done():
							aborted <- struct{}{}
						case <-ctx.Done():
						}
					default:
						w.Header().Set("Content-Type", "text/html")
						fmt.Fprint(w, "<title>"+r.URL.Path+"</title>")
					}
				}))
				defer srv.Close()
				defer cancel()
				b := New(Options{Cache: MemoryCache()})
				defer b.Close()
				p := b.NewPage()
				if err := p.Navigate(ctx, srv.URL+"/live"); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				p.StartNavigation(srv.URL+"/nav", "", func(_ string, err error) { done <- err })
				select {
				case <-hint:
				case <-ctx.Done():
					t.Fatal("preload did not start")
				}
				if err := p.DoFirst(func(c *Context) {
					if c.Title() != "/live" || p.requests.inflight != 0 || p.fetching == nil || p.fetching.links == nil || p.fetching.links.requests.inflight != 1 {
						t.Error("preload changed the active document or its request count")
					}
				}); err != nil {
					t.Fatal(err)
				}
				want := "/live"
				switch action {
				case "stop":
					p.StopLoading()
				case "replace":
					want = "/new"
					if err := p.Navigate(ctx, srv.URL+want); err != nil {
						t.Fatal(err)
					}
				case "failed-body":
					close(finish)
				}
				select {
				case <-aborted:
				case <-ctx.Done():
					t.Fatal("preload not canceled")
				}
				select {
				case err := <-done:
					if err == nil {
						t.Error("navigation should have failed")
					}
				case <-ctx.Done():
					t.Fatal("no navigation callback")
				}
				if err := p.WaitIdle(ctx, 0); err != nil {
					t.Fatal(err)
				}
				if got := p.Title(); got != want {
					t.Errorf("got %q, want %q", got, want)
				}
			})
		}
	}
}

// The two network flushes leave the head open and split a tag. No Link
// header is involved. The server withholds the body until both downloads
// start. The page must then use those very responses, even with no-store.
func TestPreloadWhileReadingHead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	seen := map[string]int{}
	styles, scripts := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case "/doc":
			w.Header().Set("Content-Type", "text/html;charset=utf-8")
			fmt.Fprint(w, `<!doctype html><head><base href="/assets/">
				<template><link rel=stylesheet href=unused></template>
				<noscript><link rel=stylesheet href=unused></noscript>
				<script>window.order = "a"; const markup = "<link rel=stylesheet href=unused>"</script>
				<link rel=stylesheet href=app.css><script sr`)
			w.(http.Flusher).Flush()
			select {
			case <-styles:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(w, `c="app.js"></script><meta name=referrer content=no-referrer>
				<script src="private.js"></script>`)
			w.(http.Flusher).Flush()
			select {
			case <-scripts:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(w, `</head><body>ok<script>order += "d"</script>`)
		default:
			mu.Lock()
			defer mu.Unlock()
			path := r.URL.Path
			seen[path]++
			if seen[path] != 1 {
				t.Errorf("duplicate request for %s", path)
				return
			}
			switch path {
			case "/assets/app.css":
				close(styles)
				w.Header().Set("Content-Type", "text/css")
				fmt.Fprint(w, "html { color: blue }")
			case "/assets/app.js":
				close(scripts)
				w.Header().Set("Content-Type", "text/javascript")
				fmt.Fprint(w, `order += "b"`)
			case "/assets/private.js":
				if r.Referer() != "" {
					t.Error("ignored referrer policy")
				}
				w.Header().Set("Content-Type", "text/javascript")
				fmt.Fprint(w, `order += "c"`)
			default:
				t.Errorf("unexpected speculative request for %s", path)
			}
		}
	}))
	defer srv.Close()
	b := New(Options{Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL+"/doc"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `order + " " + getComputedStyle(document.body).color`); got != "abcd rgb(0, 0, 255)" {
		t.Fatal(got)
	}
}

func TestHeadReaderBoundaries(t *testing.T) {
	const tag = `<link rel="stylesheet" href="é.css">`
	for _, tc := range []struct{ ct, body, want string }{
		{"text/html;charset=utf-8", "<!doctype html>" + tag + "<body>" + tag, "é.css"},
		{"text/html", "\ufeff" + tag, "é.css"},
		{"text/html", "<meta charset=utf-8>" + tag, "é.css"},
		{"text/html", "<meta charset=shift_jis>" + tag, ""},
		{"text/html;charset=utf-8", "\xff\xfe" + tag, ""},
		{"text/html;charset=utf-8", tag + "<meta http-equiv=content-security-policy>" + tag, "é.css"},
		{"text/html;charset=utf-8", "<meta name=referrer content=no-referrer>" + tag, ""},
		{"text/html;charset=utf-8", "<!--" + strings.Repeat("a", headScanBytes) + "-->" + tag, ""},
	} {
		var href string
		s := &headReader{ReadCloser: io.NopCloser(strings.NewReader(tc.body)), length: -1, contentType: tc.ct,
			send: func(batch []*html.Node) {
				for _, el := range batch {
					if el.Parent != nil || el.FirstChild != nil {
						t.Fatal("shared a live scanner node")
					}
					href += attr(el, "href")
				}
			}}
		var out strings.Builder
		// Split a potential BOM, a tag, or the leading UTF-8 sequence.
		for _, size := range []int{1, 1, 2, 16, 16, 20, len(tc.body)} {
			b := make([]byte, size)
			n, _ := s.Read(b)
			out.Write(b[:n])
		}
		if out.String() != tc.body || href != tc.want {
			t.Errorf("%.46q: read %d of %d and found %q, want %q", tc.body, out.Len(), len(tc.body), href, tc.want)
		}
	}
}

func TestHeadReaderLargeScripts(t *testing.T) {
	const css = `<link rel=stylesheet href="late.css">`
	large := strings.Repeat("var a=1 < 2;", 70000)
	for _, tc := range []struct{ text, want string }{
		{large + "</ScRiPt >" + css, "late.css"},
		{large + "</scriptable>" + css + "</script>", ""},
		{large + "<!--<script></script>" + css + "--></script>" + css, "late.css"},
		{large + "</script><meta name=referrer content=no-referrer>" + css, ""},
		{strings.Repeat("x", headScriptBytes+headScanBytes) + "</script>" + css, ""},
	} {
		data := "<script>" + tc.text + "<body>"
		for _, size := range []int{137, 16 << 10, len(data)} {
			var href string
			s := &headReader{ReadCloser: io.NopCloser(strings.NewReader(data)), length: -1, contentType: "text/html;charset=utf-8",
				send: func(batch []*html.Node) {
					for _, n := range batch {
						href += attr(n, "href")
					}
				}}
			buf := make([]byte, size)
			total := 0
			for {
				n, err := s.Read(buf)
				total += n
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if total != len(data) || href != tc.want || s.read > headScanBytes+headScriptBytes {
				t.Fatalf("read %d of %d in %d-byte chunks, scanned %d, found %q, want %q", total, len(data), size, s.read, href, tc.want)
			}
		}
	}
}

func BenchmarkHeadReaderLargeScript(b *testing.B) {
	body := "<script>" + strings.Repeat("var a=1 < 2;", 70000) + "</script><link rel=stylesheet href=late.css><body>"
	buf := make([]byte, 4096)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		found := 0
		s := &headReader{ReadCloser: io.NopCloser(strings.NewReader(body)), length: -1, contentType: "text/html;charset=utf-8",
			send: func(batch []*html.Node) { found += len(batch) }}
		for !s.stopped {
			if _, err := s.Read(buf); err != nil {
				break
			}
		}
		if found != 1 {
			b.Fatal("missed late stylesheet")
		}
	}
}

// The final response headers are known before any markup arrives.
// Both the Link header and the scanner must obey them, including for
// hints the parser never consumes.
func TestResponseLinkPolicy(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/": `Content-Security-Policy: default-src 'none'; script-src 'nonce-good'; base-uri 'none'
Link: </blocked.js>; rel=preload; as=script, </bad.js>; rel=modulepreload
Link: </blocked.css>; rel=preload; as=style, </blocked.png>; rel=preload; as=image
Link: </ok.js>; rel=preload; as=script; nonce=good
Link: </blocked.html>; rel=prefetch

<!doctype html><head>
<base href="https://other.test/">
<link rel="stylesheet" href="style.css">
<script src="head.js"></script>
<script nonce=good src="ok.js"></script></head>`,
		"page.test/ok.js": "\n\nwindow.ran = (window.ran || 0) + 1",
	}}
	p, _ := policyPage(t, site, Options{LoadImages: true, Cache: MemoryCache()}, "https://page.test/")
	expect(t, p, "window.ran", "1")
	site.mu.Lock()
	defer site.mu.Unlock()
	if got := strings.Join(site.asked, ","); got != "https://page.test/,https://page.test/ok.js" {
		t.Errorf("unexpected downloads %s", got)
	}
}

func TestResponseLinkRequestHook(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/": `Link: </one.js>; rel=preload; as=script, </two.css>; rel=preload; as=style

<!doctype html><script src=one.js></script><link rel=stylesheet href=two.css>`,
		"page.test/two.css": "Location: https://other.test/redirected.css\n\n",
	}}
	var mu sync.Mutex
	var script, redirect bool
	o := Options{Hooks: Hooks{Request: func(r RequestInfo) error {
		if r.MainFrame || r.URL.Path == "/two.css" {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		script = script || r.Type == "Script" && r.URL.Path == "/one.js" && !r.Redirect
		redirect = redirect || r.Type == "Stylesheet" && r.URL.Host == "other.test" && r.Redirect
		return ErrBlocked
	}}}
	policyPage(t, site, o, "https://page.test/")
	mu.Lock()
	defer mu.Unlock()
	if !script || !redirect || site.saw("https://page.test/one.js") || site.saw("https://other.test/redirected.css") {
		t.Errorf("request hook decisions not applied, script=%v redirect=%v", script, redirect)
	}
}

func TestBlockedPreloadBeforeDocument(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("unexpected request %s", r.URL)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Security-Policy", "script-src 'none'")
		w.Header().Set("Link", "</blocked.js>; rel=preload; as=script")
		w.(http.Flusher).Flush()
		select {
		case <-release:
			fmt.Fprint(w, "<!doctype html><body>")
		case <-ctx.Done():
		}
	}))
	defer srv.Close()
	defer cancel()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	p.AddInitScript(`window.refused=[];addEventListener("securitypolicyviolation",e=>refused.push(e.blockedURI))`)
	result := make(chan error, 1)
	go func() { result <- p.Navigate(ctx, srv.URL) }()
	for {
		held := false
		if err := p.Do(func(*Context) {
			f := p.fetching
			held = f != nil && f.links != nil && len(f.links.violations) > 0
		}); err != nil {
			t.Fatal(err)
		}
		if held {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("navigation finished before body: %v", err)
		case <-ctx.Done():
			t.Fatal("blocked hint never reached the provisional document")
		case <-time.After(5 * time.Millisecond):
		}
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "refused.join()", srv.URL+"/blocked.js")
}
