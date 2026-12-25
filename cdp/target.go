package cdp

import (
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

var execSeq atomic.Int64

// execContext is a CDP execution context: the main world or an isolated
// world of one document (a browser.Context of its own, with its own realm).
type execContext struct {
	id     int64
	unique string
	world  string // "" for the main world
	ctx    *browser.Context
	t      *target
}

type objRef struct {
	ec    *execContext
	v     js.Value
	group string
}

// helpers are pristine built-ins captured before page scripts run.
type helpers struct {
	stringify callable
	parse     callable
	then      callable
	props     callable
	funcStr   callable
}

type target struct {
	srv    *Server
	id     string
	page   *browser.Page
	bctx   string
	opener string
	unsub  func()

	mu         sync.Mutex
	sessions   map[*Session]bool
	execs      map[int64]*execContext
	byCtx      map[*browser.Context][]*execContext
	objects    map[string]*objRef
	groups     map[string][]string
	objSeq     int64
	helpers    map[*browser.Context]*helpers
	pending    map[*browser.Context]map[*request]bool
	reqIDs     map[string]string
	bodies     map[string][]byte
	bodyOrder  []string
	bodySize   int
	backend    map[*html.Node]int64
	backendRev map[int64]*html.Node
	backendSeq int64
	url, title string
	loaderID   string
	initIDs    map[string]string
	dialogCh   chan dialogAnswer
	closed     bool
}

type dialogAnswer struct {
	accept bool
	text   string
}

func newTarget(s *Server, p *browser.Page, opener string) *target {
	t := &target{
		srv: s, id: p.ID, page: p, bctx: p.BrowserContextID, opener: opener,
		sessions:   map[*Session]bool{},
		execs:      map[int64]*execContext{},
		byCtx:      map[*browser.Context][]*execContext{},
		objects:    map[string]*objRef{},
		groups:     map[string][]string{},
		helpers:    map[*browser.Context]*helpers{},
		pending:    map[*browser.Context]map[*request]bool{},
		reqIDs:     map[string]string{},
		bodies:     map[string][]byte{},
		backend:    map[*html.Node]int64{},
		backendRev: map[int64]*html.Node{},
		initIDs:    map[string]string{},
		dialogCh:   make(chan dialogAnswer, 1),
		url:        "about:blank",
	}
	t.unsub = p.Subscribe(t.onEvent)
	// The current document predates the subscription.
	_ = p.Do(func(c *browser.Context) {
		if c != nil {
			t.url = c.URL().String()
			t.loaderID = c.LoaderID()
			t.contextCreated(c)
		}
	})
	return t
}

func (t *target) close() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	if t.unsub != nil {
		t.unsub()
	}
	t.page.Close()
}

func (t *target) attach(s *Session) {
	t.mu.Lock()
	t.sessions[s] = true
	t.mu.Unlock()
}

func (t *target) detach(s *Session) {
	t.mu.Lock()
	delete(t.sessions, s)
	t.mu.Unlock()
}

func (t *target) sessionList() []*Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*Session, 0, len(t.sessions))
	for s := range t.sessions {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// emit sends an event to every attached session with domain enabled.
func (t *target) emit(domain, method string, params any) {
	for _, s := range t.sessionList() {
		if s.isEnabled(domain) {
			s.event(method, params)
		}
	}
}

func (t *target) info() map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	info := map[string]any{
		"targetId":         t.id,
		"type":             "page",
		"title":            t.title,
		"url":              t.url,
		"attached":         len(t.sessions) > 0,
		"canAccessOpener":  false,
		"browserContextId": t.srv.browserContextOf(t.bctx),
	}
	if t.title == "" {
		info["title"] = t.url
	}
	if t.opener != "" {
		info["openerId"] = t.opener
	}
	return info
}

func (t *target) infoChanged() {
	for _, c := range t.srv.connections() {
		c.targetInfoChanged(t)
	}
}

// ---------------------------------------------------------------------------
// Execution contexts (accessed on the page's event loop)

