package browser

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/js"
)

// lazyFileNames are the files a window's realm runs on first use. The
// others have effects no property leads to, or are used by every page.
var lazyFileNames = []string{
	"webcrypto.js", "idb.js", "urlpattern.js", "geometry.js", "xhr.js", "net.js", "credentials.js",
	"cache.js", "media.js", "canvas.js", "gpu.js", "rtc.js", "webrtc.js", "clipboard.js", "svg.js",
	"swservices.js", "opfs.js", "wasm.js", "navapis.js",
}

// recordDefinitions finds the properties of a realm's objects that changed
// since its last call, as lines "path key": those of the window, the native
// helpers N, and what they lead to.
const recordDefinitions = `(function (N) {
  const S = globalThis.__recorded ||= { prev: new Map(), gd: Object.getOwnPropertyDescriptor };
  const objs = new Map([[globalThis, 'window'], [N, 'N']]), cur = new Map(), out = [];
  const visit = (v, path) => { if (v !== null && (typeof v === 'object' || typeof v === 'function') && !objs.has(v)) objs.set(v, path); };
  const named = (k) => (typeof k === 'symbol' ? '@' + k.description : k);
  for (const [o, path] of objs) {
    const props = new Map(), before = S.prev.get(o), sub = path === 'window' ? '' : path + '.';
    cur.set(o, props);
    for (const k of Reflect.ownKeys(o)) {
      if (k === '__recorded') continue;
      const d = S.gd(o, k), p = before && before.get(k);
      props.set(k, d);
      if ('value' in d) visit(d.value, sub + named(k));
      else { visit(d.get, sub + named(k) + '.<get>'); visit(d.set, sub + named(k) + '.<set>'); }
      if (!before || p && Object.is(p.value, d.value) && p.get === d.get && p.set === d.set) continue;
      out.push(path + ' ' + named(k));
    }
    visit(Object.getPrototypeOf(o), sub + '<proto>');
  }
  S.prev = cur;
  return out.join('\n');
})`

