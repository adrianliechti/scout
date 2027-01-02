package browser

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestParseSiteData(t *testing.T) {
	for _, tt := range []struct {
		header string
		want   siteData
		notes  string
	}{
		{`"cookies"`, siteCookies, `info: Cleared data types: "cookies".`},
		{` "cache" ,"storage",,"cache"`, siteCache | siteStorage, `info: Cleared data types: "cache", "storage".`},
		{`"storage", "*"`, siteCookies | siteStorage | siteCache | siteHints, `info: Cleared data types: "storage", "cookies", "cache", "clientHints".`},
		{`"executionContexts", "clientHints"`, siteHints, `warning: Unrecognized type: "executionContexts". info: Cleared data types: "clientHints".`},
		{`cookies`, 0, `warning: Unrecognized type: cookies. warning: No recognized types specified.`},
		{``, 0, `warning: No recognized types specified.`},
		{`"cookies", "é"`, 0, `warning: Must only contain ASCII characters.`},
	} {
		var notes []string
		got := parseSiteData(tt.header, func(level, text string) { notes = append(notes, level+": "+text) })
		if s := strings.Join(notes, " "); got != tt.want || s != tt.notes {
			t.Errorf("%s: %b, %s\nwant %b, %s", tt.header, got, s, tt.want, tt.notes)
		}
	}
}

// siteDataServer answers /clear?<types> with the header, and /cached with a
// response to keep, which has how often it was asked for.
func siteDataServer() *origin {
	o := &origin{}
	o.handler = func(r *http.Request) (int, http.Header, string) {
		h := http.Header{"Content-Type": {"text/html"}, "Access-Control-Allow-Origin": {"https://a.test"}, "Access-Control-Allow-Credentials": {"true"}}
		clear := func() {
			q, _ := url.QueryUnescape(r.URL.RawQuery)
			if q = `"` + strings.ReplaceAll(q, ",", `", "`) + `"`; q != `""` {
				h.Set("Clear-Site-Data", q)
			}
		}
		switch r.URL.Path {
		case "/clear":
			clear()
			h.Set("Set-Cookie", "late=1; Path=/; Secure; SameSite=None")
		case "/redirect":
			clear()
			h.Set("Location", "/")
			return 302, h, ""
		case "/cached":
			h.Set("Cache-Control", "max-age=3600")
			return 200, h, fmt.Sprint(o.count("/cached"))
		case "/keeps":
			clear()
			h.Set("Cache-Control", "max-age=3600")
			return 200, h, fmt.Sprint(o.count("/keeps"))
		case "/store.js":
			h.Set("Content-Type", "text/javascript")
			return 200, h, siteDataScript
		}
		return 200, h, "<!doctype html><title>page</title>"
	}
	return o
}

// siteDataScript has fill, which stores one of each, and left, which names what
// is there. (It opens no database that is not there.)
const siteDataScript = `
const wait = q => new Promise((r, f) => { q.onsuccess = () => r(q.result); q.onerror = () => f(q.error) });
const open = () => { const q = indexedDB.open('db'); q.onupgradeneeded = () => q.result.createObjectStore('s'); return wait(q) };
const cached = async () => (await fetch('/cached')).text();
let first;
const fill = async () => {
	document.cookie = 'c=1; Secure; SameSite=None';
	localStorage.a = 1;
	sessionStorage.a = 1;
	const db = await open();
	await wait(db.transaction('s', 'readwrite').objectStore('s').put(1, 1));
	db.close();
	await (await caches.open('k')).put('/x', new Response('x'));
	const w = await (await (await navigator.storage.getDirectory()).getFileHandle('f', {create: true})).createWritable();
	await w.write('text');
	await w.close();
	first = await cached();
};
const left = async () => {
	const files = [];
	for await (const k of (await navigator.storage.getDirectory()).keys()) files.push(k);
	return [document.cookie, localStorage.a && 'local', sessionStorage.a && 'session', (await indexedDB.databases()).length && 'db',
		(await caches.keys()).length && 'caches', files.length && 'files', await cached() === first && 'http'].filter(Boolean).join(' ');
};
`

