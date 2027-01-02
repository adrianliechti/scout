package browser

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Web workers (HTML "Web workers"). Each runs its script in a realm of its
// own: a Context with an empty document, which worker.js turns into a
// DedicatedWorkerGlobalScope or a SharedWorkerGlobalScope. It lives on an
// event loop and in a runtime of its own (worker_page.go), and messages
// travel as tasks. One of plain data is taken apart and put together again
// (js.Packed). worker.js serializes others into records of plain objects,
// arrays, primitives and ArrayBuffers, which are copied here.

// A workerState is a worker. Its owners' loops read the first fields, which
// stay as they are. The last are its own loop's.
type workerState struct {
	page     *Page // the worker's own, or a service worker's host
	url      *url.URL
	loaderID string
	workerOptions
	shared  bool       // a SharedWorker: inbox holds connections
	service *swVersion // a service worker's realm (serviceworker.go)
	owner   workerOwner

	// outside is the realm that started it, until its first module's imports
	// are there, which are requests of that one (modules.go)
	outside *Context

	clients []*workerClient // the objects that stand for it; the group's lock guards them
	rest    *time.Timer     // without any, when it ends (extended); so is this
	closing atomic.Bool     // close() has stopped incoming events
	stopped atomic.Bool     // no script of it runs any more (stop)
	done    chan struct{}   // closed when its loop has ended

	ctx    *Context        // the realm, once its script arrived
	policy *responsePolicy // of the response with its script
	gl     glAgent         // its WebGL contexts
	ready  bool            // the script ran: messages to the worker flow
	inbox  []any           // messages for the worker, oldest first
}

// workerOptions are those of the Worker and SharedWorker constructors.
type workerOptions struct {
	name   string
	module bool
	// whether the requests for a module worker's script and its imports have
	// cookies: omit, same-origin or include
	credentials string
	extended    bool // a shared worker that outlives its objects for a while (extendedLife)
}

// A workerOwner is what a worker has from the realm that started it.
type workerOwner struct {
	origin, originKey, storageKey string
	referrer                      string // its referrer policy
	policy                        *securityPolicy
	cookies                       cookieSite
	hints                         hintDocument
	isolated                      bool
	cluster                       agentCluster // of a dedicated worker
}

// A workerClient is a Worker or SharedWorker object, on the loop of the realm
// that has it.
type workerClient struct {
	id   int64
	ws   *workerState
	ctx  *Context
	obj  *js.Object
	left bool // terminated, or the realm is gone: it hears nothing more
}

// workerClients are those of a loop that have not left.
type workerClients struct {
	seq  int64
	byID map[int64]*workerClient
}

// appendWorkerContexts appends the live worker realm of the page.
func (p *Page) appendWorkerContexts(out []*Context) []*Context {
	if ws := p.worker; ws != nil && ws.ctx != nil && !ws.ctx.disposed {
		out = append(out, ws.ctx)
	}
	return out
}

// post queues f as a task of the object's realm, which an object that has
// left doesn't see. Any goroutine may call it.
func (cl *workerClient) post(f func()) {
	cl.ctx.post(func() {
		if !cl.left && !cl.ctx.disposed {
			f()
		}
	})
}

// leave lets go of the worker.
func (cl *workerClient) leave() {
	if cl.left {
		return
	}
	cl.left = true
	delete(cl.ctx.page.clients.byID, cl.id)
	cl.ctx.page.group().leave(cl.ws, func(x *workerClient) bool { return x == cl })
}

// each calls f with the worker's objects. Any goroutine may call it.
func (ws *workerState) each(f func(cl *workerClient)) {
	g := ws.page.group()
	g.mu.Lock()
	list := ws.clients
	g.mu.Unlock()
	for _, cl := range list {
		f(cl)
	}
}

// dropWorkerClients disconnects the discarded realm from its workers and
// ports.
func (c *Context) dropWorkerClients() {
	for _, cl := range c.page.clients.byID {
		if cl.ctx == c {
			cl.leave()
		}
	}
	c.page.group().dropPorts(func(d *Context) bool { return d == c })
}

// ---------------------------------------------------------------------------
// Realm-neutral values

type neutralObj struct {
	keys []string
	vals []any
}

