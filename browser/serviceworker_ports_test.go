package browser

import "testing"

// TestServiceWorkerPorts sends message ports between documents and service
// workers, which run on loops of their own.
func TestServiceWorkerPorts(t *testing.T) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{
		// answers through the port it gets, and sends ports itself
		"/ports.js": `
addEventListener('message', e => {
	const d = e.data;
	if (d === 'answer') e.ports[0].postMessage([e.ports.length, e.source.type, self.serviceWorker.state].join(' '));
	if (d === 'keep') { const p = e.ports[0]; let n = 0; p.onmessage = m => p.postMessage(m.data + ++n); }
	if (d === 'give') { const c = new MessageChannel(); c.port1.onmessage = m => c.port1.postMessage('worker got ' + m.data); e.source.postMessage('here', [c.port2]); }
	if (d === 'option') { const c = new MessageChannel(); e.source.postMessage({port: c.port2}, {transfer: [c.port2]}); c.port1.postMessage('queued'); }
	if (d.pass) registration.active.postMessage({last: 1}, [d.pass]);
	if (d.last) e.ports[0].postMessage('from ' + e.source.constructor.name);
	if (d.bytes) d.port.postMessage(d.bytes.byteLength, []);
});`,
		"/plain.js": "onmessage = e => e.ports[0].postMessage('worker ' + e.data)",
	}}})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	const helpers = swHelpers + `
const next = p => new Promise(r => p.onmessage = e => r(e.data));
const message = () => new Promise(r => sw.onmessage = r);
let active;
const worker = async () => {
	const r = await sw.register('/ports.js', {scope: '/in/'});
	await reach(r.installing || r.waiting || r.active, 'activated');
	return r.active;
};
`
	for _, tt := range []struct{ name, src, want string }{
		{"from a page", `
			const w = await worker(), c = new MessageChannel();
			w.postMessage('answer', [c.port2]);
			await next(c.port1)`, "1 window activated"},
		{"one that is used again", `
			const w = await worker(), c = new MessageChannel();
			w.postMessage('keep', {transfer: [c.port2]});
			const out = [];
			for (const s of ['a', 'b', 'c']) { const n = next(c.port1); c.port1.postMessage(s); out.push(await n); };
			out.join(' ')`, "a1 b2 c3"},
		{"from a worker", `
			const w = await worker(), m = message();
			w.postMessage('give');
			const e = await m, port = e.ports[0], n = next(port);
			port.postMessage('this');
			[e.data, e.ports.length, Object.isFrozen(e.ports), await n].join(', ')`, "here, 1, true, worker got this"},
		{"in the message of a worker", `
			const w = await worker(), m = message();
			w.postMessage('option');
			const e = await m;
			[e.data.port === e.ports[0], await next(e.data.port)].join(', ')`, "true, queued"},
		{"through a worker to a worker", `
			const w = await worker(), c = new MessageChannel();
			w.postMessage({pass: c.port2}, [c.port2]);
			await next(c.port1)`, "from ServiceWorker"},
		{"with a buffer", `
			const w = await worker(), c = new MessageChannel(), bytes = new ArrayBuffer(8);
			w.postMessage({bytes, port: c.port2}, [bytes, c.port2]);
			[await next(c.port1), bytes.byteLength].join()`, "8,0"},
		{"this window's, through a frame's worker object", `
			await worker();
			const f = await frame('/in/1'), c = new MessageChannel();
			f.contentWindow.navigator.serviceWorker.controller.postMessage('answer', [c.port2]);
			const got = await next(c.port1);
			f.remove();
			got`, "1 window activated"},
		{"this window's, to a frame's own worker", `
			const f = await frame('/other/1'), c = new MessageChannel();
			new f.contentWindow.Worker('/plain.js').postMessage('x', [c.port2]);
			const got = await next(c.port1);
			f.remove();
			got`, "worker x"},
		{"what can't be sent", `
			const w = await worker(), c = new MessageChannel(), out = [];
			const fails = f => { try { f(); out.push('sent') } catch (e) { out.push(e.name) } };
			fails(() => w.postMessage({port: c.port2}));
			fails(() => w.postMessage(0, [c.port2, c.port2]));
			fails(() => w.postMessage(() => {}, [c.port2]));
			w.postMessage('answer', [c.port2]);
			fails(() => w.postMessage(0, [c.port2]));
			out.push(await next(c.port1));
			out.join(', ')`, "DataCloneError, DataCloneError, DataCloneError, DataCloneError, 1 window activated"},
	} {
		if got := evalAsync(t, p, helpers+tt.src); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// TestServiceWorkerClaims lets a worker take the documents of another
// registration, whose next worker has waited for them.
func TestServiceWorkerClaims(t *testing.T) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{
		"/empty.js": "// empty",
		"/claim.js": "onmessage = e => e.waitUntil(clients.claim())",
	}}})
	defer b.Close()
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	got := evalAsync(t, p, swHelpers+`
		const r = await sw.register('/empty.js?1', {scope: '/in/'});
		await reach(r.installing, 'activated');
		const f = await frame('/in/deep/1');
		await sw.register('/empty.js?2', {scope: '/in/'});
		const next = r.installing;
		await reach(next, 'installed');
		const n = await sw.register('/claim.js', {scope: '/in/deep/'});
		await reach(n.installing, 'activated');
		const out = [show(r), controller(f)];
		n.active.postMessage('');
		await reach(next, 'activated');
		out.push(show(r), controller(f));
		out.join(', ')`)
	if want := "- empty.js?2 empty.js?1, empty.js?1, - - empty.js?2, claim.js"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
