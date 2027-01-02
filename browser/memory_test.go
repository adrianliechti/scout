package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// A long-lived document may create workers on each same-document navigation.
// The page can even keep the JS handles after the workers have stopped.
func TestTerminatedWorkersCollected(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<body></body>`)
	eval(t, p, `
		const blob = src => URL.createObjectURL(new Blob([src], {type:'text/javascript'}));
		let messages = 0;
		const ready = ({data}) => { if (data === 'ready' && ++messages === 2) window.res = 'ready' };
		const w = new Worker(blob("postMessage('ready')"));
		w.onmessage = ready;
		const s = new SharedWorker(blob("onconnect = e => { const p = e.ports[0]; p.onmessage = () => { p.postMessage('bye'); close() }; p.postMessage('ready') }"));
		s.port.onmessage = e => { if (e.data === 'bye') window.res = 'bye'; else ready(e) }; 0`)
	waitResult(t, p, "ready")
	var collected atomic.Int32
	workers := p.ownWorkers()
	if len(workers) != 2 {
		t.Errorf("live workers = %d, want 2", len(workers))
	}
	for i, ws := range workers {
		if err := ws.page.Do(func(*Context) {
			runtime.AddCleanup(ws.ctx, func(int) { collected.Add(1) }, i)
		}); err != nil {
			t.Fatal(err)
		}
	}
	workers = nil
	eval(t, p, `window.res = ''; w.terminate(); s.port.postMessage('stop'); 0`)
	waitResult(t, p, "bye")
	for deadline := time.Now().Add(5 * time.Second); collected.Load() < 2 && time.Now().Before(deadline); {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if got := collected.Load(); got != 2 {
		t.Errorf("collected %d of 2 terminated workers", got)
	}
	if got := eval(t, p, `[w instanceof Worker, s.port instanceof MessagePort].join()`); got != "true,true" {
		t.Fatalf("lost worker handles: %s", got)
	}
}

// TestNavigationReleasesDocuments checks that documents navigated away from
// are not kept by the page: session history entries (their document, and
// classic and Navigation API states stored by it), private methods of the
// document's classes (the runtime's atom table) and child frames.
func TestNavigationReleasesDocuments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			w.Write([]byte(`<p>frame</p><script>class F { #m() { return 1 } get v() { return this.#m() } }; window.f = new F; history.replaceState({f: [f.v]}, '')</script>`))
			return
		}
		w.Write([]byte(`<!DOCTYPE html><body><iframe src="/frame"></iframe><script>
class A { #x = 1; #m() { return this.#x } get #g() { return 2 } run() { return this.#m() + this.#g } }
window.a = new A; a.run();
window.found = [history.state ? 'kept' : 'new', navigation.currentEntry.getState() ? 'kept' : 'new'].join();
if (!history.state) { const s = {list: [1, {d: new Date(0)}], n: 'x'}; s.self = s; history.replaceState(s, '') }
if (!navigation.currentEntry.getState()) navigation.updateCurrentEntry({state: {k: Symbol.iterator.description}});
</script></body>`))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var collected atomic.Int32
	const n = 12
	for i := 0; i < n; i++ {
		if err := p.Navigate(ctx, fmt.Sprintf("%s/?%d", srv.URL, i)); err != nil {
			t.Fatal(err)
		}
		p.Do(func(c *Context) {
			runtime.AddCleanup(c, func(int) { collected.Add(1) }, i)
			if c.fr != nil {
				for _, f := range c.fr.children {
					if f.ctx != nil {
						runtime.AddCleanup(f.ctx, func(int) { collected.Add(1) }, i)
					}
				}
			}
		})
	}
	// All but the current document and its frame go (the page's own network
	// idle timer may hold the newest for half a second).
	want := int32(2 * (n - 1))
	deadline := time.Now().Add(5 * time.Second)
	for collected.Load() < want && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(20 * time.Millisecond)
	}
	if got := collected.Load(); got < want {
		t.Fatalf("%d of %d discarded documents collected", got, want)
	}

	// The current document still reads its states; going back loads the
	// previous entry anew and restores the states its discarded document
	// stored.
	if got := eval(t, p, `[a.run(), history.state.list[1].d.getTime(), history.state.self === history.state, navigation.currentEntry.getState().k].join()`); got != "3,0,true,Symbol.iterator" {
		t.Fatalf("current states: %s", got)
	}
	if err := p.Do(func(c *Context) { c.page.historyGo(-1) }); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); eval(t, p, `location.search + document.readyState`) != fmt.Sprintf("?%dcomplete", n-2); {
		if time.Now().After(deadline) {
			t.Fatal("going back did not load the previous entry")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eval(t, p, `[found, history.state.n, history.state.self === history.state, history.state.list[1].d instanceof Date && history.state.list[1].d.getTime(), navigation.currentEntry.getState().k].join()`); got != "kept,kept,x,true,0,Symbol.iterator" {
		t.Fatalf("restored states: %s", got)
	}
}
