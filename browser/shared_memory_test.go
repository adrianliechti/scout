package browser

import (
	"strings"
	"testing"
)

// isolatedPage is workerPage where memory can be shared.
func isolatedPage(t *testing.T) *Page {
	t.Helper()
	isolated := "Cross-Origin-Opener-Policy: same-origin\nCross-Origin-Embedder-Policy: require-corp\n"
	shared := `onconnect = ({ports: [p]}) => { p.onmessage = ({data}) => p.postMessage(data === 'isolated?' ? self.crossOriginIsolated : 'got'); p.onmessageerror = e => p.postMessage('messageerror ' + e.data) }`
	p, _ := policyPage(t, &policySite{pages: map[string]string{
		"page.test/":          isolated + "\n<!doctype html><body></body>",
		"page.test/shared.js": "Content-Type: text/javascript\nCross-Origin-Embedder-Policy: require-corp\n\n" + shared,
		"page.test/plain.js":  "Content-Type: text/javascript\n\n" + shared,
	}}, Options{}, "https://page.test/")
	eval(t, p, workerKit)
	if got := eval(t, p, `String(crossOriginIsolated)`); got != "true" {
		t.Fatalf("crossOriginIsolated = %s", got)
	}
	return p
}

func TestSharedMemoryWithWorker(t *testing.T) {
	p := isolatedPage(t)
	for _, tt := range []struct{ name, src, want string }{
		{"message", `
			const w = work("onmessage = ({data}) => { const a = new Int32Array(data.b); Atomics.add(a, 0, 5); data.view[1] = 7; postMessage([data.b instanceof SharedArrayBuffer, data.view.buffer === data.b, data.b.byteLength].join()) }");
			const b = new SharedArrayBuffer(16), a = new Int32Array(b);
			a[0] = 1;
			w.postMessage({b, view: a});
			const out = [await w.next(), ...a];
			w.terminate();
			out.join()`, "true,true,16,6,7,0,0"},
		{"with what is not plain data", `
			const w = work("onmessage = async ({data: [blob, a]}) => { a[0] = (await blob.text()).length; postMessage(a) }");
			const a = new Uint8Array(new SharedArrayBuffer(4));
			w.postMessage([new Blob(['four']), a]);
			const back = await w.next();
			back[1] = 9;
			w.terminate();
			[...a, back.buffer === a.buffer].join()`, "4,9,0,0,false"},
		{"wait and notify", `
			const w = work("onmessage = ({data: a}) => { postMessage('waits'); const r = [Atomics.wait(a, 0, 0)]; r.push(Atomics.wait(a, 0, 0), Atomics.wait(a, 1, 0, 10)); postMessage(r.join()) }");
			const a = new Int32Array(new SharedArrayBuffer(8));
			w.postMessage(a);
			await w.next();
			while (!Atomics.notify(a, 0)) { Atomics.store(a, 0, 0); await new Promise(r => setTimeout(r, 1)); }
			a[0] = 1;
			while (Atomics.notify(a, 0));
			const r = await w.next();
			w.terminate();
			r.replace(/^ok,(ok|not-equal)/, 'ok,ok')`, "ok,ok,timed-out"},
		{"the page can't block", `
			const a = new Int32Array(new SharedArrayBuffer(8)), out = [];
			try { Atomics.wait(a, 0, 0) } catch (x) { out.push(x.name) };
			out.join()`, "TypeError"},
		{"waitAsync on the page", `
			const w = work("onmessage = ({data: a}) => { setTimeout(() => { a[0] = 1; Atomics.notify(a, 0) }, 20) }");
			const a = new Int32Array(new SharedArrayBuffer(8));
			const r = Atomics.waitAsync(a, 0, 0);
			w.postMessage(a);
			const out = [r.async, await r.value, await Atomics.waitAsync(a, 1, 0, 10).value];
			w.terminate();
			out.join()`, "true,ok,timed-out"},
		{"growable", `
			const w = work("onmessage = ({data: b}) => { b.grow(32); new Uint8Array(b)[31] = 3; postMessage([b.byteLength, b.growable].join()) }");
			const b = new SharedArrayBuffer(8, {maxByteLength: 64});
			w.postMessage(b);
			const out = [await w.next(), b.byteLength, new Uint8Array(b)[31]];
			w.terminate();
			out.join()`, "32,true,32,3"},
		{"through a port and a channel", `
			const src = "const c = new BroadcastChannel('m'); c.onmessage = ({data}) => { Atomics.add(data, 0, 1); postMessage('c') };" +
				"onmessage = ({ports: [p]}) => { p.onmessage = ({data}) => { Atomics.add(data, 0, 10); p.postMessage('p') }; postMessage('ready') }";
			const w = work(src), {port1, port2} = new MessageChannel(), a = new Int32Array(new SharedArrayBuffer(4));
			w.postMessage(0, [port2]);
			await w.next();
			withNext(port1);
			port1.postMessage(a);
			await port1.next();
			new BroadcastChannel('m').postMessage(a);
			await w.next();
			w.terminate();
			a[0]`, "11"},
		{"nested workers", `
			const inner = "onmessage = ({data}) => { data[0] = 42; postMessage(0) }";
			const w = work("const n = new Worker(URL.createObjectURL(new Blob([" + JSON.stringify(inner) + "]))); onmessage = ({data}) => n.postMessage(data); n.onmessage = () => postMessage(0)");
			const a = new Int32Array(new SharedArrayBuffer(4));
			w.postMessage(a);
			await w.next();
			w.terminate();
			a[0]`, "42"},
		{"wasm memory", `
			const m = new WebAssembly.Memory({initial: 1, maximum: 4, shared: true});
			const w = work("onmessage = ({data: m}) => { const a = new Int32Array(m.buffer); a[1] = 8; m.grow(1); new Uint8Array(m.buffer)[65536] = 6; postMessage([m instanceof WebAssembly.Memory, m.buffer instanceof SharedArrayBuffer].join()) }");
			w.postMessage(m);
			const out = [await w.next(), new Int32Array(m.buffer)[1], m.buffer.byteLength, new Uint8Array(m.buffer)[65536]];
			w.terminate();
			const c = structuredClone(m);
			out.push(c !== m, c.buffer.byteLength === m.buffer.byteLength);
			out.join()`, "true,true,8,131072,6,true,true"},
		{"clone", `
			const a = new Int32Array(new SharedArrayBuffer(4)), c = structuredClone({a, date: new Date(0)});
			c.a[0] = 3;
			[a[0], c.a.buffer !== a.buffer].join()`, "3,true"},
		{"not to storage", `
			const a = new Int32Array(new SharedArrayBuffer(4)), out = [];
			for (const f of [() => history.pushState({a}, ''), () => history.pushState(a.buffer, ''), () => structuredClone(a, {transfer: [a.buffer]})]) try { f(); out.push('no error') } catch (e) { out.push(e.name) }
			const db = await new Promise(r => { const q = indexedDB.open('db'); q.onupgradeneeded = () => q.result.createObjectStore('s'); q.onsuccess = () => r(q.result) });
			try { db.transaction('s', 'readwrite').objectStore('s').put(a, 1); out.push('no error') } catch (e) { out.push(e.name) }
			db.close();
			out.join()`, "DataCloneError,DataCloneError,DataCloneError,DataCloneError"},
		{"not to a shared worker", `
			const a = new Int32Array(new SharedArrayBuffer(4)), out = [];
			for (const u of ['/shared.js', '/plain.js']) {
				const s = new SharedWorker(u);
				withNext(s, s.port);
				s.port.postMessage('isolated?');
				out.push(await s.next());
				for (const m of [a, [new Blob([]), a], new WebAssembly.Memory({initial: 1, maximum: 1, shared: true}), 1]) { s.port.postMessage(m); out.push(await s.next()); }
			};
			out.join()`, strings.Join([]string{"true", "messageerror null", "messageerror null", "messageerror null", "got", "false", "messageerror null", "messageerror null", "messageerror null", "got"}, ",")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, tt.src); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Without isolation a page has no shared memory to send, but for WebAssembly's.
func TestSharedMemoryNeedsIsolation(t *testing.T) {
	p := workerPage(t)
	got := evalAsync(t, p, `
		const m = new WebAssembly.Memory({initial: 1, maximum: 1, shared: true}), w = work(''), out = [typeof SharedArrayBuffer];
		const {port1} = new MessageChannel();
		for (const v of [m, m.buffer, {a: new Uint8Array(m.buffer)}])
			for (const f of [v => w.postMessage(v), v => port1.postMessage(v), structuredClone]) try { f(v); out.push('no error') } catch (e) { out.push(e.name) }
		w.terminate();
		[...new Set(out)].join()`)
	if want := "undefined,DataCloneError"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// A worker that waits ends like any other, in JavaScript and in WebAssembly.
func TestSharedMemoryWaitEnds(t *testing.T) {
	// (module (import "m" "m" (memory 1 1 shared)) (func (export "f") (result i32)
	//   (memory.atomic.wait32 (i32.const 0) (i32.const 0) (i64.const -1))))
	const module = `new WebAssembly.Module(new Uint8Array([0,97,115,109,1,0,0,0, 1,5,1,96,0,1,127, 2,9,1,1,109,1,109,2,3,1,1, 3,2,1,0, 7,5,1,1,102,0,0, 10,14,1,12,0, 65,0, 65,0, 66,127, 254,1,2,0, 11]))`
	p := isolatedPage(t)
	for _, tt := range []struct{ name, src string }{
		{"Atomics.wait", `onmessage = ({data}) => { const a = new Int32Array(data.memory.buffer); postMessage(0); postMessage(Atomics.wait(a, 0, 0)) }`},
		{"memory.atomic.wait32", `onmessage = ({data}) => { const i = new WebAssembly.Instance(data.module, {m: {m: data.memory}}); postMessage(0); postMessage(i.exports.f()) }`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := evalAsync(t, p, `
				const memory = new WebAssembly.Memory({initial: 1, maximum: 1, shared: true}), module = `+module+`;
				const start = async () => { const w = work("`+tt.src+`"); w.postMessage({memory, module}); await w.next(); return w };
				// A notify of the page's wakes both kinds.
				const a = await start(), view = new Int32Array(memory.buffer);
				while (!Atomics.notify(view, 0)) await new Promise(r => setTimeout(r, 1));
				const out = [await a.next()];
				globalThis.w = await start();
				await new Promise(r => setTimeout(r, 30));
				a.terminate();
				w.terminate();
				await new Promise(r => setTimeout(r, 30));
				// It waits no more.
				out.push(Atomics.notify(view, 0));
				out.join()`)
			if got != "ok,0" && got != "0,0" {
				t.Errorf("got %s", got)
			}
			noWorkers(t, p, 0)
		})
	}
}

// Documents share memory with those of their origin in their group of
// windows. Others get a messageerror event.
func TestSharedMemoryBetweenDocuments(t *testing.T) {
	isolated := "Cross-Origin-Opener-Policy: same-origin\nCross-Origin-Embedder-Policy: require-corp\nCross-Origin-Resource-Policy: cross-origin\n"
	frame := isolated + `
<!doctype html><script>
	const to = opener || parent, say = x => to.postMessage(x, '*');
	onmessage = ({data}) => { if (data[1] instanceof SharedArrayBuffer) { new Uint8Array(data[1])[0]++; say('shared') } else say('got ' + data[0]) };
	onmessageerror = e => say('messageerror ' + e.data);
	const c = new MessageChannel();
	c.port1.onmessage = ({data}) => { new Uint8Array(data)[0]++; c.port1.postMessage('port shared') };
	c.port1.onmessageerror = () => c.port1.postMessage('port messageerror');
	const all = new BroadcastChannel('all');
	all.onmessage = ({data}) => { if (data instanceof SharedArrayBuffer) { new Uint8Array(data)[0]++; all.postMessage('channel shared') } };
	all.onmessageerror = () => all.postMessage('channel messageerror');
	let clone;
	try { structuredClone(new SharedArrayBuffer(1)); clone = 'clones' } catch (e) { clone = e.name };
	to.postMessage(crossOriginIsolated + ' ' + clone, '*', [c.port2]);
	all.postMessage('ready');
</script>`
	p, _ := policyPage(t, &policySite{pages: map[string]string{
		"page.test/":       isolated + "\n<!doctype html><body></body>",
		"page.test/frame":  frame,
		"other.test/frame": frame,
	}}, Options{}, "https://page.test/")
	eval(t, p, `
		globalThis.memory = new SharedArrayBuffer(1);
		globalThis.queue = [];
		globalThis.port = undefined;
		onmessage = e => { queue.push(e.data); if (e.ports[0]) { port = e.ports[0]; port.onmessage = e => queue.push(e.data) } };
		onmessageerror = e => queue.push('error here');
		globalThis.all = new BroadcastChannel('all');
		all.onmessage = e => { if (typeof e.data === 'string') queue.push(e.data) };
		globalThis.next = async () => { while (!queue.length) await new Promise(r => setTimeout(r, 1)); return queue.shift() };
		globalThis.frame = (src, allow) => { const f = document.createElement('iframe'); if (allow) f.allow = allow; f.src = src; document.body.append(f); return f };
		globalThis.talk = async w => {
			const out = [await next()];
			w.postMessage(['message', memory], '*');
			out.push(await next());
			port.postMessage(memory);
			out.push(await next());
			return out.join();
		};''`)
	for _, tt := range []struct{ name, src, want string }{
		{"frame", `
			const f = frame('/frame'), out = [await talk(f.contentWindow), await next()];
			all.postMessage(memory);
			out.push(await next());
			f.remove();
			out.push(new Uint8Array(memory)[0]);
			out.join()`, "true clones,ready,shared,port shared,channel shared,3"},
		{"allowed frame of another site", `
			const f = frame('https://other.test/frame', 'cross-origin-isolated'), out = await talk(f.contentWindow);
			f.remove();
			out`, "true clones,messageerror null,port messageerror"},
		{"frame of another site", `
			const f = frame('https://other.test/frame'), out = await talk(f.contentWindow);
			f.remove();
			out`, "false DataCloneError,messageerror null,port messageerror"},
		{"blank frame", `
			const f = document.createElement('iframe');
			document.body.append(f);
			const out = [f.contentWindow.crossOriginIsolated, f.contentWindow.structuredClone(memory) instanceof f.contentWindow.SharedArrayBuffer];
			f.remove();
			out.join()`, "true,true"},
		{"window", `
			const w = open('/frame'), out = [await talk(w), await next()];
			all.postMessage(memory);
			out.push(await next());
			w.close();
			out.join()`, "true clones,ready,shared,port shared,channel shared"},
		{"window without opener", `
			open('/frame', '', 'noopener');
			const out = [await next()];
			all.postMessage(memory);
			out.push(await next());
			out.join()`, "ready,channel messageerror"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, tt.src); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}
