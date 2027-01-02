package browser

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Web workers run beside the tabs. Each has a page of its own, which is not
// a tab: an event loop, which is a goroutine, and a JavaScript runtime, so
// that a worker that computes doesn't hold up what the user sees. No object
// of one runtime may reach another: what they send each other is taken apart
// (js.Packed, exportNeutral).
//
// A worker's page has the settings of its tab (Page.tab), which hears of its
// requests, messages to the console and errors. That is the tab that started
// it. Several tabs can use a shared worker; if the first lets go of it,
// another becomes its tab.

// A workerGroup is what the tabs and the workers of a browser have together.
type workerGroup struct {
	mu   sync.Mutex
	list []*workerState // those that run
	// the ports between two realms (ports.go)
	ports   map[int64]*portBridge
	portSeq int64
}

// extendedLife is how long a shared worker with an extended lifetime goes on
// without an object that stands for it. The standard suggests 10 seconds to 5
// minutes.
const extendedLife = 30 * time.Second

// tab is the page whose worker p runs, else p.
func (p *Page) tab() *Page {
	if p.of != nil {
		return p.of.Load()
	}
	return p
}

// tabs are those that use the worker that p runs, its tab first, or p.
func (p *Page) tabs() []*Page {
	if p.of == nil {
		return []*Page{p}
	}
	g := p.group()
	g.mu.Lock()
	defer g.mu.Unlock()
	return p.addUsers([]*Page{p.tab()})
}

// addUsers adds the tabs to list that have the worker of p, or p itself. The
// group is locked.
func (p *Page) addUsers(list []*Page) []*Page {
	if p.of == nil {
		if !slices.Contains(list, p) {
			list = append(list, p)
		}
		return list
	}
	for _, cl := range p.worker.clients {
		list = cl.ctx.page.addUsers(list)
	}
	return list
}

func (p *Page) group() *workerGroup { return &p.b.workers }

// running returns the workers of the browser.
func (g *workerGroup) running() []*workerState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.list)
}

// ownWorkers returns the workers of a tab that no other tab uses.
func (p *Page) ownWorkers() []*workerState {
	g := p.group()
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []*workerState
	for _, ws := range g.list {
		if ws.page.tab() == p && len(ws.page.addUsers([]*Page{p})) == 1 {
			out = append(out, ws)
		}
	}
	return out
}

// eachWorker calls f with the pages of a tab's own workers, for a setting that
// has changed: one that starts meanwhile finds it changed.
func (p *Page) eachWorker(f func(w *Page)) {
	if p.of != nil {
		return
	}
	for _, ws := range p.ownWorkers() {
		f(ws.page)
	}
}

// sharesWorkers reports whether two tabs can have a shared worker together.
// One that a program has given settings of its own, such as another user
// agent or a filter for its requests, has its workers for itself.
func (p *Page) sharesWorkers(q *Page) bool {
	return p == q || p.BrowserContextID == q.BrowserContextID && p.plain() && q.plain()
}

func (p *Page) plain() bool {
	if p.requestFilter.Load() != nil || p.bypassCSP.Load() || p.js.frozen.Load() {
		return false
	}
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	return p.userAgent == "" && len(p.extraHeaders) == 0 && p.timeZone == nil
}

// newWorkerPage makes the page of a worker that p starts, a tab or itself the
// page of a worker.
func (p *Page) newWorkerPage() *Page {
	tab := p.tab()
	w := p.b.makePage()
	w.ID, w.BrowserContextID = tab.ID, tab.BrowserContextID
	if w.of = p.of; w.of == nil {
		w.of = &atomic.Pointer[Page]{}
		w.of.Store(tab)
	}
	w.viewportW, w.viewportH, w.deviceScale = p.viewportW, p.viewportH, p.deviceScale
	w.prefersDark = p.prefersDark
	w.filesTest = p.filesTest
	w.requests = &documentRequests{page: w, of: p.requests.top()}
	return w
}

// run starts the loop of a worker that is in the group.
func (ws *workerState) run() {
	p, tab := ws.page, ws.page.tab()
	p.js.disabled.Store(tab.js.disabled.Load())
	if tab.js.frozen.Load() {
		p.js.frozen.Store(true)
	}
	go func() {
		defer ws.ended()
		p.run()
	}()
}