// exportNeutral copies a record tree built by worker.js out of its realm, for
// any other.
func (c *Context) exportNeutral(v js.Value) any {
	o, ok := asObj(v)
	if !ok {
		return v.Detached()
	}
	switch h := cvHost(v).(type) {
	case *cvSurface:
		return h.move() // canvas_screen.go
	case *vfFrame:
		// Planes are immutable. Each loop has its own drawing cache.
		return vfFrame{f: h.f, w: h.w, h: h.h, planes: h.planes, color: h.color}
	}
	if o.ClassName() == "Array" {
		n := int(toInt(jsGet(o, "length")))
		out := make([]any, n)
		for i := 0; i < n; i++ {
			out[i] = c.exportNeutral(jsGet(o, strconv.Itoa(i)))
		}
		return out
	}
	if o.IsSharedArrayBuffer() {
		m, _ := c.realm().Pack(v, nil, true)
		return &sharedMessage{from: c.cluster(), m: m, part: true} // shared_memory.go
	}
	if b, ok := arrayBufferBytes(o.Value()); ok {
		return append([]byte{}, b...)
	}
	keys := keysOf(o)
	out := &neutralObj{keys: keys, vals: make([]any, len(keys))}
	for i, k := range keys {
		out.vals[i] = c.exportNeutral(jsGet(o, k))
	}
	return out
}

// importNeutral builds a record tree in c's realm. Of plain data it makes
// what decode of worker.js does.
func importNeutral(c *Context, x any) js.Value {
	vm := c.realm()
	switch v := x.(type) {
	case nil:
		return js.Undefined
	case js.Value:
		return v
	case []any:
		items := make([]any, len(v))
		for i, e := range v {
			items[i] = importNeutral(c, e)
		}
		return toValue(vm, items).Object().Value()
	case []byte:
		return vm.NewArrayBuffer(append([]byte{}, v...)).Value()
	case *cvMoved:
		return c.cvHandle(v.arrive(c))
	case vfFrame:
		return c.cvHandle(&v)
	case *sharedMessage:
		value, ok := v.open(c)
		if v.part {
			return value
		}
		if !ok { // decode finds a part that can't be deserialized
			return importNeutral(c, &neutralObj{keys: []string{"root", "objs", "ports"}, vals: []any{
				&neutralObj{keys: []string{"r"}, vals: []any{js.Int(0)}}, []any{[]any{js.Str("Z"), nil}}, []any{}}})
		}
		return plainMessage(vm, value)
	case *js.Packed:
		value, _ := v.Unpack(vm)
		return plainMessage(vm, value)
	case *neutralObj:
		o := vm.NewObject()
		for i, k := range v.keys {
			_ = o.Set(k, importNeutral(c, v.vals[i]))
		}
		return o.Value()
	}
	return js.Undefined
}

// plainMessage is what decode returns for a message without ports.
func plainMessage(vm *js.Realm, value js.Value) js.Value {
	o := vm.NewObject()
	_ = o.Set("value", value)
	_ = o.Set("ports", vm.NewArray().Value())
	return o.Value()
}

// ---------------------------------------------------------------------------
// Natives