func (t *target) contextCreated(c *browser.Context) {
	vm := c.VM()
	h := &helpers{}
	if v, err := c.Evaluate(`[JSON.stringify, JSON.parse, Promise.prototype.then,
	(function (o, ownOnly, accessorsOnly) {
		const out = []; const seen = new Set(); let cur = o; let own = true;
		while (cur !== null && cur !== undefined) {
			for (const k of Reflect.ownKeys(cur)) {
				if (typeof k === 'symbol' || seen.has(k)) continue;
				seen.add(k);
				const d = Reflect.getOwnPropertyDescriptor(cur, k);
				if (!d || (accessorsOnly && !d.get && !d.set)) continue;
				out.push([k, d, own]);
			}
			if (ownOnly) break;
			cur = Reflect.getPrototypeOf(cur); own = false;
		}
		return out;
	}), Function.prototype.toString]`); err == nil {
		if arr, ok := asObj(v); ok {
			get := func(i int) callable {
				f, _ := assertFunction(jsGet(arr, strconv.Itoa(i)))
				return f
			}
			h.stringify, h.parse, h.then, h.props, h.funcStr = get(0), get(1), get(2), get(3), get(4)
		}
	}
	_ = vm
	t.mu.Lock()
	t.helpers[c] = h
	t.mu.Unlock()
	// An isolated world is a context of its own (browser.Context.IsolatedWorld);
	// the page creates the worlds asked for after the main one.
	t.announceExec(t.newExec(c, c.WorldName()))
}

func (t *target) newExec(c *browser.Context, world string) *execContext {
	ec := &execContext{id: execSeq.Add(1), unique: randomID(), world: world, ctx: c, t: t}
	t.mu.Lock()
	t.execs[ec.id] = ec
	t.byCtx[c] = append(t.byCtx[c], ec)
	t.mu.Unlock()
	return ec
}

func (t *target) execDescription(ec *execContext) map[string]any {
	typ := "default"
	if ec.world != "" {
		typ = "isolated"
	}
	origin := originOf(ec.ctx.URL())
	return map[string]any{
		"id":       ec.id,
		"origin":   origin,
		"name":     ec.world,
		"uniqueId": ec.unique,
		"auxData":  map[string]any{"isDefault": ec.world == "", "type": typ, "frameId": t.id},
	}
}

func (t *target) announceExec(ec *execContext) {
	t.emit("Runtime", "Runtime.executionContextCreated", map[string]any{"context": t.execDescription(ec)})
}

func (t *target) contextDestroyed(c *browser.Context) {
	t.mu.Lock()
	ecs := t.byCtx[c]
	delete(t.byCtx, c)
	delete(t.helpers, c)
	for _, ec := range ecs {
		delete(t.execs, ec.id)
	}
	for id, ref := range t.objects {
		if ref.ec.ctx == c {
			delete(t.objects, id)
		}
	}
	pend := t.pending[c]
	delete(t.pending, c)
	t.mu.Unlock()
	for r := range pend {
		r.reply(nil, serverError("Execution context was destroyed."))
	}
	for _, ec := range ecs {
		t.emit("Runtime", "Runtime.executionContextDestroyed", map[string]any{
			"executionContextId": ec.id, "executionContextUniqueId": ec.unique,
		})
	}
}

// defaultExec returns the main-world context of c's document.
func (t *target) defaultExec(c *browser.Context) *execContext {
	return t.execOf(c.MainWorld())
}

// execOf returns the execution context of the world c.
func (t *target) execOf(c *browser.Context) *execContext {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ecs := t.byCtx[c]; len(ecs) > 0 {
		return ecs[0]
	}
	return nil
}

func (t *target) exec(id int64) *execContext {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.execs[id]
}

func (t *target) execByUnique(u string) *execContext {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ec := range t.execs {
		if ec.unique == u {
			return ec
		}
	}
	return nil
}

func (t *target) helpersFor(c *browser.Context) *helpers {
	t.mu.Lock()
	defer t.mu.Unlock()
	if h := t.helpers[c]; h != nil {
		return h
	}
	return &helpers{}
}

// ---------------------------------------------------------------------------
// Remote objects

func (t *target) addObject(ec *execContext, v js.Value, group string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.objSeq++
	id := strconv.FormatInt(ec.id, 10) + "." + strconv.FormatInt(t.objSeq, 10)
	t.objects[id] = &objRef{ec: ec, v: v, group: group}
	if group != "" {
		t.groups[group] = append(t.groups[group], id)
	}
	return id
}

func (t *target) object(id string) *objRef {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.objects[id]
}

func (t *target) releaseObject(id string) {
	t.mu.Lock()
	delete(t.objects, id)
	t.mu.Unlock()
}

