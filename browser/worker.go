package browser

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/adrianliechti/scout/js"
)

// Dedicated workers (HTML "Web workers"). Each worker runs its script in a
// realm of its own: a Context with its own goja runtime and an empty
// document, which worker.js turns into a DedicatedWorkerGlobalScope. Workers
// share the page's event loop: their timers run with the page's
// (Page.frameContexts) and messages travel as tasks. worker.js serializes
// messages into realm-neutral records (plain objects, arrays, primitives and
// ArrayBuffers) that are copied between the runtimes here.

type workerState struct {
	policy   *responsePolicy // of the response with its script
	gl       glAgent         // its WebGL contexts
	id       int64
	page     *Page
	owner    *Context   // the realm that created the Worker object
	obj      *js.Object // the Worker object, in owner
	ctx      *Context   // the worker realm, once its script arrived
	url      *url.URL
	loaderID string
	module   bool
	name     string
	shared   bool          // a SharedWorker: inbox holds connections
	service  *swVersion    // a service worker's realm (serviceworker.go)
	owners   []sharedOwner // a SharedWorker's connected objects

	terminated bool  // terminate(), owner gone or close() took effect
	closing    bool  // close() has stopped incoming events
	ready      bool  // the script ran: messages to the worker flow
	inbox      []any // messages for the worker, oldest first
	outbox     []func()
}

type sharedOwner struct {
	ctx *Context
	obj *js.Object
}

// portBridge links two MessagePorts entangled across realms; ends[i] is the
// receiving side in one realm.
type portBridge struct {
	ends [2]struct {
		ctx     *Context
		fn      js.Value
		pending []any
		gone    bool // its realm was discarded
	}
}

// Workers and the ports between them run on their page's event loop.
// Keep the live set here, so a stopped worker cannot root a discarded
// document through a global registry or an owner's unload callback.
type pageWorkers struct {
	seq     int64
	list    []*workerState
	bridges map[int64]*portBridge
}

func (ws *workerState) register() {
	r := &ws.page.workers
	r.seq++
	ws.id = r.seq
	r.list = append(r.list, ws)
}

// workerContexts lists the live worker realms of the page.
func (p *Page) appendWorkerContexts(out []*Context) []*Context {
	for _, ws := range p.workers.list {
		if ws.ctx != nil && !ws.ctx.disposed {
			out = append(out, ws.ctx)
		}
	}
	return out
}

func (p *Page) workerByID(id int64) *workerState {
	for _, ws := range p.workers.list {
		if ws.id == id {
			return ws
		}
	}
	return nil
}

// dropWorkerClients disconnects the discarded realm. Termination can
// recursively stop other workers and remove them from the live list.
func (c *Context) dropWorkerClients() {
	r := &c.page.workers
	for _, ws := range slices.Clone(r.list) {
		if ws.shared {
			ws.dropOwner(c)
		} else if ws.owner == c && ws.service == nil {
			ws.terminate()
		}
	}
	for id, b := range r.bridges {
		for side := range b.ends {
			e := &b.ends[side]
			if e.ctx != c {
				continue
			}
			e.ctx, e.fn, e.pending = nil, js.Undefined, nil
			e.gone = true
			// Queued deliveries already hold b. A port still in
			// transit needs its ID until it can drain its queue.
			peer := &b.ends[1-side]
			if peer.ctx != nil || len(peer.pending) == 0 {
				delete(r.bridges, id)
			}
		}
	}
}

// terminate stops the worker: no further events reach either side.
func (ws *workerState) terminate() {
	if ws.terminated {
		return
	}
	ws.terminated = true
	r := &ws.page.workers
	if i := slices.Index(r.list, ws); i >= 0 {
		r.list = slices.Delete(r.list, i, i+1)
	}
	ws.inbox = nil
	ws.outbox = nil
	if ws.ctx != nil {
		ws.ctx.dispose()
	}
}

// ---------------------------------------------------------------------------
// Realm-neutral values

type neutralObj struct {
	keys []string
	vals []any
}

// exportNeutral copies a record tree built by worker.js out of its runtime.
// Primitives are runtime-independent goja values and are kept as is.
func exportNeutral(v js.Value) any {
	o, ok := asObj(v)
	if !ok {
		return v
	}
	if o.ClassName() == "Array" {
		n := int(toInt(jsGet(o, "length")))
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = exportNeutral(jsGet(o, strconv.Itoa(i)))
		}
		return out
	}
	if b, ok := arrayBufferBytes(o.Value()); ok {
		return append([]byte{}, b...)
	}
	keys := keysOf(o)
	out := &neutralObj{keys: keys, vals: make([]any, len(keys))}
	for i, k := range keys {
		out.vals[i] = exportNeutral(jsGet(o, k))
	}
	return out
}