// installWorkerNatives adds the helpers worker.js uses, in every realm (any
// realm can create workers); N.isWorker marks a worker realm.
func (c *Context) installWorkerNatives(n *js.Object) {
	vm := c.realm()
	_ = n.Set("isWorker", js.Bool(c.worker != nil))

	// N.workerURL(s) parses a URL as the document does, as N.parseURL.
	_ = n.Set("workerURL", newFn(vm, "workerURL", func(call *js.Call) (js.Value, error) {
		if u := c.parseURLW(call.String(0)); u != nil {
			return u.record(vm).Value(), nil
		}
		return js.Null, nil
	}))
	// N.workerNew(obj, url, type, name, credentials) -> id.
	_ = n.Set("workerNew", newFn(vm, "workerNew", func(call *js.Call) (js.Value, error) {
		return js.Int(c.joinWorker(call, false).id), nil
	}))
	// N.sharedWorkerConnect(obj, url, type, name, credentials, extended, port)
	// connects a SharedWorker object to the worker for (url, name), creating
	// it if needed; port is the serialized worker side of its port.
	_ = n.Set("sharedWorkerConnect", newFn(vm, "sharedWorkerConnect", func(call *js.Call) (js.Value, error) {
		if cl := c.joinWorker(call, true); cl != nil {
			cl.ws.send(c.exportNeutral(call.Arg(6)))
		}
		return js.Undefined, nil
	}))
	// live returns the worker of an id, nil if it takes no messages.
	live := func(id js.Value) *workerState {
		if cl := c.page.clients.byID[toInt(id)]; cl != nil && !cl.ws.closing.Load() {
			return cl.ws
		}
		return nil
	}
	_ = n.Set("workerPost", newFn(vm, "workerPost", func(call *js.Call) (js.Value, error) {
		if ws := live(call.Arg(0)); ws != nil {
			ws.send(c.exportNeutral(call.Arg(1)))
		}
		return js.Undefined, nil
	}))
	// N.workerPostPlain(id, message, transfer) posts a message of plain data
	// and returns true, or false if workerPost has to.
	_ = n.Set("workerPostPlain", newFn(vm, "workerPostPlain", func(call *js.Call) (js.Value, error) {
		ws := live(call.Arg(0))
		if ws == nil {
			return js.False, nil
		}
		m, ok := c.packMessage(call.Arg(1), call.Arg(2))
		if ok {
			ws.send(m)
		}
		return js.Bool(ok), nil
	}))
	_ = n.Set("workerTerminate", newFn(vm, "workerTerminate", func(call *js.Call) (js.Value, error) {
		if cl := c.page.clients.byID[toInt(call.Arg(0))]; cl != nil {
			cl.leave()
		}
		return js.Undefined, nil
	}))
	c.installPortNatives(n) // ports.go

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
		ws.postOwner(c.exportNeutral(call.Arg(0)))
		return js.Undefined, nil
	}))
	// N.workerGlobalPlain(message, transfer) is workerPostPlain for
	// self.postMessage.
	_ = n.Set("workerGlobalPlain", newFn(vm, "workerGlobalPlain", func(call *js.Call) (js.Value, error) {
		m, ok := c.packMessage(call.Arg(0), call.Arg(1))
		if ok {
			ws.postOwner(m)
		}
		return js.Bool(ok), nil
	}))
	// N.workerClose(): self.close() takes effect once the current task ends.
	_ = n.Set("workerClose", newFn(vm, "workerClose", func(*js.Call) (js.Value, error) {
		if ws.closing.Swap(true) {
			return js.Undefined, nil
		}
		ws.inbox, ws.ready = nil, false
		c.timers = nil // closing: no more tasks run here
		c.timerMap = map[int]*jsTimer{}
		// The current task may still post messages or report an error,
		// which its owners hear before they let go of it.
		c.post(func() {
			ws.each(func(cl *workerClient) { cl.post(cl.leave) })
			ws.stop()
		})
		return js.Undefined, nil
	}))
	// N.importScript(url) -> a function that fetches the script and runs it
	// in the global scope. What a blob URL means is found out now: a script
	// before it may revoke it.
	_ = n.Set("importScript", newFn(vm, "importScript", func(call *js.Call) (js.Value, error) {
		u, err := url.Parse(call.String(0))
		if err != nil {
			return js.Undefined, importFailed(call.String(0))
		}
		req := resourceRequest{url: u, typ: "Script", loaderID: c.loaderID,
			referrer: c.referrerTo(u), dest: "script", mode: "no-cors", initiator: c.url, headers: http.Header{"Accept": {"*/*"}}, client: c}
		c.bindBlob(&req)
		return newFn(vm, "", func(*js.Call) (js.Value, error) { return js.Undefined, c.importScript(req) }), nil
	}))
}

// importFailed is the error of importScripts for a script that it doesn't get,
// or for what one of another origin throws.
func importFailed(u string) error {
	return js.DOMException("NetworkError", "Failed to execute 'importScripts' on 'WorkerGlobalScope': The script at '"+u+"' failed to load.")
}

