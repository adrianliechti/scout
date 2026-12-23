package browser

import (
	"context"
	"testing"
	"time"
)

// A worker's global has none of the window's [LegacyUnforgeable] members
// (testharness.js tells a worker from a window by 'document' in self).
func TestWorkerGlobalHasNoWindowMembers(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><script>
		window.result = '';
		const src = "postMessage(['window', 'document', 'top'].map(k => k + ':' + (k in self)).join(' ') + ' ' + Object.prototype.toString.call(location))";
		const w = new Worker(URL.createObjectURL(new Blob([src], {type: 'text/javascript'})));
		w.onmessage = e => { window.result = e.data; };
		w.onerror = e => { window.result = 'error: ' + e.message; };
	</script>`); err != nil {
		t.Fatal(err)
	}
	want := "window:false document:false top:false [object WorkerLocation]"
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
