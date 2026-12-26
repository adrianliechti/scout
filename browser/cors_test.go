package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// corsSite is a site and another one, which logs its requests and allows
// other origins a few things.
type corsSite struct {
	site, api string
	mu        sync.Mutex
	log       []string
}

func (s *corsSite) take() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := strings.Join(s.log, "; ")
	s.log = nil
	return out
}

func newCORSSite(t *testing.T) *corsSite {
	s := &corsSite{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		line := r.Method + " " + r.URL.Path
		for _, k := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers", "Cookie"} {
			if v := r.Header.Get(k); v != "" && !(k == "Origin" && v == s.site) {
				line += " " + strings.TrimPrefix(k, "Access-Control-Request-") + "=" + v
			}
		}
		if r.Method == http.MethodOptions && (r.Header.Get("Sec-Ch-Ua") != "" || r.Header.Get("Sec-Fetch-Mode") != "cors" || r.Header.Get("User-Agent") == "") {
			line += fmt.Sprint(" ", r.Header)
		}
		s.mu.Lock()
		s.log = append(s.log, line)
		s.mu.Unlock()
		h := w.Header()
		if r.URL.Path != "/closed" {
			h.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			h.Set("Access-Control-Allow-Credentials", "true")
		}
		if r.URL.Path == "/any" {
			h.Set("Access-Control-Allow-Methods", "*")
			h.Set("Access-Control-Allow-Headers", "*")
			h.Set("Access-Control-Max-Age", "0")
		} else {
			h.Set("Access-Control-Allow-Methods", "PUT, DELETE")
			h.Set("Access-Control-Allow-Headers", "x-a, Content-Type")
			h.Set("Access-Control-Max-Age", "60")
		}
		if to := r.URL.Query().Get("to"); to != "" && r.Method != http.MethodOptions {
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, "ok")
	}))
	t.Cleanup(api.Close)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<!doctype html><title>x</title>")
	}))
	t.Cleanup(page.Close)
	// (127.0.0.1 and localhost are different sites)
	s.site, s.api = page.URL, strings.Replace(api.URL, "127.0.0.1", "localhost", 1)
	return s
}

// Page code may expose different URLs to scripts. Internal requests and
// origin checks must still use the actual records, including for redirects.
func TestCORSInternalURLRecords(t *testing.T) {
	s := newCORSSite(t)
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), s.site+"/"); err != nil {
		t.Fatal(err)
	}
	got := await(t, p, fmt.Sprintf(`(async () => {
		Object.defineProperties(URL.prototype, {
			href: {get() { return %q + '/rewritten' }},
			origin: {get() { return %q }}
		});
		const request = new Request('/ok', {referrer: %q + '/ref'});
		const response = await fetch(request);
		const xhrURL = await new Promise(resolve => {
			const xhr = new XMLHttpRequest();
			xhr.open('GET', '/ok');
			xhr.onloadend = () => resolve(xhr.responseURL);
			xhr.send();
		});
		const closed = await fetch(%q + '/closed').then(() => 'allowed', () => 'blocked');
		return [request.url, request.referrer, Response.redirect('/r').headers.get('location'),
			response.type, xhrURL, closed].join();
	})()`, s.api, s.site, s.api, s.api))
	want := s.site + "/ok,about:client," + s.site + "/r,basic," + s.site + "/ok,blocked"
	if requests := s.take(); got != want || requests != "GET /closed" {
		t.Errorf("request results = %q, want %q, other origin got %q", got, want, requests)
	}
}