func (t *target) releaseGroup(group string) {
	t.mu.Lock()
	for _, id := range t.groups[group] {
		delete(t.objects, id)
	}
	delete(t.groups, group)
	t.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Backend node ids (stable per target)

func (t *target) backendID(n *html.Node) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.backend[n]; ok {
		return id
	}
	t.backendSeq++
	t.backend[n] = t.backendSeq
	t.backendRev[t.backendSeq] = n
	return t.backendSeq
}

func (t *target) nodeByBackend(id int64) *html.Node {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.backendRev[id]
}

// ---------------------------------------------------------------------------
// Page events → CDP events

func (t *target) frameInfo(c *browser.Context) map[string]any {
	u := c.URL()
	frag := ""
	clean := *u
	if u.Fragment != "" {
		frag = "#" + u.EscapedFragment()
		clean.Fragment, clean.RawFragment = "", ""
	}
	secure := "InsecureScheme"
	if u.Scheme == "https" || u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" {
		secure = "Secure"
	}
	f := map[string]any{
		"id":                             t.id,
		"loaderId":                       c.LoaderID(),
		"url":                            clean.String(),
		"domainAndRegistry":              "",
		"securityOrigin":                 originOf(u),
		"mimeType":                       "text/html",
		"secureContextType":              secure,
		"crossOriginIsolatedContextType": "NotIsolated",
		"gatedAPIFeatures":               []string{},
	}
	if frag != "" {
		f["urlFragment"] = frag
	}
	return f
}

func (t *target) onEvent(ev browser.Event) {
	ts := t.srv.monotonic()
	switch e := ev.(type) {
	case browser.NavigationStartedEvent:
		t.emit("Page", "Page.frameStartedLoading", map[string]any{"frameId": t.id})
	case browser.NavigationFailedEvent:
		t.emit("Page", "Page.frameStoppedLoading", map[string]any{"frameId": t.id})
	case browser.FrameEvent:
		if e.Kind == browser.FrameAborted && e.Frame == t.page.TopFrame() {
			t.emit("Page", "Page.frameStoppedLoading", map[string]any{"frameId": t.id})
		}
	case browser.NavigatedEvent:
		t.mu.Lock()
		t.url = e.URL
		if !e.SameDocument {
			t.loaderID = e.LoaderID
			t.title = ""
			t.backend = map[*html.Node]int64{}
			t.backendRev = map[int64]*html.Node{}
		}
		t.mu.Unlock()
		if e.SameDocument {
			kind := "historyApi"
			if u, err := url.Parse(e.URL); err == nil && u.Fragment != "" {
				kind = "fragment"
			}
			t.emit("Page", "Page.navigatedWithinDocument", map[string]any{"frameId": t.id, "url": e.URL, "navigationType": kind})
		} else {
			for _, s := range t.sessionList() {
				s.resetNodes()
				if s.isEnabled("DOM") {
					s.event("DOM.documentUpdated", nil)
				}
			}
			t.emit("Page", "Page.frameNavigated", map[string]any{"frame": t.frameInfo(e.Context), "type": "Navigation"})
		}
		t.infoChanged()
	case browser.LifecycleEvent:
		params := map[string]any{"frameId": t.id, "loaderId": e.LoaderID, "name": e.Name, "timestamp": ts}
		for _, s := range t.sessionList() {
			if !s.isEnabled("Page") {
				continue
			}
			s.mu.Lock()
			lc := s.lifecycle
			s.mu.Unlock()
			if lc {
				s.event("Page.lifecycleEvent", params)
			}
			switch e.Name {
			case "DOMContentLoaded":
				s.event("Page.domContentEventFired", map[string]any{"timestamp": ts})
			case "load":
				s.event("Page.loadEventFired", map[string]any{"timestamp": ts})
				s.event("Page.frameStoppedLoading", map[string]any{"frameId": t.id})
			}
		}
		if e.Name == "DOMContentLoaded" || e.Name == "load" {
			// Subscribers run on the page loop: no Page.Do here.
			title := ""
			if c := t.page.LoopContext(); c != nil {
				title = c.Title()
			}
			t.mu.Lock()
			changed := title != t.title
			t.title = title
			t.mu.Unlock()
			if changed {
				t.infoChanged()
			}
		}
	case browser.ContextCreatedEvent:
		t.contextCreated(e.Context)
	case browser.ContextDestroyedEvent:
		t.contextDestroyed(e.Context)
	case browser.ConsoleEvent:
		t.consoleEvent(e)
	case browser.ExceptionEvent:
		t.exceptionEvent(e)
	case browser.RequestEvent:
		t.requestEvent(e)
	case browser.ResponseEvent:
		t.responseEvent(e)
	case browser.RequestFinishedEvent:
		t.requestFinished(e)
	case browser.DragStartEvent:
		items := []any{}
		for _, it := range e.Items {
			items = append(items, map[string]any{"mimeType": it.Type, "data": it.Data})
		}
		t.emit("Input", "Input.dragIntercepted", map[string]any{"data": map[string]any{"items": items, "dragOperationsMask": e.Operations}})
	case browser.DialogEvent:
		t.dialogEvent(e)
	case browser.BindingCalledEvent:
		if ec := t.execOf(e.Context); ec != nil {
			t.emit("Runtime", "Runtime.bindingCalled", map[string]any{"name": e.Name, "payload": e.Payload, "executionContextId": ec.id})
		}
	case browser.WindowOpenEvent:
		t.emit("Page", "Page.windowOpen", map[string]any{"url": e.URL, "windowName": "", "windowFeatures": []string{}, "userGesture": true})
		go t.srv.createTargetOpener(e.URL, e.Origin, t.bctx, t.id, e.Sandbox)
	}
}

