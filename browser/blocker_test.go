package browser

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestContentBlocker(t *testing.T) {
	const page = `<!doctype html>
<script src="https://ads.test/ad.js"></script>
<script src="https://ads.test/allowed.js"></script>
<main><div class="box promo" style="display:block!important">Sponsored</div>
<div id="consent">Cookie banner</div><div data-offer>Offer</div>
<a href="https://ads.test/go/link">Ad link</a>
<p class="keep">Article</p></main>`
	var ads, blocked atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Host == "news.test" {
			return siteResponse(r, 200, "text/html", []byte(page))
		}
		if r.URL.Path == "/ad.js" {
			ads.Add(1)
		}
		return siteResponse(r, 200, "text/javascript", []byte("window.runs=(window.runs||0)+1"), "Cache-Control", "max-age=3600")
	})
	var blocker ContentBlocker
	b := New(Options{Transport: site, ContentBlocker: &blocker, Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	p.Subscribe(func(e Event) {
		if f, ok := e.(RequestFinishedEvent); ok && errors.Is(f.Err, errBlocked) {
			blocked.Add(1)
		}
	})
	load := func(path string) string {
		t.Helper()
		if err := p.Navigate(t.Context(), "https://news.test/"+path); err != nil {
			t.Fatal(err)
		}
		return eval(t, p, "document.body.innerText")
	}
	plain := load("first")
	if !strings.Contains(plain, "Cookie banner") || eval(t, p, "runs") != "2" {
		t.Fatal("zero-value blocker changed the page")
	}
	blocker.SetLists(`||ads.test^$third-party,script
@@||ads.test/allowed.js$script
##.promo
###consent
##.keep
news.test#@#.keep
##a[href^="https://ads.test/go/"]
news.test##main > [data-offer]`)
	if got := load("second"); strings.TrimSpace(got) != "Article" {
		t.Errorf("visible text: %q", got)
	}
	if got := eval(t, p, "runs"); got != "1" || ads.Load() != 1 || blocked.Load() == 0 {
		t.Errorf("script ran from network or cache: runs=%s, ad requests=%d, blocked events=%d", got, ads.Load(), blocked.Load())
	}
	if got := eval(t, p, `[document.cookie, document.styleSheets.length, document.querySelectorAll('main > *').length].join(',')`); got != ",0,5" {
		t.Errorf("filter modified cookies, page stylesheets or DOM: %q", got)
	}
	// Check both the direct id/class lookups and the CSS selector index
	// after the page changes attributes and adds another banner.
	if got := eval(t, p, `(() => {
		const main = document.querySelector('main');
		main.querySelector('.promo').className = 'box';
		main.querySelector('#consent').id = 'notice';
		main.querySelector('[data-offer]').removeAttribute('data-offer');
		main.querySelector('a').href = '/story';
		const late = main.appendChild(document.createElement('div'));
		late.textContent = 'Late';
		const visible = () => getComputedStyle(late).display;
		const before = visible();
		late.classList.add('promo');
		return [main.innerText.includes('Late'), before, visible(),
			...Array.from(main.children, el => getComputedStyle(el).display)].join(',');
	})()`); got != "false,block,none,block,block,block,inline,block,none" {
		t.Errorf("dynamic hiding: %s", got)
	}
	blocker.SetLists()
	if got := load("third"); got != plain || eval(t, p, "runs") != "2" {
		t.Errorf("turning off filtering did not restore the page: %q", got)
	}
}

func TestContentBlockerRequests(t *testing.T) {
	var blocked atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte("<!doctype html><title>Welcome</title>"))
		case "/redirect":
			return siteResponse(r, 302, "text/plain", nil, "Location", "https://track.test/log")
		}
		blocked.Add(1)
		return siteResponse(r, 200, "text/plain", []byte("unexpected"))
	})
	var blocker ContentBlocker
	blocker.SetLists(`||news.test^$subdocument
||track.test^$xmlhttprequest,third-party,domain=news.test`)
	b := New(Options{Transport: site, ContentBlocker: &blocker})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://news.test/"); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{"https://track.test/log", "/redirect"} {
		src := fmt.Sprintf(`fetch(%q, { method: 'PUT' }).then(() => 'loaded', String)`, dest)
		if got := await(t, p, src); got != "TypeError: Failed to fetch" {
			t.Errorf("%s: %s", dest, got)
		}
	}
	if blocked.Load() != 0 {
		t.Fatalf("sent %d blocked requests, including preflight or redirect", blocked.Load())
	}
	req := resourceRequest{url: mustParse("https://news.test/"), typ: "Document", dest: "iframe"}
	if _, err := p.doRequest(t.Context(), req); !errors.Is(err, errBlocked) {
		t.Errorf("subdocument: got %v, want blocked", err)
	}
	req.dest = "object"
	if blocker.blocks(&req, req.url) {
		t.Error("subdocument rule wrongly applied to an object")
	}
	blocker.SetLists("||news.test^$object")
	if !blocker.blocks(&req, req.url) {
		t.Error("failed to apply object rule")
	}
}

