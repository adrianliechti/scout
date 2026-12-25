package browser

import (
	"bytes"
	"context"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Service workers (Service Workers spec, as Chrome ships them). A
// registration belongs to a storage key and a scope. Each version of its
// worker runs in a realm of its own on a hidden page of the browser (its
// own event loop), so it outlives the documents it serves and the
// browser's pages share it. The documents it controls send their
// navigations and requests through its fetch event first. Requests,
// responses and messages cross between the runtimes as plain Go data
// (storeValue). serviceworker.js has the script side of both ends.

type swRegistration struct {
	id                          int64
	key                         string // storage key
	scope                       string
	updateViaCache              string
	installing, waiting, active *swVersion
	unregistered                bool
	preload                     bool
	preloadHeader               string
}

type swVersion struct {
	id          int64
	reg         *swRegistration
	scriptURL   string
	script      []byte
	module      bool
	state       string // parsed, installing, installed, activating, activated, redundant
	host        *Page  // the hidden page whose loop runs the worker
	ctx         *Context
	skipWaiting bool
	settled     chan struct{}            // closed once activated or redundant
	policy      *responsePolicy          // of the response with the script
	filter      *func(RequestInfo) error // of the page that registered it (Page.SetRequestFilter)
}

// swEvent is the outcome of an event dispatched to a worker: whether its
// waitUntil promises settled well, and a fetch event's response (nil: the
// worker did not respond, the network handles the request).
type swEvent struct {
	ok   bool
	resp any
}

type swRegistry struct {
	mu       sync.Mutex
	seq      int64
	regs     []*swRegistration
	versions map[int64]*swVersion
	pending  map[int64]chan swEvent
	clients  map[*Context]*swClient // live documents that service workers may serve
	hosts    []*Page
	// stamp orders the registry's changes: documents keep a view of it
	// that the changes' messages update, and a view read later (newer) is
	// not set back by an older change's message still on their loop.
	stamp int64
}

// swClient is a document that service workers may serve, as the registry
// sees it. The document belongs to its page's loop, and the registry runs
// on other loops (the workers' and other pages') too. So it reads this
// record, which the document's loop keeps up to date under sw.mu, and the
// document's swController, which changes only under sw.mu once the
// document is a client.
type swClient struct {
	ctx       *Context
	key       string // storage key
	url       string
	id        string
	frameType string // top-level or nested
}

// swClientOf describes c, on its loop.
func (c *Context) swClientOf() *swClient {
	frameType := "top-level"
	if c.fr != nil && c.fr.frame != nil && c.fr.frame.parent != nil {
		frameType = "nested"
	}
	return &swClient{ctx: c, key: c.storageKey(), url: c.url.String(), id: c.swClientID(), frameType: frameType}
}

// info describes the client as a WindowClient.
func (cl *swClient) info() any {
	return nobj([]string{"id", "url", "type", "frameType", "focused", "visibilityState"},
		cl.id, cl.url, "window", cl.frameType, !cl.ctx.page.hidden.Load(), cl.ctx.page.visibility())
}

// swURLChanged tells the registry the URL of c, if a client, after a
// same-document navigation (on c's loop).
func (c *Context) swURLChanged() {
	b := c.page.b
	b.sw.mu.Lock()
	if cl := b.sw.clients[c]; cl != nil {
		cl.url = c.url.String()
	}
	b.sw.mu.Unlock()
}

// swControllerOf is the worker that handles c's requests.
func (b *Browser) swControllerOf(c *Context) *swVersion {
	b.sw.mu.Lock()
	defer b.sw.mu.Unlock()
	return c.swController
}

func (r *swRegistry) next() int64 {
	r.seq++
	return r.seq
}

// ---------------------------------------------------------------------------
// Registry lookups (under sw.mu)

func (b *Browser) swInit() {
	if b.sw.versions == nil {
		b.sw.versions = map[int64]*swVersion{}
		b.sw.pending = map[int64]chan swEvent{}
		b.sw.clients = map[*Context]*swClient{}
	}
}

// swMatch is the registration whose scope is the longest prefix of u, in
// the storage key (Match Service Worker Registration).
func (b *Browser) swMatch(key, u string) *swRegistration {
	var best *swRegistration
	for _, r := range b.sw.regs {
		if r.key == key && !r.unregistered && strings.HasPrefix(u, r.scope) && (best == nil || len(r.scope) > len(best.scope)) {
			best = r
		}
	}
	return best
}

func (b *Browser) swRegByID(id int64) *swRegistration {
	for _, r := range b.sw.regs {
		if r.id == id {
			return r
		}
	}
	return nil
}

func (r *swRegistration) newest() *swVersion {
	switch {
	case r.installing != nil:
		return r.installing
	case r.waiting != nil:
		return r.waiting
	}
	return r.active
}

func (b *Browser) swRemove(r *swRegistration) {
	for i, x := range b.sw.regs {
		if x == r {
			b.sw.regs = without(b.sw.regs, i)
			return
		}
	}
}

// swClientsOf lists the live clients of the storage key (controlled by v,
// when v is not nil). A document stops being one as it is discarded.
func (b *Browser) swClientsOf(key string, v *swVersion) []*swClient {
	var out []*swClient
	for _, cl := range b.sw.clients {
		if cl.key != key || (v != nil && cl.ctx.swController != v) {
			continue
		}
		out = append(out, cl)
	}
	return out
}

// ---------------------------------------------------------------------------
// Notifying clients

// swNotify runs N.swEvent(kind, args...) in every client of the key, on
// its page's loop.
func (b *Browser) swNotify(key string, kind string, args ...any) {
	for _, cl := range b.swClientsOf(key, nil) {
		cl.ctx.swPost(kind, args...)
	}
}

func (c *Context) swPost(kind string, args ...any) {
	c.post(func() {
		if c.disposed || c.nativeIfMade == nil {
			return
		}
		fn, ok := assertFunction(jsGet(c.native(), "swEvent"))
		if !ok {
			return
		}
		vals := []js.Value{js.Str(kind)}
		for _, a := range args {
			vals = append(vals, loadValue(c.realm(), a))
		}
		_, _ = c.Call(fn, js.Undefined, vals...)
	})
}

// swControllerChange tells c's scripts that v now controls it: in a task,
// in order with the registry's other messages, controller changes and
// controllerchange fires (Chrome's SetController message). Until then the
// page sees the old controller, though its requests already go to v.
func (c *Context) swControllerChange(v *swVersion) {
	c.post(func() {
		if c.disposed {
			return
		}
		c.swControllerSeen = v
		if c.nativeIfMade == nil {
			return
		}
		if fn, ok := assertFunction(jsGet(c.native(), "swEvent")); ok {
			_, _ = c.Call(fn, js.Undefined, js.Str("controllerchange"), js.Number(float64(v.id)))
		}
	})
}

// swSetState moves a version to state, telling the clients' objects.
func (b *Browser) swSetState(v *swVersion, state string) {
	v.state = state
	if (state == "activated" || state == "redundant") && v.settled != nil {
		select {
		case <-v.settled:
		default:
			close(v.settled)
		}
	}
	b.sw.stamp++
	b.swNotify(v.reg.key, "statechange", float64(v.id), state, float64(b.sw.stamp))
	// and the realms of the registration's workers (self.serviceWorker)
	seen := map[*swVersion]bool{}
	for _, x := range []*swVersion{v, v.reg.installing, v.reg.waiting, v.reg.active} {
		if x == nil || seen[x] || x.host == nil {
			continue
		}
		seen[x] = true
		x.host.post(func() {
			if c := x.ctx; c != nil && !c.disposed {
				if fn, ok := assertFunction(jsGet(c.native(), "swDispatch")); ok {
					_, _ = c.Call(fn, js.Undefined, js.Str("statechange"), js.Number(0), loadValue(c.realm(), nobj([]string{"id", "state"}, float64(v.id), state)))
				}
			}
		})
	}
}

// swSlots tells the clients that reg's installing, waiting or active
// version changed (Update Registration State).
func (b *Browser) swSlots(reg *swRegistration) {
	b.sw.stamp++
	b.swNotify(reg.key, "slots", b.swSnapshot(reg))
}

// swSnapshot is reg's state now, with its versions, for a document's view.
// The caller holds b.sw.mu.
func (b *Browser) swSnapshot(r *swRegistration) any {
	id := func(v *swVersion) any {
		if v == nil {
			return nil
		}
		return float64(v.id)
	}
	versions := []any{}
	for _, v := range []*swVersion{r.installing, r.waiting, r.active} {
		if v != nil {
			versions = append(versions, nobj([]string{"id", "scriptURL", "state"}, float64(v.id), v.scriptURL, v.state))
		}
	}
	return nobj([]string{"id", "scope", "updateViaCache", "installing", "waiting", "active", "preload", "preloadHeader", "stamp", "versions"},
		float64(r.id), r.scope, r.updateViaCache, id(r.installing), id(r.waiting), id(r.active), r.preload, r.preloadHeader, float64(b.sw.stamp), versions)
}

// ---------------------------------------------------------------------------
// Running a version

// newHostPage opens a page that is not a tab: it runs a service worker.
func (b *Browser) newHostPage() *Page {
	p := b.newPage("", false, "")
	b.sw.mu.Lock()
	b.sw.hosts = append(b.sw.hosts, p)
	b.sw.mu.Unlock()
	return p
}

// swStart runs the version's script in a new realm on a host page: true if
// it evaluated without an uncaught exception.
func (b *Browser) swStart(v *swVersion) bool {
	v.host = b.newHostPage()
	v.host.requestFilter.Store(v.filter)
	u, _ := url.Parse(v.scriptURL)
	ok := make(chan bool, 1)
	v.host.post(func() {
		ws := &workerState{page: v.host, url: u, loaderID: newLoaderID(), module: v.module, service: v}
		// in the worker registry, the host's loop runs its timers
		ws.register()
		c := newContext(v.host, u, []byte("<!DOCTYPE html><html><head></head><body></body></html>"), "text/html", ws.loaderID)
		c.parseWhole()
		c.worker = ws
		ws.ctx = c
		ws.owner = c
		v.ctx = c
		c.setPolicy(v.policy, nil, nil) // security_policy.go
		c.joinSite(nil, nil)
		c.install() // worker.js and serviceworker.js shape the global
		c.realm().SetDynamicImportEnabled(false)
		if v.module {
			ws.runModule(string(v.script), u, func(err error) {
				ok <- err == nil
			})
			return
		}
		_, err := c.runScriptSource(string(v.script), v.scriptURL)
		ok <- err == nil
	})
	select {
	case r := <-ok:
		return r
	case <-time.After(30 * time.Second):
		return false
	}
}

// swTerminate ends a version's realm on its host's event loop. Some
// callers hold sw.mu, so wait for Close and retire the host asynchronously.
func (b *Browser) swTerminate(v *swVersion) {
	host := v.host
	if host == nil {
		return
	}
	go func() {
		host.Close()
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		if i := slices.Index(b.sw.hosts, host); i >= 0 {
			b.sw.hosts = slices.Delete(b.sw.hosts, i, i+1)
		}
		if b.sw.versions[v.id] == v {
			// A late event may still need the former version's public
			// state. Drop its script, page and realm.
			if v.state == "redundant" {
				b.sw.versions[v.id] = &swVersion{id: v.id, reg: v.reg, scriptURL: v.scriptURL, state: v.state}
			} else {
				delete(b.sw.versions, v.id) // failed to start
			}
		}
	}()
}

// swDispatch fires an event in the version's realm and waits for it to
// finish: install and activate wait for waitUntil, fetch for respondWith.
func (b *Browser) swDispatch(v *swVersion, kind string, payload any, timeout time.Duration) swEvent {
	b.sw.mu.Lock()
	b.swInit()
	id := b.sw.next()
	ch := make(chan swEvent, 1)
	b.sw.pending[id] = ch
	b.sw.mu.Unlock()
	defer func() {
		b.sw.mu.Lock()
		delete(b.sw.pending, id)
		b.sw.mu.Unlock()
	}()
	v.host.post(func() {
		c := v.ctx
		if c == nil || c.disposed {
			ch <- swEvent{}
			return
		}
		fn, ok := assertFunction(jsGet(c.native(), "swDispatch"))
		if !ok {
			ch <- swEvent{}
			return
		}
		if _, err := c.Call(fn, js.Undefined, js.Str(kind), js.Number(float64(id)), loadValue(c.realm(), payload)); err != nil {
			ch <- swEvent{}
		}
	})
	select {
	case r := <-ch:
		return r
	case <-v.host.closed:
		return swEvent{}
	case <-time.After(timeout):
		return swEvent{}
	}
}

// swEventDone receives a dispatched event's outcome from the realm.
func (b *Browser) swEventDone(id int64, ev swEvent) {
	b.sw.mu.Lock()
	ch := b.sw.pending[id]
	b.sw.mu.Unlock()
	if ch != nil {
		select {
		case ch <- ev:
		default:
		}
	}
}

// ---------------------------------------------------------------------------
// Registration jobs

// swError is a rejection for register(): a DOMException name (or
// TypeError) and Chrome's message.
type swError struct{ name, msg string }

func (e *swError) Error() string { return e.msg }

func isJavaScriptMIME(ct string) bool {
	return jsMIMEEssence(mimeEssence(ct))
}

// swRegisterJob registers (or updates) the worker of scope with script,
// fetched by client: it calls resolved (the job promise, with b.sw.mu held)
// and returns the
// registration once its new version is installing (or the existing one when
// the script did not change), and finishes installing and activating it in
// the background.
func (b *Browser) swRegisterJob(client *Context, key string, script, scope *url.URL, module bool, uvc string, maxScopeChecked bool, resolved func(*swRegistration)) (*swRegistration, error) {
	failure := func(name, what string) error {
		return &swError{name, "Failed to register a ServiceWorker for scope ('" + scope.String() + "') with script ('" + script.String() + "'): " + what}
	}
	res, err := client.page.doRequest(context.Background(), resourceRequest{url: script, typ: "Script", loaderID: client.loaderID,
		referrer: client.url.String(), dest: "serviceworker", mode: "same-origin", initiator: client.url, site: &client.cookies, cache: "no-cache", owner: client,
		headers: http.Header{"Accept": {"*/*"}, "Service-Worker": {"script"}}})
	if err != nil {
		return nil, failure("TypeError", "An unknown error occurred when fetching the script.")
	}
	if res.status < 200 || res.status >= 300 {
		return nil, failure("TypeError", "A bad HTTP response code ("+strconv.Itoa(res.status)+") was received when fetching the script.")
	}
	if ct := res.headers.Get("Content-Type"); !isJavaScriptMIME(ct) {
		m, _, _ := mime.ParseMediaType(ct)
		return nil, failure("SecurityError", "The script has an unsupported MIME type ('"+m+"').")
	}
	if !maxScopeChecked {
		max := script.ResolveReference(&url.URL{Path: "./"}).Path
		if a := res.headers.Get("Service-Worker-Allowed"); a != "" {
			if au, err := script.Parse(a); err == nil {
				max = au.Path
			}
		}
		if !strings.HasPrefix(scope.Path, max) {
			return nil, failure("SecurityError", "The path of the provided scope ('"+scope.Path+"') is not under the max scope allowed ('"+max+"'). Adjust the scope, move the Service Worker script, or use the Service-Worker-Allowed HTTP header to allow the scope.")
		}
	}

	b.sw.mu.Lock()
	b.swInit()
	var reg *swRegistration
	for _, r := range b.sw.regs {
		if r.key == key && r.scope == scope.String() && !r.unregistered {
			reg = r
		}
	}
	if reg != nil {
		reg.updateViaCache = uvc
		if n := reg.newest(); n != nil && n.scriptURL == script.String() && bytes.Equal(n.script, res.body) {
			resolved(reg)
			b.sw.mu.Unlock()
			return reg, nil // unchanged
		}
	} else {
		reg = &swRegistration{id: b.sw.next(), key: key, scope: scope.String(), updateViaCache: uvc, preloadHeader: "true"}
		b.sw.regs = append(b.sw.regs, reg)
	}
	v := &swVersion{id: b.sw.next(), reg: reg, scriptURL: script.String(), script: res.body, module: module, state: "parsed", settled: make(chan struct{}),
		policy: parseResponsePolicy(script, res.headers), filter: client.page.requestFilter.Load()}
	b.sw.versions[v.id] = v
	b.sw.mu.Unlock()

	if !b.swStart(v) {
		b.swTerminate(v)
		b.sw.mu.Lock()
		if reg.newest() == nil {
			b.swRemove(reg)
		}
		b.sw.mu.Unlock()
		return nil, failure("TypeError", "ServiceWorker script evaluation failed")
	}
	b.sw.mu.Lock()
	if old := reg.installing; old != nil {
		b.swSetState(old, "redundant")
		b.swTerminate(old)
	}
	reg.installing = v
	b.swSlots(reg)
	b.swSetState(v, "installing")
	resolved(reg)
	b.swNotify(reg.key, "updatefound", float64(reg.id))
	b.sw.mu.Unlock()
	go b.swInstall(v)
	return reg, nil
}

// swInstall fires install, then moves the version to waiting and tries to
// activate it.
func (b *Browser) swInstall(v *swVersion) {
	ev := b.swDispatch(v, "install", nil, 5*time.Minute)
	b.sw.mu.Lock()
	reg := v.reg
	if reg.installing != v {
		b.sw.mu.Unlock()
		return
	}
	reg.installing = nil
	if !ev.ok {
		b.swSetState(v, "redundant")
		b.swSlots(reg)
		b.swTerminate(v)
		if reg.newest() == nil {
			b.swRemove(reg)
		}
		b.sw.mu.Unlock()
		return
	}
	if old := reg.waiting; old != nil {
		b.swSetState(old, "redundant")
		b.swTerminate(old)
	}
	reg.waiting = v
	b.swSlots(reg)
	b.swSetState(v, "installed")
	b.sw.mu.Unlock()
	b.swTryActivate(reg)
}

// swTryActivate activates the waiting version when no client uses the
// active one, or when it skipped waiting.
func (b *Browser) swTryActivate(reg *swRegistration) {
	b.sw.mu.Lock()
	v := reg.waiting
	if v == nil || (reg.active != nil && !v.skipWaiting && len(b.swClientsOf(reg.key, reg.active)) > 0) {
		b.sw.mu.Unlock()
		return
	}
	old := reg.active
	if old != nil {
		b.swSetState(old, "redundant")
	}
	reg.waiting, reg.active = nil, v
	b.swSlots(reg)
	b.swSetState(v, "activating")
	if old != nil {
		for _, cl := range b.swClientsOf(reg.key, old) {
			cl.ctx.swController = v
			cl.ctx.swControllerChange(v)
		}
	}
	b.swNotify(reg.key, "ready")
	b.sw.mu.Unlock()
	if old != nil {
		b.swTerminate(old)
	}
	b.swDispatch(v, "activate", nil, 5*time.Minute)
	b.sw.mu.Lock()
	if reg.active == v && v.state == "activating" {
		b.swSetState(v, "activated")
	}
	b.sw.mu.Unlock()
}

// swUnregister marks reg unregistered; it goes once no client uses it.
func (b *Browser) swUnregister(reg *swRegistration) {
	b.sw.mu.Lock()
	reg.unregistered = true
	b.sw.mu.Unlock()
	b.swClear(reg)
}

// swClear removes an unregistered registration nobody uses any more.
func (b *Browser) swClear(reg *swRegistration) {
	b.sw.mu.Lock()
	if !reg.unregistered || (reg.active != nil && len(b.swClientsOf(reg.key, reg.active)) > 0) {
		b.sw.mu.Unlock()
		return
	}
	b.swRemove(reg)
	var gone []*swVersion
	for _, v := range []*swVersion{reg.installing, reg.waiting, reg.active} {
		if v != nil {
			b.swSetState(v, "redundant")
			gone = append(gone, v)
		}
	}
	reg.installing, reg.waiting, reg.active = nil, nil, nil
	b.swSlots(reg)
	b.sw.mu.Unlock()
	for _, v := range gone {
		b.swTerminate(v)
	}
}

// swClientGone forgets a discarded document: a waiting version may now
// activate, an unregistered registration may go.
func (b *Browser) swClientGone(c *Context) {
	b.sw.mu.Lock()
	if _, ok := b.sw.clients[c]; !ok {
		b.sw.mu.Unlock()
		return
	}
	delete(b.sw.clients, c)
	v := c.swController
	b.sw.mu.Unlock()
	if v != nil {
		go func() {
			b.swTryActivate(v.reg)
			b.swClear(v.reg)
		}()
	}
}

// ---------------------------------------------------------------------------
// Fetch

// swNavigationController is the active worker that handles a navigation to
// u, a document of the storage key, if any.
func (b *Browser) swNavigationController(key, u string) *swVersion {
	b.sw.mu.Lock()
	defer b.sw.mu.Unlock()
	if r := b.swMatch(key, u); r != nil && r.active != nil && (r.active.state == "activating" || r.active.state == "activated") {
		return r.active
	}
	return nil
}

// swFetch runs a request through v's fetch event: the worker's response,
// or ok false when it did not respond (the network takes the request).
// A navigation preload's response (preload) becomes the event's
// preloadResponse.
func (b *Browser) swFetch(v *swVersion, r resourceRequest, clientID, resultingClientID string, preload *resourceResponse) (*resourceResponse, bool, error) {
	headers := []any{}
	for k, vs := range r.headers {
		for _, x := range vs {
			headers = append(headers, []any{strings.ToLower(k), x})
		}
	}
	var body any
	if r.body != nil {
		body = append([]byte{}, r.body...)
	}
	method := r.method
	if method == "" {
		method = http.MethodGet
	}
	redirect := r.redirect
	if redirect == "" {
		redirect = "follow"
	}
	mode := r.mode
	switch {
	case mode != "":
	case r.typ == "Fetch" || r.typ == "XHR":
		mode = "cors"
	default:
		mode = "no-cors"
	}
	dest := r.dest
	if dest == "document" || dest == "iframe" || dest == "frame" {
		mode = "navigate"
	}
	var pre any
	if preload != nil {
		hs := []any{}
		for k, vs := range preload.headers {
			for _, x := range vs {
				hs = append(hs, []any{strings.ToLower(k), x})
			}
		}
		urls := []any{}
		for _, u := range preload.urlList {
			urls = append(urls, u)
		}
		parts := nobj([]string{"type", "url", "urlList", "status", "statusText", "redirected", "headers"},
			"basic", preload.url.String(), urls, float64(preload.status), preload.statusText, preload.redirected, hs)
		pre = nobj([]string{"parts", "bytes"}, parts, append([]byte{}, preload.body...))
	}
	// an activating worker gets the event once it is activated
	b.sw.mu.Lock()
	activating := v.state == "activating"
	b.sw.mu.Unlock()
	if activating && v.settled != nil {
		select {
		case <-v.settled:
		case <-time.After(b.opts.NavigationTimeout):
		}
	}
	var asker any // of a page's navigation, for its cookies (samesite.go)
	if r.site != nil && r.site.top {
		asker = r.site.asker
	}
	req := nobj([]string{"url", "method", "headers", "body", "mode", "redirect", "destination", "referrer", "clientId", "resultingClientId", "preload", "asker"},
		r.url.String(), method, headers, body, mode, redirect, dest, r.referrer, clientID, resultingClientID, pre, asker)
	ev := b.swDispatch(v, "fetch", req, b.opts.NavigationTimeout)
	if !ev.ok {
		return nil, true, &swError{"TypeError", "Failed to fetch"}
	}
	if ev.resp == nil {
		return nil, false, nil
	}
	parts := nget(ev.resp, "parts")
	typ := nstr(nget(parts, "type"))
	if typ == "error" || (mode == "navigate" && typ == "opaque") {
		return nil, true, &swError{"TypeError", "Failed to fetch"}
	}
	res := &resourceResponse{url: r.url, workerType: typ, status: int(nnum(nget(parts, "status"))), statusText: nstr(nget(parts, "statusText")), headers: http.Header{}}
	if s := nstr(nget(parts, "url")); s != "" {
		if u, err := url.Parse(s); err == nil {
			res.url = u
		}
	}
	for _, h := range nlist(nget(parts, "headers")) {
		if kv := nlist(h); len(kv) == 2 {
			res.headers.Add(nstr(kv[0]), nstr(kv[1]))
		}
	}
	if b, ok := nget(ev.resp, "bytes").([]byte); ok {
		res.body = b
	}
	return res, true, nil
}

// swNavigationControllerFor is the active worker that controls the
// document a navigation to u (of destination dest, started by initiator)
// makes, if any.
func (b *Browser) swNavigationControllerFor(u *url.URL, dest string, initiator *url.URL) *swVersion {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") || !potentiallyTrustworthy(u) {
		return nil
	}
	if dest != "document" && (initiator == nil || siteOf(initiator) != siteOf(u)) {
		return nil
	}
	return b.swNavigationController(urlOrigin(u), u.String())
}