// importNeutral builds a record tree in vm.
func importNeutral(vm *js.Realm, x any) js.Value {
	switch v := x.(type) {
	case nil:
		return js.Undefined
	case js.Value:
		return v
	case []any:
		items := make([]any, len(v))
		for i, e := range v {
			items[i] = importNeutral(vm, e)
		}
		return toValue(vm, items).Object().Value()
	case []byte:
		return vm.NewArrayBuffer(append([]byte{}, v...)).Value()
	case *neutralObj:
		o := vm.NewObject()
		for i, k := range v.keys {
			_ = o.Set(k, importNeutral(vm, v.vals[i]))
		}
		return o.Value()
	}
	return js.Undefined
}

// ---------------------------------------------------------------------------
// Natives

// installWorkerNatives adds the helpers worker.js uses, in every realm (any
// realm can create workers); N.isWorker marks a worker realm.
func (c *Context) installWorkerNatives(n *js.Object) {
	vm := c.realm()
	_ = n.Set("isWorker", js.Bool(c.worker != nil))

	// N.workerNew(obj, url, type, name, blob) -> id. blob is undefined
	// (fetch url), null (a revoked blob URL: load failure) or the
	// {bytes, type} of a blob URL resolved at construction.
	_ = n.Set("workerNew", newFn(vm, "workerNew", func(call *js.Call) (js.Value, error) {
		ws := c.newWorker(call, false)
		ws.begin(call.Arg(4))
		return js.Int(ws.id), nil
	}))
	// N.sharedWorkerConnect(obj, url, type, name, blob, port): connects a
	// SharedWorker object to the page's worker for (url, name), creating
	// it if needed; port is the serialized worker side of its port.
	_ = n.Set("sharedWorkerConnect", newFn(vm, "sharedWorkerConnect", func(call *js.Call) (js.Value, error) {
		obj, _ := asObj(call.Arg(0))
		u, name := call.String(1), call.String(3)
		var ws *workerState
		for _, x := range c.page.workers.list {
			if x.shared && !x.closing && x.url.String() == u && x.name == name && sameOrigin(x.owner, c) {
				ws = x
			}
		}
		fresh := ws == nil
		if fresh {
			ws = c.newWorker(call, true)
		}
		ws.owners = append(ws.owners, sharedOwner{c, obj})
		ws.inbox = append(ws.inbox, exportNeutral(call.Arg(5)))
		if fresh {
			ws.begin(call.Arg(4))
		} else if ws.ready {
			ws.post(ws.deliverOne)
		}
		return js.Undefined, nil
	}))
	_ = n.Set("workerPost", newFn(vm, "workerPost", func(call *js.Call) (js.Value, error) {
		ws := c.page.workerByID(toInt(call.Arg(0)))
		if ws == nil || ws.terminated || ws.closing {
			return js.Undefined, nil
		}
		ws.inbox = append(ws.inbox, exportNeutral(call.Arg(1)))
		if ws.ready {
			ws.post(ws.deliverOne)
		}
		return js.Undefined, nil
	}))
	_ = n.Set("workerTerminate", newFn(vm, "workerTerminate", func(call *js.Call) (js.Value, error) {
		if ws := c.page.workerByID(toInt(call.Arg(0))); ws != nil {
			ws.terminate()
		}
		return js.Undefined, nil
	}))

	// Ports entangled across realms (worker.js).
	_ = n.Set("portBridgeNew", newFn(vm, "portBridgeNew", func(*js.Call) (js.Value, error) {
		r := &c.page.workers
		if r.bridges == nil {
			r.bridges = make(map[int64]*portBridge)
		}
		r.seq++
		r.bridges[r.seq] = &portBridge{}
		return js.Int(r.seq), nil
	}))
	_ = n.Set("portBridgeAttach", newFn(vm, "portBridgeAttach", func(call *js.Call) (js.Value, error) {
		id := toInt(call.Arg(0))
		b := c.page.workers.bridges[id]
		side := int(toInt(call.Arg(1))) & 1
		if b == nil {
			return js.Undefined, nil
		}
		e := &b.ends[side]
		e.ctx, e.fn = c, call.Arg(2)
		for range e.pending {
			c.post(func() { b.deliverOne(side) })
		}
		if b.ends[1-side].gone {
			delete(c.page.workers.bridges, id)
		}
		return js.Undefined, nil
	}))
	_ = n.Set("portBridgeSend", newFn(vm, "portBridgeSend", func(call *js.Call) (js.Value, error) {
		b := c.page.workers.bridges[toInt(call.Arg(0))]
		if b == nil {
			return js.Undefined, nil
		}
		to := 1 - int(toInt(call.Arg(1)))&1
		e := &b.ends[to]
		if e.gone {
			return js.Undefined, nil
		}
		e.pending = append(e.pending, exportNeutral(call.Arg(2)))
		if e.ctx != nil {
			e.ctx.post(func() { b.deliverOne(to) })
		}
		return js.Undefined, nil
	}))

	ws := c.worker
	if ws == nil {
		return
	}
	_ = n.Set("workerInfo", newFn(vm, "workerInfo", func(*js.Call) (js.Value, error) {
		o := vm.NewObject()
		_ = o.Set("url", js.Str(c.url.String()))
		_ = o.Set("name", js.Str(ws.name))
		_ = o.Set("type", js.Str(map[bool]string{true: "module", false: "classic"}[ws.module]))
		_ = o.Set("shared", js.Bool(ws.shared))
		_ = o.Set("service", js.Bool(ws.service != nil))
		_ = o.Set("origin", js.Str(c.origin()))
		return o.Value(), nil
	}))
	_ = n.Set("setWorkerLocation", newFn(vm, "setWorkerLocation", func(call *js.Call) (js.Value, error) {
		if o, ok := asObj(call.Arg(0)); ok {
			c.location = o
		}
		return js.Undefined, nil
	}))
	_ = n.Set("defineHandlerProps", newFn(vm, "defineHandlerProps", func(call *js.Call) (js.Value, error) {
		proto, _ := asObj(call.Arg(0))
		var names []string
		_ = exportTo(call.Arg(1), &names)
		if proto != nil {
			c.defineHandlerProps(proto, names)
		}
		return js.Undefined, nil
	}))
	// N.workerGlobalPost(data): self.postMessage.
	_ = n.Set("workerGlobalPost", newFn(vm, "workerGlobalPost", func(call *js.Call) (js.Value, error) {
		if ws.terminated {
			return js.Undefined, nil
		}
		data := exportNeutral(call.Arg(0))
		ws.toOwner(func() {
			o := ws.owner
			if fn, ok := assertFunction(jsGet(o.native(), "workerMessage")); ok {
				_, _ = o.Call(fn, js.Undefined, ws.obj.Value(), importNeutral(o.realm(), data))
			}
		})
		return js.Undefined, nil
	}))
	// N.workerClose(): self.close() takes effect once the current task ends.
	_ = n.Set("workerClose", newFn(vm, "workerClose", func(*js.Call) (js.Value, error) {
		if ws.closing {
			return js.Undefined, nil
		}
		ws.closing = true
		ws.inbox = nil
		ws.ready = false
		c.timers = nil // closing: no more tasks run here
		c.timerMap = map[int]*jsTimer{}
		// The current task may still post messages or report an error.
		// Drain those on the owner's lane before dropping the worker.
		c.post(func() { ws.owner.post(ws.terminate) })
		return js.Undefined, nil
	}))
	// N.importScriptFetch(url) -> text, response URL and import base.
	_ = n.Set("importScriptFetch", newFn(vm, "importScriptFetch", func(call *js.Call) (js.Value, error) {
		raw := call.String(0)
		u, err := url.Parse(raw)
		if err == nil {
			res, err2 := c.page.doRequest(context.Background(), resourceRequest{url: u, typ: "Script", loaderID: c.loaderID,
				referrer: c.referrerTo(u), dest: "script", mode: "no-cors", initiator: c.url, headers: http.Header{"Accept": {"*/*"}}, client: c})
			if err2 == nil && res.status < 400 {
				result := vm.NewObject()
				_ = result.Set("text", js.Str(string(res.body)))
				_ = result.Set("url", js.Str(res.url.String()))
				if responseCrossOrigin(c.origin(), res) {
					_ = result.Set("base", js.Str("about:blank"))
				}
				return result.Value(), nil
			}
		}
		return js.Undefined, js.DOMException("NetworkError", "Failed to execute 'importScripts' on 'WorkerGlobalScope': The script at '"+raw+"' failed to load.")
	}))
	// N.workerRunScript(src, url): runs a classic script in the global
	// scope; its exceptions propagate to the caller.
	_ = n.Set("workerRunScript", newFn(vm, "workerRunScript", func(call *js.Call) (js.Value, error) {
		return vm.RunScriptWithBase(call.String(1), call.String(0), call.String(2), 0, 0, nil)
	}))

}

