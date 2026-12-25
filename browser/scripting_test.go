package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMicrotasksWithReplacedPromise(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<script>
		const events = [];
		const target = document.createElement("div");
		new MutationObserver(() => events.push("observer")).observe(target, {attributes: true});
		// Userland promises may themselves depend on mutation delivery.
		window.Promise = {resolve() { throw new Error("used the page's Promise"); }};
		target.classList.toggle("active");
		queueMicrotask(() => events.push("microtask"));
		events.push("script");
	</script>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `events.join(",")`); got != "script,observer,microtask" {
		t.Fatalf("microtask order = %q, want script,observer,microtask", got)
	}
}

func TestCallableIntlConstructors(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(context.Background(), "<!doctype html>"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"DateTimeFormat", "NumberFormat", "Collator"} {
		if got := eval(t, p, `(() => {
			const C = Intl.`+name+`;
			const formatter = C();
			class Derived extends C {}
			return formatter.constructor === C && formatter instanceof C &&
				new Derived() instanceof Derived &&
				JSON.stringify(formatter.resolvedOptions()) === JSON.stringify(new C().resolvedOptions());
		})()`); got != "true" {
			t.Errorf("Intl.%s() compatibility: %s", name, got)
		}
	}
}

func TestLanguageDisplayNames(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(t.Context(), "<!doctype html>"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`new Intl.DisplayNames(["en"], {type:"language"}).of("de")`, "German"},
		{`new Intl.DisplayNames(["de-CH"], {type:"language"}).of("de")`, "Deutsch"},
		{`new Intl.DisplayNames("fr", {type:"language"}).of("fr")`, "français"},
		{`new Intl.DisplayNames("en", {type:"language"}).of("zz")`, "zz"},
		{`new Intl.DisplayNames("en", {type:"language", fallback:"none"}).of("zz")`, "undefined"},
	})
}

func TestGraphemeSegmenter(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(t.Context(), "<!doctype html>"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`Array.from(new Intl.Segmenter().segment("👩🏽‍💻e\u0301x"), s => s.index).join()`, "0,7,9"},
		{`new Intl.Segmenter().segment("a🇨🇭b").containing(3).segment`, "🇨🇭"},
	})
}

func TestScriptsDisabledAndFreeze(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/busy":
			// A script that keeps the event loop busy: 300ms tasks, forever.
			w.Write([]byte(`<p id=p>content</p><script>
				setInterval(() => { const t = Date.now(); while (Date.now() - t < 300) {} }, 1);
			</script>`))
		default:
			w.Write([]byte(`<p id=p>static</p><img src="/i.png"><script>document.getElementById('p').textContent = 'js ran'</script>`))
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Disabled before navigating: the script does not run, load still fires
	// (the image's internal task must not be blocked).
	p := b.NewPage()
	p.SetScriptsEnabled(false)
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	var text string
	p.Do(func(c *Context) { text = c.Document().LastChild.LastChild.FirstChild.FirstChild.Data })
	if text != "static" {
		t.Errorf("with scripts disabled, text = %q, want static", text)
	}

	// Frozen while a script hogs the loop: Do returns promptly.
	p2 := b.NewPage()
	if err := p2.Navigate(ctx, srv.URL+"/busy"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the interval start
	p2.Freeze()
	start := time.Now()
	p2.Do(func(c *Context) {})
	if d := time.Since(start); d > 150*time.Millisecond {
		t.Errorf("Do after Freeze waited %v", d)
	}
	time.Sleep(50 * time.Millisecond)
	start = time.Now()
	p2.Do(func(c *Context) {})
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Errorf("second Do after Freeze waited %v: timers still run", d)
	}
}

