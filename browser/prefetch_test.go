package browser

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrefetchForNavigation(t *testing.T) {
	for _, tc := range []struct {
		name, cache, vary string
		hits              int32
	}{
		{"cacheable", "public, max-age=60", "", 1},
		{"no-store", "no-store", "", 2},
		{"vary", "max-age=60", "Sec-Purpose", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var hits atomic.Int32
			arrived, release := make(chan struct{}, 2), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					w.Header().Set("Link", "</next#header>; rel=prefetch; referrerpolicy=no-referrer")
					io.WriteString(w, `<!DOCTYPE html><script>let order = ''; window.onload = () => order += 'w'</script>
						<link rel=prefetch href="/next#a" referrerpolicy=no-referrer onload="order+='a'">
						<link rel=prefetch href="/next#b" referrerpolicy=no-referrer onload="order+='b'">`)
				case "/next":
					hit := hits.Add(1)
					if r.Header.Get("Sec-Purpose") == "prefetch" {
						for k, want := range map[string]string{"Sec-Fetch-Dest": "empty", "Priority": "u=7, i", "Referer": ""} {
							if v := r.Header.Get(k); v != want {
								t.Errorf("%s=%q, want %q", k, v, want)
							}
						}
						arrived <- struct{}{}
						select {
						case <-release:
						case <-r.Context().Done():
							return
						case <-ctx.Done():
							return
						}
					}
					w.Header().Set("Cache-Control", tc.cache)
					if tc.vary != "" {
						w.Header().Set("Vary", tc.vary)
					}
					fmt.Fprintf(w, "<!DOCTYPE html><title>hit%d</title>", hit)
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			defer srv.Close()
			b := New(Options{Cache: MemoryCache()})
			defer b.Close()
			p := b.NewPage()
			if err := p.Navigate(ctx, srv.URL); err != nil {
				t.Fatal(err)
			}
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("prefetch never started")
			}
			if got := eval(t, p, "order"); got != "w" {
				t.Fatalf("load order %q", got)
			}
			close(release)
			waitEval(t, p, "order", "wab")
			if err := p.WaitIdle(ctx, 0); err != nil {
				t.Fatal(err)
			}
			if n := hits.Load(); n != 1 {
				t.Fatalf("duplicate prefetch: %d", n)
			}
			if err := p.Navigate(ctx, srv.URL+"/next"); err != nil {
				t.Fatal(err)
			}
			if got := eval(t, p, "document.title"); got != fmt.Sprintf("hit%d", tc.hits) || hits.Load() != tc.hits {
				t.Fatalf("title %q after %d requests, want %d", got, hits.Load(), tc.hits)
			}
		})
	}
}