// stop ends the worker: script that runs is interrupted, requests are
// cancelled, and its loop discards the realm. Any goroutine may call it.
func (ws *workerState) stop() {
	if ws.service != nil || !ws.stopped.CompareAndSwap(false, true) {
		return
	}
	p := ws.page
	p.js.frozen.Store(true)
	p.interruptScript(interruptDisposed)
	p.endLife()
}

// ended is called when the worker's loop has.
func (ws *workerState) ended() {
	ws.page.requests.letGo()
	g := ws.page.group()
	g.mu.Lock()
	if i := slices.Index(g.list, ws); i >= 0 {
		g.list = slices.Delete(g.list, i, i+1)
	}
	if ws.rest != nil {
		ws.rest.Stop()
		ws.rest = nil
	}
	g.mu.Unlock()
	close(ws.done)
}

// crashed tells the owners of a worker whose loop failed. They go on.
func (ws *workerState) crashed() {
	ws.stopped.Store(true)
	ws.loadFailed()
}

// join adds an object to a worker, which another tab may have left since.
// The group is locked.
func (g *workerGroup) join(ws *workerState, cl *workerClient) {
	// each may still read the existing elements. Append only past them.
	ws.clients = append(ws.clients, cl)
	if ws.rest != nil {
		ws.rest.Stop()
		ws.rest = nil
	}
	g.settle(ws)
}

// leave takes the objects that gone selects from a worker. It ends with the
// last of them, or a while later if it has an extended lifetime.
func (g *workerGroup) leave(ws *workerState, gone func(cl *workerClient) bool) {
	g.mu.Lock()
	if !slices.ContainsFunc(ws.clients, gone) {
		g.mu.Unlock()
		return
	}
	// each may still hold the original slice.
	ws.clients = slices.DeleteFunc(slices.Clone(ws.clients), gone)
	g.settle(ws)
	last := len(ws.clients) == 0
	if last && ws.extended && !ws.closing.Load() {
		var rest *time.Timer
		rest = time.AfterFunc(extendedLife, func() {
			g.mu.Lock()
			over := ws.rest == rest
			if over {
				ws.closing.Store(true)
			}
			g.mu.Unlock()
			if over {
				ws.stop()
			}
		})
		ws.rest, last = rest, false
	}
	if last {
		ws.closing.Store(true) // (no other SharedWorker object joins it)
	}
	g.mu.Unlock()
	if last {
		ws.stop()
	}
}

// settle gives a shared worker that its tab uses no more to one that does,
// with the workers it has started. The group is locked.
func (g *workerGroup) settle(ws *workerState) {
	if !ws.shared || len(ws.clients) == 0 {
		return
	}
	of := ws.page.of
	old := of.Load()
	for _, cl := range ws.clients {
		if cl.ctx.page.tab() == old {
			return
		}
	}
	of.Store(ws.clients[0].ctx.page.tab())
	for _, w := range g.list {
		if p := w.page; p.of == of {
			p.post(func() {
				p.requests.letGo()
				if w.ctx != nil && !old.Closed() {
					old.emit(ContextDestroyedEvent{Context: w.ctx})
				}
			})
		}
	}
}

// stopWorkers lets go of the workers of a tab that closes, and waits for those
// that end, no longer than limit: what they stored is there then.
func (p *Page) stopWorkers(limit time.Duration) {
	if p.of != nil {
		return
	}
	g := p.group()
	for _, ws := range g.running() { // (the realms of a loop that failed may not have)
		g.leave(ws, func(cl *workerClient) bool { return cl.ctx.page == p })
	}
	g.mu.Lock()
	rest := map[*atomic.Pointer[Page]]bool{} // those that go on, and the workers they started
	for _, ws := range g.list {
		if ws.rest != nil {
			rest[ws.page.of] = true
		}
	}
	var end []*workerState
	for _, ws := range g.list {
		if ws.page.tab() == p && !rest[ws.page.of] {
			end = append(end, ws)
		}
	}
	g.mu.Unlock()
	stopAll(end, limit)
}

// stopAll ends workers and waits for them, no longer than limit.
func stopAll(list []*workerState, limit time.Duration) {
	for _, ws := range list {
		ws.stop()
	}
	if limit <= 0 || len(list) == 0 {
		return
	}
	t := time.NewTimer(limit)
	defer t.Stop()
	for _, ws := range list {
		select {
		case <-ws.done:
		case <-t.C:
			return
		}
	}
}
