package browser

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a worker of page.test/shared.js answers: how many objects came to it
// before, and what one of them has told it.
const sharedScript = "Content-Type: text/javascript\n\n" + `
	let n = 0, kept = 'nothing';
	onconnect = ({ports: [port]}) => {
		const i = ++n;
		port.postMessage('ready ' + i);
		port.onmessage = async ({data}) => {
			if (data.keep) kept = data.keep;
			else if (data.fetch) port.postMessage(await fetch(data.fetch).then(r => r.text(), e => e.name));
			else if (data.log) { console.log(data.log); port.postMessage('logged') }
			else if (data.nested) {
				globalThis.inner = new Worker('data:text/javascript,onmessage = e => { console.log(e.data); postMessage("inner " + e.data) }');
				inner.onmessage = e => port.postMessage(e.data);
				inner.postMessage(data.nested);
			}
			else if (data.port) { globalThis.pass ? pass.postMessage(0, data.port) : globalThis.pass = port; if (!data.port.length) return; }
			else port.postMessage(kept);
		};
	}`

// tabKit gives a page connect(options), its SharedWorker, whose ask(message)
// is a promise of the next message of the worker.
const tabKit = workerKit + `;
	globalThis.connect = (options, url = '/shared.js') => {
		const w = new SharedWorker(url, options);
		withNext(w, w.port);
		w.ask = m => { w.port.postMessage(m); return w.next() };
		return w;
	};
	''`

// sharedTabs opens pages of a site that has a shared worker.
func sharedTabs(t *testing.T, paths ...string) (site *policySite, tabs []*Page) {
	t.Helper()
	site = &policySite{pages: map[string]string{
		"page.test/":          "\n\n<!doctype html><body></body>",
		"page.test/next":      "\n\n<!doctype html><body></body>",
		"page.test/shared.js": sharedScript,
		"page.test/text":      "Content-Type: text/plain\n\ntext",
		"other.test/":         "\n\n<!doctype html><iframe src='https://page.test/'></iframe>",
	}}
	p, _ := policyPage(t, site, Options{}, "https://"+paths[0])
	tabs = []*Page{p}
	for _, path := range paths[1:] {
		q := p.b.NewPage()
		policyLoad(t, q, "https://"+path)
		tabs = append(tabs, q)
	}
	for _, p := range tabs {
		eval(t, p, tabKit)
	}
	return site, tabs
}

func TestSharedWorkerOfTabs(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/", "page.test/next")
	a, b := tabs[0], tabs[1]
	if got := evalAsync(t, a, `globalThis.w = connect(); const first = await w.next(); w.port.postMessage({keep: 'of a'}); first`); got != "ready 1" {
		t.Fatalf("the first tab got %s", got)
	}
	if got := evalAsync(t, b, `globalThis.w = connect(); [await w.next(), await w.ask({})].join()`); got != "ready 2,of a" {
		t.Fatalf("the second tab got %s", got)
	}
	// Another name is another worker.
	if got := evalAsync(t, b, `const other = connect('other'); await other.next()`); got != "ready 1" {
		t.Errorf("a worker of another name: %s", got)
	}
	// The second tab gets along without the first, and hears what the worker
	// and those it started say from then on.
	if got := evalAsync(t, b, `await w.ask({nested: 'one'})`); got != "inner one" {
		t.Errorf("nested worker: %s", got)
	}
	var mu sync.Mutex
	var said []string
	gone := 0
	listen := func(p *Page, who string) {
		p.Subscribe(func(ev Event) {
			mu.Lock()
			defer mu.Unlock()
			switch e := ev.(type) {
			case ConsoleEvent:
				said = append(said, who+e.Text)
			case RequestEvent:
				if strings.HasSuffix(e.URL, "/text") {
					said = append(said, who+e.URL)
				}
			case ContextDestroyedEvent:
				if e.Context.worker != nil {
					gone++
				}
			}
		})
	}
	listen(a, "a:")
	listen(b, "b:")
	evalAsync(t, b, `await w.ask({log: 'early'})`)
	policyLoad(t, a, "https://page.test/next")
	got := evalAsync(t, b, `const got = [await w.ask({log: 'late'}), await w.ask({fetch: '/text'}), await w.ask({})]; w.port.postMessage({nested: 'two'}); got.push(await w.next()); got.join()`)
	if got != "logged,text,of a,inner two" {
		t.Errorf("after the first tab went on: %s", got)
	}
	a.Close()
	if got := evalAsync(t, b, `await w.ask({log: 'last'})`); got != "logged" {
		t.Errorf("after the first tab closed: %s", got)
	}
	mu.Lock()
	if got, want := strings.Join(said, " "), "a:early b:late b:https://page.test/text b:two b:last"; got != want || gone != 2 {
		t.Errorf("heard %q and of %d workers that have gone, want %q and 2", got, gone, want)
	}
	mu.Unlock()
	policyLoad(t, b, "https://page.test/next")
	noWorkers(t, b, 0)
	if n := len(b.group().running()); n != 0 {
		t.Errorf("%d workers are left", n)
	}
}

