package browser

import (
	"strings"
	"testing"
)

// lockKit has a worker's hold(name, options), which says when it has the lock
// and keeps it until let go.
const lockKit = workerKit + `;
	globalThis.holder = "let free; onmessage = ({data}) => { if (data === 'free') { free(); return } const [name, options] = data;" +
		"navigator.locks.request(name, options, l => { postMessage(l ? 'has ' + l.name : 'none'); return new Promise(r => free = r) })" +
		".then(() => postMessage('done'), e => postMessage(e.name)) }";
	globalThis.state = async () => { const q = await navigator.locks.query(); return [q.held, q.pending].map(l => l.map(x => x.name + ':' + x.mode[0]).join(' ')).join('|') };
	''`

func lockPage(t *testing.T) *Page {
	t.Helper()
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html><body></body>", "page.test/frame": "\n\n<!doctype html>"}}, Options{}, "https://page.test/")
	eval(t, p, lockKit)
	return p
}

func TestWebLocks(t *testing.T) {
	p := lockPage(t)
	for _, tt := range []struct{ name, src, want string }{
		{"a worker waits for the page", `
			const w = work(holder); let free;
			const mine = navigator.locks.request('a', () => { w.postMessage(['a', {}]); return new Promise(r => free = r) });
			while (await state() !== 'a:e|a:e') await new Promise(r => setTimeout(r, 1));
			free('result');
			const out = [await mine, await w.next(), await state()];
			w.postMessage('free');
			out.push(await w.next(), await state());
			w.terminate();
			out.join()`, "result,has a,a:e|,done,|"},
		{"the page waits for a worker, which ends", `
			const w = work(holder);
			w.postMessage(['a', {}]);
			const out = [await w.next(), await navigator.locks.request('a', {ifAvailable: true}, l => String(l))];
			const got = navigator.locks.request('a', l => l.mode);
			out.push(await state());
			w.terminate();
			out.push(await got);
			out.join()`, "has a,null,a:e|a:e,exclusive"},
		{"shared", `
			const a = work(holder), b = work(holder);
			a.postMessage(['s', {mode: 'shared'}]);
			const out = [await a.next()];
			b.postMessage(['s', {mode: 'shared'}]);
			out.push(await b.next());
			const mine = navigator.locks.request('s', () => 'mine');
			const later = navigator.locks.request('s', {mode: 'shared'}, () => 'later');
			out.push(await state());
			a.postMessage('free'); b.postMessage('free');
			out.push(await mine, await later);
			a.terminate(); b.terminate();
			out.join()`, "has s,has s,s:s s:s|s:e s:s,mine,later"},
		{"stolen", `
			const w = work(holder);
			w.postMessage(['a', {}]);
			const out = [await w.next()];
			out.push(await navigator.locks.request('a', {steal: true}, async () => w.next()), await state());
			w.terminate();
			out.join()`, "has a,AbortError,|"},
		{"aborted", `
			const w = work(holder);
			w.postMessage(['a', {}]);
			const out = [await w.next()], c = new AbortController();
			const mine = navigator.locks.request('a', {signal: c.signal}, () => 'no');
			c.abort();
			try { out.push(await mine) } catch (e) { out.push(e.name) };
			out.push(await state());
			w.terminate();
			const d = new AbortController(), early = navigator.locks.request('b', {signal: d.signal}, () => 'no');
			d.abort('why');
			try { out.push(await early) } catch (e) { out.push(e) };
			out.push(await navigator.locks.request('b', () => 'free'));
			out.join()`, "has a,AbortError,a:e|,why,free"},
		{"signals", `
			const out = [];
			for (const signal of [null, 'x', {}, AbortSignal.abort('gone')]) try { await navigator.locks.request('a', {signal}, () => 'no') } catch (e) { out.push(e.name || e) };
			const f = document.createElement('iframe');
			document.body.append(f);
			out.push(await navigator.locks.request('a', {signal: new f.contentWindow.AbortController().signal}, () => 'other realm'));
			f.remove();
			out.join()`, "TypeError,TypeError,TypeError,gone,other realm"},
		{"callbacks that fail", `
			const out = [];
			for (const f of [() => { throw 1 }, () => Promise.reject(2)]) try { await navigator.locks.request('a', f) } catch (e) { out.push(e) };
			out.push(await state());
			out.join()`, "1,2,|"},
		{"names", `
			const names = ['', ' \\x00', '\\ud800', '\\udc00', '\\ufffd', 'é'], out = [], free = [];
			for (const n of names) out.push(await new Promise(r => navigator.locks.request(n, {ifAvailable: true}, l => { r(l !== null && l.name === n); return new Promise(f => free.push(f)) })));
			out.push((await navigator.locks.query()).held.every((l, i) => l.name === names[i]));
			free.forEach(f => f());
			out.join()`, "true,true,true,true,true,true,true"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, tt.src); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Another tab and a frame of the origin have the same locks. What ends gives
// its locks back.
func TestWebLocksOfDocuments(t *testing.T) {
	p := lockPage(t)
	got := evalAsync(t, p, `
		const f = document.createElement('iframe');
		f.src = '/frame';
		await new Promise(r => { f.onload = r; document.body.append(f) });
		const held = new Promise(r => f.contentWindow.navigator.locks.request('f', () => { r(); return new Promise(() => {}) }));
		await held;
		const q = await navigator.locks.query(), mine = navigator.locks.request('f', () => 'mine');
		const out = [q.held.length, await state()];
		f.remove();
		out.push(await mine);
		globalThis.ready = new Promise(r => navigator.locks.request('tab', () => { r(); return new Promise(() => {}) }));
		await ready;
		out.join()`)
	if got != "1,f:e|f:e,mine" {
		t.Errorf("frame: %s", got)
	}
	other := p.b.NewPage()
	if err := other.Navigate(t.Context(), "https://page.test/"); err != nil {
		t.Fatal(err)
	}
	eval(t, other, lockKit)
	if got := evalAsync(t, other, `
		const ids = (await navigator.locks.query()).held.map(l => l.clientId);
		globalThis.waits = navigator.locks.request('tab', () => 'got it');
		[await state(), ids.length === 1 && /^[0-9a-f-]{36}$/.test(ids[0])].join()`); got != "tab:e|tab:e,true" {
		t.Errorf("other tab: %s", got)
	}
	loadHTML(t, p, `<body>next`)
	if got := evalAsync(t, other, `await waits`); got != "got it" {
		t.Errorf("after the tab went on: %s", got)
	}
	other.Close()
	p.b.mu.Lock()
	defer p.b.mu.Unlock()
	for key, m := range p.b.locks {
		if held, waiting := m.snapshot(); len(held)+len(waiting)+len(m.byID) != 0 {
			t.Errorf("%s: %d locks and %d requests are left", key, len(held), len(waiting))
		}
	}
}

// An opaque origin has no locks, nor has a data: worker.
func TestWebLocksOpaqueOrigin(t *testing.T) {
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "Content-Security-Policy: sandbox allow-scripts\n\n<!doctype html>"}}, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const out = [];
		for (const f of [() => navigator.locks.request('a', () => 1), () => navigator.locks.query()]) try { out.push(await f()) } catch (e) { out.push(e.name) };
		out.join()`)
	if want := strings.Repeat("SecurityError,", 2); got+"," != want {
		t.Errorf("got %s", got)
	}
	p = lockPage(t)
	if got := evalAsync(t, p, `
		const w = new Worker('data:text/javascript,' + encodeURIComponent("navigator.locks.query().then(() => postMessage('locks'), e => postMessage(e.name + ' ' + crossOriginIsolated))"));
		const got = await new Promise(r => w.onmessage = e => r(e.data));
		w.terminate();
		got`); got != "SecurityError false" {
		t.Errorf("data: worker: %s", got)
	}
}

func TestWebLocksNeedSecureContext(t *testing.T) {
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}}, Options{}, "http://page.test/")
	if got := eval(t, p, `[isSecureContext, 'locks' in navigator, typeof LockManager, typeof Lock].join()`); got != "false,false,undefined,undefined" {
		t.Errorf("got %s", got)
	}
}
