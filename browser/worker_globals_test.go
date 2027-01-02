package browser

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerNestedErrors(t *testing.T) {
	for _, kind := range []string{"classic", "module"} {
		t.Run(kind, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"page.test/":     "\n\n<!doctype html>",
				"page.test/w.js": "\n\nself.onerror = () => { throw new Error('nested') }; throw new Error('original')",
			}}
			p, _ := policyPage(t, site, Options{}, "https://page.test/")
			got := evalAsync(t, p, `
				const worker = new Worker('/w.js', {type:'`+kind+`'});
				const messages = [];
				await new Promise(resolve => {
					function record(where, e) {
						messages.push(where + ':' + e.message.split(' ').pop() + ':' + (e.error === null));
						if (messages.length === 3) resolve();
					}
					worker.onerror = e => {
						if (e.message.includes('nested')) e.preventDefault();
						record('worker', e);
					};
					window.addEventListener('error', e => {
						e.preventDefault();
						record('window', e);
					});
				});
				worker.terminate();
				messages.sort().join()`)
			if got != "window:original:true,worker:nested:true,worker:original:true" {
				t.Errorf("error events = %s", got)
			}
		})
	}
}

func TestWorkerScriptURL(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/": "\n\n<!doctype html><base href='/scripts/'>",
		"page.test/scripts/w.js": `

			Object.defineProperty(URL.prototype, 'href', {get() {return 'https://other.test/'}});
			importScripts('helper.js');
			postMessage(location.href + ':' + self.helper);`,
		"page.test/scripts/helper.js": "\n\nself.helper = 'loaded'",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	// Page code can present a different base and URL to its scripts.
	// The worker constructor still resolves against the document's base.
	got := evalAsync(t, p, `
		Object.defineProperty(document, "baseURI", {value:"https://other.test/"});
		const w = new Worker("w.js");
		const path = await new Promise(resolve => {
			w.onmessage = e => resolve(e.data);
			w.onerror = () => resolve("failed");
		});
		w.terminate(); path`)
	if got != "https://page.test/scripts/w.js:loaded" || site.saw("https://other.test/") {
		t.Errorf("worker script = %s", got)
	}

	// A real <base> changes resolution but never the owner's origin.
	got = eval(t, p, `
		document.querySelector('base').href = "https://other.test/";
		[Worker, SharedWorker].map(C => {
			try { new C('w.js'); return 'allowed' } catch (e) { return e.name }
		}).join()`)
	if got != "SecurityError,SecurityError" || site.saw("https://other.test/w.js") {
		t.Errorf("cross-origin worker scripts = %s", got)
	}
}

// In a worker these are inherited members. A library wrapping the
// prototype's fetch must see calls from the worker's global environment.
func TestWorkerGlobalScopeRequests(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/": "\n\n<!doctype html>",
		"page.test/w.js": `

			const proto = WorkerGlobalScope.prototype;
			const inherited = ['location', 'origin', 'navigator', 'fetch', 'self'].every(
				k => Object.hasOwn(proto, k) && !Object.hasOwn(self, k));
			const locationDescriptor = Object.getOwnPropertyDescriptor(proto, 'location');
			const original = proto.fetch;
			let intercepted = false;
			proto.fetch = function () {
				intercepted = true;
				return original.call(this, './ok');
			};
			fetch('/other').then(response => postMessage([inherited, intercepted, response.url,
				locationDescriptor?.get.call(self) === location, !!locationDescriptor?.set,
				origin, navigator instanceof WorkerNavigator].join()));`,
		"page.test/ok": "\n\nok",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const worker = new Worker('/w.js');
		const message = await new Promise(resolve => {
			worker.onmessage = e => resolve(e.data);
			worker.onerror = () => resolve('error');
		});
		worker.terminate(); message`)
	if got != "true,true,https://page.test/ok,true,false,https://page.test,true" || site.saw("https://page.test/other") {
		t.Errorf("WorkerGlobalScope request = %s", got)
	}
}

func TestWorkerRejectsCSSImportBeforeFetching(t *testing.T) {
	var requests atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/w.js":
			return siteResponse(r, 200, "text/javascript", []byte(`import("./sheet.css", {with: {type: "css"}})
				.then(() => postMessage("loaded"), e => postMessage(e.name))`))
		case "/sheet.css":
			requests.Add(1)
			return siteResponse(r, 200, "text/css", []byte("p { color: blue }"))
		}
		return siteResponse(r, 200, "text/html", []byte("<!doctype html>"))
	})
	p := openStream(t, Options{Transport: site}, "https://shop.test/")
	got := evalAsync(t, p, `const w = new Worker("/w.js");
		const name = await new Promise(resolve => {
			w.onmessage = e => resolve(e.data);
			w.onerror = e => resolve("error: " + e.message);
		});
		w.terminate(); name`)
	if got != "TypeError" || requests.Load() != 0 {
		t.Fatalf("worker CSS import returned %q, requests %d", got, requests.Load())
	}
}

// In a worker, feature detection must not see the document or either
// MutationObserver name. Promise polyfills use the prefixed name too
// when deciding whether they can schedule callbacks using a text node.
func TestWorkerGlobalHasNoWindowMembers(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><script>
		window.result = '';
		const src = "postMessage(['window', 'document', 'top', 'MutationObserver', 'WebKitMutationObserver'].map(k => k + ':' + (k in self)).join(' ') + ' ' + Object.prototype.toString.call(location))";
		const w = new Worker(URL.createObjectURL(new Blob([src], {type: 'text/javascript'})));
		w.onmessage = e => { window.result = e.data; };
		w.onerror = e => { window.result = 'error: ' + e.message; };
	</script>`); err != nil {
		t.Fatal(err)
	}
	want := "window:false document:false top:false MutationObserver:false WebKitMutationObserver:false [object WorkerLocation]"
	var got string
	for i := 0; i < 100; i++ {
		got = evalIn(t, p, "", "window.result")
		if got != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got != want {
		t.Errorf("worker globals = %q, want %q", got, want)
	}
}

