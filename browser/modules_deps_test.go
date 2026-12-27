package browser

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClassicImportKeys(t *testing.T) {
	const name = "https://example.test/repeated.js"
	load := func(c *Context, o scriptOptions) string {
		return c.classicImportBase(name, &scriptRun{external: true, options: o})
	}
	c := &Context{docState: &docState{}}
	first := scriptOptions{nonce: "first-value"}
	second := scriptOptions{nonce: "second-value", credentials: true}
	a, b := load(c, first), load(c, second)
	if a == b || c.importOptions[a] != first || c.importOptions[b] != second || load(c, first) != a {
		t.Fatal("repeated classic scripts lost their import settings")
	}
	if a != first.classicKey(name, true) || strings.Contains(a, first.nonce) || strings.Contains(b, second.nonce) {
		t.Fatal("unexpected import key")
	}
	if other := load(&Context{docState: &docState{}}, second); other != a {
		t.Fatal("the first key for a URL should be independent of document-specific nonces")
	}
	if load(c, scriptOptions{}) == load(c, scriptOptions{credentials: true}) {
		t.Fatal("anonymous and credentialed scripts shared an import key")
	}
}

// The worker uses the parsed import requests. Text in strings and
// comments must never start a network request, and a shared dependency
// should be downloaded once even when it is also re-exported.
func TestWorkerModuleDependencies(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]int{}
	site := siteFunc(func(r *http.Request) *http.Response {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()
		script := func(src string) *http.Response {
			return siteResponse(r, 200, "text/javascript", []byte(src))
		}
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte("<!doctype html>"))
		case "/entry.js":
			return script(`
				// import "/ignored.js"
				const s = 'export {x} from "/ignored.js"';
				import {x} from './lib.js';
				import {x as y} from './shared.js';
				await new Promise(resolve => setTimeout(resolve, 5));
				onmessage = e => postMessage(x + y + e.data)`)
		case "/lib.js":
			return script(`export /* comment */ {x} from './shared.js'`)
		case "/shared.js":
			return script(`export const x = 20`)
		case "/throws.js":
			return script(`import "./report.js"; throw Error("evaluation failed")`)
		case "/report.js":
			return script(`
				const seen = [];
				queueMicrotask(() => seen.push("microtask"));
				onerror = () => {
					seen.push("error");
					setTimeout(() => postMessage(seen.join("/")), 0);
					return true;
				}`)
		case "/missing.js":
			return script(`import "./not-found.js"`)
		case "/css.js":
			return script(`import sheet from './sheet.css' with { type: "css" }; postMessage("loaded")`)
		}
		return siteResponse(r, 404, "text/plain", nil)
	})
	p := openStream(t, Options{Transport: site}, "https://shop.test/")
	got := evalAsync(t, p, `
		const run = name => new Promise(resolve => {
			const w = new Worker(name, { type: 'module' });
			w.onmessage = e => { w.terminate(); resolve(e.data) };
			w.onerror = e => { e.preventDefault(); resolve("error") };
			w.postMessage(2);
		});
		const result = await Promise.all([run("/entry.js"), run("/css.js"), run("/throws.js"), run("/missing.js")]); result.join()`)
	mu.Lock()
	defer mu.Unlock()
	if got != "42,error,microtask/error,error" || requests["/ignored.js"] != 0 || requests["/shared.js"] != 1 || requests["/sheet.css"] != 0 {
		t.Fatalf("worker results %q, requests %v", got, requests)
	}
}

func TestRejectBytesModuleBeforeFetching(t *testing.T) {
	var requests atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/data" {
			requests.Add(1)
			return siteResponse(r, 200, "application/octet-stream", []byte{42})
		}
		return siteResponse(r, 200, "text/html", []byte("<!doctype html>"))
	})
	p := openStream(t, Options{Transport: site}, "https://shop.test/")
	got := evalAsync(t, p, `await import("/data",{with:{type:"bytes"}}).then(()=>"loaded",e=>e.name)`)
	if got != "TypeError" || requests.Load() != 0 {
		t.Fatalf("result %q, requests %d", got, requests.Load())
	}
}
