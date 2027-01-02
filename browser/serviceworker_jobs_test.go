package browser

import (
	"testing"
	"time"
)

// swHeld is a worker that installs until it gets a message.
const swHeld = `
let go;
const gone = new Promise(r => go = r);
addEventListener('install', e => e.waitUntil(gone));
addEventListener('message', go);`

// swHelpers describe a registration's workers and wait for a worker's state.
const swHelpers = `
const sw = navigator.serviceWorker;
const show = r => [r.installing, r.waiting, r.active].map(w => w ? w.scriptURL.split('/').pop() : '-').join(' ');
const reach = (w, state) => new Promise(r => { const f = () => w.state === state && r(); w.addEventListener('statechange', f); f() });
const settled = (p, ms) => Promise.race([p.then(() => 'settled', e => e.name), new Promise(r => setTimeout(r, ms, 'pending'))]);
const frame = u => new Promise(r => { const f = document.createElement('iframe'); f.src = u; f.onload = () => r(f); document.body.append(f) });
const controller = f => { const c = f.contentWindow.navigator.serviceWorker.controller; return c ? c.scriptURL.split('/').pop() : '-' };
`

func swJobsPage(t *testing.T) (*Browser, *Page) {
	b := New(Options{Transport: &swSite{scripts: map[string]string{
		"/held.js":   swHeld,
		"/empty.js":  "// empty",
		"/reject.js": "addEventListener('install', e => e.waitUntil(Promise.reject(1)))",
	}}})
	t.Cleanup(func() { b.Close() })
	p := b.NewPage()
	swNavigate(t, p, "https://a.test/index.html")
	return b, p
}

// TestServiceWorkerJobs registers, updates and unregisters one scope at once:
// each waits until the worker of the one before is installed.
func TestServiceWorkerJobs(t *testing.T) {
	_, p := swJobsPage(t)
	for _, tt := range []struct{ name, src, want string }{
		{"a second script waits for the first", `
			const first = sw.register('/held.js', {scope: '/a/'}), second = sw.register('/empty.js', {scope: '/a/'});
			const r = await first;
			const out = [show(r), await settled(second, 100), show(r)];
			r.installing.postMessage('go');
			const same = await second === r;
			out.push(same, r.installing.scriptURL.split('/').pop());
			out.join(', ')`, "held.js - -, pending, held.js - -, true, empty.js"},
		{"equal registrations are one", `
			const [one, two] = await Promise.all([sw.register('/held.js', {scope: '/b/'}), sw.register('/held.js', {scope: '/b/'})]);
			const three = await settled(sw.register('/held.js', {scope: '/b/'}), 1000);
			[one === two, three, show(one)].join(', ')`, "true, settled, held.js - -"},
		{"other scopes do not wait", `
			const r = await sw.register('/held.js', {scope: '/c/'});
			const other = await settled(sw.register('/empty.js', {scope: '/c/d/'}), 3000);
			[other, show(r)].join(', ')`, "settled, held.js - -"},
		{"unregister waits, and is after the registration", `
			const r = await sw.register('/held.js', {scope: '/e/'}), w = r.installing;
			const gone = r.unregister(), again = sw.register('/empty.js', {scope: '/e/'});
			const out = [await settled(gone, 100), w.state];
			w.postMessage('go');
			out.push(await gone, w.state);
			const n = await again;
			out.push(n === r, n.installing.scriptURL.split('/').pop());
			out.join(', ')`, "pending, installing, true, redundant, false, empty.js"},
		{"an update after unregister has nothing to update", `
			const r = await sw.register('/held.js', {scope: '/f/'}), w = r.installing;
			const gone = r.unregister(), update = r.update().then(() => 'updated', e => e.name);
			w.postMessage('go');
			[await gone, await update, await r.unregister()].join(', ')`, "true, InvalidStateError, false"},
		{"an install that fails lets the next one run", `
			const first = sw.register('/reject.js', {scope: '/g/'}), second = sw.register('/empty.js', {scope: '/g/'});
			const r = await first, w = r.installing;
			const at = new Promise(f => w.onstatechange = () => f(w.state + ' ' + show(r)));
			const out = [await at], n = await second;
			await reach(n.installing || n.waiting || n.active, 'activated');
			out.push(show(n));
			out.join(', ')`, "redundant - - -, - - empty.js"},
	} {
		if got := evalAsync(t, p, swHelpers+tt.src); got != tt.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// TestServiceWorkerJobsClosed closes the browser while a job runs and another
// waits: no worker starts after that.
func TestServiceWorkerJobsClosed(t *testing.T) {
	b, p := swJobsPage(t)
	evalAsync(t, p, `await navigator.serviceWorker.register('/held.js', {scope: '/a/'});
		navigator.serviceWorker.register('/empty.js', {scope: '/a/'}).catch(() => {});
		0`)
	b.Close()
	left := func() (int, int) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		return len(b.sw.jobs), len(b.sw.hosts)
	}
	for range 300 {
		if jobs, _ := left(); jobs == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if jobs, hosts := left(); jobs != 0 || hosts != 0 {
		t.Errorf("%d queues and %d workers are left", jobs, hosts)
	}
}

// TestServiceWorkerPlainFrame keeps the worker of a frame that has no scripts:
// a new version waits until the frame is gone.
func TestServiceWorkerPlainFrame(t *testing.T) {
	_, p := swJobsPage(t)
	got := evalAsync(t, p, swHelpers+`
		await reach((await sw.register('/empty.js', {scope: '/in/'})).installing, 'activated');
		const one = await frame('/in/1');
		const r = await sw.register('/empty.js?new', {scope: '/in/'});
		const next = r.installing;
		await reach(next, 'installed');
		const wait = await settled(reach(next, 'activating'), 100);
		const out = [wait, show(r), controller(one)];
		const two = await frame('/in/2');
		out.push(controller(two));
		one.remove();
		two.remove();
		await reach(next, 'activated');
		out.push(show(r), controller(await frame('/in/3')));
		out.join(', ')`)
	if want := "pending, - empty.js?new empty.js, empty.js, empty.js, - - empty.js?new, empty.js?new"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