// A script that does not compile reports its SyntaxError where in the script
// the error is, with the context of the DOM call that ran it, as Chrome does.
func TestInsertedScriptSyntaxError(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(context.Background(), `<!doctype html><div id=d></div><script>
		const R = [];
		addEventListener('error', e => R.push([e.message, e.filename === location.href, e.lineno, e.colno,
			e.error.message, e.error.stack.split('\n')[0], Object.getOwnPropertyNames(e.error).join()].join(' | ')));
		const mk = t => { const s = document.createElement('script'); s.text = t; return s; };
		const d = document.getElementById('d');
		d.append(mk('a b'));
		d.appendChild(mk('\n  a b'));
		{ const s = document.createElement('script'); d.append(s); s.text = 'a b'; }
		{ const s = document.createElement('script'); d.append(s); s.textContent = 'a b'; }
		document.write('<script>a b<\/script>');
	</script>`); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Uncaught SyntaxError: Failed to execute 'append' on 'Element': Unexpected identifier 'b' | true | 1 | 3 | Failed to execute 'append' on 'Element': Unexpected identifier 'b' | SyntaxError: Unexpected identifier 'b' | stack,message",
		"Uncaught SyntaxError: Failed to execute 'appendChild' on 'Node': Unexpected identifier 'b' | true | 2 | 5 | Failed to execute 'appendChild' on 'Node': Unexpected identifier 'b' | SyntaxError: Unexpected identifier 'b' | stack,message",
		"Uncaught SyntaxError: Failed to set the 'text' property on 'HTMLScriptElement': Unexpected identifier 'b' | true | 1 | 3 | Failed to set the 'text' property on 'HTMLScriptElement': Unexpected identifier 'b' | SyntaxError: Unexpected identifier 'b' | stack,message",
		"Uncaught SyntaxError: Failed to set the 'textContent' property on 'HTMLScriptElement': Unexpected identifier 'b' | true | 1 | 3 | Failed to set the 'textContent' property on 'HTMLScriptElement': Unexpected identifier 'b' | SyntaxError: Unexpected identifier 'b' | stack,message",
		"Uncaught SyntaxError: Failed to execute 'write' on 'Document': Unexpected identifier 'b' | true | 1 | 3 | Failed to execute 'write' on 'Document': Unexpected identifier 'b' | SyntaxError: Unexpected identifier 'b' | stack,message",
	}
	got := eval(t, p, `R.join('\n')`)
	if w := strings.Join(want, "\n"); got != w {
		t.Errorf("error events:\n%s\nwant\n%s", got, w)
	}
}

// TestDisposedInterruptNotReported: a script stopped because its document
// went away (interruptDisposed) is not a page error, as in Chrome, where
// navigating away stops scripts silently; other interrupts are reported.
// pagecompare counted "Script interrupted: context disposed" on elpais.com
// and coop.ch, which navigate while their scripts run.
func TestDisposedInterruptNotReported(t *testing.T) {
	b := New(Options{ScriptTimeout: 2 * time.Second}) // (bounds a missed interrupt)
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var got []string
	p.Subscribe(func(e Event) {
		if ev, ok := e.(ExceptionEvent); ok {
			mu.Lock()
			got = append(got, ev.Message)
			mu.Unlock()
		}
	})
	for _, reason := range []string{interruptDisposed, "too long"} {
		eval(t, p, `setTimeout(() => { for (;;); }, 0); ''`)
		// pending until the timer's script runs
		p.jsRuntime().Interrupt(reason)
		eval(t, p, `''`)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got, "|") != "Script interrupted: too long" {
		t.Errorf("page errors %q, want only the second interrupt", got)
	}
}

