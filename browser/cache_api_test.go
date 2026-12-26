package browser

import "testing"

func TestCacheQuery(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://assets.test/")
	got := await(t, p, `(async () => {
		const cache = await caches.open('assets');
		const req = (lang, url = '/a?v=1') => new Request(url, {headers: {'X-Lang': lang}});
		const put = (lang, value) => cache.put(req(lang, '/a?v=1#part'), new Response(value, {headers: {vary: 'X-Lang, X-Other'}}));
		await put('de', 'alt');
		await cache.put('/b', new Response(null));
		await put('en', 'hello');
		await put('de', 'neu');
		const results = [
			await (await cache.match(req('de'))).text(),
			await (await cache.match(req('de', '/a?v=2'), {ignoreSearch: true})).text(),
			await (await cache.match('/a?v=1', {ignoreVary: true})).text(),
			(await cache.match('/b')).body === null,
			(await cache.keys()).map(r => new URL(r.url).pathname + (r.headers.get('X-Lang') || '')).join(),
			(await cache.matchAll('/a?v=1', {ignoreVary:true})).length,
			(await cache.matchAll()).length,
			(await cache.match(new Request('/b',{method:'POST'}))) === undefined,
			!!await cache.match(new Request('/b',{method:'POST'}), {ignoreMethod: true}),
			await cache.delete('/a?v=1'),
			await cache.delete(req('en')),
			await cache.delete(req('en')),
		];
		return results.join('|');
	})()`)
	if want := "neu|neu|hello|true|/b,/aen,/ade|2|3|true|true|false|true|false"; got != want {
		t.Errorf("query and replace = %q, want %q", got, want)
	}
	other := storagePage(t, b, "https://assets.test/another")
	got = await(t, other, `(async () => {
		const a = await caches.match('/a?v=1', {cacheName:'assets', ignoreVary:true});
		const b = await caches.match('/a?v=1#ignored', {ignoreVary:true});
		const bytes = new Uint8Array(await a.arrayBuffer());
		bytes[0] = 0;
		const c = await caches.open('assets');
		return [(await b.text()), await (await c.match('/a?v=1', {ignoreVary:true})).text(),
			await c.delete('/a', {ignoreSearch:true, ignoreVary:true}), (await c.keys()).length].join();
	})()`)
	if got != "neu,neu,true,1" {
		t.Errorf("other page = %q", got)
	}
}

func TestCacheVary(t *testing.T) {
	b := New(Options{Transport: storageSite{}})
	defer b.Close()
	p := storagePage(t, b, "https://assets.test/")
	got := await(t, p, `(async () => {
		const c = await caches.open('assets');
		await c.addAll(['/one', '/two']);
		const vary = [['Vary', 'X-Lang'], ['Vary', 'X-Theme']];
		const req = new Request('/one', {headers:{'X-Theme':''}});
		await c.put(req, new Response('empty', {headers:vary}));
		await c.put('/one', new Response('absent', {headers:vary}));
		const all = await c.matchAll('/one', {ignoreVary:true});
		const bad = new Response('bad', {headers:[...vary, ['vary', '*']]});
		return [(await c.keys()).map(r => new URL(r.url).pathname).join(),
			await (await c.match(req)).text(), await (await c.match('/one')).text(),
			(await Promise.all(all.map(r => r.text()))).join(),
			await c.put('/two',bad).then(() => 'accepted', e => e.name),
			bad.bodyUsed, !!await c.match('/two')].join('|');
	})()`)
	if want := "/two,/one,/one|empty|absent|empty,absent|TypeError|false|true"; got != want {
		t.Fatalf("Vary = %q, want %q", got, want)
	}
}

// One small update and two lookups among large, unrelated responses.
func BenchmarkCacheAPI(b *testing.B) {
	br := New(Options{Transport: storageSite{}})
	defer br.Close()
	p := storagePage(b, br, "https://assets.test/")
	if got := await(b, p, `(async () => {
		const c = await caches.open('assets');
		const chunk = new Uint8Array(512 * 1024);
		for (let i = 0; i < 16; i++) await c.put('/chunk' + i, new Response(chunk));
		return (await c.keys()).length;
	})()`); got != "16" {
		b.Fatal(got)
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := await(b, p, `(async () => {
			const c = await caches.open('assets');
			await c.put('/settings', new Response('ok'));
			if (await c.match('/missing')) return 'unexpected match';
			return (await c.match('/settings')).text();
		})()`); got != "ok" {
			b.Fatal(got)
		}
	}
}