// What goes to another origin after a preflight only, and what of it the
// server's answer allows. (As recorded from Chrome.)
func TestCORSPreflight(t *testing.T) {
	s := newCORSSite(t)
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), s.site+"/"); err != nil {
		t.Fatal(err)
	}
	const failed = "TypeError: Failed to fetch"
	for _, c := range []struct{ url, init, want, requests string }{
		{"/put", `{method: 'PUT', headers: {'X-A': '1', 'content-type': 'application/json'}, body: '{}'}`, "200",
			"OPTIONS /put Method=PUT Headers=content-type,x-a; PUT /put"},
		{"/put", `{method: 'PUT', headers: {'X-A': '2'}}`, "200", "PUT /put"}, // (Max-Age)
		{"/put", `{method: 'DELETE', credentials: 'include'}`, "200", "OPTIONS /put Method=DELETE; DELETE /put"},
		{"/patch", `{method: 'PATCH'}`, failed, "OPTIONS /patch Method=PATCH"},
		{"/header", `{headers: {'x-b': '1'}}`, failed, "OPTIONS /header Method=GET Headers=x-b"},
		{"/closed", `{method: 'PUT'}`, failed, "OPTIONS /closed Method=PUT"},
		{"/closed", `{}`, failed, "GET /closed"},
		{"/any", `{method: 'PATCH', headers: {'x-b': '1'}}`, "200", "OPTIONS /any Method=PATCH Headers=x-b; PATCH /any"},
		{"/any", `{method: 'PATCH', credentials: 'include'}`, failed, "OPTIONS /any Method=PATCH"},
		{"/any", `{headers: {authorization: 'x'}}`, failed, "OPTIONS /any Method=GET Headers=authorization"},
		// what a form or a link can send needs none
		{"/simple", `{method: 'POST', body: 'x'}`, "200", "POST /simple"},
		{"/simple", `{method: 'POST', body: new URLSearchParams('a=1')}`, "200", "POST /simple"},
		{"/simple", `{method: 'POST', body: new FormData()}`, "200", "POST /simple"},
		{"/simple", `{headers: {accept: 'application/json', range: 'bytes=0-10', 'accept-language': 'de', dpr: '2'}}`, "200", "GET /simple"},
		{"/long", `{headers: {accept: 'a'.repeat(200)}}`, failed, "OPTIONS /long Method=GET Headers=accept"},
		{"/range", `{headers: {range: 'bytes=-10'}}`, failed, "OPTIONS /range Method=GET Headers=range"},
		{"/nocors", `{mode: 'no-cors', method: 'POST', body: '{}', headers: {'content-type': 'application/json'}}`, "0", "POST /nocors"},
		// redirects
		{"/r?to=/end", `{}`, "200", "GET /r; GET /end"},
		{"/r1?to=/end1", `{method: 'PUT'}`, "200", "OPTIONS /r1 Method=PUT; PUT /r1; OPTIONS /end1 Method=PUT; PUT /end1"},
		{"/closed?to=/end2", `{}`, failed, "GET /closed"},
	} {
		s.take()
		got := await(t, p, fmt.Sprintf(`fetch(%q, %s).then((r) => r.status, String)`, s.api+c.url, c.init))
		if log := s.take(); got != c.want || log != c.requests {
			t.Errorf("%s %s = %q, want %q\n got %s\nwant %s", c.url, c.init, got, c.want, log, c.requests)
		}
	}
	// from the own origin, by a redirect
	if got := await(t, p, fmt.Sprintf(`fetch('/?to=' + encodeURIComponent(%q), {method: 'PUT'}).then((r) => r.status + r.type, String)`, s.api+"/own")); got != "200cors" {
		t.Errorf("redirected: %q", got)
	}
	if got, want := s.take(), "OPTIONS /own Method=PUT; PUT /own"; got != want {
		t.Errorf("redirected: %s, want %s", got, want)
	}
	// XMLHttpRequest: also when it has upload listeners; and beacons
	xhr := `new Promise((ok) => { const x = new XMLHttpRequest(); %s; x.open('POST', %q); x.onloadend = () => ok(x.status); x.send('x'); })`
	await(t, p, fmt.Sprintf(xhr, "", s.api+"/x1"))
	await(t, p, fmt.Sprintf(xhr, "x.upload.onload = () => {}", s.api+"/x2"))
	if got, want := s.take(), "POST /x1; OPTIONS /x2 Method=POST; POST /x2"; got != want {
		t.Errorf("XMLHttpRequest: %s, want %s", got, want)
	}
	for _, typ := range []string{"text/plain", "application/json"} {
		eval(t, p, fmt.Sprintf(`navigator.sendBeacon(%q, new Blob(['{}'], {type: %q}))`, s.api+"/beacon", typ))
		if err := p.WaitIdle(t.Context(), 20*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := s.take(), "POST /beacon; OPTIONS /beacon Method=POST Headers=content-type; POST /beacon"; got != want {
		t.Errorf("sendBeacon: %s, want %s", got, want)
	}
}

// Documents without an address of their own read what their origin may:
// srcdoc ones that of their parent, sandboxed ones nothing that is not
// open to all.
func TestCORSInheritedOrigin(t *testing.T) {
	s := newCORSSite(t)
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), s.site+"/"); err != nil {
		t.Fatal(err)
	}
	read := func(attrs string) string {
		return await(t, p, fmt.Sprintf(`new Promise((ok) => {
			onmessage = (e) => ok(e.data);
			const f = document.createElement('iframe');
			f.srcdoc = "<body><script>const get = (u, o) => fetch(u, o).then((r) => r.type, (e) => e.name);"
				+ "Promise.all([get('%[1]s/'), get('%[2]s/closed'), get('%[2]s/open', {credentials: 'include'})]).then((r) => parent.postMessage(r.join(), '*'))<"+"/script>";
			%[3]s
			document.body.append(f);
		})`, s.site, s.api, attrs))
	}
	if got, want := read(""), "basic,TypeError,cors"; got != want {
		t.Errorf("srcdoc: %s, want %s", got, want)
	}
	if got, want := read("f.setAttribute('sandbox', 'allow-scripts');"), "TypeError,TypeError,cors"; got != want {
		t.Errorf("sandboxed: %s, want %s", got, want)
	}
	if log := strings.Split(s.take(), "; "); !slices.Contains(log, "GET /open Origin=null") {
		t.Errorf("requests: %q", log)
	}
}
