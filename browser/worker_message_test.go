package browser

import "testing"

const echoWorker = `

	self.onmessage = e => {
		const d = e.data;
		if (e.ports.length) {
			const port = e.ports[0];
			port.onmessage = m => port.postMessage(m.data, m.data.bytes ? [m.data.bytes.buffer] : []);
			port.postMessage({hello: 'port'});
			return;
		}
		if (d && d.check) {
			postMessage({
				realm: Object.getPrototypeOf(d) === Object.prototype && Object.getPrototypeOf(d.list) === Array.prototype &&
					d.bytes instanceof Uint8Array && d.bytes.buffer instanceof ArrayBuffer,
				same: d.a === d.b, cycle: d.self === d, sum: d.bytes.reduce((a, b) => a + b, 0), list: d.list,
			});
			return;
		}
		postMessage(d, d && d.bytes ? [d.bytes.buffer] : []);
		if (d && d.bytes) postMessage(d.bytes.byteLength);
	};`

// Plain data is cloned into the other realm in one step, and everything else
// goes through worker.js's records. Pages must not see which.
func TestWorkerMessageData(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":     "\n\n<!doctype html>",
		"page.test/w.js": echoWorker,
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	eval(t, p, `
		globalThis.start = () => {
			const w = new Worker('/w.js'), got = [], waiting = [];
			w.onmessage = e => waiting.length ? waiting.shift()(e.data) : got.push(e.data);
			w.next = () => got.length ? Promise.resolve(got.shift()) : new Promise(r => waiting.push(r));
			return w;
		}; ''`)

	for _, tt := range []struct{ name, script, want string }{
		{"realm", `
			const shared = {x: 1}, m = {check: true, a: shared, b: shared, list: [1, 'two', null], bytes: new Uint8Array([1, 2, 3])};
			m.self = m;
			w.postMessage(m);
			const r = await w.next();
			out = [JSON.stringify(r), r instanceof Object, r.list instanceof Array, m.bytes.length].join()`,
			`{"realm":true,"same":true,"cycle":true,"sum":6,"list":[1,"two",null]},true,true,3`},
		{"copied when sent", `
			const m = {n: 1, in: [1]};
			w.postMessage(m);
			m.n = 2; m.in.push(2);
			out = JSON.stringify(await w.next())`,
			`{"n":1,"in":[1]}`},
		{"transfer both ways", `
			const bytes = new Uint8Array([7, 8, 9]);
			w.postMessage({bytes}, [bytes.buffer]);
			const r = await w.next();
			out = [bytes.length, bytes.buffer.detached, r.bytes.join('-'), r.bytes instanceof Uint8Array, await w.next()].join()`,
			`0,true,7-8-9,true,0`},
		{"in order", `
			for (const m of [{n: 1}, new Map([[1, 2]]), 'three', {n: 4}, new Date(5), [6]]) w.postMessage(m);
			const kinds = [];
			for (let i = 0; i < 6; i++) { const r = await w.next(); kinds.push(r instanceof Map ? 'map' : r instanceof Date ? 'date' : JSON.stringify(r)); }
			out = kinds.join()`,
			`{"n":1},map,"three",{"n":4},date,[6]`},
		{"getter and own __proto__", `
			w.postMessage({get x() { return 'read' }, ['__proto__']: 1});
			const r = await w.next();
			out = [r.x, Object.hasOwn(r, '__proto__'), Object.getPrototypeOf(r) === Object.prototype].join()`,
			`read,true,true`},
		{"refused", `
			const bytes = new Uint8Array(4), errors = [];
			for (const [m, list] of [[{f() {}}, []], [{s: Symbol()}, []], [{bytes, f() {}}, [bytes.buffer]], [{}, [bytes.buffer, bytes.buffer]], [{}, [{}]]]) {
				try { w.postMessage(m, list); errors.push('sent') } catch (e) { errors.push(e.name) }
			}
			w.postMessage('after');
			out = [...errors, bytes.length, await w.next()].join()`,
			`DataCloneError,DataCloneError,DataCloneError,DataCloneError,DataCloneError,4,after`},
		{"port", `
			const {port1, port2} = new MessageChannel(), got = [];
			let more;
			port1.onmessage = e => { got.push(e.data); more && more() };
			const until = n => new Promise(r => { (more = () => got.length >= n && r())() });
			port1.postMessage({early: true});
			w.postMessage({}, [port2]);
			await until(2);
			const bytes = new Uint8Array([1, 2]);
			port1.postMessage({bytes}, [bytes.buffer]);
			port1.postMessage({m: new Set([3])});
			port1.postMessage({n: 4});
			await until(5);
			out = [JSON.stringify(got[0]), JSON.stringify(got[1]), bytes.length, got[2].bytes.join('-'),
				got[2].bytes instanceof Uint8Array, got[3].m.has(3), got[4].n].join()`,
			`{"hello":"port"},{"early":true},0,1-2,true,true,4`},
		{"errors", `
			const e = new RangeError('outer', {cause: new TypeError('inner')}), d = new DOMException('m', 'AbortError');
			e.cause.cause = e;
			w.postMessage([e, d, new QuotaExceededError('q', {quota: 1, requested: 2}), new Error('x', {cause: undefined})]);
			const [r, s, q, n] = await w.next();
			out = [r.name, r.cause instanceof TypeError, r.cause.message, r.cause.cause === r, r.stack === e.stack, Object.keys(r).length,
				s.name, s.code, s.stack === d.stack, q instanceof QuotaExceededError, q.quota, q.requested,
				Object.hasOwn(n, 'cause'), Object.hasOwn(s, 'cause')].join()`,
			`RangeError,true,inner,true,true,0,AbortError,20,true,true,1,2,true,false`},
		{"resizable buffer", `
			const b = new ArrayBuffer(4, {maxByteLength: 16});
			w.postMessage([new Uint8Array(b, 1), new DataView(b, 0, 2)]);
			const [v, d] = await w.next();
			v.buffer.resize(8);
			out = [v.length, v.buffer.maxByteLength, d.byteLength, d.buffer === v.buffer].join()`,
			`7,16,2,true`},
		{"file list", `
			const data = new DataTransfer();
			data.items.add(new File(['abc'], 'a.txt'));
			w.postMessage(data.files);
			const l = await w.next();
			out = [l instanceof FileList, l.length, l[0].name, await l[0].text()].join()`,
			`true,1,a.txt,abc`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := evalAsync(t, p, `const w = start(); let out; `+tt.script+`; w.terminate(); out`); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestStructuredCloneData(t *testing.T) {
	p, _ := policyPage(t, &policySite{pages: map[string]string{"page.test/": "\n\n<!doctype html>"}}, Options{}, "https://page.test/")
	for _, tt := range []struct{ name, script, want string }{
		{"graph", `const s = [1], m = {a: s, b: s}; m.m = m;
			const c = structuredClone(m); [c !== m, c.a === c.b, c.a !== s, c.m === c].join()`, "true,true,true,true"},
		{"holes and extra properties", `const a = [1, , 3]; a.x = 'y';
			const c = structuredClone(a); [c.length, 1 in c, c.x].join()`, "3,false,y"},
		{"classes lose their prototype", `class P { constructor() { this.x = 1 } }
			const c = structuredClone({p: new P}); [c.p instanceof P, c.p.x].join()`, "false,1"},
		{"transfer", `const b = new Uint8Array([1, 2]).buffer;
			const c = structuredClone({b, v: new Uint8Array(b, 1)}, {transfer: [b]});
			[b.detached, c.b.byteLength, c.v[0], c.v.buffer === c.b].join()`, "true,2,2,true"},
		{"refused transfer leaves the buffer", `const b = new ArrayBuffer(3);
			let name; try { structuredClone({b, f() {}}, {transfer: [b]}) } catch (e) { name = e.name }
			[name, b.byteLength].join()`, "DataCloneError,3"},
		{"transfer keeps the order", `const b = new ArrayBuffer(2);
			const c = structuredClone({s: new Set([1, b, 2]), m: new Map([[b, 1], [2, 3]]), e: new Error('x', {cause: b})}, {transfer: [b]});
			[...Array.from(c.s, (x) => x.byteLength || x), Array.from(c.m.keys()).indexOf(c.e.cause), c.s.has(c.e.cause), b.detached].join()`, "1,2,2,0,true,true"},
		{"cause", `const e = new Error('m', {cause: {n: 1}}); let read = 0;
			const f = new Error('f'); Object.defineProperty(f, 'cause', {get() { read++; return 1 }});
			const c = structuredClone(e), d = Object.getOwnPropertyDescriptor(c, 'cause');
			[c.cause.n, c.cause !== e.cause, d.writable, d.enumerable, d.configurable, 'cause' in structuredClone(f), read,
				'errors' in structuredClone(new AggregateError([1], 'a'))].join()`, "1,true,true,false,true,false,0,false"},
		{"cause that can't be cloned", `let name; try { structuredClone(new Error('m', {cause() {}})); structuredClone(new Error('m', {cause: () => 1})) } catch (e) { name = e.name }
			name`, "DataCloneError"},
		{"views", `class Bytes extends Uint8Array {}
			const b = new ArrayBuffer(8, {maxByteLength: 16}), all = new Uint8Array(b, 4), some = new Uint8Array(b, 0, 2);
			const c = structuredClone({all, some, sub: new Bytes(1)}); c.all.buffer.resize(16);
			let out = [c.all.length, c.some.length, c.all.buffer === c.some.buffer, c.sub.constructor === Uint8Array];
			b.resize(1); try { structuredClone(all) } catch (e) { out.push(e.name) }
			out.join()`, "12,2,true,true,DataCloneError"},
		{"transferred view goes on tracking", `const b = new ArrayBuffer(2, {maxByteLength: 8});
			const c = structuredClone(new Uint8Array(b), {transfer: [b]}); c.buffer.resize(5); c.length + ''`, "5"},
		{"options", `const gone = new ArrayBuffer(1); gone.transfer();
			const two = new ArrayBuffer(1), memory = new WebAssembly.Memory({initial: 1}), {port1} = new MessageChannel();
			const say = (f) => { try { f(); return 'ok' } catch (e) { return e.name } };
			[() => structuredClone(1, null), () => structuredClone(1, 1), () => structuredClone(1, {transfer: null}), () => structuredClone(1, {transfer: [null]}),
				() => structuredClone(1, {transfer: [{}]}), () => structuredClone(1, {transfer: [gone]}), () => structuredClone(1, {transfer: [two, two]}),
				() => structuredClone(1, {transfer: [memory.buffer]}), () => structuredClone(1, {transfer: new Set([two])}),
				() => postMessage(1, '*', null), () => postMessage(1, '*', {length: 1}), () => postMessage(1, '*', undefined),
				() => port1.postMessage(1, null), () => port1.postMessage(1, 1), () => port1.postMessage(1, {length: 0}), () => port1.postMessage(1, {transfer: 1}),
			].map(say).join()`, "ok,TypeError,TypeError,TypeError,DataCloneError,DataCloneError,DataCloneError,TypeError,ok,TypeError,TypeError,ok,ok,TypeError,ok,TypeError"},
		{"a getter moves what is in the list", `const b = new ArrayBuffer(1);
			let name; try { structuredClone({get x() { b.transfer(); return 1 }}, {transfer: [b]}) } catch (e) { name = e.name + ' ' + e.message }
			name`, "DataCloneError ArrayBuffer at index 0 is already detached."},
		{"quota", `const say = (f) => { try { return f() } catch (e) { return e.name } };
			const e = say(() => { try { crypto.getRandomValues(new Uint8Array(65537)) } catch (e) { return e } });
			[e instanceof QuotaExceededError, e.name, e.code, e.quota, Object.getPrototypeOf(QuotaExceededError) === DOMException,
				new DOMException('m', 'QuotaExceededError') instanceof QuotaExceededError,
				say(() => new QuotaExceededError('m', {quota: -1})), say(() => new QuotaExceededError('m', {quota: 2, requested: 1})), say(() => new QuotaExceededError('m', {quota: NaN}))].join()`,
			"true,QuotaExceededError,22,,true,false,RangeError,RangeError,TypeError"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := eval(t, p, `{`+tt.script+`}`); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

// A window's messages are cloned in its own realm, with what moves there.
func TestMessageBetweenFrames(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/": "\n\n<!doctype html><iframe src=/frame></iframe>",
		"page.test/frame": `

			<!doctype html><script>
			onmessage = e => {
				const d = e.data, c = document.createElement('canvas').getContext('2d');
				const r = [d instanceof Object, d.list instanceof Array, d.buffer instanceof ArrayBuffer, d.buffer.byteLength, d.buffer.maxByteLength, d.port === e.ports[0], d.error.cause.n];
				if (d.image) { c.drawImage(d.image, 0, 0); r.push(d.image instanceof ImageBitmap, c.getImageData(1, 1, 1, 1).data.join('-')); }
				d.port.postMessage(r.join());
			};
			</script>`,
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	got := evalAsync(t, p, `
		const canvas = new OffscreenCanvas(2, 2), x = canvas.getContext('2d');
		x.fillStyle = 'rgb(1, 2, 3)'; x.fillRect(0, 0, 2, 2);
		const image = canvas.transferToImageBitmap(), buffer = new ArrayBuffer(3, {maxByteLength: 9});
		const {port1, port2} = new MessageChannel(), reply = new Promise(r => { port1.onmessage = e => r(e.data) });
		frames[0].postMessage({list: [1], buffer, port: port2, image, error: new Error('m', {cause: {n: 5}})}, '*', [buffer, port2, image]);
		const out = [await reply, buffer.detached, image.width];
		const mine = new ArrayBuffer(1);
		try { frames[0].postMessage(1, '*', [mine, mine]) } catch (e) { out.push(e instanceof frames[0].DOMException, mine.detached) }
		out.push(frames[0].structuredClone({}) instanceof frames[0].Object, structuredClone(new frames[0].Map([[1, 2]])) instanceof Map);
		out.join()`)
	if want := "true,true,true,3,9,true,5,true,1-2-3-255,true,0,true,false,true,true"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