// What the first tab is doing doesn't matter to the second.
func TestSharedWorkerOfBusyTab(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/", "page.test/")
	a, b := tabs[0], tabs[1]
	evalAsync(t, a, `globalThis.w = connect(); await w.next()`)
	evalAsync(t, b, `globalThis.w = connect(); await w.next()`)
	a.Freeze()
	if got := evalAsync(t, b, `await w.ask({})`); got != "nothing" {
		t.Errorf("got %s", got)
	}
	if got := evalAsync(t, b, `w.port.close(); const again = connect('new'); await again.next()`); got != "ready 1" {
		t.Errorf("a new worker: %s", got)
	}
}

// Tabs can talk directly through a port that the worker passes on.
func TestPortBetweenTabs(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/", "page.test/")
	a, b := tabs[0], tabs[1]
	evalAsync(t, a, `
		globalThis.w = connect(); await w.next();
		globalThis.port = new Promise(r => w.port.onmessage = e => r(withNext({port: e.ports[0]}, e.ports[0])));
		w.port.postMessage({port: []}); 0`)
	evalAsync(t, b, `
		const w = connect(); await w.next();
		const {port1, port2} = new MessageChannel();
		globalThis.end = withNext({port: port1}, port1);
		port1.postMessage('early');
		w.port.postMessage({port: [port2]}, [port2]); 0`)
	if got := evalAsync(t, a, `globalThis.end = await port; const first = await end.next(); end.port.postMessage(new Map([[1, 'map']])); first`); got != "early" {
		t.Errorf("the first tab got %s", got)
	}
	if got := evalAsync(t, b, `const m = await end.next(); m.get(1)`); got != "map" {
		t.Errorf("the second tab got %s", got)
	}
	a.Close()
	b.Close()
	g := a.group()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.ports) != 0 {
		t.Errorf("%d bridges are left", len(g.ports))
	}
}

