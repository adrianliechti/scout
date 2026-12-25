package browser

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"testing"
	"time"
	"weak"
)

// Closing the page while the child is still fetching can prevent its
// completion task from ever running. Resource Timing must not keep the
// container (or its JS heap) alive in that case.
func TestClosingPageDuringFrameFetch(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/child" {
			close(started)
			<-release
		}
		return siteResponse(r, 200, "text/html", []byte("<!doctype html><body>"))
	})
	b := New(Options{Transport: site})
	defer b.Close()
	w := func() weak.Pointer[Page] {
		defer close(release)
		p := b.NewPage()
		defer p.Close()
		if err := p.Navigate(t.Context(), "https://test.example/"); err != nil {
			t.Fatal(err)
		}
		eval(t, p, `const f=document.createElement("iframe"); f.src="/child"; document.body.append(f); 0`)
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("frame request did not start")
		}
		return weak.Make(p)
	}()
	for range 100 {
		runtime.GC()
		if w.Value() == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("the frame request kept the closed page alive")
}

// TestDiscarded checks that what a page makes and lets go of is freed:
// elements with their listeners, lists and state, observers, frames. Every
// one of them has 100 KB on it. (Caches of a few entries may keep some.)
func TestDiscarded(t *testing.T) {
	_, p := newTestPage(t)
	setContent(t, p, `<!DOCTYPE html><style>.c1 { color: red }</style><body><div id=r></div><div id=s>x</div>`)
	heap := func() float64 {
		eval(t, p, "document.body.offsetHeight")
		time.Sleep(20 * time.Millisecond) // tasks, microtasks
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return float64(m.HeapAlloc)
	}
	run := func(js string, n int) {
		t.Helper()
		if got := eval(t, p, fmt.Sprintf(`{const r = document.getElementById('r'), s = document.getElementById('s');
			const big = (o) => { o.big = new Uint8Array(100000); return o }, el = (n) => big(document.createElement(n));
			for (let i = 0; i < %d; i++) {%s}} 0`, n, js)); got != "0" {
			t.Fatalf("%s: %s", js, got)
		}
	}
	const n = 60
	for _, js := range []string{
		`const d = el('div'); d.className = 'c1'; d.style.color = 'red'; d.dataset.a = 1; d.attributes.length; d.getAttributeNode('class')`,
		`big(document.createTextNode('x')); big(document.createDocumentFragment())`,
		`const d = el('div'); d.addEventListener('click', () => d); d.onclick = () => d; d.click()`,
		`const d = el('div'); d.className = 'c1'; d.id = 'q'; r.append(d); if (i % 10 == 0) d.offsetHeight; d.remove()`,
		`r.innerHTML = '<p class=c1><b>x</b></p>'; big(r.firstChild); r.offsetHeight; r.textContent = ''`,
		`const d = el('div'); d.append('x'); big(d.childNodes); big(d.children); big(d.querySelectorAll('*')); big(d.getElementsByTagName('a')).length; big(d.classList)`,
		`const f = el('form'), d = el('input'); d.name = 'x'; f.append(d); d.value = 'x'; d.checked = true; d.validity; f.elements.length; new FormData(f)`,
		`const d = el('select'); d.add(new Option('a')); d.value = 'a'; d.options.length; d.selectedOptions.length`,
		`const d = el('canvas'); d.getContext('2d').fillRect(0, 0, 1, 1)`,
		`const d = el('img'); d.alt = 'x'; big(new Image())`,
		`const d = el('video'); d.volume = .5; d.muted = true; el('audio').currentTime`,
		`const d = el('template'); d.innerHTML = '<p>x'; big(d.content)`,
		`s.dispatchEvent(big(new CustomEvent('foo', {detail: big({})}))); s.click()`,
		`const x = big(document.createRange()); x.selectNode(s); big(document.createTreeWalker(s))`,
		`big(getComputedStyle(s)).color; big(s.getBoundingClientRect())`,
		`const a = big(new AbortController()); big(a.signal).addEventListener('abort', () => a); if (i % 2) a.abort()`,
		`const m = big(new MutationObserver(() => m)); m.observe(el('div'), {childList: true})`,
		`const m = big(new MutationObserver(() => m)), d = el('div'); r.append(d); m.observe(d, {subtree: true, attributes: true}); d.remove(); d.id = 'a'`,
		`const m = big(new IntersectionObserver(() => m)); const d = el('div'); m.observe(d); m.unobserve(d); m.disconnect()`,
		`const m = big(new ResizeObserver(() => m)); const d = el('div'); m.observe(d); m.unobserve(d); m.disconnect()`,
		`const o = big({}); setTimeout(() => o); const t = setInterval(() => o, 9); clearInterval(t); requestAnimationFrame(() => o); Promise.resolve(o).then((x) => x)`,
		`big(new XMLHttpRequest()); big(new DOMParser().parseFromString('<p>x', 'text/html')); big(new Headers()); big(new URL('https://a.example/?a=1').searchParams)`,
		`const d = el('div'); big(d.attachShadow({mode: 'open'})).innerHTML = '<style>p{color:red}</style><slot></slot><p>x</p>'; d.append(el('b')); r.append(d); if (i % 10 == 0) d.offsetHeight; d.remove()`,
		`const d = el('style'); d.textContent = '.a' + i + '{color:red}'; document.head.append(d); big(d.sheet); if (i % 10 == 0) r.offsetHeight; d.remove()`,
		`const d = el('div'); r.append(d); big(d.animate([{opacity: 0}, {opacity: 1}], 1)).cancel(); d.remove()`,
		`if (i % 4 == 0) { const d = el('iframe'); r.append(d); big(d.contentWindow); big(d.contentDocument.body); d.contentWindow.onload = () => d; d.remove() }`,
		`const a = [big({})]; a.join(); const m = new Map([[a, a]]), w = new WeakMap([[a, a]])`,
	} {
		run(js, 10) // (what is made once)
		before := heap()
		run(js, n)
		after := heap()
		for i := 0; after-before > 2.5e6 && i < 20; i++ { // (timers, finished loads)
			time.Sleep(50 * time.Millisecond)
			after = heap()
		}
		if kept := after - before; kept > 2.5e6 {
			t.Errorf("%.1f of %d kept: %s", kept/1e5, n, js)
		}
	}
}

