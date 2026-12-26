package browser

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// swSite serves pages and service worker scripts; the scripts can change
// (updates).
type swSite struct {
	mu      sync.Mutex
	scripts map[string]string
}

func (s *swSite) set(path, src string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scripts[path] = src
}

func (s *swSite) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	src, isScript := s.scripts[r.URL.Path]
	s.mu.Unlock()
	h := http.Header{"Content-Type": {"text/html"}}
	body := `<!doctype html><title>network</title><p>` + r.URL.Path
	switch {
	case isScript:
		h.Set("Content-Type", "text/javascript")
		body = src
	case r.URL.Path == "/data.txt":
		h.Set("Content-Type", "text/plain")
		body = "from network"
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const swScript = `
self.addEventListener('install', (e) => { e.waitUntil(caches.open('v1').then((c) => c.put('/precached.txt', new Response('precached')))); });
self.addEventListener('activate', (e) => { e.waitUntil(self.clients.claim()); });
self.addEventListener('fetch', (e) => {
  const u = new URL(e.request.url);
  if (u.pathname === '/data.txt') e.respondWith(new Response('from worker ' + e.request.mode + ' ' + (e.clientId !== '')));
  else if (u.pathname === '/offline.html') e.respondWith(new Response('<!doctype html><title>offline page</title>', { headers: { 'content-type': 'text/html' } }));
  else if (u.pathname.endsWith('.txt')) e.respondWith(caches.match(e.request).then((r) => r || fetch(e.request)));
});
self.addEventListener('message', (e) => { e.source.postMessage({ echo: e.data, from: self.serviceWorker.state }); });
`

func swNavigate(t *testing.T, p *Page, u string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, u); err != nil {
		t.Fatal(err)
	}
}

// Forwarding a navigation with fetch(event.request) must not dispatch a
// second fetch event to the worker. Bound the recursion even on failure.
func TestServiceWorkerForwardsNavigation(t *testing.T) {
	site := &swSite{scripts: map[string]string{"/sw.js": `
		let calls = 0;
		addEventListener('fetch', event => {
			if (event.request.mode !== 'navigate') return;
			if (++calls > 1) {
				event.respondWith(new Response('called twice'));
				return;
			}
			event.respondWith(fetch(event.request).then(async res => new Response(
				(await res.text()).replace('network', 'forwarded ' + calls),
				{headers: {'Content-Type': 'text/html'}})));
		});`}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/")
	await(t, p, `navigator.serviceWorker.register('/sw.js').then(() => navigator.serviceWorker.ready).then(() => true)`)
	swNavigate(t, p, "https://a.test/next")
	if got := eval(t, p, `document.title`); got != "forwarded 1" {
		t.Errorf("forwarded navigation title = %q", got)
	}
}

func TestServiceWorkerRegistrationURL(t *testing.T) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{"/sw.js": "/* empty */"}}})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	got := evalAsync(t, p, `
		const sw = navigator.serviceWorker;
		const reg = await sw.register("/sw.js");
		Object.defineProperty(document, "baseURI", {value: "https://b.test/"});
		const same = await sw.getRegistration() === reg;
		const other = await sw.getRegistration("https://b.test/").catch(e => e.name);
		const invalid = await sw.getRegistration("https://[").catch(e => e.name);
		[same, other, invalid].join()`)
	if got != "true,SecurityError,TypeError" {
		t.Errorf("getRegistration = %s", got)
	}
}

