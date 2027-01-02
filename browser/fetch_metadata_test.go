package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// TestFetchMetadata checks the request headers of navigations and of the
// subresources a document loads against what Chrome sends.
func TestFetchMetadata(t *testing.T) {
	var mu sync.Mutex
	got := map[string]http.Header{}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got["other"+r.URL.Path] = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>other</title>`))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Clone()
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><link rel=stylesheet href=/s.css><script src=/a.js></script>
<img src=/i.png><img src=/c.png crossorigin><script type=module src=/m.js></script>
<iframe src=/f></iframe><a id=go href=/next>next</a> <a id=go2 href=/next2>next</a>`))
		case "/s.css":
			w.Header().Set("Content-Type", "text/css")
		case "/a.js":
			w.Header().Set("Content-Type", "text/javascript")
		case "/away":
			http.Redirect(w, r, other.URL+"/landed", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><title>x</title>`))
		}
	}))
	defer srv.Close()
	b := New(Options{UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	wait := func(path string) http.Header {
		t.Helper()
		for i := 0; i < 200; i++ {
			mu.Lock()
			h := got[path]
			mu.Unlock()
			if h != nil {
				return h
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no request for %s", path)
		return nil
	}
	check := func(path, site, mode, user, dest string) {
		t.Helper()
		h := wait(path)
		g := [4]string{h.Get("Sec-Fetch-Site"), h.Get("Sec-Fetch-Mode"), h.Get("Sec-Fetch-User"), h.Get("Sec-Fetch-Dest")}
		if want := [4]string{site, mode, user, dest}; g != want {
			t.Errorf("%s: Sec-Fetch-Site/Mode/User/Dest = %q, want %q", path, g, want)
		}
	}
	check("/", "none", "navigate", "?1", "document")
	check("/s.css", "same-origin", "no-cors", "", "style")
	check("/a.js", "same-origin", "no-cors", "", "script")
	check("/i.png", "same-origin", "no-cors", "", "image")
	// crossorigin images and module scripts are CORS requests.
	check("/c.png", "same-origin", "cors", "", "image")
	check("/m.js", "same-origin", "cors", "", "script")
	check("/f", "same-origin", "navigate", "", "iframe")
	doc := wait("/")
	if g := doc.Get("Accept"); g != "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7" {
		t.Errorf("document Accept = %q", g)
	}
	if doc.Get("Upgrade-Insecure-Requests") != "1" {
		t.Errorf("document Upgrade-Insecure-Requests = %q", doc.Get("Upgrade-Insecure-Requests"))
	}
	if wait("/f").Get("Upgrade-Insecure-Requests") != "1" {
		t.Error("iframe navigation lacks Upgrade-Insecure-Requests")
	}
	// A link in a blank popup navigates from the popup's inherited origin.
	eval(t, p, `{ const w = window.open(), a = w.document.createElement('a');
a.href = location.origin + '/from-blank'; w.document.body.append(a); a.click(); }`)
	check("/from-blank", "same-origin", "navigate", "", "document")
	// A link clicked from script is no user activation; one the user
	// clicks is.
	eval(t, p, `document.getElementById('go2').click()`)
	check("/next2", "same-origin", "navigate", "", "document")
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	var x, y float64
	fmt.Sscan(eval(t, p, `{ const r = document.getElementById('go').getBoundingClientRect(); (r.x + 2) + ' ' + (r.y + 2) }`), &x, &y)
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: x, Y: y, Button: 0, Buttons: 1, ClickCount: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: x, Y: y, Button: 0, ClickCount: 1})
	})
	check("/next", "same-origin", "navigate", "?1", "document")
	if err := p.WaitIdle(ctx, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// A script navigation that redirects to another origin of the same
	// site widens the site.
	eval(t, p, `location.href = '/away'`)
	check("/away", "same-origin", "navigate", "", "document")
	check("other/landed", "same-site", "navigate", "", "document")
}

// TestOriginHeader checks the Origin header of fetch() and XHR requests as
// Chrome sends it: on CORS requests to another origin, on same-origin
// requests that are not GET or HEAD, and "null" after a redirect through a
// third origin.
func TestOriginHeader(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{}
	record := func(name string, r *http.Request) {
		mu.Lock()
		got[name] = r.Header.Values("Origin")
		mu.Unlock()
	}
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("third"+r.URL.Path, r)
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}))
	defer third.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("other"+r.URL.Path, r)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.URL.Path == "/bounce" {
			http.Redirect(w, r, third.URL+"/end", http.StatusFound)
			return
		}
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record(r.URL.Path, r)
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>o</title>`))
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	await(t, p, `Promise.all([
		fetch('/get'), fetch('/post', { method: 'POST', body: 'x' }),
		fetch('`+other.URL+`/cors'), fetch('`+other.URL+`/nocors', { mode: 'no-cors' }),
		fetch('`+other.URL+`/bounce'),
		new Promise((r) => { const x = new XMLHttpRequest(); x.open('GET', '`+other.URL+`/xhr'); x.onloadend = r; x.send(); }),
	]).then(() => 'ok')`)
	origin := srv.URL
	for path, want := range map[string]string{"/get": "", "/post": origin, "other/cors": origin, "other/nocors": "",
		"other/bounce": origin, "third/end": "null", "other/xhr": origin} {
		mu.Lock()
		h := got[path]
		mu.Unlock()
		g := ""
		if len(h) > 0 {
			g = h[0]
		}
		if g != want || len(h) > 1 {
			t.Errorf("%s: Origin %q, want %q", path, h, want)
		}
	}
}

// A document can suppress Referer without losing the Origin that a
// same-origin API checks on a CORS-mode POST.
func TestOriginWithNoReferrer(t *testing.T) {
	const origin = "https://app.test"
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(`<meta name=referrer content=no-referrer>`),
				"Referrer-Policy", "same-origin", "Set-Cookie", "__Host-session=test; Path=/; Secure; HttpOnly")
		}
		if r.Referer() != "" || r.Header.Get("Cookie") != "__Host-session=test" {
			t.Errorf("%s: Referer %q, Cookie %q", r.URL.Path, r.Referer(), r.Header.Get("Cookie"))
		}
		if r.URL.Path == "/preview" && r.Header.Get("Origin") != origin {
			return siteResponse(r, 403, "text/plain", []byte(r.Header.Get("Origin")))
		}
		return siteResponse(r, 200, "text/plain", []byte(r.Header.Get("Origin")))
	})
	p := openStream(t, Options{Transport: site}, origin+"/")
	for _, tc := range []struct{ request, want string }{
		{`fetch('/preview', {method:'POST', headers:{'Content-Type':'application/json'}, body:'{}'})`, "200 " + origin},
		{`fetch('/get')`, "200 absent"},
		{`fetch('/post', {method:'POST', mode:'same-origin'})`, "200 null"},
		{`fetch('/post', {method:'POST', mode:'no-cors'})`, "200 null"},
	} {
		if got := await(t, p, tc.request+`.then(async r => r.status + ' ' + (await r.text() || 'absent'))`); got != tc.want {
			t.Errorf("%s: status and Origin = %q, want %q", tc.request, got, tc.want)
		}
	}
	got := await(t, p, `new Promise(ok => {
		const x = new XMLHttpRequest();
		x.open('POST', '/preview');
		x.setRequestHeader('Content-Type', 'application/json');
		x.onloadend = () => ok(x.status + ' ' + x.responseText);
		x.send('{}');
	})`)
	if got != "200 "+origin {
		t.Errorf("XHR status and Origin = %q", got)
	}
}