// ---------------------------------------------------------------------------
// Lifecycle

// newWorker registers a worker created by c from the arguments
// (obj, url, type, name) of N.workerNew or N.sharedWorkerConnect.
func (c *Context) newWorker(call *js.Call, shared bool) *workerState {
	obj, _ := asObj(call.Arg(0))
	u, err := url.Parse(call.String(1))
	if obj == nil || err != nil {
		c.throwType("Failed to construct 'Worker': invalid arguments.")
	}
	ws := &workerState{page: c.page, owner: c, obj: obj, url: u, loaderID: newLoaderID(),
		module: call.String(2) == "module", name: call.String(3), shared: shared}
	ws.register()
	return ws
}

// post queues a task of the worker's.
func (ws *workerState) post(fn func()) { ws.page.tasks.push(laneAside, fn) }

// begin loads the worker's script: blob is undefined (fetch the URL), null
// (a revoked blob URL: load failure) or the {bytes, type} of a blob URL
// resolved at construction.
func (ws *workerState) begin(blob js.Value) {
	switch {
	case blob.IsNull():
		ws.owner.post(ws.loadFailed)
	case !blob.IsUndefined() && !ws.allowed(ws.url):
		ws.owner.post(ws.loadFailed)
	case !blob.IsUndefined():
		src := ""
		if o, ok := asObj(blob); ok {
			if b, ok := exportNeutral(jsGet(o, "bytes")).([]byte); ok {
				src = string(b)
			}
		}
		ws.post(func() { ws.start(src, ws.url) })
	default:
		ws.fetch()
	}
}