func TestClearSiteData(t *testing.T) {
	const all = "c=1 local session db caches files http"
	b := New(Options{Transport: siteDataServer(), Cache: MemoryCache()})
	defer b.Close()
	var mu sync.Mutex
	var notes []string
	p := b.NewPage()
	p.Subscribe(func(e Event) {
		if m, ok := e.(ConsoleEvent); ok {
			mu.Lock()
			notes = append(notes, m.Level+": "+m.Text)
			mu.Unlock()
		}
	})
	const frame = `const frame = u => new Promise(r => { const f = document.createElement('iframe'); f.src = u; f.onload = () => r(f); document.body.append(f) });`
	for _, tt := range []struct{ name, page, src, want, note string }{
		{"cookies", "https://a.test/", `await fetch('/clear?cookies')`, "local session db caches files http", `info: Clear-Site-Data header on 'https://a.test/clear?cookies': Cleared data types: "cookies".`},
		{"cache", "https://a.test/", `await fetch('/clear?cache')`, "c=1; late=1 local session db caches files", ""},
		{"storage", "https://a.test/", `await fetch('/clear?storage')`, "c=1; late=1 http", ""},
		{"everything", "https://a.test/", `await fetch('/clear?*')`, "", ""},
		{"nothing known", "https://a.test/", `await fetch('/clear?executionContexts')`, "c=1; late=1 local session db caches files http", ""},
		{"a frame", "https://a.test/", `await frame('/clear?*')`, "", `info: Clear-Site-Data header on 'https://a.test/clear?*': Cleared data types: "cookies", "storage", "cache", "clientHints".`},
		{"a redirect", "https://a.test/", `await fetch('/redirect?*')`, "", ""},
		{"no credentials", "https://a.test/", `await fetch('/clear?*', {credentials: 'omit'})`, all,
			`error: Clear-Site-Data header on 'https://a.test/clear?*': The request's credentials mode prohibits modifying cookies and other local data.`},
		{"no credentials for another origin", "https://a.test/", `await fetch('https://sub.a.test/clear?*')`, all, ""},
		{"another origin of the site", "https://a.test/", `await fetch('https://sub.a.test/clear?*', {credentials: 'include'})`, "local session db caches files http", ""},
		{"another site", "https://a.test/", `await fetch('https://b.test/clear?*', {credentials: 'include'})`, all, ""},
		{"this origin in another site", "https://a.test/", `const f = await frame('https://b.test/?'); f.src = 'https://b.test/clear?*'; await new Promise(r => f.onload = r)`, all, ""},
	} {
		swNavigate(t, p, tt.page)
		mu.Lock()
		notes = nil
		mu.Unlock()
		got := evalAsync(t, p, siteDataScript+frame+`await fill(); `+tt.src+`; await left()`)
		if got != tt.want {
			t.Errorf("%s: %q is left, want %q", tt.name, got, tt.want)
		}
		mu.Lock()
		if s := strings.Join(notes, "\n"); tt.note != "" && s != tt.note {
			t.Errorf("%s:\n%s\nwant\n%s", tt.name, s, tt.note)
		}
		mu.Unlock()
		b.Jar().Clear()
	}
	swNavigate(t, p, "http://a.test/")
	if got := evalAsync(t, p, `localStorage.a = 1; await fetch('/clear?*'); localStorage.a`); got != "1" {
		t.Errorf("an insecure origin: %s", got)
	}
}

// TestClearSiteDataFrame has an origin in a page of its own and in a frame of
// another site: each clears what it has there.
func TestClearSiteDataFrame(t *testing.T) {
	b := New(Options{Transport: siteDataServer(), Cache: MemoryCache()})
	defer b.Close()
	own, in := b.NewPage(), b.NewPage()
	swNavigate(t, own, "https://b.test/")
	swNavigate(t, in, "https://a.test/")
	evalAsync(t, in, `const f = document.createElement('iframe'); f.src = 'https://b.test/'; const p = new Promise(r => f.onload = r); document.body.append(f); await p; 0`)
	var inner *Context
	key := make(chan string, 1)
	in.post(func() {
		inner = in.frameContexts()[0]
		inner.localStorage.set("a", "1")
		key <- inner.storageKey()
	})
	if got := <-key; got != "https://b.test ^https://a.test" {
		t.Fatalf("the frame's storage key is %s", got)
	}
	evalAsync(t, own, `localStorage.a = 1; 0`)
	has := func() string {
		s := ""
		for _, k := range []string{"https://b.test", "https://b.test ^https://a.test"} {
			_, ok := b.storageFor(k).get("a")
			s += fmt.Sprint(ok, " ")
		}
		return strings.TrimSpace(s)
	}
	evalAsync(t, in, `await fetch('https://b.test/clear?storage', {mode: 'no-cors', credentials: 'include'}); 0`)
	if got := has(); got != "true false" {
		t.Errorf("after a request in the other site's page: %s", got)
	}
	inner.localStorage.set("a", "1")
	evalAsync(t, own, `await fetch('/clear?storage'); 0`)
	if got := has(); got != "false true" {
		t.Errorf("after a request in its own page: %s", got)
	}
}

