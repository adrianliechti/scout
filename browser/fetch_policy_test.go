package browser

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestFetchPolicySource(t *testing.T) {
	for _, tc := range []struct {
		source, url  string
		redirect, ok bool
	}{
		{"'self'", "https://shop.test/s", false, true},
		{"'self'", "https://shop.test:8123/s", false, false},
		{"*.shop.test", "https://sub.shop.test/s", false, true},
		{"*.shop.test", "https://shop.test/s", false, false},
		{"*.shop.test", "https://noshop.test/s", false, false},
		{"shop.test:443", "https://shop.test/s", false, true},
		{"https://shop.test", "https://shop.test:443/s", false, true},
		{"shop.test:*", "https://shop.test:8000/s", false, true},
		{"https://shop.test/static/", "https://shop.test/static/js/a", false, true},
		{"https://shop.test/static/", "https://shop.test/static", false, false},
		{"https://shop.test/static/js", "https://shop.test/static%2Fjs", false, false},
		{"https://shop.test/static%2Fjs", "https://shop.test/static/js", false, false},
		{"https://shop.test/static%2Fjs/", "https://shop.test/static%2fjs/a", false, true},
		{"https://shop.test/static%2F", "https://shop.test/static/a", false, false},
		{"https://shop.test/static/js", "https://shop.test/%73tatic/js", false, true},
		{"https://shop.test/static/js", "https://shop.test/static/js/", false, false},
		{"https://shop.test/static/", "https://shop.test/index", true, true},
		{"https://shop.test/static/", "https://third.test/static/", true, false},
		{"https://user@shop.test", "https://shop.test/", false, false},
	} {
		u, err := url.Parse(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		self, _ := url.Parse("https://shop.test")
		policy := parseCSP([]string{"script-src " + tc.source}, self, false)[0]
		if _, got := policy.allows(cspSubject{directive: "script-src-elem", redirected: tc.redirect}, u); got != tc.ok {
			t.Errorf("matching %q against %q (redirect %v) got %v", tc.url, tc.source, tc.redirect, got)
		}
	}
}

func TestMixedContentBeforeDispatch(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<link rel=preload as=script href="http://other.test/a">
				<script src="http://other.test/a"></script>
				<link rel=stylesheet href="/redirect">`))
		case "/redirect":
			return siteResponse(r, 302, "text/plain", nil, "Location", "http://other.test/b")
		case "/loopback":
			if r.URL.Hostname() == "127.0.0.1" {
				return siteResponse(r, 200, "text/plain", []byte("local"), "Access-Control-Allow-Origin", "*")
			}
		}
		t.Errorf("unexpected request %s", r.URL)
		return siteResponse(r, 200, "text/plain", nil)
	})
	p := openStream(t, Options{Transport: site}, "https://shop.test/")
	if got := eval(t, p, `navigator.sendBeacon("http://other.test/d", "data")`); got != "false" {
		t.Errorf("insecure beacon was queued = %s", got)
	}
	got := evalAsync(t, p, `
		const read = u => fetch(u, {keepalive:true}).then(r => r.text(), e => e.name);
		const all = await Promise.all([read("http://other.test/c"), read("/redirect"), read("http://127.0.0.1/loopback")]); all.join()`)
	if got != "TypeError,TypeError,local" {
		t.Errorf("mixed content = %s", got)
	}
}

// A link and its consumer can have different permissions, in either order.
// A blocked preload mustn't make an authorized consumer fail either.
func TestFetchPolicyHintAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-test'; style-src 'nonce-test'")
			io.WriteString(w, `<!DOCTYPE html>
				<script nonce=test>window.log=''</script>
				<script>log+='bad-inline'</script>
				<link rel=preload as=script nonce=test href="/hint-only.js">
				<link rel=preload as=script href="/consumer.js">
				<link rel=preload as=style nonce=test href="/hint-only.css">
				<link rel=preload as=style href="/consumer.css">
				<link rel=stylesheet href="/hint-only.css">
				<link rel=stylesheet href="/consumer.css" nonce=test>
				<script src="/hint-only.js"></script>
				<script src="/consumer.js" nonce=test></script>
				<script type=module nonce=test src="/module.js"></script>
				<script src="/blocked.js"></script>
				<img src="/blocked.png">`)
		case "/hint-only.js", "/consumer.js", "/module.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprintf(w, "window.log+=%q", r.URL.Path)
		case "/hint-only.css":
			w.Header().Set("Content-Type", "text/css")
			io.WriteString(w, "body{padding-left:5px}")
		case "/consumer.css":
			w.Header().Set("Content-Type", "text/css")
			io.WriteString(w, "body{padding-right:7px}")
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `[window.log,getComputedStyle(document.body).paddingLeft,getComputedStyle(document.body).paddingRight].join()`); got != "/consumer.js/module.js,0px,7px" {
		t.Fatalf("applied resources: %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, target := range []string{"/hint-only.js", "/hint-only.css", "/consumer.js", "/consumer.css", "/module.js"} {
		if hits[target] != 1 {
			t.Errorf("%s got %d requests", target, hits[target])
		}
	}
}

func TestFetchPolicyRedirectAndMeta(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected cross-origin request %s", r.URL) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Security-Policy", "script-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self'")
			w.Header().Set("Link", "<"+other.URL+"/header>; rel=preload; as=script")
			fmt.Fprintf(w, `<!DOCTYPE html>
				<script>window.log=[]; fetch("/redirect").catch(()=>log.push("redirect")); fetch(%q).catch(()=>log.push("direct"))</script>
				<script src="/redirect"></script>
				<meta http-equiv="Content-Security-Policy" content="img-src 'none'; script-src 'none'">
				<script src="/after.js"></script>
				<link rel=preload as=image href="/image"><img src="/image">`, other.URL+"/direct")
		case "/redirect":
			http.Redirect(w, r, other.URL+"/target", http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer srv.Close()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "log.sort().join()", "direct,redirect")
	if err := p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

func TestDynamicInlinePolicy(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html>
<meta http-equiv="Content-Security-Policy" content="script-src 'nonce-trusted' 'strict-dynamic'">
<script nonce=trusted>let ran = ""</script>
<script>ran += "parser"</script>
<script id=empty></script>
<template id=tpl><script>ran += "t"</script></template>
<script nonce=trusted>
  document.write("<script>ran += 'write'<\/script>");
  const s = document.createElement("script");
  s.textContent = "ran += 'a'";
  document.head.appendChild(s);
  document.head.appendChild(document.querySelector("#tpl").content);
  document.querySelector("#empty").textContent = "ran += 'b'";
</script>`)
	if got := eval(t, p, "ran"); got != "atb" {
		t.Fatal(got)
	}
	// A second enforcing policy must agree, even on dynamic scripts.
	policies := parseCSP([]string{"script-src 'nonce-trusted' 'strict-dynamic'", "script-src 'nonce-other'"}, nil, false)
	allows := func(nonce string, dynamic bool) bool {
		for _, p := range policies {
			if _, ok := p.allowsInline(inlineCode{directive: "script-src-elem", nonce: nonce, src: "x", element: true, dynamic: dynamic}); !ok {
				return false
			}
		}
		return true
	}
	if allows("", true) || !allows("other", true) || allows("other", false) {
		t.Fatal("inline script did not satisfy all policies")
	}
}