func TestContentBlockerWebSocket(t *testing.T) {
	var dials atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		http.Error(w, "unexpected connection", 403)
	}))
	defer server.Close()
	var blocker ContentBlocker
	blocker.SetLists("||127.0.0.1^$websocket")
	b := New(Options{ContentBlocker: &blocker})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "data:text/html,hello"); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`new Promise(resolve => {
		const ws = new WebSocket(%q);
		ws.onclose = e => resolve(e.code);
	})`, "ws"+strings.TrimPrefix(server.URL, "http"))
	if got := await(t, p, src); got != "1006" || dials.Load() != 0 {
		t.Errorf("close code %s, dialed %d times", got, dials.Load())
	}
}

func TestContentBlockerShared(t *testing.T) {
	const lists = "##main > [data-offer]\nnews.test##div.promo\n||ads.test^"
	var b ContentBlocker
	b.SetLists(lists)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			u := mustParse("https://example.org/")
			if i%2 == 0 {
				u = mustParse("https://news.test/")
			}
			for range 4 {
				var state cssState
				b.styles(&state, u)
				if state.ua == nil || !b.blocks(&resourceRequest{typ: "Image", initiator: u}, mustParse("https://ads.test/")) {
					t.Error("incomplete filter set")
				}
			}
		})
	}
	for range 4 {
		b.SetLists(lists)
	}
	wg.Wait()
}

func TestContentBlockerStreamsAndPopups(t *testing.T) {
	var unexpected atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte("<!doctype html><title>News</title>"))
		case "/redirect":
			return siteResponse(r, 302, "text/plain", nil, "Location", "https://ads.test/stream")
		}
		unexpected.Add(1)
		return siteResponse(r, 200, "text/plain", []byte("unexpected"))
	})
	var blocker ContentBlocker
	blocker.SetLists("||ads.test^$media,xmlhttprequest,popup,domain=news.test")
	b := New(Options{Transport: site, ContentBlocker: &blocker})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://news.test/"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "window.open('https://ads.test/advert') === null"); got != "true" {
		t.Errorf("blocked popup returned a window: %s", got)
	}
	for _, typ := range []string{"Media", "EventSource"} {
		for _, target := range []string{"https://ads.test/stream", "https://news.test/redirect"} {
			r := resourceRequest{url: mustParse(target), initiator: mustParse("https://news.test/"), typ: typ, method: "GET"}
			resp, err := p.streamRequest(t.Context(), r)
			if resp != nil {
				resp.Body.Close()
			}
			if !errors.Is(err, errBlocked) {
				t.Errorf("%s %s: got %v, want blocked", typ, target, err)
			}
		}
	}
	if got := unexpected.Load(); got != 0 {
		t.Errorf("sent %d blocked requests", got)
	}
}

func TestContentBlockerStyleExceptions(t *testing.T) {
	const page = `<!doctype html><body><div id="generic">G</div><aside>S</aside><div id="common">C</div><footer>F</footer>`
	var unexpected atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Host != "news.test" {
			unexpected.Add(1)
		}
		return siteResponse(r, 200, "text/html", []byte(page))
	})
	var blocker ContentBlocker
	blocker.SetFilters([]string{`###generic
news.test##aside
@@||news.test/partial$generichide
@@||news.test/exempt$elemhide
@@||news.test/allow$document`}, &ContentStyles{
		CSS: `@import "https://external.test/style.css"; #common {display:none!important} body {background-image:url(https://external.test/image)}`,
		Match: func(host string) string {
			if host == "news.test" {
				return "footer {display:none!important}"
			}
			return ""
		},
	})
	b := New(Options{Transport: site, ContentBlocker: &blocker, LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	check := func(path, want string) {
		t.Helper()
		if err := p.Navigate(t.Context(), "https://news.test/"+path); err != nil {
			t.Fatal(err)
		}
		if got := eval(t, p, `document.body.innerText.replace(/\s+/g,'')`); got != want {
			t.Errorf("on /%s got visible text %q, want %q", path, got, want)
		}
	}
	check("story", "")
	check("more", "")
	check("partial", "GC")
	check("exempt", "GSCF")
	check("allow", "GSCF")
	check("story", "")
	blocker.SetLists("###generic")
	check("more", "SCF")
	if unexpected.Load() != 0 {
		t.Fatal("loaded an external stylesheet or image from a filter")
	}
}