func TestPrefetchCancellation(t *testing.T) {
	for _, action := range []string{"stop", "navigate", "fetch"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			arrived, ended := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					io.WriteString(w, `<!DOCTYPE html><link rel=prefetch href=/next><link rel=prefetch href=/later>`)
				case "/next":
					if r.Header.Get("Sec-Purpose") != "prefetch" {
						if r.Header.Get("Sec-Fetch-Dest") == "empty" {
							io.WriteString(w, "active")
							return
						}
						io.WriteString(w, `<title>actual</title>`)
						return
					}
					close(arrived)
					select {
					case <-r.Context().Done():
						close(ended)
					case <-ctx.Done():
					}
				default:
					if action != "fetch" || r.URL.Path != "/later" {
						t.Errorf("unexpected request %s", r.URL)
					}
				}
			}))
			defer srv.Close()
			b := New(Options{Cache: MemoryCache()})
			defer b.Close()
			p := b.NewPage()
			if err := p.Navigate(ctx, srv.URL); err != nil {
				t.Fatal(err)
			}
			select {
			case <-arrived:
			case <-ctx.Done():
				t.Fatal("prefetch never started")
			}
			switch action {
			case "stop":
				p.StopLoading()
			case "fetch":
				eval(t, p, `window.actual = ""; fetch("/next").then(r=>r.text()).then(s=>actual=s); 0`)
				waitEval(t, p, "actual", "active")
			case "navigate":
				if err := p.Navigate(ctx, srv.URL+"/next"); err != nil {
					t.Fatal(err)
				}
				if got := eval(t, p, "document.title"); got != "actual" {
					t.Fatal(got)
				}
			}
			select {
			case <-ended:
			case <-ctx.Done():
				t.Fatal("request not canceled")
			}
			if err := p.WaitIdle(ctx, 0); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrefetchBoundaries(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("cross-origin prefetch %s", r.URL) }))
	defer other.Close()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			fmt.Fprintf(w, `<!DOCTYPE html><script>let statusLog=''</script>
				<link rel=prefetch href="%s">
				<link rel=prefetch media=print href=/print>
				<link id=gone rel=prefetch href=/removed>
				<link id=changed rel=prefetch href=/stale>
				<script>gone.remove();changed.href='%s'</script>
				<link rel=prefetch href=/big onerror="statusLog+='b'">
				<link rel=prefetch href=/redirect onerror="statusLog+='r'">`, other.URL, other.URL)
		case "/big":
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Content-Length", strconv.Itoa(maxPrefetchBytes+1))
			w.WriteHeader(200)
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case "/blocked":
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			w.Header().Set("Link", "</header>; rel=prefetch")
			io.WriteString(w, `<!DOCTYPE html><link rel=prefetch href=/blocked-resource>`)
		case "/many":
			io.WriteString(w, "<!DOCTYPE html>")
			for i := range maxPrefetches + 4 {
				fmt.Fprintf(w, `<link rel=prefetch href="/item?%d">`, i)
			}
		case "/item":
			count.Add(1)
		default:
			t.Errorf("unexpected prefetch %s", r.URL)
		}
	}))
	defer srv.Close()
	b := New(Options{Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	for _, path := range []string{"/", "/blocked", "/many"} {
		if err := p.Navigate(ctx, srv.URL+path); err != nil {
			t.Fatal(err)
		}
		if err := p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if path == "/" {
			if got := eval(t, p, "statusLog"); got != "br" {
				t.Errorf("error events %q", got)
			}
		}
	}
	if n := count.Load(); n != maxPrefetches {
		t.Errorf("got %d prefetches, want %d", n, maxPrefetches)
	}
}

func TestPrefetchAnonymousScript(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const site = "https://pages.test"
	const cdn = "https://cdn.test"
	var hits atomic.Int32
	b := New(Options{Cache: MemoryCache(), Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<script>let events='';window.executed=0</script>
				<link rel=prefetch as=script crossorigin href="https://cdn.test/next.js" onload="events+='s'">
				<link rel=prefetch as=script crossorigin href="https://cdn.test/denied.js" onerror="events+='x'">
				<link rel=prefetch as=script crossorigin=use-credentials href="https://cdn.test/private">
				<link rel=prefetch as=script href="https://cdn.test/no-cors">
				<link rel=prefetch crossorigin href="https://cdn.test/document">
				<link rel=prefetch as=script crossorigin href="http://cdn.test/insecure">
				<link rel=prefetch as=script crossorigin href="https://other.test/blocked" onerror="events+='b'">`),
				"Content-Security-Policy", "default-src 'self' https://cdn.test; script-src 'unsafe-inline' https://cdn.test")
		case "/next.js", "/denied.js":
			if r.Header.Get("Origin") != site || r.Header.Get("Sec-Purpose") != "prefetch" ||
				r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Error("expected an anonymous CORS prefetch")
			}
			if r.URL.Path == "/denied.js" {
				return siteResponse(r, 200, "text/javascript", nil)
			}
			hits.Add(1)
			return siteResponse(r, 200, "text/javascript", []byte("window.executed++"),
				"Cache-Control", "public, max-age=60", "Access-Control-Allow-Origin", site, "Set-Cookie", "extra=1; SameSite=None; Secure")
		default:
			t.Errorf("unexpected request %s", r.URL)
			return siteResponse(r, 404, "text/plain", nil)
		}
	})})
	defer b.Close()
	u, _ := url.Parse(cdn + "/")
	b.jar.SetCookies(u, []*http.Cookie{{Name: "state", Value: "private", Secure: true, SameSite: http.SameSiteNoneMode}})
	p := b.NewPage()
	p.SetExtraHeaders(http.Header{"Authorization": {"test"}})
	if err := p.Navigate(ctx, site+"/"); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "events", "sxb")
	if got := b.jar.Cookies(u); len(got) != 1 || got[0].Name != "state" {
		t.Error("anonymous prefetch changed cookies")
	}
	if got := eval(t, p, "executed"); got != "0" {
		t.Error("prefetch executed code")
	}
	p.SetExtraHeaders(nil)
	eval(t, p, `const s=document.createElement("script");s.crossOrigin="anonymous";s.src="https://cdn.test/next.js";document.head.append(s);0`)
	waitEval(t, p, "executed", "1")
	if n := hits.Load(); n != 1 {
		t.Errorf("script fetched %d times", n)
	}
}

func TestPrefetchByteBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	body := make([]byte, maxPrefetchBytes)
	var hits atomic.Int32
	b := New(Options{Cache: MemoryCache(), Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<script>let events=""</script>
				<link rel=prefetch href="/a" onload="events+='a'">
				<link rel=prefetch href="/b" onload="events+='b'">
				<link rel=prefetch href="/c" onload="events+='c'">
				<link rel=prefetch href="/d" onerror="events+='d'">`))
		}
		hits.Add(1)
		return siteResponse(r, 200, "application/octet-stream", body, "Cache-Control", "max-age=60")
	})})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, "https://pages.test/"); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "events", "abcd")
	if n := hits.Load(); n != prefetchBudget/maxPrefetchBytes {
		t.Errorf("got %d prefetches", n)
	}
}