// TestPagesFreed checks that a document is freed when its page shows
// another one or closes, whatever it did.
func TestPagesFreed(t *testing.T) {
	b, p := newTestPage(t)
	const page = `<!DOCTYPE html><style>p { color: red; transition: color 1s }</style><body><video></video><canvas></canvas><input value=x>
		<iframe srcdoc="<script>parent.f = () => window</script>"></iframe><script>
		for (let i = 0; i < 200; i++) { const p = document.createElement('p'); p.textContent = i; document.body.append(p); (window.x ||= []).push(p) }
		const w = new Worker('data:text/javascript,setInterval(() => postMessage(1), 5)'); w.onmessage = () => x;
		setInterval(() => x, 10); addEventListener('scroll', () => x); addEventListener('unload', () => x); document.onclick = () => x;
		new MutationObserver(() => x).observe(document, {subtree: true, childList: true});
		new ResizeObserver(() => x).observe(document.body); new IntersectionObserver(() => x).observe(x[9]);
		const raf = () => requestAnimationFrame(raf); raf(); requestIdleCallback(() => x);
		x[1].animate([{opacity: 0}, {opacity: 1}], {duration: 1e5}); x[2].style.color = 'blue'; x[3].attachShadow({mode: 'open'}).innerHTML = '<style>p{}</style>';
		new BroadcastChannel('a').onmessage = () => x; const m = new MessageChannel(); m.port1.onmessage = () => x; m.port2.postMessage(1);
		scrollTo(0, 100);
		history.pushState({x: 1}, '', '#a'); getSelection().selectAllChildren(x[4]); document.querySelector('input').focus();
		fetch('data:,x').then(() => x); new Promise(() => x); customElements.define('x-a', class extends HTMLElement { connectedCallback() { x } }); document.body.append(document.createElement('x-a'));
		new Audio('data:audio/wav,x').play().catch(() => x); new FinalizationRegistry(() => x).register(x[5]);
		document.querySelector('canvas').getContext('2d').fillText('x', 0, 0); matchMedia('(min-width: 1px)').onchange = () => x;
		try { null.x } catch (e) { x[6].e = e } console.log(x[7]); getComputedStyle(x[2]).color;
		</script>`
	show := func(p *Page) weak.Pointer[Context] {
		t.Helper()
		setContent(t, p, page)
		if _, err := p.Screenshot(context.Background(), ScreenshotOptions{}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if got := eval(t, p, "x.length"); got != "200" {
			t.Fatal(got)
		}
		var w weak.Pointer[Context]
		if err := p.Do(func(c *Context) { w = weak.Make(c) }); err != nil {
			t.Fatal(err)
		}
		return w
	}
	gone := func(w weak.Pointer[Context]) bool {
		for range 100 {
			if runtime.GC(); w.Value() == nil {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}
	w := show(p)
	setContent(t, p, "<p>x")
	if !gone(w) {
		t.Error("the document stays after the page shows another")
	}
	w = func() weak.Pointer[Context] {
		q := b.NewPage()
		defer q.Close()
		return show(q)
	}()
	if !gone(w) {
		t.Error("the document stays after its page closed")
	}
}