func TestBroadcastBetweenTabs(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/", "page.test/", "other.test/")
	a, b, embeds := tabs[0], tabs[1], tabs[2]
	evalAsync(t, a, `
		globalThis.heard = withNext(new BroadcastChannel('ch'));
		globalThis.w = work("const c = new BroadcastChannel('ch'); c.onmessage = e => postMessage('worker ' + e.data); postMessage('ready')");
		await w.next()`)
	// A site has another storage in a page of another one: nothing of the
	// tabs gets there.
	if err := embeds.Do(func(c *Context) {
		for _, d := range c.page.frameContexts() {
			if _, err := d.Evaluate(`const c = new BroadcastChannel('ch'); c.onmessage = e => globalThis.heard = e.data; c.postMessage('embedded')`); err != nil {
				t.Error(err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	evalAsync(t, b, `new BroadcastChannel('ch').postMessage('hello'); 0`)
	if got := evalAsync(t, a, `[await heard.next(), await w.next()].join()`); got != "hello,worker hello" {
		t.Errorf("got %s", got)
	}
	_ = embeds.Do(func(c *Context) {
		for _, d := range c.page.frameContexts() {
			if v, err := d.Evaluate(`typeof heard`); err != nil || v.String() != "undefined" {
				t.Errorf("the embedded page heard it: %v %v", v, err)
			}
		}
	})
}

// A service worker hears the pages and workers of its storage key, and they
// hear it.
func TestBroadcastServiceWorker(t *testing.T) {
	site, tabs := sharedTabs(t, "page.test/", "page.test/", "other.test/")
	a, b, embeds := tabs[0], tabs[1], tabs[2]
	site.mu.Lock()
	site.pages["page.test/sw.js"] = "Content-Type: text/javascript\n\n" + `
		const c = new BroadcastChannel('ch');
		c.onmessage = async ({data}) => c.postMessage('service worker ' + (data instanceof Map ? data.get(1) : data instanceof Blob ? await data.text() : data));`
	site.mu.Unlock()
	evalAsync(t, a, `
		globalThis.reg = await navigator.serviceWorker.register('/sw.js');
		await new Promise(r => { const w = reg.installing || reg.waiting || reg.active; const look = () => w.state === 'activated' ? r() : w.addEventListener('statechange', look, {once: true}); look() });
		0`)
	const listen = `globalThis.heard = [], globalThis.c = new BroadcastChannel('ch'); c.onmessage = e => heard.push(e.data + '@' + e.origin); 0`
	other := a.b.NewPageInContext("other")
	policyLoad(t, other, "https://page.test/")
	eval(t, other, listen)
	eval(t, b, listen)
	if err := embeds.Do(func(c *Context) {
		for _, d := range c.page.frameContexts() {
			if _, err := d.Evaluate(listen); err != nil {
				t.Error(err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	got := evalAsync(t, a, `
		globalThis.c = withNext(new BroadcastChannel('ch'));
		const out = [];
		for (const m of ['text', new Map([[1, 'map']]), new Blob(['blob'])]) { c.postMessage(m); out.push(await c.next()) }
		const w = work("const c = new BroadcastChannel('ch'); c.onmessage = e => postMessage(e.data); c.postMessage('of a worker')");
		out.push(await w.next(), await c.next(), await c.next());
		out.join()`)
	if want := "service worker text,service worker map,service worker blob,service worker of a worker,of a worker,service worker of a worker"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// Other tabs hear both, and so do those of another browser context, which
	// has the same service worker, but not the same pages.
	hears := func(p *Page, list ...string) {
		t.Helper()
		const from = "@https://page.test"
		got, want := "", strings.Join(list, from+",")+from
		for deadline := time.Now().Add(5 * time.Second); got != want; time.Sleep(time.Millisecond) {
			if got = eval(t, p, `heard.filter(m => !m.startsWith('[object')).join()`); time.Now().After(deadline) {
				t.Fatalf("heard\n%s, want\n%s", got, want)
			}
		}
	}
	hears(b, "text", "service worker text", "service worker map", "service worker blob", "of a worker", "service worker of a worker")
	hears(other, "service worker text", "service worker map", "service worker blob", "service worker of a worker")
	if err := embeds.Do(func(c *Context) {
		for _, d := range c.page.frameContexts() {
			if v, err := d.Evaluate(`heard.join()`); err != nil || v.String() != "" {
				t.Errorf("the embedded page heard %v %v", v, err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	// One that has ended hears nothing more. (It controls the page that was
	// opened last, so it goes on as long as that one is there.)
	other.Close()
	if got := evalAsync(t, a, `await reg.unregister()`); got != "true" {
		t.Fatalf("unregister: %s", got)
	}
	sw := &a.b.sw
	for deadline, left := time.Now().Add(5*time.Second), 1; left > 0; time.Sleep(time.Millisecond) {
		sw.mu.Lock()
		left = len(sw.hosts)
		sw.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the service worker runs on")
		}
	}
	eval(t, b, `heard = []; 0`)
	eval(t, a, `c.postMessage('late'); c.postMessage('later'); 0`)
	hears(b, "late", "later")
}

// A worker is not shared with a tab that is another storage, or that a
// program has set up in its own way.
func TestSharedWorkerApart(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/", "other.test/")
	a, embeds := tabs[0], tabs[1]
	evalAsync(t, a, `globalThis.w = connect(); await w.next()`)
	if err := embeds.Do(func(c *Context) {
		for _, d := range c.page.frameContexts() {
			if _, err := d.Evaluate(`const w = new SharedWorker('/shared.js'); w.port.onmessage = e => top.postMessage(e.data, '*')`); err != nil {
				t.Error(err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	eval(t, embeds, `onmessage = e => window.res = e.data; 0`)
	waitResult(t, embeds, "ready 1")

	refused := errors.New("refused")
	filter := func(r RequestInfo) error {
		if r.URL.Path == "/text" {
			return refused
		}
		return nil
	}
	for name, set := range map[string]func(p *Page){
		"filter":     func(p *Page) { p.SetRequestFilter(filter) },
		"user agent": func(p *Page) { p.SetUserAgent("Agent/1") },
		"headers":    func(p *Page) { p.SetExtraHeaders(http.Header{"X-Extra": {"1"}}) },
		"zone":       func(p *Page) { _ = p.SetTimeZone("Asia/Tokyo") },
		"policy":     func(p *Page) { p.SetBypassCSP(true) },
		"context":    nil,
	} {
		t.Run(name, func(t *testing.T) {
			q := a.b.NewPageInContext(map[bool]string{true: "other"}[set == nil])
			defer q.Close()
			if set != nil {
				set(q)
			}
			policyLoad(t, q, "https://page.test/")
			eval(t, q, tabKit)
			if got := evalAsync(t, q, `const w = connect(); await w.next()`); got != "ready 1" {
				t.Errorf("got %s", got)
			}
		})
	}

	// The filter that one of its tabs gets later counts too, whichever tab
	// the worker belongs to.
	b := a.b.NewPage()
	policyLoad(t, b, "https://page.test/")
	eval(t, b, tabKit)
	if got := evalAsync(t, b, `globalThis.w = connect(); await w.next(); await w.ask({fetch: '/text'})`); got != "text" {
		t.Errorf("without a filter: %s", got)
	}
	b.SetRequestFilter(filter)
	if got := evalAsync(t, a, `await w.ask({fetch: '/text'})`); got != "TypeError" {
		t.Errorf("with the filter of the other tab: %s", got)
	}
}

// resting returns the worker that waits for its end without an object.
func resting(t *testing.T, b *Browser) *workerState {
	t.Helper()
	g := &b.workers
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		g.mu.Lock()
		for _, ws := range g.list {
			if ws.rest != nil {
				g.mu.Unlock()
				return ws
			}
		}
		g.mu.Unlock()
	}
	t.Fatal("no worker rests")
	return nil
}

func TestSharedWorkerExtendedLifetime(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/")
	p := tabs[0]
	b := p.b
	const again = `globalThis.w = connect({extendedLifetime: true}); [await w.next(), await w.ask({})].join()`
	evalAsync(t, p, `globalThis.w = connect({extendedLifetime: true}); await w.next(); w.port.postMessage({keep: 'it'}); await w.ask({nested: 'in'})`)

	// The next page finds it again, and another tab when the first is closed.
	policyLoad(t, p, "https://page.test/next")
	ws := resting(t, b)
	eval(t, p, tabKit)
	if got := evalAsync(t, p, again); got != "ready 2,it" {
		t.Errorf("the next page got %s", got)
	}
	start := time.Now()
	p.Close()
	if d := time.Since(start); d > closeWait/2 {
		t.Errorf("the tab took %v to close", d)
	}
	if resting(t, b) != ws {
		t.Error("another worker rests")
	}
	q := b.NewPage()
	policyLoad(t, q, "https://page.test/")
	eval(t, q, tabKit)
	if got := evalAsync(t, q, again); got != "ready 3,it" {
		t.Errorf("another tab got %s", got)
	}
	if ws.page.tab() != q {
		t.Error("the worker is not of the tab that uses it")
	}

	// It ends after a while, with what it started.
	policyLoad(t, q, "https://page.test/next")
	resting(t, b)
	b.workers.mu.Lock()
	ws.rest.Reset(0)
	b.workers.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); len(b.workers.running()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d workers are left", len(b.workers.running()))
		}
	}
	eval(t, q, tabKit)
	if got := evalAsync(t, q, again); got != "ready 1,nothing" {
		t.Errorf("a new worker answers %s", got)
	}

	// Or with the browser.
	q.Close()
	ws = resting(t, b)
	b.Close()
	select {
	case <-ws.done:
	default:
		t.Error("the worker outlives the browser")
	}
}

// One whose script fails doesn't go on.
func TestSharedWorkerExtendedFailure(t *testing.T) {
	_, tabs := sharedTabs(t, "page.test/")
	p := tabs[0]
	eval(t, p, workerAnswer)
	got := evalAsync(t, p, `const all = []; for (let i = 0; i < 2; i++) all.push(await answer(new SharedWorker('/none.js', {extendedLifetime: true}))); all.join()`)
	if got != "Event,Event" {
		t.Errorf("got %s", got)
	}
	noWorkers(t, p, 0)
}

func TestWorkerFileReaderSync(t *testing.T) {
	p := workerPage(t)
	const src = `
		const name = f => { try { return f() } catch (e) { return e.name + ': ' + e.message } };
		const r = new FileReaderSync(), text = new Blob(['h\u00e9llo'], {type: 'text/plain;charset=utf-8'}), bare = new Blob(['a']);
		const report = () => [r.readAsText(text), r.readAsText(text, 'windows-1252'), r.readAsText(text, 'nope'), r.readAsDataURL(text), r.readAsDataURL(bare),
			r.readAsDataURL(new Blob([])), r.readAsBinaryString(text).length, new Uint8Array(r.readAsArrayBuffer(bare))[0],
			name(() => r.readAsText('x')), name(() => r.readAsText()), name(() => FileReaderSync.prototype.readAsText.call({}, bare)),
			String(r), FileReaderSync.length, r.readAsText.length,
			typeof CanvasRenderingContext2D, 'CanvasRenderingContext2D' in self, 'responseXML' in XMLHttpRequest.prototype].join('\\n');`
	want := "héllo\nhÃ©llo\nhéllo\ndata:text/plain;charset=utf-8;base64,aMOpbGxv\ndata:application/octet-stream;base64,YQ==\ndata:application/octet-stream;base64,\n6\n97\n" +
		"TypeError: Failed to execute 'readAsText' on 'FileReaderSync': parameter 1 is not of type 'Blob'.\n" +
		"TypeError: Failed to execute 'readAsText' on 'FileReaderSync': 1 argument required, but only 0 present.\n" +
		"TypeError: Illegal invocation\n[object FileReaderSync]\n0\n1\nundefined\nfalse\nfalse"
	for _, make := range []string{"work(src + 'postMessage(report())')", "(s => withNext(s, s.port))(new SharedWorker(scriptURL(src + 'onconnect = e => e.ports[0].postMessage(report())')))"} {
		if got := evalAsync(t, p, "const src = `"+src+"`; const w = "+make+"; await w.next()"); got != want {
			t.Errorf("%s: got\n%s\nwant\n%s", make, got, want)
		}
	}
	if got := eval(t, p, `[typeof FileReaderSync, typeof CanvasRenderingContext2D, 'responseXML' in XMLHttpRequest.prototype].join()`); got != "undefined,function,true" {
		t.Errorf("in a page: %s", got)
	}
}

// gatedSite holds up what it is asked for until the gate opens.
type gatedSite struct {
	*policySite
	path        string
	asked, gate chan struct{}
}

func (s *gatedSite) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == s.path {
		close(s.asked)
		<-s.gate
	}
	return s.policySite.RoundTrip(r)
}

// A tab that closes while its worker loads leaves it to the others.
func TestSharedWorkerLoadsForOthers(t *testing.T) {
	site := &gatedSite{path: "/shared.js", asked: make(chan struct{}), gate: make(chan struct{}),
		policySite: &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>", "page.test/shared.js": sharedScript}}}
	b := New(Options{Transport: site})
	defer b.Close()
	var tabs [2]*Page
	for i := range tabs {
		tabs[i] = b.NewPage()
		policyLoad(t, tabs[i], "https://page.test/")
		eval(t, tabs[i], tabKit+`; globalThis.w = connect(); 0`)
		<-site.asked
	}
	tabs[0].Close()
	close(site.gate)
	if got := evalAsync(t, tabs[1], `await w.next()`); got != "ready 2" {
		t.Errorf("got %s", got)
	}
}