// derivePlatformFiles runs all files in the realms of a page with a secure
// context and of one without, and says in platformfiles.txt's form what the
// lazy ones define.
func derivePlatformFiles(t *testing.T) string {
	t.Helper()
	type def struct{ path, key string }
	files := map[string][]def{}
	secure := map[string]map[def]bool{}
	flags := map[def]string{}
	valued := map[string]bool{} // the globals that scripts can replace, no accessors
	for _, url := range []string{"https://page.test/frame", "http://page.test/frame"} {
		p := platformPage(t, Options{UserAgent: chromeMacUA}, func(p *Page) { // (which has the most to define)
			p.filesTest = &filesTest{all: true, after: func(c *Context, file string) {
				if c.fr.frame.parent != nil || c.url.Host != "page.test" {
					return
				}
				rec := must(c.realm().RunScript("", recordDefinitions)).Object()
				out := toStr(must(rec.Call(js.Undefined, c.native().Value())))
				if file == "" || url[4] != 's' && secure[file] == nil {
					return
				}
				if secure[file] == nil {
					secure[file] = map[def]bool{}
				}
				for line := range strings.SplitSeq(out, "\n") {
					path, key, ok := strings.Cut(line, " ")
					if !ok {
						continue
					}
					d := def{path, key}
					if url[4] == 's' {
						files[file] = append(files[file], d)
						secure[file][d] = true
					} else {
						if _, ok := secure[file][d]; !ok {
							t.Errorf("%s: %s %s is only defined in an insecure context", file, path, key)
						}
						secure[file][d] = false
					}
				}
			}}
		}, url)
		if url[4] != 's' {
			continue
		}
		if err := p.Do(func(c *Context) {
			for n := range strings.SplitSeq(toStr(must(c.Evaluate(`Object.entries(Object.getOwnPropertyDescriptors(globalThis)).filter(([k, d]) => d.writable && k !== 'globalThis').map(([k]) => k).join()`))), ",") {
				valued[n] = true
			}
			_ = c.window().Set("__N", c.native().Value())
			for f, ds := range files {
				for _, d := range ds {
					if slices.Contains(lazyFileNames, f) && c.lazyObjectOf(d.path) == nil {
						t.Errorf("%s changes %s of %s, which can't be deferred", f, d.key, d.path)
						continue
					}
					flags[d] = toStr(must(c.Evaluate(fmt.Sprintf(`((path, key) => {
  const o = path === 'window' ? globalThis : path === 'N' ? __N : path.split('.').reduce((o, k) => o[k], path.startsWith('N.') ? { N: __N } : globalThis);
  const d = Object.getOwnPropertyDescriptor(o, key.startsWith('@Symbol.') ? Symbol[key.slice(8)] : key);
  return (d.get || d.set ? 'a' : '') + (d.writable ? 'w' : '') + (d.enumerable ? 'e' : '') + (d.configurable ? 'c' : '');
})(%q, %q)`, d.path, d.key))))
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	var sb strings.Builder
	sb.WriteString(`# What the platform's files read, and what the lazy ones, which run on first use, define (platformfiles.go).
# Generated: UPDATE_PLATFORMFILES=1 go test ./browser -run 'TestPlatformFiles$'
# A property's attributes follow it (a: an accessor); "!" is one of secure contexts only.
# The late globals are those that N.global gives files that run before the one that defines them.
`)
	definer := map[string]int{} // the files that define globals
	for i, f := range polyfillFiles() {
		for _, d := range files[f.name] {
			if _, ok := definer[d.key]; d.path == "window" && !ok {
				definer[d.key] = i
			}
		}
	}
	late := map[string]bool{}
	for _, f := range polyfillFiles() {
		for _, m := range regexp.MustCompile(`N\.global\('(\w+)'`).FindAllStringSubmatch(f.src, -1) {
			if i, ok := definer[m[1]]; !ok || !slices.Contains(lazyFileNames, polyfillFiles()[i].name) {
				late[m[1]] = true
			}
		}
	}
	fmt.Fprintf(&sb, "late %s\n", strings.Join(slices.Sorted(maps.Keys(late)), " "))
	for i, f := range polyfillFiles() {
		lazy := slices.Contains(lazyFileNames, f.name)
		script, err := js.CompileBuiltin(f.name, f.src)
		if err != nil {
			t.Fatal(err)
		}
		reads := slices.DeleteFunc(script.Globals(), func(n string) bool {
			j, defined := definer[n]
			switch {
			case !valued[n], n == "Intl" && !lazy: // (eager files read the page's: making it takes time)
				return true
			case !defined || j < i && (lazy || !slices.Contains(lazyFileNames, polyfillFiles()[j].name)):
				return false
			case j < i:
				t.Errorf("%s reads %s of the lazy %s: use N.global", f.name, n, polyfillFiles()[j].name)
			case lazy:
				t.Errorf("%s reads %s, which it or the later %s defines", f.name, n, polyfillFiles()[j].name)
			case j > i:
				t.Errorf("%s reads %s of the later %s", f.name, n, polyfillFiles()[j].name)
			}
			return true // its own
		})
		if !lazy {
			fmt.Fprintf(&sb, "file %s\nreads %s\n", f.name, strings.Join(reads, " "))
			continue
		}
		fmt.Fprintf(&sb, "lazy %s\nreads %s\n", f.name, strings.Join(reads, " "))
		var paths []string
		byPath := map[string][]string{}
		for _, d := range files[f.name] {
			if byPath[d.path] == nil {
				paths = append(paths, d.path)
			}
			k := d.key + ":" + flags[d]
			if secure[f.name][d] {
				k += "!"
			}
			byPath[d.path] = append(byPath[d.path], k)
		}
		for _, p := range paths {
			fmt.Fprintf(&sb, "%s %s\n", p, strings.Join(byPath[p], " "))
		}
	}
	return sb.String()
}

func platformPage(t *testing.T, opts Options, setup func(*Page), url string) *Page {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/isolated" {
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
		}
		if r.URL.Path == "/frame" {
			fmt.Fprint(w, "<!DOCTYPE html>frame")
			return
		}
		fmt.Fprint(w, "<!DOCTYPE html><title>x</title><body>x<iframe src=/frame></iframe><iframe sandbox=allow-scripts src=/frame></iframe>")
	}))
	t.Cleanup(srv.Close)
	opts.Transport = servedAt(srv.Listener.Addr().String())
	b := New(opts)
	t.Cleanup(b.Close)
	p := b.NewPage()
	if err := p.Do(func(*Context) { setup(p) }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, url); err != nil {
		t.Fatal(err)
	}
	return p
}

// servedAt answers requests for any host, https ones too, from a server.
type servedAt string

func (addr servedAt) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.URL.Scheme, r.URL.Host = "http", string(addr)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

// TestPlatformFiles checks that platformfiles.txt says what the files define.
func TestPlatformFiles(t *testing.T) {
	got := derivePlatformFiles(t)
	if t.Failed() {
		return
	}
	if os.Getenv("UPDATE_PLATFORMFILES") != "" {
		if err := os.WriteFile("platformfiles.txt", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got != platformFilesText {
		g, w := strings.Split(got, "\n"), strings.Split(platformFilesText, "\n")
		for i := range g {
			if i >= len(w) || g[i] != w[i] {
				t.Fatalf("platformfiles.txt is stale from line %d:\n%s", i+1, g[i])
			}
		}
		t.Fatal("platformfiles.txt is stale")
	}
}

// TestLazyRealm checks that a script finds the same objects, properties,
// attributes, functions and order of keys in a realm that runs files on
// first use and in one that ran them all, in every kind of document.
func TestLazyRealm(t *testing.T) {
	dump, err := os.ReadFile("testdata/realm/dump.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, url string
		opts      Options
		expr      string // the global of the document to look at
	}{
		{name: "secure", url: "https://page.test/", expr: "window"},
		{name: "insecure", url: "http://page.test/", expr: "window"},
		{name: "isolated", url: "https://page.test/isolated", expr: "window"},
		{name: "about:blank", url: "about:blank", expr: "window"},
		{name: "frame", url: "https://page.test/", expr: "frames[0]"},
		{name: "sandboxed frame", url: "https://page.test/", expr: "sandboxed"},
		{name: "plain user agent", url: "https://page.test/", expr: "window", opts: Options{UserAgent: "scout/1.0"}},
		{name: "phone", url: "https://page.test/", expr: "window", opts: Options{UserAgent: "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Mobile Safari/537.36"}},
		{name: "Firefox", url: "https://page.test/", expr: "window", opts: Options{UserAgent: "Mozilla/5.0 (X11; Linux x86_64; rv:145.0) Gecko/20100101 Firefox/145.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got [2][]string
			for i := range got {
				ft := &filesTest{all: i == 1, failed: func(err error) { t.Error(err) }}
				p := platformPage(t, tc.opts, func(p *Page) { p.filesTest = ft }, tc.url)
				var out string
				if err := p.Do(func(c *Context) {
					d := c
					if tc.expr != "window" {
						for _, f := range c.fr.children {
							if hasAttr(f.element, "sandbox") == (tc.expr == "sandboxed") {
								d = f.ctx
							}
						}
					}
					if i == 0 {
						_ = d.realm()
						for name, g := range d.lazyGroups {
							if g.Built() {
								t.Errorf("%s ran with the realm", name)
							}
						}
					}
					out = toStr(must(d.Evaluate(string(dump))))
				}); err != nil {
					t.Fatal(err)
				}
				got[i] = strings.Split(out, "\n")
			}
			if len(got[0]) < 20000 {
				t.Fatalf("only %d lines", len(got[0]))
			}
			n := 0
			for i := range min(len(got[0]), len(got[1])) {
				if got[0][i] != got[1][i] {
					t.Errorf("line %d:\n%.300s\nwant\n%.300s", i, got[0][i], got[1][i])
					if n++; n == 5 {
						break
					}
				}
			}
			if len(got[0]) != len(got[1]) {
				t.Errorf("%d lines, want %d", len(got[0]), len(got[1]))
			}
		})
	}
}

// TestLazyWorkerRealm checks that a worker whose files run on first use has
// the globals of one that ran them all, and none that only windows have.
func TestLazyWorkerRealm(t *testing.T) {
	dump, err := os.ReadFile("testdata/realm/dump.js")
	if err != nil {
		t.Fatal(err)
	}
	const worker = `new Promise((done, fail) => {
		const w = new %s(URL.createObjectURL(new Blob([%q])));
		w.onerror = (e) => fail(e.message);
		(w.port || w).onmessage = (e) => done(e.data);
	})`
	for _, kind := range []string{"Worker", "SharedWorker"} {
		for _, url := range []string{"https://page.test/frame", "http://page.test/frame"} {
			t.Run(kind+" "+url[:5], func(t *testing.T) {
				t.Parallel()
				var got [2][]string
				for i := range got {
					ft := &filesTest{all: i == 1, failed: func(err error) { t.Error(err) }}
					p := platformPage(t, Options{}, func(p *Page) { p.filesTest = ft }, url)
					src := "const lines = () => " + strings.TrimSpace(string(dump)[strings.Index(string(dump), "(function"):]) + ";\n" +
						"if (self.postMessage) postMessage(lines()); else onconnect = (e) => e.ports[0].postMessage(lines());"
					got[i] = strings.Split(await(t, p, fmt.Sprintf(worker, kind, src)), "\n")
				}
				if len(got[0]) < 15000 {
					t.Fatalf("only %d lines: %.300s", len(got[0]), got[0])
				}
				for i := range min(len(got[0]), len(got[1])) {
					if got[0][i] != got[1][i] {
						t.Fatalf("line %d:\n%.300s\nwant\n%.300s", i, got[0][i], got[1][i])
					}
				}
				if len(got[0]) != len(got[1]) {
					t.Errorf("%d lines, want %d", len(got[0]), len(got[1]))
				}
				for _, l := range got[0] {
					switch name, _, _ := strings.Cut(l, " "); name {
					case ".chrome", ".document", ".webkitRequestAnimationFrame", ".BatteryManager", ".CredentialsContainer",
						".CropTarget", ".SpeechSynthesis", ".SVGLength", ".HTMLElement":
						t.Errorf("a worker has %s", name)
					}
				}
			})
		}
	}
}

// Files that run on first use in a service worker find the interfaces that
// serviceworker.js defined, after worker.js shaped the global.
func TestLazyServiceWorkerFiles(t *testing.T) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{"/sw.js": `onmessage = (e) => {
		const get = (k) => typeof Object.getOwnPropertyDescriptor(ServiceWorkerRegistration.prototype, k).get;
		e.source.postMessage([get('pushManager'), get('sync'), typeof registration.pushManager.subscribe, typeof CryptoKey, 'XMLHttpRequest' in self].join());
	};`}}})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	got := await(t, p, `new Promise(async (done) => {
		navigator.serviceWorker.onmessage = (e) => done(e.data);
		const reg = await navigator.serviceWorker.register('/sw.js');
		await navigator.serviceWorker.ready;
		reg.active.postMessage(1);
	})`)
	if want := "function,function,function,function,false"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestLazyFilesPristine checks that files that run after the page's scripts