// importScript fetches a script for importScripts and runs it. Its exceptions
// are the caller's.
func (c *Context) importScript(req resourceRequest) error {
	failed := importFailed(req.url.String())
	res, err := c.page.doRequest(c.page.lifetime, req)
	if err != nil || res.status < 200 || res.status >= 300 {
		return failed
	}
	muted, err := c.page.elementResponse(res, nil, c.origin())
	if err != nil || muted && orbBlocks(extractedMIME(res.headers), res.body) {
		return failed
	}
	// Unlike a worker's own script, this one has to be JavaScript wherever it
	// is from. Only a Blob made without a type is let through: pages have
	// those, and Chrome asks no blob URL for one.
	m := extractedMIME(res.headers)
	if !jsMIMEEssence(m) && (req.url.Scheme != "blob" || res.headers.Get("Content-Type") != "") {
		c.consoleError("Refused to execute script from '" + req.url.String() + "' because its MIME type ('" + m + "') is not executable.")
		return failed
	}
	base := ""
	if muted {
		base = "about:blank"
	}
	_, err = c.realm().RunScriptWithBase(res.url.String(), encUTF8Decode(res.body), base, 0, 0, nil)
	var ex *js.Exception
	if muted && errors.As(err, &ex) {
		return failed // (what a script of another origin throws is its own business)
	}
	return err
}

// ---------------------------------------------------------------------------
// Lifecycle

// joinWorker makes the worker object of the arguments (obj, url, type, name,
// credentials, extended) of N.workerNew or N.sharedWorkerConnect, and starts a
// worker for it: if it is a SharedWorker, only if there is none of the name,
// URL and storage key yet, in this or another tab. If that one has other
// options, the object hears of an error and joinWorker returns nil.
func (c *Context) joinWorker(call *js.Call, shared bool) *workerClient {
	obj, _ := asObj(call.Arg(0))
	u, err := url.Parse(call.String(1))
	if obj == nil || err != nil {
		c.throwType("Failed to construct 'Worker': invalid arguments.")
	}
	own := &c.page.clients
	own.seq++
	cl := &workerClient{id: own.seq, ctx: c, obj: obj}
	o := workerOptions{module: call.String(2) == "module", name: call.String(3), credentials: call.String(4), extended: shared && call.Arg(5).Truthy()}
	key, storage := c.originKey(), c.storageKey()
	g := c.page.group()
	g.mu.Lock()
	for _, ws := range g.list {
		if shared && ws.shared && !ws.closing.Load() && ws.url.String() == u.String() && ws.name == o.name &&
			ws.owner.originKey == key && ws.owner.storageKey == storage && ws.page.tab().sharesWorkers(c.page.tab()) {
			cl.ws = ws
		}
	}
	fresh := cl.ws == nil
	if !fresh && cl.ws.workerOptions != o {
		g.mu.Unlock()
		c.consoleError("Failed to construct 'SharedWorker': the worker of this URL and name has another type or lifetime, or other credentials.")
		c.post(func() {
			if !c.disposed {
				c.dispatchSimple(obj.Value(), "error", false, true)
			}
		})
		return nil
	}
	if fresh {
		cl.ws = &workerState{page: c.page.newWorkerPage(), url: u, loaderID: newLoaderID(), workerOptions: o, shared: shared, outside: c,
			owner: workerOwner{origin: c.origin(), originKey: key, storageKey: storage, referrer: c.referrerPolicy(), policy: c.policy(),
				cookies: c.cookies, hints: c.hintDocument(), isolated: c.isolated},
			done: make(chan struct{})}
		if !shared {
			cl.ws.owner.cluster = c.cluster()
		}
		cl.ws.page.worker = cl.ws
		g.list = append(g.list, cl.ws)
	}
	g.join(cl.ws, cl)
	g.mu.Unlock()
	if own.byID == nil {
		own.byID = map[int64]*workerClient{}
	}
	own.byID[cl.id] = cl
	if fresh {
		cl.ws.run()
		cl.ws.begin(c)
	}
	return cl
}

// begin gets the script for c, which starts the worker. Resolve a blob URL
// before returning to the caller. A later revoke cannot cancel the worker,
// and no JavaScript ArrayBuffer is needed.
func (ws *workerState) begin(c *Context) {
	if ws.url.Scheme != "blob" {
		ws.fetch(c)
		return
	}
	entry, ok := c.localBlob(ws.url.String())
	if !ok || !c.cspAllows(cspSubject{directive: "worker-src"}, ws.url, true) || ws.module && !isJavaScriptMIME(entry.typ) {
		ws.loadFailed()
		return
	}
	ws.page.post(func() { ws.start(encUTF8Decode(entry.data), ws.url) })
}

