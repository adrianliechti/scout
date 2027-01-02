package browser

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// workerKit gives a page work(src), which starts a worker, whose next() is a
// promise of its next message.
const workerKit = `
	globalThis.withNext = (target, source = target) => {
		const got = [], waiting = [];
		source.onmessage = e => waiting.length ? waiting.shift()(e.data) : got.push(e.data);
		target.next = () => got.length ? Promise.resolve(got.shift()) : new Promise(r => waiting.push(r));
		return target;
	};
	globalThis.scriptURL = src => URL.createObjectURL(new Blob([src], {type: 'text/javascript'}));
	globalThis.work = (src, options) => withNext(new Worker(scriptURL(src), options));
	globalThis.spin = ms => { const end = performance.now() + ms; while (performance.now() < end); };
	''`

func workerPage(t *testing.T) *Page {
	t.Helper()
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html><body></body>"}}, Options{}, "https://page.test/")
	eval(t, p, workerKit)
	return p
}

// noWorkers waits until the tab has no more than n workers.
func noWorkers(t *testing.T, p *Page, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		have := len(p.ownWorkers())
		if have <= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d workers are left, want %d", have, n)
		}
	}
}

// Whatever a worker does, the page goes on.
func TestWorkerBusy(t *testing.T) {
	p := workerPage(t)
	for _, tt := range []struct{ name, src string }{
		{"script", `postMessage(1); for (;;);`},
		{"message", `onmessage = () => { for (;;); }; postMessage(1)`},
		{"microtasks", `postMessage(1); const again = () => Promise.resolve().then(again); again()`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := evalAsync(t, p, `
				const w = work(`+"`"+tt.src+"`"+`);
				await w.next();
				w.postMessage(0);
				let ticks = 0;
				await new Promise(r => { const id = setInterval(() => { if (++ticks === 10) { clearInterval(id); r() } }, 1) });
				w.terminate();
				ticks`)
			if got != "10" {
				t.Errorf("ticks = %s", got)
			}
			noWorkers(t, p, 0)
		})
	}
}

// And the worker goes on while the page is busy.
func TestWorkerBesideBusyPage(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const w = work('let n = 0; setInterval(() => n++, 1); onmessage = () => postMessage(n); postMessage(0)');
		await w.next();
		w.postMessage(0);
		const before = await w.next();
		spin(150);
		w.postMessage(0);
		const during = await w.next() - before;
		w.terminate();
		during > 20 ? 'ok' : 'only ' + during`)
	if got != "ok" {
		t.Error(got)
	}
}

// Two workers talk to each other through a channel of the page, which has no
// part in it once they have its ports.
func TestWorkerPortsBetweenWorkers(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const src = "onmessage = ({data, ports: [port]}) => {" +
			"let n = 0; port.onmessage = ({data}) => { n++; if (data.n < 50) port.postMessage({n: data.n + 1}); else postMessage('done'); };" +
			"self.onmessage = () => postMessage(n); if (data.first) setTimeout(() => port.postMessage({n: 0}), 20); postMessage('ready') }";
		const a = work(src), b = work(src);
		const {port1, port2} = new MessageChannel();
		a.postMessage({}, [port1]);
		b.postMessage({first: true}, [port2]);
		await a.next(); await b.next();
		spin(300);
		// What they said meanwhile is all there.
		a.postMessage(0); b.postMessage(0);
		const out = [];
		for (const w of [a, b]) { let m; while ((m = await w.next()) === 'done'); out.push(m); }
		a.terminate(); b.terminate();
		out.join()`)
	if got != "26,25" {
		t.Errorf("messages received = %s, want 26,25", got)
	}
	noWorkers(t, p, 0)
}