// work with the globals from before them, as Chrome's own code does.
func TestLazyFilesPristine(t *testing.T) {
	p := platformPage(t, Options{}, func(p *Page) {
		p.filesTest = &filesTest{failed: func(err error) { t.Error(err) }}
	}, "https://page.test/frame")
	eval(t, p, `(async () => {
  const seen = [], real = { Promise, Map, WeakMap, Object, setTimeout, Symbol };
  const trap = (name) => function () { seen.push(name); throw new Error(name + ' of the page'); };
  for (const n of ['Map', 'Set', 'WeakMap', 'WeakSet', 'Promise', 'Event', 'EventTarget', 'DOMException', 'Uint8Array', 'TypeError', 'setTimeout',
    'Blob', 'URL', 'TextEncoder', 'fetch', 'structuredClone', 'DOMMatrix', 'Element', 'HTMLCanvasElement']) window[n] = trap(n);
  const defineProperty = Object.defineProperty, assign = Object.assign, keys = Object.keys;
  Object.defineProperty = trap('defineProperty'); Object.assign = trap('assign'); Object.keys = trap('keys');
  const out = [];
  const step = async (name, fn) => { try { out.push(name + ' ' + await fn()); } catch (e) { out.push(name + ' FAILED ' + e); } };
  await step('crypto', () => crypto.randomUUID().length);
  await step('digest', async () => (await crypto.subtle.digest('SHA-256', new Int8Array(3))).byteLength);
  await step('idb', () => new real.Promise((r, j) => { const q = indexedDB.open('x'); q.onsuccess = () => { r(q.result.name); q.result.close(); }; q.onerror = j; }));
  await step('pattern', () => new URLPattern({ pathname: '/:a' }).exec('https://x/y').pathname.groups.a);
  await step('canvas', () => { const c = document.createElement('canvas'); c.getContext('2d').fillRect(0, 0, 9, 9); return c.toDataURL().slice(0, 14); });
  await step('webgl', () => typeof WebGLRenderingContext + document.createElement('canvas').getContext('webgl'));
  await step('rect', () => new DOMRect(1, 2, 3, 4).right);
  await step('svg', () => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'); s.setAttribute('viewBox', '0 0 5 6'); return s.viewBox.baseVal.height; });
  await step('permissions', async () => (await navigator.permissions.query({ name: 'geolocation' })).state);
  await step('credentials', () => typeof navigator.credentials.get + navigator.plugins.length);
  await step('rtc', () => typeof new RTCPeerConnection().createOffer);
  await step('audio', () => new OfflineAudioContext(1, 10, 44100).createGain().gain.value);
  await step('caches', async () => (await caches.keys()).length);
  await step('wasm', () => WebAssembly.validate(new ArrayBuffer(8)));
  await step('xhr', () => new XMLHttpRequest().readyState);
  await step('kept', () => window.Map.name === '' && seen.length === 0 ? 'the page\'s own stay' : 'used ' + seen);
  window.res = out.join('\n');
})()`)
	waitResult(t, p, `crypto 36
digest 32
idb x
pattern y
canvas data:image/png
webgl function[object WebGLRenderingContext]
rect 4
svg 6
permissions prompt
credentials function5
rtc function
audio 1
caches 0
wasm false
xhr 0
kept the page's own stay`)
}