// fetch fetches the worker's script, as a request of c's document.
func (ws *workerState) fetch(c *Context) {
	p, owner := ws.page, c.page
	requests := owner.requestStarted()
	r := resourceRequest{url: ws.url, typ: "Script", loaderID: ws.loaderID, origin: c.origin(), referrer: c.referrerTo(ws.url), referrerPolicy: c.referrerPolicy(),
		dest: ws.dest(), mode: "same-origin", initiator: c.siteURL(), site: &ws.owner.cookies, headers: http.Header{"Accept": {"*/*"}}, owner: c,
		noCookie: ws.module && ws.credentials == "omit"}
	go func() {
		defer owner.post(requests.finished)
		res, err := p.doRequest(p.lifetime, r)
		p.post(func() {
			if err != nil || res.status < 200 || res.status >= 300 {
				ws.loadFailed()
				return
			}
			if why := ws.scriptRefused(res); why != "" {
				ws.refuse(why)
				return
			}
			ws.policy = parseResponsePolicy(res.url, res.headers)
			if ws.shared {
				_, coep := isolationHeaders(res.headers)
				ws.owner.isolated = coep && potentiallyTrustworthy(res.url)
			}
			ws.start(encUTF8Decode(res.body), res.url)
		})
	}()
}

// scriptRefused returns why the response is no script for the worker, or "".
// Servers send those of classic workers with all sorts of types. The standard
// wants a JavaScript one, but Chrome, which pages are made for, takes what it
// takes for a script element: text/plain, but no image.
func (ws *workerState) scriptRefused(res *resourceResponse) string {
	if ws.module {
		if m := extractedMIME(res.headers); !jsMIMEEssence(m) {
			return "Refused to execute the script of a worker from '" + res.url.String() + "' because its MIME type ('" + m + "') is not executable."
		}
		return ""
	}
	if !httpScheme(res.url.Scheme) {
		return "" // (a data URL: no server says what it is)
	}
	return scriptResponseBlocked(res.headers, res.body, false)
}

// dest is the destination of a request for its script.
func (ws *workerState) dest() string {
	if ws.shared {
		return "sharedworker"
	}
	return "worker"
}

// refuse is loadFailed for a reason that the console of the realms with its
// objects has.
func (ws *workerState) refuse(why string) {
	ws.each(func(cl *workerClient) { cl.post(func() { cl.ctx.consoleError(why) }) })
	ws.loadFailed()
}

// loadFailed fires a plain error event at the objects of a worker that can't
// run, and ends it. Any goroutine may call it.
func (ws *workerState) loadFailed() {
	g := ws.page.group()
	g.mu.Lock()
	ws.closing.Store(true) // (an object that comes now starts another worker)
	alone := len(ws.clients) == 0
	g.mu.Unlock()
	if alone {
		ws.stop()
		return
	}
	ws.each(func(cl *workerClient) {
		cl.post(func() {
			cl.ctx.dispatchSimple(cl.obj.Value(), "error", false, true)
			cl.leave()
		})
	})
}

// start creates the worker realm and runs the worker's script.
func (ws *workerState) start(src string, u *url.URL) {
	if ws.stopped.Load() {
		return
	}
	c := newContext(ws.page, u, []byte("<!DOCTYPE html><html><head></head><body></body></html>"), "text/html", ws.loaderID)
	c.parseWhole()
	c.worker = ws
	c.isolatedGroup = ws.owner.isolated
	c.isolated = ws.owner.isolated && u.Scheme != "data" // (a dedicated worker shares its owner's agent cluster)
	ws.page.jsRuntime().SetCanBlock(true)
	c.hintDoc = &ws.owner.hints
	ws.ctx = c
	if u.Scheme == "blob" { // a blob URL worker has its creator's origin
		c.fx().origin = ws.owner.origin
		c.fx().originKey = ws.owner.originKey
	}
	var from *securityPolicy
	if inheritsPolicy(u) {
		from = ws.owner.policy
	}
	c.setPolicy(ws.policy, from, nil) // security_policy.go
	c.joinSite(nil, &ws.owner.cookies)
	c.install() // worker.js reshapes the global for a worker realm
	if ws.module {
		c.setImportOptions(u.String(), scriptOptions{credentials: ws.credentials == "include", omit: ws.credentials == "omit"})
		ws.runModule(src, u, func(err error) {
			if c.disposed {
				return
			}
			var ex *js.Exception
			if errors.As(err, &ex) {
				ws.notRun(ex)
				return
			}
			ws.loadFailed()
		}, func(err error) {
			if c.disposed {
				return
			}
			// An exception during evaluation is reported in the worker itself,
			// where earlier modules may already have installed an error
			// handler.
			if err != nil {
				c.reportException(err)
			}
			ws.scriptRan()
		})
		return
	}
	ws.outside = nil
	_, err := c.guard(func() (js.Value, error) { return c.realm().RunScript(u.String(), src) })
	var ex *js.Exception
	if ws.shared && errors.As(err, &ex) && ex.NotRun() {
		ws.notRun(ex)
		return
	}
	if err != nil {
		c.reportException(err)
	}
	ws.scriptRan()
}

