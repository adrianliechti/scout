package browser

import (
	"net/http"
	"strings"
	"testing"
)

// workerAnswer gives a page answer(worker), a promise of a worker's first
// message, or of the class of its error event and that one's message.
const workerAnswer = `
	globalThis.answer = w => new Promise(resolve => {
		const from = w.port || w, done = v => { w.terminate && w.terminate(); resolve(v) };
		from.onmessage = e => done(e.data);
		w.onerror = e => { e.preventDefault(); done(e.constructor.name + (e.message ? ':' + e.message : '')) };
	});
	''`

// A classic worker runs what a server sends as another type, as Chrome does,
// unless that is an image or the like or the server forbids it. A module does
// not.
func TestWorkerScriptType(t *testing.T) {
	const ran = "self.postMessage ? postMessage('ran') : (onconnect = e => e.ports[0].postMessage('ran'))"
	site := &policySite{pages: map[string]string{
		"page.test/":         "\n\n<!doctype html>",
		"page.test/js":       "Content-Type: application/javascript\n\n" + ran,
		"page.test/plain":    "Content-Type: text/plain\n\n" + ran,
		"page.test/html":     "\n\n" + ran,
		"page.test/image":    "Content-Type: image/png\n\n" + ran,
		"page.test/table":    "Content-Type: text/csv\n\n" + ran,
		"page.test/strict":   "Content-Type: text/plain\nX-Content-Type-Options: nosniff\n\n" + ran,
		"page.test/bom.js":   "\n\n\ufeff" + ran,
		"page.test/latin.js": "Content-Type: text/javascript; charset=iso-8859-1\n\nconst said = 'é'; " + strings.ReplaceAll(ran, "'ran'", "said"),
		"page.test/import":   "Content-Type: text/javascript\n\ntry { importScripts('/plain') } catch (e) { postMessage(e.name) }",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	eval(t, p, workerAnswer)
	for _, tt := range []struct{ name, script, want string }{
		{"JavaScript", `[new Worker('/js'), new Worker('/js', {type: 'module'}), new SharedWorker('/js')]`, "ran,ran,ran"},
		{"plain text", `[new Worker('/plain'), new Worker('/plain', {type: 'module'}), new SharedWorker('/plain')]`, "ran,Event,ran"},
		{"HTML", `[new Worker('/html'), new SharedWorker('/html')]`, "ran,ran"},
		{"image", `[new Worker('/image'), new SharedWorker('/image'), new Worker('/table')]`, "Event,Event,Event"},
		{"nosniff", `[new Worker('/strict'), new SharedWorker('/strict')]`, "Event,Event"},
		{"byte order mark", `[new Worker('/bom.js'), new Worker('/bom.js', {type: 'module'})]`, "ran,ran"},
		{"always UTF-8", `[new Worker('/latin.js')]`, "é"},
		{"importScripts", `[new Worker('/import')]`, "NetworkError"},
		{"blobs", `[new Worker(URL.createObjectURL(new Blob(["` + ran + `"]))), new Worker(URL.createObjectURL(new Blob(["` + ran + `"], {type: 'text/javascript'})))]`, "ran,ran"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, `const all = await Promise.all(`+tt.script+`.map(answer)); all.join()`); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

// The page that starts a worker decides what it may load at first; then the
// worker's own response does.
func TestWorkerScriptPolicy(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":        "Content-Security-Policy: worker-src 'self' blob:; script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:\n\n<!doctype html>",
		"page.test/mod.js":  "\n\nimport 'https://other.test/dep.js'; postMessage('ran')",
		"page.test/own.js":  "Content-Security-Policy: script-src 'none'\n\ntry { importScripts('/dep.js') } catch (e) { postMessage(e.name) }",
		"page.test/free.js": "\n\nimportScripts('https://other.test/dep.js'); postMessage('ran')",
		"page.test/dep.js":  "\n\n",
		"other.test/dep.js": "Access-Control-Allow-Origin: *\n\n",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	eval(t, p, workerAnswer)
	got := evalAsync(t, p, `
		const all = await Promise.all([new Worker('/mod.js', {type: 'module'}), new Worker('/own.js'), new Worker('/free.js')].map(answer));
		all.join()`)
	if want := "Event,NetworkError,ran"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestWorkerScriptRequests(t *testing.T) {
	heard := map[string]string{}
	site := &policySite{pages: map[string]string{
		"page.test/start":           "Set-Cookie: c=1; Path=/\nLocation: /page\n\n",
		"page.test/page":            "Referrer-Policy: origin\n\n<!doctype html>",
		"page.test/mod.js":          "\n\nimport '/dep.js'; postMessage('ran')",
		"page.test/dep.js":          "\n\n",
		"page.test/classic.js":      "\n\nimportScripts('/helper.js?a b'); postMessage(self.name)",
		"page.test/helper.js?a%20b": "Content-Type: text/javascript\n\n",
		"page.test/shared.js":       "\n\nonconnect = e => e.ports[0].postMessage(name)",
	}}
	site.heard = func(r *http.Request) {
		heard[r.URL.Path] = r.Header.Get("Referer") + " " + r.Header.Get("Cookie") + " " + r.Header.Get("Sec-Fetch-Dest")
	}
	p, _ := policyPage(t, site, Options{}, "https://page.test/start")
	eval(t, p, workerAnswer)
	got := evalAsync(t, p, `
		const all = await Promise.all([new Worker('/mod.js', {type: 'module', credentials: 'omit'}), new Worker('/classic.js', {name: 'me'}), new SharedWorker('/shared.js', 1)].map(answer));
		all.join()`)
	if want := "ran,me,1"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	for path, want := range map[string]string{
		"/mod.js":     "https://page.test/  worker",
		"/dep.js":     "https://page.test/  worker", // (the page's policy counts for it)
		"/classic.js": "https://page.test/ c=1 worker",
		"/helper.js":  "https://page.test/classic.js c=1 script",
		"/shared.js":  "https://page.test/ c=1 sharedworker",
	} {
		if heard[path] != want {
			t.Errorf("%s: heard %q, want %q", path, heard[path], want)
		}
	}
}

func TestImportScripts(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":          "\n\n<!doctype html>",
		"other.test/throw.js": "\n\nthrow new Error('secret')",
		"page.test/throw.js":  "\n\nthrow new Error('mine')",
		"page.test/bad.js":    "\n\n}",
		"page.test/w.js": `

			const out = [];
			for (const u of ['https://other.test/throw.js', '/throw.js', '/bad.js', '/none.js', 'http://[']) {
				try { importScripts(u); out.push('ran') } catch (e) { out.push(e.name + (e.message === 'mine' ? '!' : '')) }
			}
			const first = URL.createObjectURL(new Blob(['URL.revokeObjectURL(second)'])), second = URL.createObjectURL(new Blob(['out.push("second")']));
			self.second = second;
			importScripts(first, second);
			postMessage(out.join());`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	eval(t, p, workerAnswer)
	got := evalAsync(t, p, `await answer(new Worker('/w.js'))`)
	if want := "NetworkError,Error!,SyntaxError,NetworkError,SyntaxError,second"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A script that does not run says so to the one who started it, with an
// event that tells nothing of it.
func TestSharedWorkerErrors(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":          "\n\n<!doctype html>",
		"page.test/bad.js":    "\n\n}",
		"page.test/import.js": "\n\nimport '/none.js'",
		"page.test/link.js":   "\n\nimport {x} from '/empty.js'",
		"page.test/empty.js":  "\n\n",
		"page.test/good.js":   "\n\nonconnect = e => e.ports[0].postMessage('ran')",
	}}
	p, console := policyPage(t, site, Options{}, "https://page.test/")
	eval(t, p, workerAnswer)
	for _, tt := range []struct{ name, script, want string }{
		{"does not compile", `[new SharedWorker('/bad.js'), new SharedWorker('/bad.js', {type: 'module'}), new Worker('/bad.js', {type: 'module'})]`, "Event,Event,Event"},
		{"imports fail", `[new SharedWorker('/import.js', {type: 'module'}), new SharedWorker('/link.js', {type: 'module'}), new SharedWorker('/none.js')]`, "Event,Event,Event"},
		{"options differ", `[new SharedWorker('/good.js'), new SharedWorker('/good.js', {type: 'module'}), new SharedWorker('/good.js', {name: 'other', type: 'module'}),
			new SharedWorker('/good.js', {credentials: 'omit'}), new SharedWorker('/good.js', {type: 'classic'}), new SharedWorker('/good.js', {extendedLifetime: true})]`, "ran,Event,ran,Event,ran,Event"},
		{"classic", `[new Worker('/bad.js')]`, "ErrorEvent:Uncaught SyntaxError: Unexpected token '}'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, `const all = await Promise.all(`+tt.script+`.map(answer)); all.join()`); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
	if !strings.Contains(console(), "has another type or lifetime, or other credentials") {
		t.Errorf("the console does not tell why options that differ are refused: %s", console())
	}
	got := eval(t, p, `
		[() => new Worker('/good.js', 1), () => new Worker('/good.js', {credentials: 'some'}), () => new SharedWorker('/good.js', {type: 'some'})].map(f => {
			try { f(); return 'made' } catch (e) { return e.name }
		}).join()`)
	if want := "TypeError,TypeError,TypeError"; got != want {
		t.Errorf("bad options: got %s, want %s", got, want)
	}
}

func TestWorkerNameAndScope(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const w = work("const d = Object.getOwnPropertyDescriptor(self, 'name'), before = name; name = 'new'; const handler = {handleEvent() { postMessage('called') }}; onmessage = handler; " +
			"postMessage([before, typeof d.get, d.enumerable, 'name' in Object.getPrototypeOf(self), name, typeof SharedWorker, onmessage === handler].join()); onmessage = e => postMessage('heard')", {name: 'old'});
		const out = [await w.next()];
		w.postMessage(1);
		out.push(await w.next());
		w.terminate(); out.join()`)
	if want := "old,function,true,false,new,undefined,true,heard"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A URL's query may have characters that a request line can't.
func TestQueryWithSpaces(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":              "\n\n<!doctype html><body></body>",
		"page.test/a.js?x%20%22y": "\n\nwindow.ran = document.currentScript.src",
		"page.test/f?q=a%20b":     "\n\n<!doctype html><title>frame</title>",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const s = document.createElement('script'), f = document.createElement('iframe');
		s.src = '/a.js?x "y'; f.src = '/f?q=a b';
		await Promise.all([s, f].map(e => new Promise(r => { e.onload = r; e.onerror = r; document.body.append(e) })));
		const text = await (await fetch('/f?q=a b')).text();
		[window.ran, f.contentDocument.title, text.length > 10].join()`)
	if want := "https://page.test/a.js?x%20%22y,frame,true"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The query of a URL is in the encoding of its page, and what that lacks a
// character reference, as in Chrome.
func TestQueryEncoding(t *testing.T) {
	site := &policySite{pages: map[string]string{}}
	for path, charset := range map[string]string{"west": "windows-1252", "turkish": "windows-1254", "utf8": "utf-8"} {
		site.pages["page.test/"+path] = "Content-Type: text/html; charset=" + charset + "\n\n<!doctype html><script src='/a.js?" + path + "=&Gbreve;'></script>"
	}
	p, _ := policyPage(t, site, Options{}, "https://page.test/west")
	policyLoad(t, p, "https://page.test/turkish")
	policyLoad(t, p, "https://page.test/utf8")
	for _, want := range []string{"west=%26%23286%3B", "turkish=%D0", "utf8=%C4%9E"} {
		if !site.saw("https://page.test/a.js?" + want) {
			t.Errorf("no request for %s: %q", want, site.asked)
		}
	}
}
