package browser

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// storageSite serves blank pages for any URL; the tests drive them with
// scripts. iframe.html embeds a frame of the URL its query names.
type storageSite struct{}

func (storageSite) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `<!doctype html><title>t</title>`
	if r.URL.Path == "/iframe.html" {
		body += `<iframe src="` + r.URL.RawQuery + `"></iframe>`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func storagePage(t testing.TB, b *Browser, u string) *Page {
	t.Helper()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, u); err != nil {
		t.Fatal(err)
	}
	return p
}

// await evaluates an async expression and returns its result as a string.
func await(t testing.TB, p *Page, src string) string {
	t.Helper()
	eval(t, p, `globalThis.__r = undefined; Promise.resolve().then(async () => String(await (`+src+`))).then(v => { __r = v; }, e => { __r = 'ERR ' + e.name + ': ' + e.message; }), ''`)
	for i := 0; i < 200; i++ {
		if r := eval(t, p, `globalThis.__r === undefined ? '\x00' : __r`); r != "\x00" {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: no result", src)
	return ""
}

const idbHelpers = `
  const req = (r) => new Promise((ok, ko) => { r.onsuccess = () => ok(r.result); r.onerror = () => ko(r.error); });
  const open = (name) => { const r = indexedDB.open(name, 1); r.onupgradeneeded = () => { const s = r.result.createObjectStore('s', { keyPath: 'id' }); s.createIndex('by', 'tag'); }; return req(r); };
`

// TestIndexedDBOutlivesDocument checks that IndexedDB data is the
// origin's for the browser's lifetime: a later document of the page, and
// another page, see it.
func TestIndexedDBOutlivesDocument(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/one")
	if got := await(t, p, `(async () => {`+idbHelpers+`
		const db = await open('d');
		const tx = db.transaction('s', 'readwrite');
		tx.objectStore('s').put({ id: 1, tag: 'x', when: new Date(0), bytes: new Uint8Array([1, 2]), file: new File(['hi'], 'f.txt') });
		tx.objectStore('s').put({ id: 2, tag: 'y' });
		tx.objectStore('s').put({ id: 3, tag: 'x' });
		await new Promise((ok) => { tx.oncomplete = ok; });
		const tx2 = db.transaction('s', 'readwrite');
		tx2.objectStore('s').delete(3);
		await new Promise((ok) => { tx2.oncomplete = ok; });
		return 'written';
	})()`); got != "written" {
		t.Fatalf("write: %s", got)
	}
	check := `(async () => {` + idbHelpers + `
		const db = await open('d');
		const s = db.transaction('s').objectStore('s');
		const one = await req(s.get(1));
		const keys = await req(s.getAllKeys());
		const byX = await req(s.index('by').getAllKeys('x'));
		return [keys.join(), byX.join(), one.when instanceof Date, one.bytes[1], await one.file.text(), (await indexedDB.databases()).map((d) => d.name + d.version).join()].join(' ');
	})()`
	want := "1,2 1 true 2 hi d1"
	// a later document of the same page
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://a.test/two"); err != nil {
		t.Fatal(err)
	}
	if got := await(t, p, check); got != want {
		t.Errorf("after navigating: %s, want %s", got, want)
	}
	// another page of the browser
	if got := await(t, storagePage(t, b, "https://a.test/three"), check); got != want {
		t.Errorf("in another page: %s, want %s", got, want)
	}
	// another origin sees nothing
	if got := await(t, storagePage(t, b, "https://b.test/"), `indexedDB.databases().then((l) => l.length)`); got != "0" {
		t.Errorf("another origin sees %s databases", got)
	}
	// a page's commit reaches a page holding the database open
	q := storagePage(t, b, "https://a.test/four")
	await(t, q, `(async () => {`+idbHelpers+` globalThis.db = await open('d'); return 1; })()`)
	await(t, p, `(async () => {`+idbHelpers+` const db = await open('d'); const tx = db.transaction('s', 'readwrite'); tx.objectStore('s').put({ id: 9, tag: 'z' }); await new Promise((ok) => { tx.oncomplete = ok; }); return 1; })()`)
	if got := await(t, q, `(async () => {`+idbHelpers+` return (await req(db.transaction('s').objectStore('s').getAllKeys())).join(); })()`); got != "1,2,9" {
		t.Errorf("open connection in another page sees %s, want 1,2,9", got)
	}
}

// TestStoragePartitioned checks that a frame embedded by another site gets
// storage of its own (Storage Partitioning, as in Chrome).
func TestStoragePartitioned(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	top := storagePage(t, b, "https://a.test/")
	await(t, top, `(async () => { const d = await navigator.storage.getDirectory(); await d.getFileHandle('first-party', { create: true }); return 1; })()`)
	embedder := storagePage(t, b, "https://b.test/iframe.html?https://a.test/frame")
	time.Sleep(200 * time.Millisecond)
	var names string
	if err := embedder.Do(func(c *Context) {
		for _, fc := range c.page.frameContexts() {
			names = fc.storageKey()
		}
	}); err != nil {
		t.Fatal(err)
	}
	if names != "https://a.test ^https://b.test" {
		t.Errorf("embedded a.test frame's storage key = %q", names)
	}
	if err := top.Do(func(c *Context) { names = c.storageKey() }); err != nil {
		t.Fatal(err)
	}
	if names != "https://a.test" {
		t.Errorf("first-party storage key = %q", names)
	}
}

// TestOPFS checks the origin private file system: files outlive the
// document and are shared by the browser's pages; writable streams commit
// on close; a dedicated worker's sync access handle locks the file.
func TestOPFS(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/")
	for _, c := range [][2]string{
		{`(async () => {
			const root = await navigator.storage.getDirectory();
			const dir = await root.getDirectoryHandle('docs', { create: true });
			const f = await dir.getFileHandle('a.txt', { create: true });
			const w = await f.createWritable();
			await w.write('hello ');
			await w.write(new Uint8Array([119, 111, 114, 108, 100]));
			const before = (await f.getFile()).size;
			await w.close();
			const file = await f.getFile();
			return [before, file.size, file.type, await file.text(), Object.prototype.toString.call(w)].join(' ');
		})()`, "0 11 text/plain hello world [object FileSystemWritableFileStream]"},
		{`(async () => {
			const root = await navigator.storage.getDirectory();
			const f = await (await root.getDirectoryHandle('docs')).getFileHandle('a.txt');
			const w = await f.createWritable({ keepExistingData: true });
			await w.seek(6); await w.write({ type: 'write', data: 'WORLD' }); await w.truncate(8); await w.close();
			return (await f.getFile()).text();
		})()`, "hello WO"},
		{`(async () => {
			const root = await navigator.storage.getDirectory();
			const errs = [];
			for (const f of [() => root.getFileHandle('nope'), () => root.getDirectoryHandle('docs').then((d) => d.getDirectoryHandle('a.txt')), () => root.removeEntry('docs'), () => root.getFileHandle('a/b', { create: true })]) {
				try { await f(); errs.push('ok'); } catch (e) { errs.push(e.name); }
			}
			return errs.join();
		})()`, "NotFoundError,TypeMismatchError,InvalidModificationError,TypeError"},
		{`(async () => {
			const root = await navigator.storage.getDirectory();
			const d = await root.getDirectoryHandle('docs');
			const names = [];
			for await (const [n, h] of d) names.push(n + ':' + h.kind);
			return [names.join(), (await root.resolve(await d.getFileHandle('a.txt'))).join('/'), await d.isSameEntry(await root.getDirectoryHandle('docs'))].join(' ');
		})()`, "a.txt:file docs/a.txt true"},
		// Free-space probes must fail before allocating the requested bytes.
		{`(async () => {
			const root = await navigator.storage.getDirectory();
			const f = await root.getFileHandle('probe', {create:true});
			const errors = [];
			for (const op of [w => w.truncate(2 ** 43 - 1), async w => {
				await w.seek(Number.MAX_SAFE_INTEGER);
				await w.write("x");
			}]) {
				const w = await f.createWritable();
				try { await op(w); } catch (e) { errors.push(e.name); }
			}
			const size = (await f.getFile()).size;
			await root.removeEntry('probe');
			return errors.join() + " " + size;
		})()`, "QuotaExceededError,QuotaExceededError 0"},
	} {
		if got := await(t, p, c[0]); got != c[1] {
			t.Errorf("%s\n got %s\nwant %s", c[0], got, c[1])
		}
	}
	// another page, and a dedicated worker's sync access handle
	q := storagePage(t, b, "https://a.test/other")
	got := await(t, q, `new Promise((resolve) => {
		const src = 'onmessage = async () => { const r = []; try {' +
			'const root = await navigator.storage.getDirectory();' +
			'const f = await (await root.getDirectoryHandle("docs")).getFileHandle("a.txt");' +
			'const h = await f.createSyncAccessHandle();' +
			'const b = new Uint8Array(5); r.push(h.read(b, { at: 0 }), new TextDecoder().decode(b), h.getSize());' +
			'h.write(new Uint8Array([33]), { at: 8 }); r.push(h.getSize());' +
			'try { h.truncate(2 ** 43); } catch (e) { r.push(e.name); }' +
			'try { h.write(b, { at: Number.MAX_SAFE_INTEGER }); } catch (e) { r.push(e.name); }' +
			'try { await f.createWritable(); } catch (e) { r.push(e.name); }' +
			'h.close(); try { h.getSize(); } catch (e) { r.push(e.name); }' +
			'} catch (e) { r.push("ERR " + e.name + ": " + e.message); } postMessage(r.join(" ")); };';
		const w = new Worker(URL.createObjectURL(new Blob([src], { type: 'text/javascript' })));
		w.onmessage = (e) => resolve(e.data);
		w.postMessage(1);
	})`)
	if want := "5 hello 8 9 QuotaExceededError QuotaExceededError NoModificationAllowedError InvalidStateError"; got != want {
		t.Errorf("worker: %s, want %s", got, want)
	}
	if got := await(t, p, `navigator.storage.getDirectory().then((r) => r.getDirectoryHandle('docs')).then((d) => d.getFileHandle('a.txt')).then((f) => f.getFile()).then((f) => f.text())`); got != "hello WO!" {
		t.Errorf("after the worker wrote: %q", got)
	}
	// handles survive structuredClone and IndexedDB
	if got := await(t, p, `(async () => {
		const f = await (await (await navigator.storage.getDirectory()).getDirectoryHandle('docs')).getFileHandle('a.txt');
		const c = structuredClone(f);
		const r = indexedDB.open('h', 1);
		r.onupgradeneeded = () => r.result.createObjectStore('s');
		const db = await new Promise((ok) => { r.onsuccess = () => ok(r.result); });
		const tx = db.transaction('s', 'readwrite'); tx.objectStore('s').put(f, 'k');
		await new Promise((ok) => { tx.oncomplete = ok; });
		return [c.name, await c.isSameEntry(f)].join(' ');
	})()`); got != "a.txt true" {
		t.Errorf("clone: %s", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://a.test/again"); err != nil {
		t.Fatal(err)
	}
	if got := await(t, p, `(async () => {
		const r = indexedDB.open('h', 1);
		const db = await new Promise((ok) => { r.onsuccess = () => ok(r.result); });
		const g = db.transaction('s').objectStore('s').get('k');
		const h = await new Promise((ok) => { g.onsuccess = () => ok(g.result); });
		return [Object.prototype.toString.call(h), await (await h.getFile()).text()].join(' ');
	})()`); got != "[object FileSystemFileHandle] hello WO!" {
		t.Errorf("handle from IndexedDB after navigating: %s", got)
	}
}