// A hidden page can change routes many times before its first prefetch.
// Discarded hints must release both their nodes and their queue slots.
func TestPrefetchDetachedLinks(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			io.WriteString(w, "<!DOCTYPE html><body><main></main>")
		case "/next":
			hits.Add(1)
			io.WriteString(w, "warmed")
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	b := New(Options{Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), srv.URL); err != nil {
		t.Fatal(err)
	}
	p.SetVisible(false)
	if got := eval(t, p, `
		let order = "";
		const main = document.querySelector("main");
		function hint(href, name) {
			const link = document.createElement("link");
			link.rel = "prefetch";
			link.href = href;
			link.onload = () => order += name;
			main.appendChild(link);
			return link;
		}
		for (let i = 0; i < 32; i++) {
			const a = hint("/discard/"+i, "x");
			a.href = "/other/"+i;
			if (i % 2) a.remove();
			else main.replaceChildren();
		}
		const a = hint("/next", "a"), b = hint("/next", "b");
		a.remove();
		main.appendChild(a);
		const c = hint("/next", "x");
		c.rel = "icon";
		order`); got != "" {
		t.Fatal(got)
	}
	if err := p.Do(func(c *Context) {
		if n := len(c.css.links); n != 2 {
			t.Errorf("kept %d links, want 2", n)
		}
		q := c.prefetchQueue
		if q == nil || q.next != 0 || len(q.jobs) != 1 || len(q.jobs[0].links) != 2 {
			t.Errorf("want just the two live hints in one pending job, got %+v", q)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !t.Failed() {
		p.SetVisible(true)
		waitEval(t, p, "order", "ba")
		if hits.Load() != 1 {
			t.Errorf("prefetched %d times", hits.Load())
		}
	}
}