func (t *target) consoleEvent(e browser.ConsoleEvent) {
	ec := t.execOf(e.Context)
	if ec == nil {
		return
	}
	var args []any
	for _, a := range e.Args {
		ro, _ := ec.remote(a, false, "console")
		args = append(args, ro)
	}
	if args == nil {
		args = []any{}
	}
	typ := e.Level
	params := map[string]any{
		"type":               typ,
		"args":               args,
		"executionContextId": ec.id,
		"timestamp":          float64(e.Time.UnixNano()) / 1e6,
		"stackTrace":         map[string]any{"callFrames": []any{}},
	}
	t.emit("Runtime", "Runtime.consoleAPICalled", params)
	// Chrome does not mirror console API calls to Log.entryAdded (and
	// Puppeteer would report them twice if it did).
}

var exceptionSeq atomic.Int64

func (t *target) exceptionEvent(e browser.ExceptionEvent) {
	if e.Context == nil {
		return
	}
	ec := t.execOf(e.Context)
	if ec == nil {
		return
	}
	details := map[string]any{
		"exceptionId":        exceptionSeq.Add(1),
		"text":               "Uncaught",
		"lineNumber":         0,
		"columnNumber":       0,
		"url":                e.URL,
		"executionContextId": ec.id,
	}
	if !e.Value.IsUndefined() {
		ro, _ := ec.remote(e.Value, false, "")
		details["exception"] = ro
	} else {
		details["exception"] = map[string]any{"type": "object", "subtype": "error", "className": "Error", "description": e.Message}
	}
	if e.Stack != "" {
		details["stackTrace"] = map[string]any{"callFrames": []any{}, "description": e.Stack}
	}
	t.emit("Runtime", "Runtime.exceptionThrown", map[string]any{"timestamp": float64(time.Now().UnixNano()) / 1e6, "exceptionDetails": details})
}

// dialogEvent blocks the page (like a real modal dialog) until a client
// answers with Page.handleJavaScriptDialog, or a timeout.
func (t *target) dialogEvent(e browser.DialogEvent) {
	listening := false
	for _, s := range t.sessionList() {
		if s.isEnabled("Page") {
			listening = true
		}
	}
	if !listening {
		return
	}
	select {
	case <-t.dialogCh:
	default:
	}
	t.emit("Page", "Page.javascriptDialogOpening", map[string]any{
		"url": e.URL, "message": e.Message, "type": e.Type, "hasBrowserHandler": false, "defaultPrompt": e.DefaultPrompt,
	})
	ans := dialogAnswer{accept: e.Type != "beforeunload" || true}
	select {
	case ans = <-t.dialogCh:
	case <-time.After(5 * time.Second):
		ans = dialogAnswer{accept: true, text: e.DefaultPrompt}
	}
	t.page.SetDialogBehavior(ans.accept, ans.text)
	t.emit("Page", "Page.javascriptDialogClosed", map[string]any{"result": ans.accept, "userInput": ans.text})
}

func originOf(u *url.URL) string {
	switch u.Scheme {
	case "http", "https", "ws", "wss", "ftp":
		return u.Scheme + "://" + u.Host
	case "file":
		return "file://"
	}
	return "null"
}

func trimFragment(s string) string {
	if i := strings.IndexByte(s, '#'); i >= 0 {
		return s[:i]
	}
	return s
}