// TestClearSiteDataOpen clears the storage while databases and files are open,
// also those of another page.
func TestClearSiteDataOpen(t *testing.T) {
	b := New(Options{Transport: siteDataServer()})
	defer b.Close()
	p, other := b.NewPage(), b.NewPage()
	swNavigate(t, p, "https://a.test/")
	swNavigate(t, other, "https://a.test/")
	const hold = siteDataScript + `
		const db = await open();
		window.log = [];
		db.onclose = () => log.push('close');
		const tx = db.transaction('s', 'readwrite');
		tx.onabort = () => log.push('abort ' + tx.error.name);
		const again = () => { const q = tx.objectStore('s').put(1, 1); q.onsuccess = again; q.onerror = () => {} };
		again();
		const file = await (await navigator.storage.getDirectory()).getFileHandle('f', {create: true});
		window.w = await file.createWritable();
		await w.write('text');
		window.after = async () => {
			const out = [log.join(' ')];
			try { db.transaction('s') } catch (e) { out.push(e.name) }
			out.push(await w.close().then(() => 'saved', e => e.name));
			out.push((await indexedDB.databases()).length);
			const fresh = await open();
			out.push(await wait(fresh.transaction('s').objectStore('s').count()));
			fresh.close();
			return out.join(', ');
		};`
	evalAsync(t, other, hold+`0`)
	got := evalAsync(t, p, hold+`await fetch('/clear?storage'); await new Promise(r => setTimeout(r)); await after()`)
	// (closing a stream whose file is gone succeeds and saves nothing)
	want := "abort AbortError close, InvalidStateError, saved, 0, 0"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := evalAsync(t, other, `await after()`); got != strings.Replace(want, "0, 0", "1, 0", 1) { // (p has made it again)
		t.Errorf("the other page: %s", got)
	}
	if got := evalAsync(t, p, `const k = []; for await (const n of (await navigator.storage.getDirectory()).keys()) k.push(n); k.length`); got != "0" {
		t.Errorf("%s files", got)
	}
}

func TestClearSiteDataFiles(t *testing.T) {
	s := newOriginStorage()
	s.local.set("k", "v")
	for _, path := range [][]string{{"a"}, {"b"}, {"dir", "c"}} {
		for i, name := range path {
			if err := s.opfsGet(path[:i], name, i < len(path)-1, true); err != "" {
				t.Fatal(err)
			}
		}
		id, err := s.opfsOpenSync(path)
		if err != "" || s.opfsSyncWrite(id, 0, []byte("data")) != "" {
			t.Fatalf("could not write %v", path)
		}
	}
	kids := s.opfs.kids
	local, files := s.local.edits, s.edits[partOPFS]
	s.clear()
	s.clear()
	if len(s.opfs.kids) != 0 || len(s.syncs) != 0 || s.opfsUsage() != 0 {
		t.Error("a file, handle or its contents survived clearing the origin")
	}
	for _, k := range kids {
		if k.parent != nil {
			t.Errorf("%s is still linked to the root", k.name)
		}
	}
	if s.local.edits != local+1 || s.edits[partOPFS] != files+1 {
		t.Error("clearing the origin should record one edit per storage area")
	}
}

