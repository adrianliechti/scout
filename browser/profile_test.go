package browser

import (
	"bytes"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestProfileConsecutiveIDBSnapshots(t *testing.T) {
	fsys, err := DirCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.(*dirCache).Close()
	b := New(Options{})
	defer b.Close()
	// Drive the writer by hand, one tick at a time.
	p := profile{fsys: fsys, b: b, saved: map[string][storeParts]int64{}}
	write := func(key, name string) {
		s := b.originStorage(key)
		s.idbCommit(name, nobj([]string{"version", "schema"}, 1.0, []any{}))
		p.flush()
	}
	const a, z = "https://a.test", "https://z.test"
	write(a, strings.Repeat("a", 8192))
	first := p.idbBuf
	write(z, "small")
	if cap(first) == 0 || cap(p.idbBuf) == 0 || &first[:1][0] != &p.idbBuf[:1][0] {
		t.Fatal("consecutive writes did not share scratch space")
	}
	for _, key := range []string{a, z} {
		_, want, _ := b.originStorage(key).encodePart(key, partIDB, nil)
		got, err := fs.ReadFile(fsys, storeName(key, partIDB))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("snapshot for %s: %v, got %d bytes, want %d", key, err, len(got), len(want))
		}
	}
	p.flush()
	if p.idbBuf != nil {
		t.Fatal("idle writer retained snapshot buffer")
	}
}

// TestProfileKeepsStorage checks that a browser with Options.Storage
// finds what a page of an earlier browser on the same storage stored:
// cookies with an expiry, localStorage, IndexedDB, the Cache API and the
// origin private file system, and not session cookies.
func TestProfileKeepsStorage(t *testing.T) {
	dir := t.TempDir()
	open := func() *Browser {
		fsys, err := DirCache(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fsys.(interface{ Close() error }).Close() })
		return New(Options{Transport: storageSite{}, Storage: fsys})
	}

	b := open()
	p := storagePage(t, b, "https://a.test/")
	u, _ := url.Parse("https://a.test/")
	future := time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat)
	b.Jar().SetCookieString(u, "login=1; Secure; HttpOnly; Expires="+future, true)
	b.Jar().SetCookieString(u, "deleted=1; Max-Age=0; Expires="+future, true)
	if got := await(t, p, `(async () => {`+idbHelpers+`
		document.cookie = 'kept=1; max-age=3600';
		document.cookie = 'session=1';
		sessionStorage.setItem('session', '1');
		localStorage.setItem('k', 'vé🙂');
		localStorage.setItem('n', '2');
		const db = await open('d');
		const tx = db.transaction('s', 'readwrite');
		tx.objectStore('s').put({ id: 1, tag: 'x', when: new Date(5), bytes: new Uint8Array([7, 8]), file: new File(['hi'], 'f.txt') });
		await new Promise((ok) => { tx.oncomplete = ok; });
		const cache = await caches.open('c');
		await cache.put('/thing', new Response('cached', { headers: { 'X-A': 'b' } }));
		const root = await navigator.storage.getDirectory();
		const dir = await root.getDirectoryHandle('docs', { create: true });
		const w = await (await dir.getFileHandle('a.txt', { create: true })).createWritable();
		await w.write('file text');
		await w.close();
		return 'stored';
	})()`); got != "stored" {
		t.Fatalf("store: %s", got)
	}
	b.Close()

	b = open()
	defer b.Close()
	p = storagePage(t, b, "https://a.test/again")
	if got := b.Jar().CookieHeader(u); got != "login=1; kept=1" {
		t.Errorf("after reopening cookie header = %q", got)
	}
	got := await(t, p, `(async () => {`+idbHelpers+`
		const db = await open('d');
		const one = await req(db.transaction('s').objectStore('s').get(1));
		const res = await (await caches.open('c')).match('/thing');
		const root = await navigator.storage.getDirectory();
		const file = await (await (await root.getDirectoryHandle('docs')).getFileHandle('a.txt')).getFile();
		return [
			document.cookie, sessionStorage.length,
			localStorage.length, localStorage.key(0), localStorage.getItem('k') === 'vé🙂',
			one.tag, one.when.getTime(), one.bytes.join('+'), await one.file.text(),
			await res.text(), res.headers.get('X-A'),
			await file.text(),
		].join(' ');
	})()`)
	if want := "kept=1 0 2 k true x 5 7+8 hi cached b file text"; got != want {
		t.Errorf("after reopening: %s, want %s", got, want)
	}
	// another origin's storage stays empty
	if got := await(t, storagePage(t, b, "https://b.test/"), `Promise.resolve(localStorage.length + ' ' + document.cookie)`); got != "0 " {
		t.Errorf("another origin: %q", got)
	}
}

// TestProfileWritesChanges checks that changes are written while the
// browser runs, and that what a page empties leaves no file.
func TestProfileWritesChanges(t *testing.T) {
	fsys := MemoryCache()
	b := New(Options{Transport: storageSite{}, Storage: fsys})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/")
	eval(t, p, `localStorage.setItem('a', '1')`)
	name := storeName("https://a.test", partLocal)
	waitFile := func(exists bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, err := fs.Stat(fsys, name)
			if (err == nil) == exists {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: exists %v, want %v", name, err == nil, exists)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFile(true)
	eval(t, p, `localStorage.clear()`)
	waitFile(false)
}

// TestProfileIgnoresDamage checks that a damaged file leaves the storage
// empty rather than failing.
func TestProfileIgnoresDamage(t *testing.T) {
	fsys := MemoryCache()
	w := &storeWriter{}
	w.header("https://a.test")
	w.uvarint(5) // five items, and none follows
	if err := fsys.WriteFile(storeName("https://a.test", partLocal), w.buf, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsys.WriteFile(cookiesFile, []byte("not a store"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{Transport: storageSite{}, Storage: fsys})
	defer b.Close()
	p := storagePage(t, b, "https://a.test/")
	if got := eval(t, p, `localStorage.length + ' ' + document.cookie`); got != "0 " {
		t.Errorf("got %q", got)
	}
}

func TestStoredValues(t *testing.T) {
	in := []any{
		nil, storedUndefined, true, false, 1.5, math.Inf(-1), math.Copysign(0, -1), int64(-1 << 60),
		"", "a\xed\xa0\x80b", []byte{0, 255}, []any{"x", []any{}},
		&neutralObj{keys: []string{"a", "b"}, vals: []any{1.0, &neutralObj{}}},
	}
	w := &storeWriter{}
	w.value(in)
	w.value(math.NaN())
	r := &storeReader{buf: w.buf}
	out := r.value(0)
	nan, _ := r.value(0).(float64)
	if r.err != nil || len(r.buf) != 0 {
		t.Fatalf("read: %v, %d bytes left", r.err, len(r.buf))
	}
	// (neutralObj{} reads back with empty, non-nil lists)
	in[len(in)-1].(*neutralObj).vals[1] = &neutralObj{keys: []string{}, vals: []any{}}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("got %#v\nwant %#v", out, in)
	}
	if math.Signbit(out.([]any)[6].(float64)) != true {
		t.Error("-0 lost its sign")
	}
	if !math.IsNaN(nan) {
		t.Errorf("NaN read back as %v", nan)
	}
	// a deep tree fails rather than overflow the stack
	deep := &storeWriter{}
	for range maxStoreDepth + 2 {
		deep.buf = append(deep.buf, tagArray, 1)
	}
	deep.buf = append(deep.buf, tagNull)
	if r := (&storeReader{buf: deep.buf}); r.value(0) == nil || r.err == nil {
		t.Error("a value nested too deep was read")
	}
}