// TestServiceWorker registers a worker and checks its lifecycle, the
// requests and navigations it serves, the caches it shares with pages,
// messaging and unregistering.
func TestServiceWorker(t *testing.T) {
	site := &swSite{scripts: map[string]string{"/sw.js": swScript}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	if got := await(t, p, `(async () => {
		const states = [];
		const reg = await navigator.serviceWorker.register('/sw.js');
		const first = [reg.scope, reg.installing.state, navigator.serviceWorker.controller].join(' ');
		const w = reg.installing;
		w.addEventListener('statechange', () => states.push(w.state));
		const changed = new Promise((r) => navigator.serviceWorker.addEventListener('controllerchange', r, { once: true }));
		await navigator.serviceWorker.ready;
		await changed; // clients.claim() in activate: while activating
		if (w.state !== 'activated') await new Promise((r) => w.addEventListener('statechange', () => { if (w.state === 'activated') r(); }));
		return [first, states.join(','), reg.active === navigator.serviceWorker.controller].join(' | ');
	})()`); got != "https://a.test/ installing  | installed,activating,activated | true" {
		t.Errorf("lifecycle: %s", got)
	}
	// claimed: its requests go through the worker, which reads the caches
	// the page shares
	if got := await(t, p, `(async () => {
		const r1 = await (await fetch('/data.txt')).text();
		const r2 = await (await fetch('/precached.txt')).text();
		const c = await caches.open('v1');
		await c.put('/page.txt', new Response('put by the page'));
		const r3 = await (await fetch('/page.txt')).text();
		return [r1, r2, r3, (await caches.keys()).join()].join(' | ');
	})()`); got != "from worker cors true | precached | put by the page | v1" {
		t.Errorf("fetch: %s", got)
	}
	// messages both ways
	if got := await(t, p, `new Promise((res) => {
		navigator.serviceWorker.onmessage = (e) => res([JSON.stringify(e.data), e.source === navigator.serviceWorker.controller].join(' '));
		navigator.serviceWorker.controller.postMessage({ n: 1 });
	})`); got != `{"echo":{"n":1},"from":"activated"} true` {
		t.Errorf("message: %s", got)
	}
	// another tab: its navigation goes through the worker, which controls it
	q := b.NewPage()
	swNavigate(t, q, "https://a.test/offline.html")
	if got := eval(t, q, `document.title + ' ' + !!navigator.serviceWorker.controller`); got != "offline page true" {
		t.Errorf("navigation: %s", got)
	}
	// another origin is not served
	o := b.NewPage()
	swNavigate(t, o, "https://b.test/offline.html")
	if got := eval(t, o, `document.title + ' ' + navigator.serviceWorker.controller`); got != "network null" {
		t.Errorf("other origin: %s", got)
	}
	// an update with skipWaiting replaces the controller
	site.set("/sw.js", swScript+`
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('fetch', (e) => { if (new URL(e.request.url).pathname === '/version') e.respondWith(new Response('v2')); });`)
	if got := await(t, p, `(async () => {
		const reg = await navigator.serviceWorker.getRegistration();
		const changed = new Promise((r) => navigator.serviceWorker.addEventListener('controllerchange', r, { once: true }));
		await reg.update();
		await changed;
		return [await (await fetch('/version')).text(), reg.active.state].join(' ');
	})()`); got != "v2 activated" {
		t.Errorf("update: %s", got)
	}
	// unregistering: no registration left once its clients are gone
	if got := await(t, p, `(async () => { const reg = await navigator.serviceWorker.getRegistration(); return await reg.unregister(); })()`); got != "true" {
		t.Errorf("unregister: %s", got)
	}
	p.Close()
	q.Close()
	r := b.NewPage()
	swNavigate(t, r, "https://a.test/offline.html")
	if got := await(t, r, `navigator.serviceWorker.getRegistrations().then((l) => document.title + ' ' + l.length)`); got != "network 0" {
		t.Errorf("after unregistering: %s", got)
	}
	// Both the updated version and the original must release their host
	// pages while the browser remains open.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		b.sw.mu.Lock()
		retained := len(b.sw.hosts) != 0
		for _, v := range b.sw.versions {
			retained = retained || v.host != nil || v.ctx != nil || len(v.script) != 0
		}
		b.sw.mu.Unlock()
		if !retained {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unregistered service worker still holds its page or script")
		}
	}
}