// allowed reports whether the policy of the owner allows a worker of the
// blob: or data: URL u. (fetch asks about the others.)
func (ws *workerState) allowed(u *url.URL) bool {
	return ws.owner.cspAllows(cspSubject{directive: "worker-src"}, u, true)
}

// dropOwner forgets a discarded realm using a shared worker; the worker
// ends with its last owner.
func (ws *workerState) dropOwner(c *Context) {
	kept := ws.owners[:0]
	for _, o := range ws.owners {
		if o.ctx != c {
			kept = append(kept, o)
		}
	}
	clear(ws.owners[len(kept):])
	ws.owners = kept
	if len(kept) == 0 {
		ws.terminate()
	} else if ws.owner == c {
		ws.owner, ws.obj = kept[0].ctx, kept[0].obj
	}
}

// fetch fetches the worker's script.
func (ws *workerState) fetch() {
	p := ws.page
	requests := p.requestStarted()
	referrer, docURL := ws.owner.url.String(), ws.owner.siteURL()
	u, site, owner := ws.url, &ws.owner.cookies, ws.owner
	go func() {
		defer p.post(requests.finished)
		dest := "worker"
		if ws.shared {
			dest = "sharedworker"
		}
		res, err := p.doRequest(context.Background(), resourceRequest{url: u, typ: "Script", loaderID: ws.loaderID, referrer: referrer,
			dest: dest, mode: "same-origin", initiator: docURL, site: site, headers: http.Header{"Accept": {"*/*"}}, owner: owner})
		p.post(func() {
			if err != nil || res.status < 200 || res.status >= 300 {
				ws.loadFailed()
				return
			}
			ws.policy = parseResponsePolicy(res.url, res.headers)
			ws.start(string(res.body), res.url)
		})
	}()
}

// loadFailed fires a plain error event at the Worker object.
func (ws *workerState) loadFailed() {
	if ws.terminated || ws.owner.disposed {
		return
	}
	if ws.shared {
		for _, o := range ws.owners {
			if !o.ctx.disposed {
				o.ctx.dispatchSimple(o.obj.Value(), "error", false, true)
			}
		}
	} else {
		ws.owner.dispatchSimple(ws.obj.Value(), "error", false, true)
	}
	ws.terminate()
}

