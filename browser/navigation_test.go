package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/adrianliechti/scout/js"
)

func TestCanRewriteURL(t *testing.T) {
	cases := []struct {
		doc, target string
		want        bool
	}{
		{"http://a.test/x", "http://a.test/y?q#f", true},
		{"http://a.test/x", "http://a.test:80/y", true},
		{"http://a.test/x", "https://a.test/x", false},
		{"http://a.test/x", "http://b.test/x", false},
		{"http://a.test/x", "http://u@a.test/x", false},
		{"http://a.test:8080/x", "http://a.test/x", false},
		{"file:///a/b", "file:///a/b?q#f", true},
		{"file:///a/b", "file:///a/c", false},
		{"about:blank", "about:blank#x", true},
		{"about:blank", "about:srcdoc", false},
		{"blob:http://a.test/1", "blob:http://a.test/2", false},
	}
	for _, tc := range cases {
		d, _ := url.Parse(tc.doc)
		g, _ := url.Parse(tc.target)
		if got := canRewriteURL(d, g); got != tc.want {
			t.Errorf("canRewriteURL(%s, %s) = %v, want %v", tc.doc, tc.target, got, tc.want)
		}
	}
}

func TestPercentDecode(t *testing.T) {
	for in, want := range map[string]string{
		"a%20b": "a b", "%41%4a%4A": "AJJ", "100%": "100%", "%zz%2": "%zz%2", "x%2": "x%2", "plain": "plain",
	} {
		if got := percentDecode(in); got != want {
			t.Errorf("percentDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionHistoryPushReplace(t *testing.T) {
	u, _ := url.Parse("http://a.test/")
	h := &sessionHistory{idx: -1}
	a, b, c := newHistoryEntry(u, nil), newHistoryEntry(u, nil), newHistoryEntry(u, nil)
	h.push(a)
	h.push(b)
	h.idx = 0
	if dropped := h.push(c); len(dropped) != 1 || dropped[0] != b {
		t.Fatalf("push dropped %v, want the forward entry", dropped)
	}
	if len(h.entries) != 2 || h.current() != c {
		t.Fatalf("entries %d, current %v", len(h.entries), h.current())
	}
	d := newHistoryEntry(u, nil)
	if old := h.replace(d); old != c || d.key != c.key || d.id == c.id {
		t.Fatalf("replace must keep the key and mint a new id")
	}
	for i := 0; i < maxHistoryEntries+5; i++ {
		h.push(newHistoryEntry(u, nil))
	}
	if len(h.entries) != maxHistoryEntries || h.idx != maxHistoryEntries-1 {
		t.Fatalf("history not capped: %d entries, idx %d", len(h.entries), h.idx)
	}
}

func TestHistoryAndNavigationAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!DOCTYPE html><body><div style="height:2000px"></div><script>
window.log = [];
addEventListener('popstate', (e) => log.push('pop:' + JSON.stringify(e.state)));
navigation.addEventListener('navigate', (e) => {
  log.push('nav:' + e.navigationType + ':' + new URL(e.destination.url).pathname);
  if (e.canIntercept && e.destination.url.endsWith('/spa')) e.intercept({ handler: () => Promise.resolve() });
});
addEventListener('scroll', () => log.push('scroll:' + scrollY));
</script></body>`))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/start"); err != nil {
		t.Fatal(err)
	}
	steps := map[string]string{
		`history.pushState({n: 1}, '', '/one'); history.pushState({n: 2}, '', '/two'); [history.length, location.pathname, navigation.entries().length, navigation.currentEntry.index].join()`: "3,/two,3,2",
		`history.back(); [location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`:                                                                                   `/two,{"n":2},false`,
		`[location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`:                                                                                                   `/one,{"n":1},true`,
		`navigation.navigate('/spa'); [location.pathname, navigation.canGoForward, history.length].join()`:                                                                                     "/spa,false,3",
		`navigation.updateCurrentEntry({state: 7}); navigation.currentEntry.getState()`:                                                                                                        "7",
		`(() => { try { history.pushState(null, '', 'https://other.test/'); } catch (e) { return e.name } })()`:                                                                                "SecurityError",
		`location.hash = 'frag'; location.href.endsWith('/spa#frag') + ':' + navigation.currentEntry.getState()`:                                                                               "true:7",
		`scrollTo(0, 40); scrollBy({top: 2}); [scrollY, pageYOffset].join()`:                                                                                                                   "42,42",
		`log.join(' ')`: `nav:push:/one nav:push:/two nav:traverse:/one pop:{"n":1} nav:push:/spa nav:push:/spa pop:null`,
	}
	order := []string{
		`history.pushState({n: 1}, '', '/one'); history.pushState({n: 2}, '', '/two'); [history.length, location.pathname, navigation.entries().length, navigation.currentEntry.index].join()`,
		`history.back(); [location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`,
		`[location.pathname, JSON.stringify(history.state), navigation.canGoForward].join()`,
		`navigation.navigate('/spa'); [location.pathname, navigation.canGoForward, history.length].join()`,
		`navigation.updateCurrentEntry({state: 7}); navigation.currentEntry.getState()`,
		`(() => { try { history.pushState(null, '', 'https://other.test/'); } catch (e) { return e.name } })()`,
		`location.hash = 'frag'; location.href.endsWith('/spa#frag') + ':' + navigation.currentEntry.getState()`,
		`scrollTo(0, 40); scrollBy({top: 2}); [scrollY, pageYOffset].join()`,
		`log.join(' ')`,
	}
	for _, src := range order {
		if got, want := eval(t, p, src), steps[src]; got != want {
			t.Errorf("%s\n  = %q\n want %q", src, got, want)
		}
	}
	// scroll events are coalesced into one per frame
	time.Sleep(100 * time.Millisecond)
	if got := eval(t, p, `log.filter((l) => l.startsWith('scroll')).join()`); got != "scroll:42" {
		t.Errorf("scroll events = %q, want one scroll:42", got)
	}
}

func TestRecursiveFrameNavigation(t *testing.T) {
	// Limit the depth in the test even if the guard is missing.
	for _, tc := range []struct {
		name, script string
		requests     int
		commits      string
	}{
		{"src", `i.src = "#other"; document.body.append(i);`, 1, "1"},
		{"navigate", `document.body.append(i); i.contentWindow.navigation.navigate("#other");`, 2, "2"},
		// The redirected response arrives before the frame can check its final URL.
		{"redirect", `document.body.append(i); i.contentWindow.navigation.navigate("/redirect");`, 5, "2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"page.test/": "\n\n" + `<!doctype html><body><script>
					top.visits = (top.visits || 0) + 1;
					if (parent === top) {
						const i = document.createElement('iframe');
						` + tc.script + `
					}
				</script>`,
				"page.test/redirect": "Location: /#other\n\n",
			}}
			p, _ := policyPage(t, site, Options{}, "https://page.test/")
			if got := eval(t, p, "String(visits)"); got != tc.commits {
				t.Errorf("committed %s copies of the page, want %s", got, tc.commits)
			}
			site.mu.Lock()
			defer site.mu.Unlock()
			if len(site.asked) != tc.requests {
				t.Errorf("got requests %v, want %d", site.asked, tc.requests)
			}
		})
	}
}

func TestNavigationPrecommit(t *testing.T) {
	site := &policySite{pages: map[string]string{"page.test/start": "\n\n<!DOCTYPE html><body>"}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/start")
	got := evalAsync(t, p, `
		const log = [];
		let control, release;
		const gate = new Promise(resolve => release = resolve);
		navigation.onnavigate = e => e.intercept({
			precommitHandler: async c => {
				control = c;
				log.push(location.pathname);
				await gate;
				try { c.redirect("https://other.test/"); } catch (err) { log.push(err.name); }
				const state = { n: 2 };
				c.redirect("/redirected", { history:"replace", state, info:"redirect" });
				state.n++;
				log.push(e.info, e.destination.getState().n);
				c.addHandler(() => log.push(location.pathname));
			},
			handler: () => log.push("handler")
		});
		navigation.oncurrententrychange = () => log.push("committed");
		const pending = navigation.navigate("/next");
		const transition = navigation.transition;
		await Promise.resolve();
		log.push(location.pathname);
		release();
		await Promise.all([pending.finished, transition.committed, transition.finished]);
		try { control.addHandler(()=>{}); } catch(err) { log.push(err.name); }
		log.push(history.length, navigation.currentEntry.getState().n);
		log.join()`)
	if got != "/start,/start,SecurityError,redirect,2,committed,handler,/redirected,InvalidStateError,1,2" {
		t.Errorf("precommit order and redirect = %s", got)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.asked) != 1 {
		t.Errorf("intercepted navigation reached network: %v", site.asked)
	}
}

func TestNavigationPrecommitSuperseded(t *testing.T) {
	site := &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		let resume, signal, late = false;
		const gate = new Promise(resolve => resume = resolve);
		navigation.onnavigate = e => {
			signal = e.signal;
			e.intercept({precommitHandler:()=>gate, handler:()=>late = true});
		};
		const first = navigation.navigate("/first");
		const trans = navigation.transition;
		const settled = Promise.all([first.committed,first.finished,trans.committed,trans.finished].map(p=>p.catch(e=>e.name)));
		navigation.onnavigate = e => e.intercept();
		await navigation.navigate("/second").finished;
		resume();
		const out = [await settled, signal.aborted, location.pathname, late, history.length];
		out.join()`)
	if got != "AbortError,AbortError,AbortError,AbortError,true,/second,false,2" {
		t.Errorf("superseded navigation = %s", got)
	}
}

func TestNavigationPrunedTraversal(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":      "\n\n<!doctype html><iframe src='/child'></iframe>",
		"page.test/child": "\n\n<!doctype html>",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const log = [];
		const dest = await navigation.navigate("#forward").finished;
		await navigation.back().finished;
		let start, release, signal;
		const waiting = new Promise(resolve => start = resolve);
		const gate = new Promise(resolve => release = resolve);
		navigation.addEventListener("navigate", e => {
			signal = e.signal;
			e.intercept({precommitHandler() { start(); return gate }});
		}, {once:true});
		dest.ondispose = () => log.push(dest.index, navigation.entries().includes(dest));
		const result = navigation.traverseTo(dest.key);
		const settled = Promise.all([result.committed, result.finished].map(v => v.catch(e => e.name)));
		await waiting;
		frames[0].history.pushState(null, "", "#child");
		log.push(await settled, signal.aborted);
		release();
		await Promise.resolve();
		log.push(location.href, navigation.canGoForward);
		log.join()`)
	if got != "-1,false,AbortError,AbortError,true,https://page.test/,false" {
		t.Errorf("pruned traversal = %s", got)
	}
}

func TestNavigationDuringAbort(t *testing.T) {
	site := &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		let second, nested;
		navigation.addEventListener("navigate", e => {
			e.signal.onabort = () => nested = navigation.navigate("#nested");
			second = navigation.navigate("#second");
		}, {once:true});
		const first = navigation.navigate("#first");
		const outcome = v => v.then(e => new URL(e.url).hash, e => e.name);
		const out = await Promise.all([first, nested, second].flatMap(r => [outcome(r.committed), outcome(r.finished)]));
		out.join()`)
	if got != "AbortError,AbortError,#nested,AbortError,#second,#second" {
		t.Errorf("navigation results = %s", got)
	}
}

func TestNavigationAPIErrors(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":      "\n\n<!doctype html><iframe src='/child'></iframe>",
		"page.test/child": "\n\n<!doctype html>",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const log = [];
		async function rejected(result) {
			for (const promise of [result.committed, result.finished]) {
				try { await promise } catch (e) { log.push(e.name) }
			}
		}
		await rejected(navigation.navigate("javascript:void 0", {history:"replace"}));
		const frame = document.querySelector("iframe");
		const nav = frame.contentWindow.navigation;
		await nav.navigate("#a").finished;
		nav.onnavigate = nav.onnavigateerror = () => log.push("unexpected");
		const pending = nav.back();
		frame.remove();
		await rejected(pending);
		log.join()`)
	if got != "NotSupportedError,NotSupportedError,AbortError,AbortError" {
		t.Errorf("navigation promises = %s", got)
	}
}

func TestHistoryLateNavigationObserver(t *testing.T) {
	for _, tc := range []struct{ name, action, want string }{
		{"late", "", "first,success,second"},
		{"superseded", "history.replaceState(null, '', '?b')", "AbortError,replace,first,success,second"},
		{"stopped", "window.stop()", "AbortError,first,second"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}}
			p, _ := policyPage(t, site, Options{}, "https://page.test/")
			got := evalAsync(t, p, `
				const log = [];
				history.pushState(null, "", "?a");
				navigation.onnavigate = e => log.push(e.navigationType);
				navigation.onnavigateerror = e => log.push(e.error.name);
				navigation.onnavigatesuccess = () => log.push("success");
				`+tc.action+`;
				await Promise.resolve();
				log.push("first");
				await Promise.resolve();
				log.push("second");
				log.join()`)
			if got != tc.want {
				t.Errorf("events = %q, want %q", got, tc.want)
			}
		})
	}
}

// Single-page applications often update the current URL as filters or
// visible items change without ever using the Navigation API.
func BenchmarkHistoryReplaceState(b *testing.B) {
	br := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		return siteResponse(r, 200, "text/html", []byte("<!doctype html><body>"))
	})})
	defer br.Close()
	p := br.NewPage()
	if err := p.Navigate(b.Context(), "https://page.test/"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	if err := p.Do(func(c *Context) {
		v, err := c.Evaluate(`() => history.replaceState(null, "", "?page=1")`)
		if err != nil {
			b.Error(err)
			return
		}
		replace, _ := assertFunction(v)
		for b.Loop() {
			if _, err := c.Call(replace, js.Undefined); err != nil {
				b.Error(err)
				break
			}
		}
	}); err != nil {
		b.Fatal(err)
	}
}