func TestServiceWorkerModuleImports(t *testing.T) {
	site := &swSite{scripts: map[string]string{
		"/sw.js": `
			import text from "./file.js" with {type:"text"};
			self.onmessage = event => event.waitUntil(
				import("./file.js", {with:{type:"text"}}).then(
					() => event.source.postMessage("allowed"),
					e => event.source.postMessage(text + ":" + e.name)));`,
		"/file.js": "plain text served with a JavaScript MIME type",
	}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	got := await(t, p, `(async () => {
		await navigator.serviceWorker.register("/sw.js", {type:"module"});
		const r = await navigator.serviceWorker.ready;
		const message = new Promise(resolve => navigator.serviceWorker.onmessage = e => resolve(e.data));
		r.active.postMessage("go");
		return await message;
	})()`)
	if got != site.scripts["/file.js"]+":TypeError" {
		t.Fatalf("service worker imports = %q", got)
	}
}

// TestServiceWorkerRegisterErrors checks register()'s rejections, which
// read as Chrome's.
func TestServiceWorkerRegisterErrors(t *testing.T) {
	site := &swSite{scripts: map[string]string{"/throws.js": `throw new Error('boom')`, "/sub/sw.js": `//`}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/")
	for _, c := range [][2]string{
		{`'/page.html'`, "SecurityError: Failed to register a ServiceWorker for scope ('https://a.test/') with script ('https://a.test/page.html'): The script has an unsupported MIME type ('text/html')."},
		{`'/throws.js'`, "TypeError: Failed to register a ServiceWorker for scope ('https://a.test/') with script ('https://a.test/throws.js'): ServiceWorker script evaluation failed"},
		{`'https://b.test/sw.js'`, "SecurityError: Failed to register a ServiceWorker: The origin of the provided scriptURL ('https://b.test') does not match the current origin ('https://a.test')."},
		{`'/sub/sw.js', { scope: '/' }`, "SecurityError: Failed to register a ServiceWorker for scope ('https://a.test/') with script ('https://a.test/sub/sw.js'): The path of the provided scope ('/') is not under the max scope allowed ('/sub/'). Adjust the scope, move the Service Worker script, or use the Service-Worker-Allowed HTTP header to allow the scope."},
		{`'data:text/javascript,1'`, "TypeError: Failed to register a ServiceWorker: The URL protocol of the script ('data:text/javascript,1') is not supported."},
	} {
		if got := await(t, p, `navigator.serviceWorker.register(`+c[0]+`).then(() => 'ok', (e) => e.name + ': ' + e.message)`); got != c[1] {
			t.Errorf("register(%s):\n got %s\nwant %s", c[0], got, c[1])
		}
	}
	// insecure contexts have no navigator.serviceWorker
	q := b.NewPage()
	swNavigate(t, q, "http://insecure.test/")
	if got := eval(t, q, `'serviceWorker' in navigator`); got != "false" {
		t.Errorf("insecure context: serviceWorker in navigator = %s", got)
	}
}

// TestServiceWorkerClients checks the clients a worker sees: their URLs,
// also after a same-document navigation, frame types and ids.
func TestServiceWorkerClients(t *testing.T) {
	site := &swSite{scripts: map[string]string{"/sw.js": `
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));
self.addEventListener('message', (e) => e.waitUntil((async () => {
  const all = await self.clients.matchAll();
  const me = await self.clients.get(e.source.id);
  e.source.postMessage([all.map((c) => c.url + ' ' + c.frameType).sort().join(', '), me.url, me.id === e.source.id].join(' | '));
})()));
`}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	if got := await(t, p, `(async () => {
		const changed = new Promise((r) => navigator.serviceWorker.addEventListener('controllerchange', r, { once: true }));
		await navigator.serviceWorker.register('/sw.js');
		await changed;
		return !!navigator.serviceWorker.controller;
	})()`); got != "true" {
		t.Fatalf("controlled: %s", got)
	}
	q := b.NewPage()
	swNavigate(t, q, "https://a.test/second.html")
	if got := await(t, p, `new Promise((res) => {
		history.pushState(null, '', '/moved.html?x');
		navigator.serviceWorker.onmessage = (e) => res(e.data);
		navigator.serviceWorker.controller.postMessage('clients');
	})`); got != "https://a.test/moved.html?x top-level, https://a.test/second.html top-level | https://a.test/moved.html?x | true" {
		t.Errorf("clients: %s", got)
	}
}

// The service worker owns its host context. Looking up a missing blob
// through that owner used to reenter the same JavaScript map recursively.
func TestWorkerBlobLookup(t *testing.T) {
	const script = `
self.addEventListener('activate',e=>e.waitUntil(self.clients.claim()));
self.addEventListener('message',e=>e.waitUntil((async()=>{
  try { e.source.postMessage(await (await fetch(e.data)).text()) }
  catch(err){e.source.postMessage(err.name)}
})()));`
	site := &swSite{scripts: map[string]string{"/sw.js": script}}
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	if got := await(t, p, `(async()=>{
 const ready=new Promise(r=>navigator.serviceWorker.oncontrollerchange=r)
 await navigator.serviceWorker.register('/sw.js')
 await ready
 const ask=u=>new Promise(r=>{
  navigator.serviceWorker.onmessage=e=>r(e.data)
  navigator.serviceWorker.controller.postMessage(u)
 })
 const url=URL.createObjectURL(new Blob(["stored"]))
 const answer=await ask(url)
 URL.revokeObjectURL(url)
 return [answer,await ask(url),await ask('blob:https://a.test/missing')].join()
})()`); got != "stored,TypeError,TypeError" {
		t.Errorf("service worker: %s", got)
	}
	if got := await(t, p, `(async()=>{
 const data=URL.createObjectURL(new Blob(['from-page']))
 const script=URL.createObjectURL(new Blob(['onmessage=async e=>{try{postMessage(await(await fetch(e.data)).text())}catch(err){postMessage(err.name)}}']))
 const w=new Worker(script)
 const ask=()=>new Promise(r=>{w.onmessage=e=>r(e.data);w.postMessage(data)})
 const first=await ask()
 URL.revokeObjectURL(data)
 const second=await ask()
 w.terminate()
 return first+','+second
})()`); got != "from-page,TypeError" {
		t.Errorf("dedicated worker: %s", got)
	}
}