// A port can go on from one realm to another, with what waits for it.
func TestWorkerPortMoves(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const a = work("onmessage = ({ports: [port]}) => postMessage('back', [port])");
		const {port1, port2} = new MessageChannel();
		port1.postMessage('early');
		const back = new Promise(r => a.onmessage = e => r(e.ports[0]));
		a.postMessage(0, [port2]);
		port1.postMessage({n: 1});
		const moved = await back;
		port1.postMessage(new Map([[1, 2]]));
		const b = work("onmessage = ({ports: [port]}) => { const got = []; port.onmessage = ({data}) => {" +
			"got.push(data instanceof Map ? 'map' : data.n || data); if (data === 'last') port.postMessage(got.join()) } }");
		b.postMessage(0, [moved]);
		port1.postMessage('last');
		const out = await withNext({}, port1).next();
		a.terminate(); b.terminate();
		out`)
	if got != "early,1,map,last" {
		t.Errorf("got %s", got)
	}
	noWorkers(t, p, 0)
	g := p.group()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.ports) != 0 {
		t.Errorf("%d bridges are left", len(g.ports))
	}
}

func TestWorkerBroadcast(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const src = name => "const c = new BroadcastChannel('ch'); c.onmessage = async ({data, origin}) => {" +
			"if (data.to !== '" + name + "') return;" +
			"const v = data.v instanceof Blob ? await data.v.text() : data.v instanceof Map ? data.v.get(1) : data.v;" +
			"c.postMessage({from: '" + name + "', v, origin}) }; postMessage('ready')";
		const a = work(src('a')), b = work(src('b'));
		const other = new BroadcastChannel('other');
		other.onmessage = () => { throw new Error('another channel') };
		await a.next(); await b.next();
		const ch = new BroadcastChannel('ch'), out = [];
		withNext(ch);
		for (const m of [{to: 'a', v: 'text'}, {to: 'b', v: new Map([[1, 'map']])}, {to: 'a', v: new Blob(['blob'])}]) {
			ch.postMessage(m);
			out.push(JSON.stringify(await ch.next()));
		}
		a.terminate(); b.terminate(); ch.close(); other.close();
		out.join()`)
	want := `{"from":"a","v":"text","origin":"https://page.test"},{"from":"b","v":"map","origin":"https://page.test"},{"from":"a","v":"blob","origin":"https://page.test"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// An OffscreenCanvas draws on the element from its worker.
func TestWorkerCanvas(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = 4;
		document.body.append(canvas);
		const off = canvas.transferControlToOffscreen();
		const w = work("let c, x; onmessage = ({data}) => { if (data.c) { c = data.c; x = c.getContext('2d'); }" +
			"else { if (data.size) c.width = c.height = data.size; x.fillStyle = data.fill; x.fillRect(0, 0, 9, 9); } }");
		w.postMessage({c: off}, [off]);
		const shows = async (color, size) => {
			const x = new OffscreenCanvas(8, 8).getContext('2d');
			for (let i = 0; i < 300; i++) {
				await new Promise(requestAnimationFrame);
				x.clearRect(0, 0, 8, 8);
				x.drawImage(canvas, 0, 0);
				const at = (...p) => Array.from(x.getImageData(...p, 1, 1).data).join(' ');
				if (at(0, 0) === color) return [at(size - 1, size - 1) === color, at(7, 7)].join('/');
			}
			return 'never ' + color;
		};
		const out = [];
		w.postMessage({fill: '#f00'});
		out.push(await shows('255 0 0 255', 4));
		w.postMessage({fill: '#0f0'});
		out.push(await shows('0 255 0 255', 4));
		w.postMessage({fill: '#00f', size: 6});
		out.push(await shows('0 0 255 255', 6));
		w.terminate();
		// What it drew stays.
		await new Promise(r => setTimeout(r, 30));
		out.push(await shows('0 0 255 255', 6));
		out.join()`)
	if want := "true/0 0 0 0,true/0 0 0 0,true/0 0 0 0,true/0 0 0 0"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestWorkerCanvasWebGL(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = 4;
		document.body.append(canvas);
		const off = canvas.transferControlToOffscreen();
		const w = work("let g; onmessage = ({data}) => { if (data.c) g = data.c.getContext('webgl2'); else { g.clearColor(...data); g.clear(g.COLOR_BUFFER_BIT) } }");
		w.postMessage({c: off}, [off]);
		const x = new OffscreenCanvas(4, 4).getContext('2d'), out = [];
		for (const color of [[1, 0, 0, 1], [0, 0, 1, 1]]) {
			const want = color.map(v => v * 255).join(' ');
			let have;
			w.postMessage(color);
			for (let i = 0; i < 300 && have !== want; i++) {
				await new Promise(requestAnimationFrame);
				x.drawImage(canvas, 0, 0);
				have = Array.from(x.getImageData(2, 2, 1, 1).data).join(' ');
			}
			out.push(have);
		}
		w.terminate();
		out.join()`)
	if want := "255 0 0 255,0 0 255 255"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A worker whose loop fails tells its owner. Workers it started end.
func TestWorkerCrash(t *testing.T) {
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}},
		Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, "https://page.test/")
	eval(t, p, workerKit)
	got := evalAsync(t, p, `
		globalThis.w = work("const n = new Worker('data:text/javascript,postMessage(1)'); n.onmessage = () => postMessage('ready')");
		globalThis.failed = new Promise(r => w.onerror = e => r([e.type, e instanceof ErrorEvent].join()));
		await w.next()`)
	if got != "ready" {
		t.Fatal(got)
	}
	workers := p.ownWorkers()
	if len(workers) != 2 {
		t.Fatalf("%d workers", len(workers))
	}
	workers[0].page.post(func() { panic("for the test") })
	if got := evalAsync(t, p, `await failed`); got != "error,false" {
		t.Errorf("error event = %s", got)
	}
	noWorkers(t, p, 0)
	if got := evalAsync(t, p, `const v = work("postMessage('another')"); await v.next()`); got != "another" || p.Crashed() {
		t.Errorf("after the crash: %s, page crashed: %v", got, p.Crashed())
	}
}

// What ends with what: nested workers with their owner, and all with the
// document and the page.
func TestWorkerEnds(t *testing.T) {
	const nested = `const inner = "onmessage = () => { for (;;); }; postMessage('in')";
		const w = work("const n = new Worker(URL.createObjectURL(new Blob([" + JSON.stringify(inner) + "]))); n.onmessage = () => { n.postMessage(0); postMessage('ready') }; setInterval(() => {}, 1)");
		const s = new SharedWorker(scriptURL("onconnect = ({ports: [p]}) => p.postMessage('ready')"));
		await w.next(); withNext(s, s.port); await s.next();`
	t.Run("terminate", func(t *testing.T) {
		p := workerPage(t)
		evalAsync(t, p, nested+`w.terminate(); 0`)
		noWorkers(t, p, 1)
	})
	t.Run("navigation", func(t *testing.T) {
		p := workerPage(t)
		evalAsync(t, p, nested+`0`)
		loadHTML(t, p, `<body>next`)
		noWorkers(t, p, 0)
	})
	t.Run("page", func(t *testing.T) {
		p := workerPage(t)
		evalAsync(t, p, nested+`0`)
		start := time.Now()
		p.Close()
		if left, d := len(p.ownWorkers()), time.Since(start); left != 0 || d > time.Second {
			t.Errorf("%d workers are left after Close, which took %v", left, d)
		}
	})
	t.Run("close", func(t *testing.T) {
		p := workerPage(t)
		got := evalAsync(t, p, `
			const w = work("close(); postMessage('last'); Promise.resolve().then(() => postMessage('later')); setTimeout(() => postMessage('never'))");
			const out = [await w.next(), await w.next()];
			w.next().then(m => out.push(m));
			await new Promise(r => setTimeout(r, 50));
			out.join()`)
		if got != "last,later" {
			t.Errorf("got %s", got)
		}
		noWorkers(t, p, 0)
	})
}

// A worker's requests, messages and errors are its page's, and the page's
// settings its.
func TestWorkerIsPartOfItsPage(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/w.js":
			w.Header().Set("Content-Type", "text/javascript")
			io.WriteString(w, `onmessage = async ({data}) => {
				if (data === 'zone') postMessage(new Date(0).getTimezoneOffset());
				else if (data === 'log') { console.log('from the worker', {n: 1}); setTimeout(() => { throw new Error('its error') }) }
				else postMessage(await (await fetch(data)).text());
			}`)
		case "/slow":
			<-release
			io.WriteString(w, "slow")
		case "/echo":
			io.WriteString(w, r.Header.Get("User-Agent")+" "+r.Header.Get("X-Extra"))
		default:
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<!doctype html>")
		}
	}))
	defer srv.Close()
	p := New(Options{}).NewPage()
	defer p.Close()
	p.SetUserAgent("Agent/1")
	p.SetExtraHeaders(http.Header{"X-Extra": {"one"}})
	var mu sync.Mutex
	seen := map[string]int{}
	defer p.Subscribe(func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		switch e := ev.(type) {
		case RequestEvent:
			seen["request "+strings.TrimPrefix(e.URL, srv.URL)]++
		case ConsoleEvent:
			seen["console "+e.Text]++
		case ExceptionEvent:
			seen["exception "+e.Message]++
		case LifecycleEvent:
			seen[e.Name]++
		}
	})()
	count := func(what string) int {
		mu.Lock()
		defer mu.Unlock()
		return seen[what]
	}
	until := func(what string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); count(what) == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("no %s", what)
			}
		}
	}
	navigate := func(u string) {
		t.Helper()
		if err := p.Navigate(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	navigate(srv.URL + "/")
	eval(t, p, workerKit)
	if got := evalAsync(t, p, `globalThis.w = withNext(new Worker('/w.js')); w.postMessage('/echo'); await w.next()`); got != "Agent/1 one" {
		t.Errorf("headers = %q", got)
	}
	p.SetUserAgent("Agent/2")
	p.SetExtraHeaders(http.Header{"X-Extra": {"two"}})
	if got := evalAsync(t, p, `w.postMessage('/echo'); await w.next()`); got != "Agent/2 two" {
		t.Errorf("headers after a change = %q", got)
	}
	if err := p.SetTimeZone("Asia/Tokyo"); err != nil {
		t.Fatal(err)
	}
	if got := evalAsync(t, p, `w.postMessage('zone'); await w.next()`); got != "-540" {
		t.Errorf("time zone offset = %s", got)
	}
	eval(t, p, `w.postMessage('log'); 0`)
	until("console from the worker {n: 1}")
	until("exception Error: its error")
	for _, what := range []string{"request /w.js", "request /echo"} {
		if count(what) == 0 {
			t.Errorf("no %s", what)
		}
	}

	// The network is idle when the worker's requests are done too, and a
	// request of one that ends is.
	mu.Lock()
	clear(seen)
	mu.Unlock()
	navigate(srv.URL + "/next")
	eval(t, p, workerKit+`; globalThis.w = withNext(new Worker('/w.js')); w.postMessage('/slow'); 0`)
	until("request /slow")
	time.Sleep(700 * time.Millisecond)
	if count("networkIdle") != 0 {
		t.Error("idle during a worker's request")
	}
	eval(t, p, `w.terminate(); 0`)
	until("networkIdle")

	// Nor does a worker that waits for a script hold up its end.
	eval(t, p, `new Worker('data:text/javascript,importScripts("`+srv.URL+`/slow?script")'); 0`)
	until("request /slow?script")
	loadHTML(t, p, `<body>next`)
	noWorkers(t, p, 0)
	close(release)
}

// A frozen page's workers are frozen too.
func TestWorkerFreeze(t *testing.T) {
	p := workerPage(t)
	evalAsync(t, p, `globalThis.w = work("postMessage('ready'); for (;;);"); await w.next()`)
	ws := p.ownWorkers()[0]
	p.Freeze()
	if err := ws.page.Do(func(*Context) {}); err != nil { // its loop is free
		t.Error(err)
	}
}