// start creates the worker realm and runs the worker's script.
func (ws *workerState) start(src string, u *url.URL) {
	if ws.terminated || ws.owner.disposed {
		return
	}
	c := newContext(ws.page, u, []byte("<!DOCTYPE html><html><head></head><body></body></html>"), "text/html", ws.loaderID)
	c.parseWhole()
	c.worker = ws
	c.lane.set(laneAside)
	c.isolated = ws.owner.isolated // a worker shares its owner's agent cluster
	ws.ctx = c
	if u.Scheme == "blob" { // a blob URL worker has its creator's origin
		c.fx().origin = ws.owner.origin()
		c.fx().originKey = ws.owner.originKey()
	}
	var from *securityPolicy
	if inheritsPolicy(u) {
		from = ws.owner.policy()
	}
	c.setPolicy(ws.policy, from, nil) // security_policy.go
	c.joinSite(nil, ws.owner)
	c.install() // worker.js reshapes the global for a worker realm
	if ws.module {
		ws.runModule(src, u, func(err error) {
			if ws.terminated {
				return
			}
			if err != nil {
				// A failed dependency fetch prevents startup. An exception
				// during evaluation is reported in the worker itself, where
				// earlier modules may already have installed an error handler.
				var ex *js.Exception
				if !errors.As(err, &ex) {
					ws.owner.post(ws.loadFailed)
					return
				}
				c.reportException(err)
			}
			ws.scriptRan()
		})
		return
	}
	_, _ = c.runScriptSource(src, u.String())
	ws.scriptRan()
}

// runModule uses the same parsed graph as document scripts. The parser
// supplies the import attributes before we start each request. A worker
// must be ready to receive messages only once the graph has evaluated.
func (ws *workerState) runModule(src string, u *url.URL, done func(error)) {
	c := ws.ctx
	_, err := c.guard(func() (js.Value, error) {
		c.realm().LoadModule(u.String(), src, func(_ *js.Object, err error) {
			done(err)
		})
		return js.Undefined, nil
	})
	if err != nil {
		done(err)
	}
}

// scriptRan enables the worker's message port: queued messages follow.
func (ws *workerState) scriptRan() {
	if ws.terminated || ws.closing || ws.ready {
		return
	}
	ws.ready = true
	for range ws.inbox {
		ws.post(ws.deliverOne)
	}
}

// deliverOne delivers the oldest message for the worker.
func (ws *workerState) deliverOne() {
	if ws.terminated || len(ws.inbox) == 0 || ws.ctx == nil || ws.ctx.disposed {
		return
	}
	data := ws.inbox[0]
	ws.inbox[0] = nil
	ws.inbox = ws.inbox[1:]
	c := ws.ctx
	deliver := "globalMessage"
	if ws.shared {
		deliver = "globalConnect"
	}
	if fn, ok := assertFunction(jsGet(c.native(), deliver)); ok {
		_, _ = c.Call(fn, js.Undefined, importNeutral(c.realm(), data))
	}
}

// toOwner queues f as a task of the owner, in order.
func (ws *workerState) toOwner(f func()) {
	ws.outbox = append(ws.outbox, f)
	ws.owner.post(func() {
		if ws.terminated || len(ws.outbox) == 0 || ws.owner.disposed {
			return
		}
		f := ws.outbox[0]
		ws.outbox[0] = nil
		ws.outbox = ws.outbox[1:]
		f()
	})
}

// uncaughtError forwards an exception not handled in the worker to the
// Worker object, as a cancelable ErrorEvent (its error is null).
func (ws *workerState) uncaughtError(msg, file string, line, col int) {
	if ws.terminated || ws.shared || ws.service != nil {
		return
	}
	ws.toOwner(func() {
		o := ws.owner
		ev := o.newEventObject("ErrorEvent", "error", false, true)
		o.setEventField(ev, "message", "Uncaught "+msg)
		o.setEventField(ev, "filename", file)
		o.setEventField(ev, "lineno", line)
		o.setEventField(ev, "colno", col)
		o.setEventField(ev, "error", js.Null)
		if o.dispatch(ws.obj, ev) && !o.disposed {
			// An uncanceled event also reaches the owner's global. The
			// original exception object never crosses worker boundaries.
			o.dispatchErrorEventAt(msg, js.Null, file, line, col)
		}
	})
}

// deliverOne delivers the oldest message waiting at side i of the bridge.
func (b *portBridge) deliverOne(i int) {
	e := &b.ends[i]
	if len(e.pending) == 0 || e.ctx == nil {
		return
	}
	data := e.pending[0]
	e.pending[0] = nil
	e.pending = e.pending[1:]
	c := e.ctx
	if c.disposed {
		return
	}
	if fn, ok := assertFunction(e.fn); ok {
		_, _ = c.Call(fn, js.Undefined, importNeutral(c.realm(), data))
	}
}