// TestClearSiteDataProfile clears what an earlier run kept, which this one
// has not read.
func TestClearSiteDataProfile(t *testing.T) {
	store, cache := MemoryCache(), MemoryCache()
	run := func(src string) string {
		b := New(Options{Storage: store, Cache: cache, Transport: siteDataServer()})
		defer b.Close()
		p := b.NewPage()
		swNavigate(t, p, "https://a.test/other")
		return evalAsync(t, p, siteDataScript+src)
	}
	run(`await fill(); document.cookie = 'c=1; max-age=3600'; 0`)
	if got := run(`first = '1'; await left()`); got != "c=1 local db caches files http" {
		t.Fatalf("the second run has %q", got)
	}
	run(`await fetch('/clear?*'); 0`)
	if got := run(`first = '1'; const n = (await indexedDB.databases()).length + (await caches.keys()).length + localStorage.length; [n, document.cookie].join()`); got != "0," {
		t.Errorf("the last run has %s", got)
	}
}

// TestClearSiteDataLoop ends a script that would run for ever, not only the
// worker's place in the list.
func TestClearSiteDataLoop(t *testing.T) {
	b, p, _ := siteDataWorkers(t)
	evalAsync(t, p, `navigator.serviceWorker.register('/loop.js').catch(() => {}); 0`)
	var host *Page
	wait := func(what string, done func() bool) {
		for range 300 {
			if done() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the worker's script does not ", what)
	}
	wait("start", func() bool {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		if len(b.sw.hosts) > 0 {
			host = b.sw.hosts[0]
		}
		return host != nil && host.js.running.Load() != nil
	})
	evalAsync(t, p, `await fetch('/clear?storage'); 0`)
	wait("end", func() bool { return host.js.running.Load() == nil })
}

// TestDeletedDatabase deletes a database in one page while another writes to
// it: that doesn't bring it back.
func TestDeletedDatabase(t *testing.T) {
	b := New(Options{Transport: siteDataServer()})
	defer b.Close()
	p, other := b.NewPage(), b.NewPage()
	swNavigate(t, p, "https://a.test/")
	swNavigate(t, other, "https://a.test/")
	evalAsync(t, other, siteDataScript+`window.db = await open(); window.tx = db.transaction('s', 'readwrite'); await wait(tx.objectStore('s').put(1, 1)); 0`)
	evalAsync(t, other, siteDataScript+`window.tx = db.transaction('s', 'readwrite'); let stop = false; window.end = () => stop = true;
		const again = () => { if (!stop) tx.objectStore('s').put(2, 2).onsuccess = again }; again(); 0`)
	evalAsync(t, p, siteDataScript+`await wait(indexedDB.deleteDatabase('db')); 0`)
	evalAsync(t, other, `const done = new Promise(r => tx.oncomplete = r); end(); await done; 0`)
	if got := evalAsync(t, p, `const l = await indexedDB.databases(); JSON.stringify(l)`); got != "[]" {
		t.Errorf("there is %s", got)
	}
}

// TestClearSiteDataHints forgets the client hints that an origin asked for.
func TestClearSiteDataHints(t *testing.T) {
	b := New(Options{Transport: siteDataServer()})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/")
	for _, tt := range []struct {
		u    string
		left int
	}{{"/clear?storage", 2}, {"https://b.test/clear?clientHints", 2}, {"/clear?clientHints", 1}, {"/clear?cookies", 1}} {
		b.mu.Lock()
		b.hints = map[string]hintSet{"https://a.test": 1, "https://b.test": 1}
		b.mu.Unlock()
		evalAsync(t, p, `await fetch('`+tt.u+`', {mode: 'no-cors', credentials: 'include'}); 0`)
		b.mu.Lock()
		if len(b.hints) != tt.left {
			t.Errorf("%s: %v", tt.u, b.hints)
		}
		b.mu.Unlock()
	}
}

func TestHTTPCacheForget(t *testing.T) {
	o := siteDataServer()
	fsys := MemoryCache()
	fill := func() {
		rt := cached(o, fsys, 0)
		for _, site := range []string{"https://a.test", "https://b.test"} {
			get(t, rt, site, "https://a.test/cached")
			get(t, rt, site, "https://sub.a.test/cached")
		}
	}
	// what each of the sites still has, by who asks and for what
	hits := func(rt http.RoundTripper) string {
		out := ""
		for _, site := range []string{"https://a.test", "https://b.test"} {
			for _, u := range []string{"https://a.test/cached", "https://sub.a.test/cached"} {
				status, _, _ := getMode(t, rt, site, "only-if-cached", u)
				out += fmt.Sprint(status == 200, " ")
			}
		}
		return strings.TrimSpace(out)
	}
	fill()
	rt := cached(o, fsys, 0) // (as in the next run: the files are all it has)
	c := rt.(*cacheTransport).cache
	c.forget("https://a.test", "https://a.test")
	if got := hits(rt); got != "false true true true" {
		t.Errorf("the next run: %s", got)
	}
	fill()
	c.forget("https://sub.a.test", "https://b.test", "https://a.test"+credentialless)
	if got := hits(rt); got != "true false true false" {
		t.Errorf("two partitions: %s", got)
	}

	// what is on its way is not stored, and what is asked for after that is
	late := "https://a.test/late"
	o.handler = func(*http.Request) (int, http.Header, string) {
		if o.count("/late") == 1 {
			c.forget("https://a.test", "https://a.test")
		}
		return 200, http.Header{"Cache-Control": {"max-age=3600"}}, fmt.Sprint(o.count("/late"))
	}
	var got []string
	for range 3 {
		_, body, _ := get(t, rt, "https://a.test", late)
		got = append(got, body)
	}
	if want := []string{"1", "2", "2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := (&httpCache{fsys: memFiles{"x": {Data: []byte("scrap")}}}).readKey("x"); got != "" {
		t.Errorf("a file that is no entry has the key %s", got)
	}
}

type memFiles fstest.MapFS

func (m memFiles) Open(name string) (fs.File, error)           { return fstest.MapFS(m).Open(name) }
func (m memFiles) WriteFile(string, []byte, fs.FileMode) error { return nil }
func (m memFiles) Remove(string) error                         { return nil }

// siteDataWorkers serves workers, and /clear as siteDataServer does.
func siteDataWorkers(t *testing.T) (*Browser, *Page, *origin) {
	o := siteDataServer()
	pages := o.handler
	scripts := map[string]string{
		"/held.js":  swHeld,
		"/empty.js": "// empty",
		"/loop.js":  "for (;;);",
		"/stays.js": "addEventListener('activate', e => e.waitUntil(new Promise(() => {})))",
		"/fetch.js": `addEventListener('fetch', e => {
			const u = new URL(e.request.url);
			if (u.pathname === '/never') e.respondWith(new Promise(() => {}));
			if (u.pathname === '/made') e.respondWith(new Response('made', {headers: {'Clear-Site-Data': '"*"'}}));
			if (u.pathname === '/clear') e.respondWith(fetch(e.request));
		})`,
	}
	o.handler = func(r *http.Request) (int, http.Header, string) {
		if src, ok := scripts[r.URL.Path]; ok {
			return 200, http.Header{"Content-Type": {"text/javascript"}}, src
		}
		return pages(r)
	}
	b := New(Options{Transport: o})
	t.Cleanup(b.Close)
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	return b, p, o
}

// Hold a controlled fetch between its creation and the worker's fetch
// event. Clearing the origin must not send that request to the network.
func TestClearSiteDataPendingFetch(t *testing.T) {
	_, p, _ := siteDataWorkers(t)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	p.SetRequestFilter(func(r RequestInfo) error {
		if r.URL.Path == "/never" {
			<-gate
		}
		return nil
	})
	got := evalAsync(t, p, swHelpers+`
		const r = await sw.register('/fetch.js', {scope: '/in/'});
		await reach(r.installing, 'activated');
		const f = await frame('/in/1');
		window.pending = f.contentWindow.fetch('/never').then(() => 'network', e => e.name);
		await fetch('/clear?storage');
		controller(f)`)
	release()
	if got != "-" {
		t.Fatalf("controller after clearing = %s", got)
	}
	if got := evalAsync(t, p, `await pending`); got != "TypeError" {
		t.Errorf("pending fetch = %s", got)
	}
}

// TestClearSiteDataWorkers removes the service workers of an origin at once,
// whatever they do.
func TestClearSiteDataWorkers(t *testing.T) {
	b, p, _ := siteDataWorkers(t)
	const clear = `const clear = () => fetch('/clear?storage'); const count = async () => (await sw.getRegistrations()).length;`
	for _, tt := range []struct{ name, src, want string }{
		{"one that has a page", `
			const r = await sw.register('/fetch.js', {scope: '/in/'}), w = r.installing;
			await reach(w, 'activated');
			const f = await frame('/in/1'), c = f.contentWindow.navigator.serviceWorker;
			const out = [controller(f)];
			const change = new Promise(r => c.oncontrollerchange = () => r('change ' + controller(f)));
			const never = f.contentWindow.fetch('/never').then(() => 'answered', e => e.name);
			const ready = await c.ready;
			await clear();
			out.push(w.state, await change, await never, show(r), ready === await c.ready, await count());
			f.remove();
			out.join(', ')`, "fetch.js, redundant, change -, TypeError, - - -, true, 0"},
		{"one that is unregistered and still has a page", `
			const r = await sw.register('/empty.js', {scope: '/in/'}), w = r.installing;
			await reach(w, 'activated');
			const f = await frame('/in/1');
			const out = [await r.unregister(), controller(f)];
			const change = new Promise(r => f.contentWindow.navigator.serviceWorker.oncontrollerchange = () => r('change ' + controller(f)));
			await clear();
			out.push(w.state, await change);
			f.remove();
			out.join(', ')`, "true, empty.js, redundant, change -"},
		{"one that installs, and the jobs behind it", `
			const r = await sw.register('/held.js', {scope: '/a/'}), w = r.installing;
			const next = sw.register('/empty.js', {scope: '/a/'}).then(() => 'registered', e => e.name + ': ' + e.message);
			const gone = r.unregister().then(String, e => e.name);
			await clear();
			[w.state, await next, await gone, show(r), await count()].join(', ')`,
			"redundant, AbortError: Failed to register a ServiceWorker for scope ('https://a.test/a/') with script ('https://a.test/empty.js'): Operation has been aborted, AbortError, - - -, 0"},
		{"one that never ends its script", `
			const r = sw.register('/loop.js', {scope: '/l/'}).then(() => 'registered', e => e.name);
			await settled(new Promise(() => {}), 200);
			await clear();
			const out = [await r, await count()];
			const n = await sw.register('/empty.js', {scope: '/l/'});
			await reach(n.installing, 'activated');
			await n.unregister();
			out.push('again');
			out.join(', ')`, "AbortError, 0, again"},
		{"one that activates", `
			const r = await sw.register('/stays.js', {scope: '/s/'}), w = r.installing;
			await reach(w, 'activating');
			await clear();
			[w.state, show(r), await count()].join(', ')`, "redundant, - - -, 0"},
		{"not for a worker's own response", `
			const r = await sw.register('/fetch.js', {scope: '/in/'}), w = r.installing;
			await reach(w, 'activated');
			localStorage.a = 1;
			const f = await frame('/in/1');
			const out = [await (await f.contentWindow.fetch('/made')).text(), w.state, localStorage.a];
			f.remove();
			await clear();
			out.push(w.state);
			out.join(', ')`, "made, activated, 1, redundant"},
		{"for a page that the worker itself fetches", `
			const r = await sw.register('/fetch.js', {scope: '/'}), w = r.installing;
			await reach(w, 'activated');
			const f = await frame('/clear?storage');
			const out = [f.contentDocument.title, controller(f), w.state, await count()];
			f.remove();
			out.join(', ')`, "page, -, redundant, 0"},
		{"while it has a page to answer", `
			const r = await sw.register('/fetch.js', {scope: '/'}), w = r.installing;
			await reach(w, 'activated');
			const late = frame('/never');
			const out = [await settled(late, 100)];
			await clear();
			const f = await late;
			out.push(f.contentDocument.title, controller(f));
			f.remove();
			out.join(', ')`, "pending, page, -"},
	} {
		start := time.Now()
		if got := evalAsync(t, p, swHelpers+clear+tt.src); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: took %v", tt.name, d)
		}
	}
	// the workers of other origins stay, and no other is left
	other := b.NewPage()
	swNavigate(t, other, "https://b.test/")
	evalAsync(t, other, swHelpers+`await reach((await sw.register('/empty.js', {scope: '/'})).installing, 'activated'); 0`)
	evalAsync(t, p, `await fetch('/clear?*'); 0`)
	if got := evalAsync(t, other, swHelpers+`show((await sw.getRegistrations())[0])`); got != "- - empty.js" {
		t.Errorf("another origin has %s", got)
	}
	for range 300 {
		b.sw.mu.Lock()
		hosts, jobs := len(b.sw.hosts), len(b.sw.jobs)
		b.sw.mu.Unlock()
		if hosts == 1 && jobs == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("workers or jobs are left")
}