// TestWindowFunctionLengths: setTimeout's length and scrollTo's name are
// non-enumerable and configurable, like every function's (Chrome 158).
// They were enumerable, so nzz.ch's Object.assign(wrapper, setTimeout)
// copied length onto an arrow function and threw "Cannot assign to read
// only property 'length' of function".
func TestWindowFunctionLengths(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ src, want string }{
		{`['setTimeout', 'setInterval', 'scroll', 'scrollTo', 'scrollBy'].map(n => Object.keys(window[n]).length).join()`, "0,0,0,0,0"},
		{`JSON.stringify(Object.getOwnPropertyDescriptor(setTimeout, 'length'))`, `{"value":1,"writable":false,"enumerable":false,"configurable":true}`},
		{`JSON.stringify(Object.getOwnPropertyDescriptor(scrollTo, 'name'))`, `{"value":"scrollTo","writable":false,"enumerable":false,"configurable":true}`},
		{`'use strict'; const w = (...a) => setTimeout(...a); Object.assign(w, setTimeout); typeof w`, "function"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestModuleScriptEvaluatedOnce: module scripts of one URL share the
// module map's entry, whichever way they are loaded (a script element, a
// second one, a dynamic import, crossorigin or not): the module runs once,
// as in Chrome 158. scout ran it for each script element, and nytimes.com
// threw "Custom element with tag nyt-betamax is already defined".
func TestModuleScriptEvaluatedOnce(t *testing.T) {
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/m.js" {
			downloads.Add(1)
			w.Header().Set("Content-Type", "text/javascript")
			w.Write([]byte("window.evals = (window.evals || 0) + 1; export const x = 1;"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!DOCTYPE html><link rel=modulepreload href="/m.js">
<script type=module src="/m.js"></script><script type=module src="/m.js"></script>
<script type=module>import('/m.js').then(() => { const s = document.createElement('script'); s.type = 'module'; s.src = './m.js';
s.crossOrigin = 'use-credentials'; s.onload = () => { window.done = 'evals=' + window.evals; }; document.head.append(s); });</script>`))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	var got string
	for i := 0; i < 100; i++ {
		if got = eval(t, p, "String(window.done || '')"); got != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got != "evals=1" {
		t.Errorf("got %q, want evals=1", got)
	}
	if n := downloads.Load(); n != 1 {
		t.Errorf("downloaded the same module %d times, want one request", n)
	}
}

// TestCollectionStackFrames: a stack frame of a method called on a
// NodeList or DOMTokenList names the interface, as in Chrome 158 ("at
// NodeList.forEach (<anonymous>)"), not scout's internal class
// ("DynamicObject.forEach", in microsoft.com's error reports).
func TestCollectionStackFrames(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><p class=a>x</p>`); err != nil {
		t.Fatal(err)
	}
	src := `[() => document.querySelectorAll('p').forEach(() => null.x), () => document.querySelector('p').classList.forEach(() => null.x)]
		.map(f => { try { f() } catch (e) { return e.stack.split('\n')[2].trim() } }).join(' | ')`
	if got, want := eval(t, p, src), "at NodeList.forEach (<anonymous>) | at DOMTokenList.forEach (<anonymous>)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestUnhandledRejectionMessage: an unhandled rejection's page error reads
// as Chrome 158 reports it (CDP's text and the exception's description),
// with the error's name (corriere.it's "Uncaught (in promise) TypeError:
// Cannot read properties of null"), and an object other than an error by
// its class (ok.ru's XMLHttpRequest).
func TestUnhandledRejectionMessage(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mu sync.Mutex
	var got []string
	p.Subscribe(func(e Event) {
		if ev, ok := e.(ExceptionEvent); ok {
			mu.Lock()
			got = append(got, ev.Message)
			mu.Unlock()
		}
	})
	if err := p.SetContent(ctx, `<!DOCTYPE html><script>
		Promise.reject(new TypeError('boom'));
		Promise.reject(undefined);
		Promise.reject('text');
		Promise.reject(new XMLHttpRequest());
	</script>`); err != nil {
		t.Fatal(err)
	}
	want := "Uncaught (in promise) TypeError: boom|Uncaught (in promise) undefined|Uncaught (in promise) text|Uncaught (in promise) XMLHttpRequest"
	for i := 0; i < 50; i++ {
		mu.Lock()
		s := strings.Join(got, "|")
		mu.Unlock()
		if s == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Errorf("got %q\nwant %q", strings.Join(got, "|"), want)
}

// TestCallStackDepth checks that page scripts recurse at least as deep as
// they can in Chrome 158 (whose limit is its stack's size: 16,195 calls of
// a function calling itself, 8,887 with a few locals, 6,350 through a
// getter, 3,890 through forEach) and then get V8's RangeError.
func TestCallStackDepth(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><p>x</p>`)
	for _, tc := range []struct {
		name, src string
		min       int
	}{
		{"simple", `function f() { d++; f(); } f();`, 16195},
		{"locals", `function g(a, b, c) { d++; const x = a + 1, y = b + 2; g(x, y, [x, y]); } g(1, 2, 3);`, 8887},
		{"getter", `const o = { get p() { d++; return this.p; } }; o.p;`, 6350},
		{"forEach", `function h() { d++; [1].forEach(h); } h();`, 3890},
	} {
		got := eval(t, p, `(() => { let d = 0; try { `+tc.src+` } catch (e) { return d + ' ' + e; } return 'no error'; })()`)
		var n int
		var msg string
		if i := strings.IndexByte(got, ' '); i > 0 {
			n, _ = strconv.Atoi(got[:i])
			msg = got[i+1:]
		}
		if n < tc.min || msg != "RangeError: Maximum call stack size exceeded" {
			t.Errorf("%s: %q, want at least %d calls, then V8's RangeError", tc.name, got, tc.min)
		}
	}
}