// Scripts added with AddInitScript (CDP Page.addScriptToEvaluateOnNewDocument)
// run in documents only, not in workers, as in Chrome: one that reads
// window threw "ReferenceError: window is not defined" in every worker.
func TestInitScriptNotInWorker(t *testing.T) {
	_, p := newTestPage(t)
	p.AddInitScript(`self.inits = (self.inits || 0) + 1`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><script>
		window.result = '';
		const w = new Worker(URL.createObjectURL(new Blob(["postMessage(String(self.inits))"], {type: 'text/javascript'})));
		w.onmessage = e => { window.result = 'worker ' + e.data + ', window ' + window.inits; };
	</script>`); err != nil {
		t.Fatal(err)
	}
	var got string
	for i := 0; i < 100; i++ {
		if got = evalIn(t, p, "", "window.result"); got != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if want := "worker undefined, window 1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A page's script goes on after it terminates a worker, also in the
// worker's event.
func TestWorkerTerminateGoesOn(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body></body>`)
	eval(t, p, `const make = (src) => new Worker(URL.createObjectURL(new Blob([src])));
		const w = make('postMessage(1)');
		w.onmessage = () => {
			w.terminate();
			const v = make('onmessage = (e) => postMessage("got " + e.data)');
			v.onmessage = (e) => { v.terminate(); window.res = e.data; };
			v.postMessage('it');
		}; 0`)
	waitResult(t, p, "got it")
}

func TestSharedWorkerOutlivesCreator(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body><iframe></iframe></body>`)
	eval(t, p, `
		const f = document.querySelector('iframe');
		const url = URL.createObjectURL(new Blob([
			"let n=0; onconnect = e => { const p=e.ports[0], i=++n; p.onmessage = () => p.postMessage('reply '+i); p.postMessage('ready '+i) }"
		], {type:'text/javascript'}));
		const a = new f.contentWindow.SharedWorker(url);
		const b = new SharedWorker(url);
		b.port.onmessage = e => window.res = e.data; 0`)
	waitResult(t, p, "ready 2")
	eval(t, p, `window.res = ''; f.remove(); b.port.postMessage('ping'); 0`)
	waitResult(t, p, "reply 2")
	g := p.group()
	if err := p.Do(func(c *Context) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if len(g.list) != 1 || len(g.list[0].clients) != 1 || g.list[0].clients[0].ctx != c || len(g.ports) != 1 {
			t.Error("only the second owner and its port should remain")
		}
	}); err != nil {
		t.Fatal(err)
	}
	loadHTML(t, p, `<body>done`)
	left := func() (workers, ports int) {
		g.mu.Lock()
		defer g.mu.Unlock()
		return len(g.list), len(g.ports)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if workers, _ := left(); workers == 0 {
			break // (its loop has ended)
		}
	}
	if workers, ports := left(); workers != 0 || ports != 0 {
		t.Errorf("%d workers and %d ports outlived the last owner", workers, ports)
	}
}

func TestWorkerSelfCloseFinishesTask(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, "<!doctype html>")
	got := evalAsync(t, p, `
		const src = 'onmessage = () => { close(); postMessage("final"); throw new Error("last"); }';
		const w = new Worker(URL.createObjectURL(new Blob([src], {type:"text/javascript"})));
		const events = [];
		const result = await new Promise(resolve => {
			w.onmessage = e => events.push(e.data);
			w.onerror = e => { e.preventDefault(); events.push("error"); resolve(events.join()); };
			w.postMessage("first");
			w.postMessage("pending");
		}); result`)
	if got != "final,error" {
		t.Fatal(got)
	}
}