// swIntercept is the service worker's part of a request (doRequest): the
// worker's response for a navigation to a URL in an active worker's scope
// or for a request of a document a worker controls; ok false when no
// worker responds.
func (p *Page) swIntercept(r *resourceRequest) (*resourceResponse, bool, error) {
	b := p.b
	if r.url == nil || (r.url.Scheme != "https" && r.url.Scheme != "http") || r.typ == "Ping" || r.noWorker {
		return nil, false, nil
	}
	if r.mode == "navigate" {
		if !potentiallyTrustworthy(r.url) {
			return nil, false, nil
		}
		// a top-level document, or a frame of the same site as the
		// document that navigates it (other frames are partitioned)
		if r.dest != "document" && (r.initiator == nil || siteOf(r.initiator) != siteOf(r.url)) {
			return nil, false, nil
		}
		v := b.swNavigationController(urlOrigin(r.url), r.url.String())
		if v == nil {
			return nil, false, nil
		}
		r.controller = v
		// navigation preload: the network's response, fetched alongside
		var preload *resourceResponse
		b.sw.mu.Lock()
		enabled, header := v.reg.preload, v.reg.preloadHeader
		b.sw.mu.Unlock()
		if enabled && (r.method == "" || r.method == http.MethodGet) {
			pr := *r
			pr.noWorker, pr.controller = true, nil
			pr.headers = r.headers.Clone()
			if pr.headers == nil {
				pr.headers = http.Header{}
			}
			if header == "" {
				header = "true"
			}
			pr.headers.Set("Service-Worker-Navigation-Preload", header)
			preload, _ = p.doRequest(context.Background(), pr)
		}
		res, ok, err := b.swFetch(v, *r, "", "", preload)
		if res != nil {
			res.controller = v
		}
		return res, ok, err
	}
	c := r.client
	if c == nil {
		return nil, false, nil
	}
	b.sw.mu.Lock()
	v, id := c.swController, ""
	if cl := b.sw.clients[c]; cl != nil {
		id = cl.id
	}
	b.sw.mu.Unlock()
	if v == nil || v.ctx == c {
		return nil, false, nil
	}
	return b.swFetch(v, *r, id, "", nil)
}

// swClientID is the document's client id, made on first use, on its loop:
// the registry has it once the document is a client (swClient).
func (c *Context) swClientID() string {
	if c.swID == "" {
		c.swID = uuidString()
	}
	return c.swID
}

func uuidString() string {
	h := newID()
	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}