// notRun ends a worker whose script does not compile. Its objects get a plain
// event: no script ran in it that could hear of the error, which the console
// has. (The object of a classic dedicated worker gets the message instead, as
// in Chrome: see start.)
func (ws *workerState) notRun(ex *js.Exception) {
	msg, _, _ := strings.Cut(ex.Error(), "\n")
	ws.ctx.page.emit(ExceptionEvent{Context: ws.ctx, Message: msg, Stack: ex.String(), URL: ws.ctx.url.String(), Value: ex.Value()})
	ws.loadFailed()
}

// runModule uses the same parsed graph as document scripts. The parser
// supplies the import attributes before we start each request. A worker
// must be ready to receive messages only once the graph has evaluated.
//
// failed is called for an import that isn't there, a module that doesn't
// compile, or an import of a name that it doesn't export: nothing runs then.
// Else ran is, with what the modules threw.
func (ws *workerState) runModule(src string, u *url.URL, failed, ran func(error)) {
	c := ws.ctx
	_, err := c.guard(func() (js.Value, error) {
		c.realm().FetchModuleGraph(js.ModuleSource{Name: u.String(), Source: src}, func(g *js.ModuleGraph, err error) {
			ws.outside = nil
			if err == nil {
				err = g.Link()
			}
			if err != nil {
				failed(err)
				return
			}
			g.Evaluate(func(_ *js.Object, err error) { ran(err) })
		})
		return js.Undefined, nil
	})
	if err != nil {
		failed(err)
	}
}

// scriptRan enables the worker's message port: queued messages follow.
func (ws *workerState) scriptRan() {
	if ws.closing.Load() || ws.ready {
		return
	}
	ws.ready = true
	for range ws.inbox {
		ws.page.post(ws.deliverOne)
	}
}

// send queues a message for the worker: see importNeutral. Any goroutine may
// call it.
func (ws *workerState) send(data any) {
	ws.page.post(func() {
		if ws.closing.Load() {
			return
		}
		ws.inbox = append(ws.inbox, data)
		if ws.ready {
			ws.deliverOne()
		}
	})
}

// deliverOne delivers the oldest message for the worker.
func (ws *workerState) deliverOne() {
	if len(ws.inbox) == 0 || ws.ctx == nil || ws.ctx.disposed {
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
		_, _ = c.Call(fn, js.Undefined, importNeutral(c, data))
	}
}

// postOwner sends the Worker object a message: see importNeutral.
func (ws *workerState) postOwner(data any) {
	ws.each(func(cl *workerClient) {
		cl.post(func() {
			if fn, ok := assertFunction(jsGet(cl.ctx.native(), "workerMessage")); ok {
				_, _ = cl.ctx.Call(fn, js.Undefined, cl.obj.Value(), importNeutral(cl.ctx, data))
			}
		})
	})
}

// uncaughtError forwards an exception not handled in the worker to the
// Worker object, as a cancelable ErrorEvent (its error is null).
func (ws *workerState) uncaughtError(msg, file string, line, col int) {
	if ws.shared || ws.service != nil {
		return
	}
	ws.each(func(cl *workerClient) {
		cl.post(func() {
			o := cl.ctx
			ev := o.newEventObject("ErrorEvent", "error", false, true)
			o.setEventField(ev, "message", "Uncaught "+msg)
			o.setEventField(ev, "filename", file)
			o.setEventField(ev, "lineno", line)
			o.setEventField(ev, "colno", col)
			o.setEventField(ev, "error", js.Null)
			if o.dispatch(cl.obj, ev) && !o.disposed {
				// An uncanceled event also reaches the owner's global. The
				// original exception object never crosses worker boundaries.
				o.dispatchErrorEventAt(msg, js.Null, file, line, col)
			}
		})
	})
}
