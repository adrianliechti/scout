package browser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
)

// Nested browsing contexts.
//
// A frame is a browsing context: the page's top-level one, an iframe/frame
// element's, or a popup opened by window.open. It outlives the documents it
// shows: each navigation creates a new Context (document + JS realm) and
// replaces frame.ctx. All contexts of a page run on the page's event loop;
// values crossing realms go through the membrane (membrane.go), and windows
// of other browsing contexts are seen through WindowProxy objects that always
// forward to the frame's current Window.

type frame struct {
	page        *Page
	ctx         *Context   // current document
	parent      *frame     // nil for top-level browsing contexts
	owner       *Context   // document holding element
	element     *html.Node // iframe/frame element (child frames)
	name        string
	opener      *frame
	popup       bool
	window      int  // a popup's WindowOpenEvent.Window
	discarding  bool // unload handlers still see the window, but cannot navigate it
	discarded   bool
	traversal   *uint64 // last step queued by History.go in this frame tree (on the root)
	navSeq      int
	delaying    *Context           // document whose load event this frame delays
	creating    bool               // building the initial about:blank document
	initialLoad bool               // the frame element still awaits its first load
	group       int                // browsing context group of a top-level frame (noopener popups get their own)
	cancelNav   context.CancelFunc // an uncommitted navigation, including about:blank and srcdoc
	lazy        *navRequest        // resolved iframe source waiting for the viewport
	remote      *Context           // the document shown, when its viewport is the size below (frameViewport)
	size        [2]float64         // of a cross-origin document's viewport, kept by sizeFrames
	drag        *dragState         // the drag of pointer input entering this browsing context (dnd.go)
	sandbox     sandboxFlags       // that a popup has from the document that opened it (sandbox.go)

	// proxies has the WindowProxy objects of the frame, by the realm that
	// uses it (its winFrames has the frame, until that is discarded).
	proxies map[*frameRealm]*js.Object
}

// pageFrames is the page-wide frame state (owned by the event loop).
type pageFrames struct {
	top    *frame
	popups []*frame
	realms []*Context // incumbent realm stack (see pushRealm)
	groups int        // last browsing context group id
	opened int        // last popup's window
	// homes maps a node another realm's tree took in to the realm that
	// holds its wrapper and state (membrane.go nodeHome).
	homes nodeMap[*Context]
}

func (p *Page) pf() *pageFrames {
	if p.fx == nil {
		p.fx = &pageFrames{}
	}
	return p.fx
}

// bctx returns the browsing context showing c, or nil.
func (c *Context) bctx() *frame {
	if c.fr == nil {
		return nil
	}
	return c.fr.frame
}

func (f *frame) top() *frame {
	for f.parent != nil {
		f = f.parent
	}
	return f
}

// attachTopContext makes c the document of the page's top-level browsing
// context. It is called before c's realm is installed.
func (p *Page) attachTopContext(c *Context) {
	pf := p.pf()
	if pf.top == nil {
		pf.top = &frame{page: p}
	}
	pf.top.ctx = c
	c.fx().frame = pf.top
}

// frameContexts lists the live documents of the page's child frames and
// popups (not the top-level document), and the realm of a worker's page.
func (p *Page) frameContexts() []*Context { return p.appendFrameContexts(nil) }

func (p *Page) appendFrameContexts(out []*Context) []*Context {
	out = appendChildContexts(out, p.ctx)
	if p.fx != nil {
		for _, f := range p.fx.popups {
			if !f.discarded && f.ctx != nil && !f.ctx.disposed {
				out = appendChildContexts(append(out, f.ctx), f.ctx)
			}
		}
	}
	return p.appendWorkerContexts(out) // worker.go
}

func appendChildContexts(out []*Context, c *Context) []*Context {
	if c == nil || c.disposed || c.fr == nil {
		return out
	}
	for _, f := range c.fr.children {
		if !f.discarded && f.ctx != nil && !f.ctx.disposed {
			out = appendChildContexts(append(out, f.ctx), f.ctx)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Origins and base URLs

// originOverride is the origin inherited by about:blank and srcdoc documents.
func (c *Context) originOverride() (string, bool) {
	if c.fr != nil && c.fr.origin != "" {
		return c.fr.origin, true
	}
	return "", false
}

// siteURL is the URL standing for c's origin as a request's initiator
// (Sec-Fetch-Site): its URL, or for about:blank and srcdoc documents, the
// origin they inherit.
func (c *Context) siteURL() *url.URL {
	if o, ok := c.originOverride(); ok && o != "null" {
		if u, err := url.Parse(o + "/"); err == nil {
			return u
		}
	}
	return c.url
}

// fallbackBaseURL is the base URL of a document without <base>: its URL, or
// its creator's base for about:blank and srcdoc documents.
func (c *Context) fallbackBaseURL() *url.URL {
	if c.fr != nil && c.fr.base != "" {
		if u, err := url.Parse(c.fr.base); err == nil {
			return u
		}
	}
	return c.url
}

func sameOrigin(a, b *Context) bool {
	return a == b || a.originKey() == b.originKey()
}

// opaqueOrigins numbers opaque origins.
var opaqueOrigins atomic.Int64

// originKey identifies c's origin for comparing it: its serialization, or
// for an opaque origin ("null"), a key of its own, which about:blank and
// srcdoc documents and workers share with their creator.
func (c *Context) originKey() string {
	if c.fr != nil && c.fr.originKey != "" {
		return c.fr.originKey
	}
	o := c.origin()
	if o != "null" {
		return o
	}
	k := "null#" + strconv.FormatInt(opaqueOrigins.Add(1), 10)
	c.fx().originKey = k
	return k
}

func isAboutBlank(u *url.URL) bool {
	return u != nil && u.Scheme == "about" && (u.Opaque == "blank" || u.Opaque == "")
}

var aboutBlankURL, _ = url.Parse("about:blank")
var aboutSrcdocURL, _ = url.Parse("about:srcdoc")

func newLoaderID() string { return strings.ToUpper(newID()[:32]) }

// ---------------------------------------------------------------------------
// Documents of a frame

// newDocument creates the context for the document res shown in f,
// discarding the previous one. creator (the initiator) gives about:blank and
// srcdoc documents their origin and base URL.
func (f *frame) newDocument(res *fetchedDocument, creator *Context, req *navRequest) *Context {
	u, loaderID := res.url, res.loaderID
	if loaderID == "" {
		loaderID = newLoaderID()
	}
	nc := newContext(f.page, u, res.body, res.contentType, loaderID)
	nc.isolatedGroup = f.isolates(res, creator) // shared_memory.go
	nc.swController, f.page.nextController = f.page.nextController, nil
	r := nc.fx()
	r.frame = f
	if creator != nil && u.Scheme == "about" {
		r.origin = creator.origin()
		r.originKey = creator.originKey()
		r.base = creator.baseURLText()
	}
	nc.sandbox = f.sandboxFor() // sandbox.go
	var in *Context
	if f.parent != nil {
		in = f.parent.ctx
	}
	nc.setPolicy(res.policy, res.from, in) // security_policy.go
	if res.blob != nil {
		nc.setDocumentBlob(res.blob)
	}
	if res.pdf != nil {
		nc.showPDF(res.pdf)
	}
	if res.image != nil {
		nc.showImage(res.image)
	}
	if nc.sandboxed(sandboxScripts) {
		nc.scripting = false
	}
	if nc.sandboxed(sandboxOrigin) || res.opaque {
		r.origin, r.originKey = "null", "" // a unique opaque origin (originKey)
	}
	if creator != nil && u.Scheme == "about" && nc.swController == nil && r.origin != "null" && r.origin == creator.origin() {
		nc.swController = f.page.b.swControllerOf(creator) // inherits its creator's worker
	}
	nc.swControllerSeen = nc.swController
	old := f.ctx
	if old != nil {
		// contentDocument and the WindowProxy still point at old until
		// its unload handlers finish. They may remove this very iframe.
		if !res.javascriptURL {
			old.beforeUnload()
		}
		old.dispose()
		if f.discarded || f.ctx != old {
			return nil
		}
	}
	nc.joinSite(f, nil)
	nc.lane.set(f.laneFor(nc.origin()))
	f.ctx = nc
	nc.referrer, nc.askedBy = res.referrer, res.askedBy
	var changes []historyDisposal
	var restore *historyEntry
	if req != nil {
		h := f.page.frameHistory(f)
		nc.loadType = h.commitHistory(req, nc, u)
		switch nc.loadType {
		case "push":
			changes = nc.pruneOtherFrames()
		case "traverse", "reload":
			restore = h.current()
		}
	}
	nc.isolated = nc.isolatedGroup && nc.policyAllows("cross-origin-isolated")
	if nc.swController != nil && !f.creating {
		nc.swJoin() // serviceworker.go
	}
	if nc.rt = f.page.jsRuntime(); nc.wantsRealm() {
		nc.install()
	} else {
		nc.deferred = true // until something needs it (realm.go)
		nc.recordResources()
	}
	if restore != nil && !restore.state.isUndefined() {
		nc.needRealm()
		nc.historyState = nc.restoreClassicState(restore)
	}
	if old != nil && old.fr != nil && old.fr.initialBlank && old.realmIfMade != nil {
		nc.adoptWindowListeners(old)
	}
	if !f.creating {
		f.page.emit(FrameEvent{Kind: FrameCommitted, Frame: Frame{f}, URL: u.String(), LoaderID: loaderID, Context: nc})
		nc.showNotes(res.notes)
	}
	notifyDisposals(changes)
	if f.ctx != nc || f.discarded {
		return nil
	}
	return nc
}

// emitFrame emits a FrameEvent about c's browsing context.
func (c *Context) emitFrame(kind FrameEventKind) {
	if f := c.bctx(); f != nil && (c.fr == nil || !c.fr.initialBlank) {
		c.page.emit(FrameEvent{Kind: kind, Frame: Frame{f}, URL: c.href(), LoaderID: c.loaderID})
	}
}

// loadInitialBlank gives f its initial about:blank document synchronously.
func (f *frame) loadInitialBlank(creator *Context) {
	f.creating = true
	res := &fetchedDocument{url: aboutBlankURL, contentType: "text/html"}
	if creator != nil {
		res.from = creator.policy()
	}
	nc := f.newDocument(res, creator, nil)
	nc.fx().initialBlank = true
	nc.load()
	f.creating = false
}

// adoptWindowListeners approximates the reuse of the initial about:blank
// document's Window by the first document loaded in its place: listeners
// added to the window (e.g. by the opener right after window.open) move over.
func (c *Context) adoptWindowListeners(old *Context) {
	if !sameOrigin(c, old) {
		return
	}
	for _, l := range old.listeners.Get(old.windowIfMade) {
		if l.removed {
			continue
		}
		if l.handler {
			// An on... listener is only a slot. The callback lives in
			// the Window's property table, and can have been replaced.
			if v, ok := old.handlerProps.Get(old.windowIfMade)[l.typ]; ok {
				c.setEventHandler(c.window(), l.typ, c.importValue(old, v))
			}
			continue
		}
		nl := *l
		nl.fn = c.importValue(old, l.fn)
		c.listeners.Set(c.window(), append(c.listeners.Get(c.window()), &nl))
	}
}

// cancelNavigation also invalidates jobs already posted to the event loop.
// A replacement navigation or a script-created parser inherits any delay
// on the parent's load event.
func (f *frame) cancelNavigation() {
	f.navSeq++
	if f.cancelNav != nil {
		f.cancelNav()
		f.cancelNav = nil
	}
}

// navigate starts loading req in f. Navigations other than javascript: and
// fragment ones complete asynchronously; a later navigation cancels an
// earlier one still in flight.
func (f *frame) navigate(req *navRequest, initiator *Context) {
	if f.discarded || f.discarding || f.ctx != nil && (f.ctx.disposing || f.ctx.inBeforeUnload) {
		return
	}
	p := f.page
	if !req.reload {
		f.lazy = nil // a new navigation supersedes any deferred source
	}
	u := req.url
	cur := f.ctx
	if u.Scheme == "javascript" {
		if f.element != nil && (f.element.Data == "object" || f.element.Data == "embed") {
			return
		}
		if cur != nil && !cur.disposed {
			src := percentDecode(strings.TrimPrefix(u.String(), "javascript:"))
			// A new navigation or document.open() before the task
			// runs cancels it, including a write to the initial blank.
			seq, gen := f.navSeq, cur.parseGen
			delay := f.initialLoad && !req.lazyFrame && f.owner != nil && f.owner.delayLoad()
			p.post(func() {
				if delay {
					defer f.owner.undelayLoad()
				}
				// A non-string result leaves the initial document in
				// place. Report its load only after the script has run.
				defer f.finishInitialBlank(cur, seq, gen)
				if cur.disposed || f.navSeq != seq || cur.parseGen != gen || !cur.javascriptURLAllowed(src, initiator) {
					return
				}
				v, err := cur.runScriptSource(src, "javascript:")
				// A string result becomes the frame's new document, at
				// the URL of the one it replaces, unless the script
				// started another navigation.
				if s, ok := stringOf(v); ok && err == nil && f.ctx == cur && !f.discarded && f.navSeq == seq && cur.parseGen == gen {
					cu := *cur.url
					res := literalHTML(s)
					res.javascriptURL = true
					f.navigate(&navRequest{url: &cu, content: res, replace: true, histIndex: -1, lazyFrame: req.lazyFrame}, cur)
				}
			})
		}
		return
	}
	if u.Scheme == "blob" && initiator != nil && urlOrigin(u) != initiator.origin() {
		return // only the blob URL's origin may navigate to it
	}
	req.bindBlob(p.b, cur, initiator)
	// navigation.go: fragment navigations (synchronous) and the navigate event.
	if req.content == nil && cur != nil && !cur.disposed {
		before := cur.url
		if !cur.beginNavigation(req, initiator) {
			// A same-document navigation can settle on the initial
			// blank document before a deferred source ever started.
			if f.initialLoad && cur.url != before && isAboutBlank(cur.url) {
				seq, gen := f.navSeq, cur.parseGen
				cur.queueTask(0, func() { f.finishInitialBlank(cur, seq, gen) })
			}
			return
		}
	}
	f.cancelNavigation()
	seq := f.navSeq
	ctx, cancel := context.WithCancel(p.lifetime)
	f.cancelNav = cancel
	if req.lazyFrame {
		f.stopDelay()
	} else {
		f.delayOwnerLoad()
	}
	loaderID := newLoaderID()
	p.emit(FrameEvent{Kind: FrameNavigating, Frame: Frame{f}, URL: u.String(), LoaderID: loaderID})
	// superseded reports (and drops) a navigation a later one replaced.
	superseded := func() bool {
		if f.discarded || seq != f.navSeq {
			p.emit(FrameEvent{Kind: FrameAborted, Frame: Frame{f}, URL: u.String(), LoaderID: loaderID})
			return true
		}
		return false
	}
	// Finish the running script, but abandon the document being
	// replaced. Its readystatechange can supersede this navigation.
	if f.element != nil && cur != nil && cur.loadPending {
		if req.submitter != nil && req.submitter != cur {
			// A form targeting another document plans a navigation.
			// The target's current script still sees the old ready state.
			cur.post(func() {
				if f.ctx == cur && !f.discarded && seq == f.navSeq && cur.loadPending {
					cur.abortFrameLoad()
				}
			})
		} else {
			cur.abortFrameLoad()
			if superseded() {
				return
			}
		}
	}
	var in *Context
	if f.parent != nil {
		in = f.parent.ctx
	}
	required := f.requiredCSP(in)
	if req.content != nil || u.Scheme == "about" {
		p.post(func() {
			if superseded() {
				return
			}
			f.cancelNav = nil
			cancel()
			res := req.content
			if res == nil && u.Scheme == "about" && u.Opaque == "srcdoc" {
				// Traverse to the original markup, even if the attribute
				// has since changed. The container supplies the origin.
				e := req.histEntry
				if req.reload {
					e = p.frameHistory(f).current()
				}
				if e != nil {
					res = literalHTML(e.srcdoc)
					initiator = in
				}
			}
			if res == nil {
				res = literalHTML("")
			}
			res.url, res.status, res.loaderID = u, 200, loaderID
			res.from = req.makerPolicy(initiator, in, f.ctx)
			if required != nil {
				res.policy = &responsePolicy{required: required, csp: []*cspPolicy{required}}
			}
			f.commit(res, initiator, req)
		})
		return
	}
	checkAncestors := f.parent != nil && !req.browserUI && req.method != http.MethodPost
	abort := func(recursive bool) {
		p.emit(FrameEvent{Kind: FrameAborted, Frame: Frame{f}, URL: u.String(), LoaderID: loaderID})
		f.stopDelay()
		// A response without a document doesn't settle navigation
		// promises, or dispatch navigatesuccess or navigateerror.
		if recursive && cur != nil && !cur.disposed {
			cur.navAbortOngoing(false)
		}
	}
	if checkAncestors && f.repeatsURL(u, true) {
		f.cancelNav = nil
		cancel()
		abort(true)
		return
	}
	if req.method == "" {
		req.method = http.MethodGet
	}
	requests := p.requestStarted()
	// The fetch destination (a popup's is a document) and the initiating
	// document (the container's for a child frame's own navigations).
	req.nested = f.parent != nil
	if f.element != nil {
		switch f.element.Data {
		case "frame", "object", "embed":
			req.frameDest = f.element.Data
		}
	}
	src := initiator
	if src == nil {
		src = req.initiator
	}
	if src != nil {
		req.initiatorURL = src.siteURL()
		_, req.userActivated = src.activationState()
	} else if f.owner != nil {
		req.initiatorURL = f.owner.siteURL()
	}
	if src == nil {
		src = f.owner
	}
	req.nav = &navLimits{embedder: in, submitter: req.submitter, initiator: src}
	if required != nil {
		req.nav.required, req.nav.embedderOrigin = required, in.origin()
	}
	req.asked(src, in, cur)
	// The embedder opens a separate tab for a popup's WindowOpenEvent.
	if !f.popup {
		req.download = req.downloadPolicy(p.b, src)
	}
	l := f.laneFor(urlOrigin(req.url))
	go func() {
		defer cancel()
		res, err := p.fetchDocument(ctx, req, loaderID)
		p.tasks.push(l, func() {
			requests.finished()
			if superseded() {
				res.closePDF()
				return
			}
			f.cancelNav = nil
			// A redirect can lead back to an ancestor even when the
			// original URL was safe. Check the final URL on the page loop.
			recurs := err == nil && checkAncestors && res.url != u && res.url.Scheme != "about" && f.repeatsURL(res.url, true)
			if recurs || errors.Is(err, ErrDownload) || errors.Is(err, errNoDocument) {
				res.closePDF()
				abort(recurs)
				return
			}
			if err == nil && !f.framingAllowed(res) {
				res.closePDF()
				err = errFraming
			}
			// A PDF source attribute must never turn an unexpected HTML
			// response into an executable document.
			if err == nil && initiator == in && (req.frameDest == "object" || req.frameDest == "embed") && res.pdf == nil {
				abort(false)
				return
			}
			if err != nil {
				p.log.Debug("frame navigation failed", "url", u.String(), "err", err)
				p.emit(FrameEvent{Kind: FrameFailed, Frame: Frame{f}, URL: u.String(), LoaderID: loaderID, Err: err})
				res = &fetchedDocument{url: u, status: 0, contentType: "text/html", opaque: isPolicyError(err)} // the error page
			} else {
				res.loaderID = loaderID
				if inheritsPolicy(res.url) {
					res.from = req.makerPolicy(src, in, f.ctx)
				}
			}
			res.askedBy = req.askedBy
			f.commit(res, initiator, req)
		})
	}()
}

func (f *frame) commit(res *fetchedDocument, initiator *Context, req *navRequest) {
	f.inheritEncoding(res) // encoding.go
	// perf_nav.go: the fetch timing goes to the new document's context.
	f.page.nextNavTiming = res.timing
	f.page.nextController = res.controller // serviceworker.go: taken by newDocument
	nc := f.newDocument(res, initiator, req)
	if nc == nil {
		f.page.nextNavTiming = nil
		return
	}
	f.page.nextNavTiming = nil
	nc.charset = res.encoding
	nc.setRefresh(res.refresh)
	nc.loadResponseLinks(res.links)
	nc.load()
}

// repeatsURL compares with ancestor documents, ignoring fragments. The
// iframe src steps skip even the first match. For script navigations allow
// one match, like Chromium, but stop a page creating copies of itself down
// the frame tree (including through a redirect). POSTs can return different
// documents at each level.
func (f *frame) repeatsURL(u *url.URL, allowOne bool) bool {
	for a := f.parent; a != nil; a = a.parent {
		if a.ctx != nil && sameDocumentURL(a.ctx.url, u) {
			if !allowOne {
				return true
			}
			allowOne = false
		}
	}
	return false
}

// requestNavigation navigates f on behalf of initiator: the page's top-level
// browsing context goes through the page's navigation, others load in place.
func (f *frame) requestNavigation(req *navRequest, initiator *Context) {
	if f.discarded || f.discarding || initiator != nil && !initiator.mayNavigate(f) {
		return
	}
	if f.parent == nil && !f.popup {
		if req.nav == nil {
			req.nav = &navLimits{initiator: initiator}
		}
		f.page.requestNavigation(req)
		return
	}
	if f.popup {
		f.announceNavigation(req, initiator)
	}
	f.navigate(req, initiator)
}

// announceNavigation tells the embedder, which shows popup f in a page of
// its own, that another window's document navigates it.
func (f *frame) announceNavigation(req *navRequest, initiator *Context) {
	src := req.initiator
	if src == nil {
		src = initiator
	}
	if src == nil || req.url == nil || isAboutBlank(req.url) || req.url.Scheme == "javascript" {
		return
	}
	if by := src.bctx(); by == nil || by.top() == f {
		return // (the embedder's page does that itself)
	}
	if u, ok := src.admitPopup(req); ok {
		f.page.emit(WindowNavigatedEvent{WindowOpenEvent{URL: u.String(), Origin: src.origin(), Sandbox: Sandbox{f.sandbox}, Window: f.window}})
	}
}

// admitPopup checks the request for a window's document while the document
// that makes it is known: the embedder loads its URL in a page of its own.
func (c *Context) admitPopup(req *navRequest) (*url.URL, bool) {
	p := c.page
	r := resourceRequest{url: req.url, typ: "Popup", method: req.method, initiator: c.siteURL(),
		nav: &navLimits{submitter: req.submitter, initiator: c}}
	if req.url.Scheme == "file" && !p.b.localFileAllowed(&r) {
		return nil, false
	}
	u, err := p.admit(&r, req.url, false) // security_policy.go
	if err != nil {
		p.log.Debug("popup blocked", "url", req.url.String(), "err", err)
		return nil, false
	}
	return u, true
}

// requestNavigation navigates the browsing context showing c.
func (c *Context) requestNavigation(req *navRequest) {
	f := c.bctx()
	if f == nil {
		c.page.requestNavigation(req)
		return
	}
	if f.ctx != c || c.disposed {
		return // documents that are no longer shown can't navigate
	}
	if i := req.initiator; i != nil && i != c && !i.mayNavigate(f) {
		return // (a script of another document set location)
	}
	f.requestNavigation(req, c)
}

// navigateTarget navigates the browsing context named by a link or form
// target ("" and _self: c's own).
func (c *Context) navigateTarget(target string, req *navRequest) {
	t := strings.TrimSpace(target)
	f := c.bctx()
	switch strings.ToLower(t) {
	case "", "_self":
		c.requestNavigation(req)
		return
	case "_parent":
		if f != nil && f.parent != nil {
			f.parent.requestNavigation(req, c)
			return
		}
		c.requestNavigation(req)
		return
	case "_top":
		if f != nil {
			f.top().requestNavigation(req, c)
			return
		}
		c.requestNavigation(req)
		return
	case "_blank":
		c.openAuxiliary(req, "", req.noopener)
		return
	}
	if nf := c.findFrame(t); nf != nil {
		nf.requestNavigation(req, c)
		return
	}
	c.openAuxiliary(req, t, req.noopener)
}

// relNoOpener applies a link's or form's rel to a navigation request: a
// new window it opens gets no opener with noopener or noreferrer, or for
// target=_blank without rel=opener (as in Chrome). (noreferrer's referrer:
// navigationReferrer.)
func relNoOpener(el *html.Node, target string, req *navRequest) {
	rel := strings.Fields(strings.Map(asciiLower, attr(el, "rel")))
	has := func(k string) bool { return slices.Contains(rel, k) }
	req.noopener = has("noreferrer") || has("noopener") ||
		strings.EqualFold(strings.TrimSpace(target), "_blank") && !has("opener")
}

// findFrame finds a browsing context of the page by name.
func (c *Context) findFrame(name string) *frame {
	if name == "" {
		return nil
	}
	var found *frame
	var walk func(f *frame)
	walk = func(f *frame) {
		if found != nil || f == nil || f.discarded {
			return
		}
		if f.name == name {
			found = f
			return
		}
		if f.ctx != nil {
			for _, ch := range f.ctx.childFrames() {
				walk(ch)
			}
		}
	}
	pf := c.page.pf()
	group := 0
	if f := c.bctx(); f != nil {
		group = f.top().group
	}
	for _, t := range append([]*frame{pf.top}, pf.popups...) {
		if t != nil && t.group == group {
			walk(t)
		}
	}
	return found
}

// openAuxiliary creates a popup; with noopener it has no opener and starts
// its own browsing context group (its name isn't visible to ours).
func (c *Context) openAuxiliary(req *navRequest, name string, noopener bool) *frame {
	p := c.page
	about, sandbox := "about:blank", c.popupSandbox()
	if req != nil && req.url != nil {
		about = req.url.String()
	}
	if !c.mayOpenPopup(about) {
		return nil
	}
	if req != nil && req.nav != nil && req.nav.initiator != nil {
		// (of a script of another document that calls this one's open)
		if !req.nav.initiator.mayOpenPopup(about) {
			return nil
		}
		sandbox |= req.nav.initiator.popupSandbox()
	}
	if req != nil && req.url != nil && req.url.Scheme != "javascript" {
		u, ok := c.admitPopup(req)
		if !ok {
			return nil
		}
		req.url = u
	}
	pf := p.pf()
	pf.opened++
	f := &frame{page: p, popup: true, window: pf.opened, name: name, sandbox: sandbox}
	if noopener {
		pf.groups++
		f.group = pf.groups
	} else {
		f.opener = c.bctx()
		if f.opener != nil {
			f.group = f.opener.top().group
		}
	}
	pf.popups = append(pf.popups, f)
	f.loadInitialBlank(c)
	p.emit(FrameEvent{Kind: FrameCreated, Frame: Frame{f}, URL: "about:blank", Context: f.ctx})
	if req != nil && req.url != nil {
		if !isAboutBlank(req.url) {
			f.navigate(req, c)
		}
		p.emit(WindowOpenEvent{URL: req.url.String(), Origin: c.origin(), Sandbox: Sandbox{f.sandbox}, Window: f.window})
	}
	return f
}

// isChildBrowsingContext reports whether c is shown in an iframe or popup
// (it has its own list of session history entries).
func (c *Context) isChildBrowsingContext() bool {
	f := c.bctx()
	return f != nil && (f.parent != nil || f.popup)
}

// ---------------------------------------------------------------------------
// Load event

// abortFrameLoad stops "the end" even when parsing has finished and
// the document is waiting for a deferred script, image, or child frame.
// A superseding navigation keeps the delay on the parent.
func (c *Context) abortFrameLoad() {
	c.loadPending = false
	c.parserAborted = c.parsing || c.scriptParser != nil
	c.parseGen++
	c.abortParser()
	if s := c.scriptParser; s != nil {
		s.lp.stop()
		c.scriptParser = nil
	}
	c.fr.loadWaiter = nil
	if c.readyState != "complete" {
		c.setReadyState("complete")
	}
}

// finishLoad runs the rest of the load steps once the load event can fire,
// then reports the load to the container.
func (c *Context) finishLoad(gen int) {
	if c.disposed || c.parseGen != gen {
		return
	}
	// Resolve backgrounds only once pending style and script events have
	// run. Flushing layout earlier can change which sheet a pending
	// <style> load event observes. Images can delay load in turn.
	if c.fr == nil || c.fr.delayCount == 0 {
		c.loadBackgroundImages()
	}
	if c.fr != nil && c.fr.delayCount > 0 {
		// Recheck when the task runs. A microtask can add another
		// load blocker after the last one releases the delay.
		c.fr.loadWaiter = func() { c.finishLoad(gen) }
		return
	}
	// A navigation started from a load listener delays the parent
	// in its own right. Release only the delay of this document.
	f := c.bctx()
	var delayed *Context
	if f != nil && f.ctx == c && !f.creating {
		delayed, f.delaying = f.delaying, nil
	}
	c.dispatchLoad(gen)
	if delayed != nil {
		delayed.undelayLoad()
	}
	if wf := c.webfonts; wf != nil && wf.afterLoad != nil {
		c.fontTask(wf.afterLoad)
		wf.afterLoad = nil
	}
}

func (f *frame) finishInitialBlank(c *Context, seq, gen int) {
	if f.initialLoad && f.ctx == c && !c.disposed && c.fr != nil && c.fr.initialBlank &&
		f.navSeq == seq && c.parseGen == gen && f.cancelNav == nil && f.lazy == nil {
		f.fireElementLoad()
	}
}

func (f *frame) fireElementLoad() {
	o := f.owner
	if f.discarded || o == nil || o.disposed || f.element == nil {
		return
	}
	f.initialLoad = false
	if f.ctx != nil {
		f.ctx.iframeLoadInProgress = true // document.open() now mutes the load
		defer func(c *Context) { c.iframeLoadInProgress = false }(f.ctx)
	}
	o.fire(f.element, "load", false, false)
}

func (f *frame) delayOwnerLoad() {
	o := f.owner
	if f.delaying != nil || o == nil || o.disposed || o.readyState == "complete" {
		return
	}
	f.delaying = o
	o.fx().delayCount++
}

func (f *frame) stopDelay() {
	o := f.delaying
	if o == nil {
		return
	}
	f.delaying = nil
	o.undelayLoad()
}

// ---------------------------------------------------------------------------
// Frame elements

func isFrameElement(n *html.Node) bool {
	return n != nil && n.Type == html.ElementNode && n.Namespace == "" &&
		(n.Data == "iframe" || n.Data == "frame" || pdfSource(n) != "")
}

// childFrames lists the frames of c's document in tree order.
func (c *Context) childFrames() []*frame {
	r := c.fr
	if r == nil || len(r.children) == 0 {
		return nil
	}
	// (a frame made or discarded sets listVersion to -1)
	if r.listVersion == c.childListVersion && r.list != nil {
		return r.list
	}
	var out []*frame
	for n, f := range r.children {
		if !f.discarded && c.isConnected(n) {
			out = append(out, f)
		}
	}
	if len(out) > 1 {
		// (in tree order)
		out = out[:0]
		c.walkShadowIncluding(c.doc, func(n *html.Node) {
			if f := r.children[n]; f != nil && !f.discarded {
				out = append(out, f)
			}
		})
	}
	r.list = out
	r.listVersion = c.childListVersion
	return out
}

func (c *Context) frameOf(n *html.Node) *frame {
	if c.fr == nil || n == nil {
		return nil
	}
	if f := c.fr.children[n]; f != nil && !f.discarded {
		return f
	}
	return nil
}

// framesConnected creates browsing contexts for the frame elements of a
// subtree that became connected.
func (c *Context) framesConnected(n *html.Node) {
	if c.disposed || !c.hasRealm() || c.bctx() == nil {
		return
	}
	var els []*html.Node
	c.walkShadowIncluding(n, func(e *html.Node) {
		if isFrameElement(e) {
			els = append(els, e)
		}
	})
nextFrame:
	for _, e := range els {
		for _, root := range c.fr.unloading {
			if c.hostIncludingContains(root, e) {
				continue nextFrame
			}
		}
		if f := c.frameOf(e); (f == nil || f.discarding) && c.isConnected(e) {
			c.createChildFrame(e)
		}
	}
}

func (c *Context) createChildFrame(el *html.Node) {
	r := c.fx()
	f := &frame{page: c.page, parent: c.bctx(), owner: c, element: el, name: attr(el, "name"), initialLoad: true}
	r.children[el] = f
	r.listVersion = -1
	f.loadInitialBlank(c)
	if f.discarded {
		return
	}
	c.page.emit(FrameEvent{Kind: FrameCreated, Frame: Frame{f}, URL: "about:blank", Context: f.ctx})
	if c.loadType == "traverse" && c.parsing && el.Data == "iframe" && c.restoreChildHistory(f) {
		return
	}
	f.processAttributes(true)
}

// processAttributes navigates a frame to its srcdoc or src.
func (f *frame) processAttributes(initial bool) {
	el, c := f.element, f.owner
	if f.discarded || f.discarding || c == nil || c.disposed {
		return
	}
	f.lazy = nil
	if sd, ok := getAttr(el, "srcdoc"); ok && el.Data == "iframe" {
		replace := f.ctx != nil && (!f.ctx.completelyLoaded() || f.ctx.href() == "about:srcdoc")
		f.navigateSource(&navRequest{url: aboutSrcdocURL, content: literalHTML(sd), replace: replace, histIndex: -1})
		return
	}
	var u *url.URL
	src := attr(el, "src")
	if el.Data == "object" {
		src = attr(el, "data")
	}
	if src = strings.TrimSpace(src); src != "" {
		if r, err := c.resolve(src); err == nil && usableURL(r) {
			u = r
		}
	}
	if u == nil || isAboutBlank(u) {
		if initial {
			f.navigateSource(&navRequest{url: aboutBlankURL, initialBlank: true})
			return
		}
		u = aboutBlankURL
	} else if f.repeatsURL(u, false) {
		return
	}
	replace := f.ctx != nil && !f.ctx.completelyLoaded()
	f.navigateSource(&navRequest{url: u, method: http.MethodGet, referrer: c.navigationReferrer(el), fromElement: true, histIndex: -1, replace: replace})
}

// Resolve the URL at attribute processing time, even if a later change
// to the base URL precedes the first intersection. A lazy frame keeps
// its initial about:blank document and never delays its owner's load.
func (f *frame) navigateSource(req *navRequest) {
	c := f.owner
	if f.element.Data == "iframe" && strings.EqualFold(attr(f.element, "loading"), "lazy") &&
		!c.page.scriptsOff() && !c.sandboxed(sandboxScripts) {
		req.lazyFrame = true
		f.lazy = req
		c.watchLazyLoad(f.element)
		return
	}
	f.loadSource(req)
}

func (f *frame) loadSource(req *navRequest) {
	f.lazy = nil
	if req.initialBlank {
		f.fireElementLoad()
		return
	}
	f.navigate(req, f.owner)
}

func usableURL(u *url.URL) bool {
	switch u.Scheme {
	case "http", "https", "ws", "wss":
		return u.Host != ""
	case "":
		return false
	}
	return true
}

// frameAttrChanged re-navigates a frame whose source changed. A plug-in
// can also switch between an ordinary image and a PDF.
func (c *Context) frameAttrChanged(n *html.Node, name string) {
	if name == "loading" && isHTMLTag(n, "iframe") {
		if f := c.frameOf(n); f != nil && f.lazy != nil && !strings.EqualFold(attr(n, "loading"), "lazy") {
			f.loadSource(f.lazy)
		}
		return
	}
	if isHTMLTag(n, "embed") && (name == "src" || name == "type") ||
		isHTMLTag(n, "object") && (name == "data" || name == "type") {
		f := c.frameOf(n)
		if pdfSource(n) == "" {
			if f != nil {
				f.discard()
			}
		} else if f == nil {
			c.framesConnected(n)
		} else {
			f.processAttributes(false)
		}
		return
	}
	if c.fr == nil || (name != "src" && name != "srcdoc") || !isFrameElement(n) {
		return
	}
	f := c.frameOf(n)
	if f == nil {
		return
	}
	if name == "src" && n.Data == "iframe" && hasAttr(n, "srcdoc") {
		return
	}
	f.processAttributes(false)
}

// disconnectFrames runs before detaching the subtree. Unload handlers
// may move another frame out of it or try to create new frames within it.
// Collect first, recheck each owner and suppress loads under this root
// until the last callback returns.
func (c *Context) disconnectFrames(n *html.Node, childrenOnly bool) {
	if c.fr == nil || len(c.fr.children) == 0 {
		return
	}
	r := c.fr
	var fs []*frame
	collect := func(e *html.Node) {
		if f := r.children[e]; f != nil && !f.discarding {
			fs = append(fs, f)
		}
	}
	if childrenOnly {
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			c.walkShadowIncluding(child, collect)
		}
	} else {
		c.walkShadowIncluding(n, collect)
	}
	if len(fs) == 0 {
		return
	}
	r.unloading = append(r.unloading, n)
	defer func() {
		last := len(r.unloading) - 1
		r.unloading[last] = nil
		r.unloading = r.unloading[:last]
	}()
	for _, f := range fs {
		if r.children[f.element] == f && c.hostIncludingContains(n, f.element) {
			f.discard()
		}
	}
}

// discard destroys a browsing context and its descendants.
func (f *frame) discard() {
	if f.discarded || f.discarding {
		return
	}
	// Keep contentWindow and contentDocument reachable during pagehide
	// and unload. The callbacks may move or even reattach the element,
	// in which case the new frame owns its slot by the time we return.
	f.discarding = true
	f.lazy = nil
	f.cancelNavigation()
	f.stopDelay()
	if f.ctx != nil {
		f.ctx.dispose()
	}
	f.discarded = true
	f.discarding = false
	if o := f.owner; o != nil && o.fr != nil && f.element != nil && o.fr.children[f.element] == f {
		delete(o.fr.children, f.element)
		o.fr.listVersion = -1
		o.fr.list = nil
	}
	if f.popup {
		pf := f.page.pf()
		for i, x := range pf.popups {
			if x == f {
				pf.popups = without(pf.popups, i)
				break
			}
		}
	}
	for r := range f.proxies {
		delete(r.winFrames, f)
	}
	delete(f.page.frameHist, f) // its session history goes with it
	f.page.emit(FrameEvent{Kind: FrameDestroyed, Frame: Frame{f}})
}

// discardChildFrames is called when c's document is unloaded.
func (c *Context) discardChildFrames() {
	if c.fr == nil || len(c.fr.children) == 0 {
		return
	}
	parent := c.histFor().current()
	for i, f := range c.childFrames() {
		h := c.page.frameHist[f]
		f.discard()
		if parent == nil || parent.ctx() != c || h.current() == nil {
			continue
		}
		if len(h.entries) > 1 || len(h.current().nested) > 0 {
			parent.nested = append(parent.nested, nestedHistory{i, f.name, h})
		}
	}
	for _, f := range c.fr.children {
		f.discard()
	}
}

// ---------------------------------------------------------------------------
// Window

// windowFor returns how browsing context f's window is seen from c: c's own
// global object, or a WindowProxy.
func (c *Context) windowFor(f *frame) js.Value {
	if f == nil || f.ctx == nil {
		return js.Null
	}
	if f.ctx == c {
		return c.window().Value()
	}
	r := c.fx()
	if p := f.proxies[r]; p != nil {
		return p.Value()
	}
	p := c.newWindowProxy(&windowProxy{c: c, f: f})
	if f.proxies == nil {
		f.proxies = map[*frameRealm]*js.Object{}
	}
	f.proxies[r] = p
	if !f.discarded {
		r.winFrames[f] = true
	}
	c.page.proxyFrames.Set(p, f)
	return p.Value()
}

// windowProxyFactory builds a WindowProxy as a JavaScript Proxy whose traps
// call windowProxy's methods (string keys) or, for symbol keys and
// descriptors, the target Window when it is same-origin.
const windowProxyFactory = `'use strict'; (function (get, set, has, del, keys, target) {
  const sym = (k) => typeof k === 'symbol';
  return new Proxy(Object.create(null), {
    get(t, k) { if (sym(k)) { const w = target(); return w ? w[k] : undefined; } return get(k); },
    set(t, k, v) { if (sym(k)) { const w = target(); if (w) w[k] = v; return true; } return set(k, v); },
    has(t, k) { if (sym(k)) { const w = target(); return w ? k in w : false; } return has(k); },
    deleteProperty(t, k) { if (sym(k)) { const w = target(); return w ? delete w[k] : true; } return del(k); },
    ownKeys(t) { const w = target(); return w ? Reflect.ownKeys(w) : keys(); },
    getOwnPropertyDescriptor(t, k) {
      const w = target();
      if (w) return Reflect.getOwnPropertyDescriptor(w, k);
      if (!sym(k) && has(k)) return { value: get(k), writable: false, enumerable: false, configurable: true };
      return undefined;
    },
    defineProperty(t, k, d) { const w = target(); return w ? Reflect.defineProperty(w, k, d) : false; },
    getPrototypeOf(t) { const w = target(); return w ? Object.getPrototypeOf(w) : null; },
    setPrototypeOf() { return false; },
    preventExtensions() { return false; },
  });
})`

func (c *Context) newWindowProxy(w *windowProxy) *js.Object {
	r := c.fx()
	if r.proxyFactory == nil {
		v, err := c.realm().RunBuiltin("scout:windowproxy", windowProxyFactory)
		if err != nil {
			panic(err)
		}
		r.proxyFactory, _ = assertFunction(v)
	}
	vm := c.realm()
	fn := func(f js.Func) js.Value { return newFn(vm, "", f) }
	p, err := r.proxyFactory(js.Undefined,
		fn(func(call *js.Call) (js.Value, error) { return w.Get(call.String(0)), nil }),
		fn(func(call *js.Call) (js.Value, error) { return js.Bool(w.Set(call.String(0), call.Arg(1))), nil }),
		fn(func(call *js.Call) (js.Value, error) { return js.Bool(w.Has(call.String(0))), nil }),
		fn(func(call *js.Call) (js.Value, error) { return js.Bool(w.Delete(call.String(0))), nil }),
		fn(func(call *js.Call) (js.Value, error) { return strArray(vm, w.Keys()).Value(), nil }),
		// Not newFn: it would map the Window back to this very proxy.
		jsport.NewFn(vm, "", func(call *js.Call) (js.Value, error) {
			if s := w.target(); s != nil && sameOrigin(w.c, s) {
				return s.window().Value(), nil
			}
			return js.Null, nil
		}),
	)
	if err != nil {
		panic(err)
	}
	// HTML's WindowProxy [[GetOwnProperty]] and [[DefineOwnProperty]] are
	// the Window's, which a proxy's invariants would not allow: defining a
	// non-configurable property threw, and `document` read as configurable
	p.Object().SetProxyUnchecked()
	return p.Object()
}

var crossOriginWindowProps = map[string]bool{"window": true, "self": true, "location": true, "close": true,
	"closed": true, "focus": true, "blur": true, "frames": true, "length": true, "top": true, "opener": true,
	"parent": true, "postMessage": true}

// windowMember reports whether every Window has the property key.
func windowMember(key string) bool {
	for _, o := range []string{"window", "Window.prototype", "EventTarget.prototype"} {
		if _, ok := surfaceIndex()[o].rank[key]; ok {
			return true
		}
	}
	switch key { // Object.prototype
	case "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString", "toString", "valueOf",
		"__proto__", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__":
		return true
	}
	return false
}

// windowProxy forwards to the current Window of a browsing context.
type windowProxy struct {
	c *Context
	f *frame
}

func (w *windowProxy) target() *Context {
	s := w.f.ctx
	if s == nil || !s.hasRealm() {
		return nil
	}
	return s
}

// frameMember returns a member of the Window that tells about the frame
// tree. The Window's own accessors for these are in installFrameWindow. This
// needs no realm of s: ad scripts search the whole frame tree through
// frames, length and names. It is also what a cross-origin read gives,
// where a property that the page put in its place doesn't show.
func (w *windowProxy) frameMember(s *Context, key string) (js.Value, bool) {
	f := s.bctx()
	if f == nil {
		return js.Undefined, false
	}
	switch key {
	case "window", "self", "frames":
		return w.c.windowFor(f), true
	case "top":
		return w.c.windowFor(f.top()), true
	case "parent":
		if f.parent != nil {
			f = f.parent
		}
		return w.c.windowFor(f), true
	case "opener":
		if f.opener == nil || f.opener.discarded {
			return js.Null, true
		}
		return w.c.windowFor(f.opener), true
	case "closed":
		return js.Bool(f.discarded), true
	case "length":
		return js.Int(int64(len(s.childFrames()))), true
	}
	return js.Undefined, false
}

func (w *windowProxy) Get(key string) js.Value {
	s := w.target()
	if s == nil {
		return js.Undefined
	}
	if s == w.c {
		return jsGet(s.window(), key)
	}
	same := sameOrigin(w.c, s)
	if !same || s.deferred {
		if v, ok := w.frameMember(s, key); ok {
			return v
		}
		// (a member of every window goes before a frame's name)
		if f := s.namedFrame(key); f != nil && !crossOriginWindowProps[key] && (!same || !windowMember(key)) {
			return w.c.windowFor(f)
		}
	}
	if !same && key == "location" {
		return w.c.crossOriginLocation(w.f)
	}
	if !same && !crossOriginWindowProps[key] {
		if key == "then" {
			return js.Undefined
		}
		w.c.throwDOM("SecurityError", fmt.Sprintf("Failed to read a named property '%s' from 'Window': Blocked a frame with origin \"%s\" from accessing a cross-origin frame.", key, w.c.origin()))
	}
	var v js.Value
	w.c.callIn(s, func() {
		defer w.c.pushRealm(w.c)()
		v = jsGet(s.window(), key)
	})
	if v.IsUndefined() {
		return js.Undefined
	}
	return w.c.importValue(s, v)
}

func (w *windowProxy) Set(key string, val js.Value) bool {
	s := w.target()
	if s == nil {
		return false
	}
	if !sameOrigin(w.c, s) && key != "location" {
		w.c.throwDOM("SecurityError", fmt.Sprintf("Failed to set a named property '%s' on 'Window': Blocked a frame with origin \"%s\" from accessing a cross-origin frame.", key, w.c.origin()))
	}
	v := s.importValue(w.c, val)
	ok := true
	w.c.callIn(s, func() {
		defer w.c.pushRealm(w.c)()
		var err error
		// (false for a read-only property: the assignment throws in
		// strict code only)
		if ok, err = s.window().TrySet(key, v); err != nil {
			throwErr(err)
		}
	})
	return ok
}

func (w *windowProxy) Has(key string) bool {
	s := w.target()
	if s == nil {
		return false
	}
	if !sameOrigin(w.c, s) {
		if crossOriginWindowProps[key] || s.namedFrame(key) != nil {
			return true
		}
		if key == "then" {
			return false
		}
		w.c.throwDOM("SecurityError", fmt.Sprintf("Failed to read a named property '%s' from 'Window': Blocked a frame with origin \"%s\" from accessing a cross-origin frame.", key, w.c.origin()))
	}
	return s.hasProperty(s.window(), key)
}

func (w *windowProxy) Delete(key string) bool {
	s := w.target()
	if s == nil || !sameOrigin(w.c, s) {
		return false
	}
	ok := true
	w.c.callIn(s, func() { ok = s.window().Delete(key) == nil })
	return ok
}

func (w *windowProxy) Keys() []string {
	s := w.target()
	if s == nil {
		return nil
	}
	if !sameOrigin(w.c, s) {
		var keys []string
		for i := range s.childFrames() {
			keys = append(keys, strconv.Itoa(i))
		}
		for k := range crossOriginWindowProps {
			keys = append(keys, k)
		}
		sort.Strings(keys[len(s.childFrames()):])
		return keys
	}
	var keys []string
	w.c.callIn(s, func() { keys = keysOf(s.window()) })
	return keys
}

// installFrameWindow defines the window members that depend on the frame
// tree, the HTMLIFrameElement/HTMLFrameElement content accessors and window
// named access to child frames. It runs at the end of installWindow.
func (c *Context) installFrameWindow() {
	vm := c.realm()
	w := c.window()
	get := func(name string, fn func() js.Value) {
		_ = defineAccessorProp(w, name, newFn(vm, "", func(*js.Call) (js.Value, error) { return fn(), nil }), js.Undefined, true, true)
	}
	replaceable := func(name string, fn func() js.Value) { c.defineReplaceable(w, name, fn) }
	// top is [LegacyUnforgeable]
	_ = defineAccessorProp(w, "top", newFn(vm, "", func(*js.Call) (js.Value, error) {
		if f := c.bctx(); f != nil {
			return c.windowFor(f.top()), nil
		}
		return w.Value(), nil
	}), js.Undefined, c.worker != nil, true)
	replaceable("parent", func() js.Value { // [Replaceable]
		if f := c.bctx(); f != nil && f.parent != nil {
			return c.windowFor(f.parent)
		}
		return w.Value()
	})
	get("frameElement", func() js.Value {
		f := c.bctx()
		if f == nil || f.element == nil || f.owner == nil || f.discarded || f.owner.disposed || !sameOrigin(c, f.owner) {
			return js.Null
		}
		return c.importValue(f.owner, f.owner.wrap(f.element))
	})
	replaceable("opener", func() js.Value {
		if f := c.bctx(); f != nil && f.opener != nil && !f.opener.discarded {
			return c.windowFor(f.opener)
		}
		return js.Null
	})
	get("closed", func() js.Value {
		f := c.bctx()
		return js.Bool(f != nil && f.discarded)
	})
	replaceable("length", func() js.Value { return js.Int(int64(len(c.childFrames()))) })
	_ = defineAccessorProp(w, "name", newFn(vm, "", func(*js.Call) (js.Value, error) {
		if f := c.bctx(); f != nil {
			return js.Str(f.name), nil
		}
		return js.Str(""), nil
	}), newFn(vm, "", func(call *js.Call) (js.Value, error) {
		if f := c.bctx(); f != nil {
			f.name = call.String(0)
		}
		return js.Undefined, nil
	}), true, true)

	replaceable("event", func() js.Value {
		if c.fr != nil && !c.fr.currentEvent.IsUndefined() {
			return c.fr.currentEvent
		}
		return js.Undefined
	})
	_ = w.Set("postMessage", newFn(vm, "postMessage", func(call *js.Call) (js.Value, error) {
		c.postMessage(call)
		return js.Undefined, nil
	}))
	_ = w.Set("open", newFn(vm, "open", func(call *js.Call) (js.Value, error) {
		return c.windowOpen(call)
	}))
	_ = w.Set("close", newFn(vm, "close", func(call *js.Call) (js.Value, error) {
		if f := c.bctx(); f != nil && f.popup && f.ctx == c {
			f.discard()
		}
		return js.Undefined, nil
	}))

	contentWindow := func(this js.Value) (js.Value, error) {
		if f := c.frameOf(c.nodeArg(this)); f != nil {
			return c.windowFor(f), nil
		}
		return js.Null, nil
	}
	contentDocument := func(this js.Value) (js.Value, error) {
		f := c.frameOf(c.nodeArg(this))
		if f == nil || f.ctx == nil || !sameOrigin(c, f.ctx) {
			return js.Null, nil
		}
		return c.importValue(f.ctx, f.ctx.wrap(f.ctx.doc)), nil
	}
	for _, name := range []string{"HTMLIFrameElement", "HTMLFrameElement", "HTMLObjectElement"} {
		if cl := c.classes()[name]; cl != nil {
			cl.getter("contentWindow", contentWindow)
			cl.getter("contentDocument", contentDocument)
		}
	}
}

// namedFrame returns the child browsing context that the property name of
// c's window means, an index or a name, or nil.
func (c *Context) namedFrame(name string) *frame {
	kids := c.childFrames()
	if len(kids) == 0 || name == "" {
		return nil
	}
	if i, err := strconv.Atoi(name); err == nil && strconv.Itoa(i) == name {
		if i >= 0 && i < len(kids) {
			return kids[i]
		}
		return nil
	}
	for _, f := range kids {
		if f.name == name {
			return f
		}
	}
	return nil
}

// postMessage queues a MessageEvent on c's window, from the calling realm.
func (c *Context) postMessage(call *js.Call) {
	if call.Len() == 0 { // (nothing is posted, not a message of undefined)
		c.throwType("Failed to execute 'postMessage' on 'Window': 1 argument required, but only 0 present.")
	}
	src := c.incumbent()
	targetOrigin := "/"
	if o, ok := asObj(call.Arg(1)); ok && !isNullish(o.Value()) {
		if t := jsGet(o, "targetOrigin"); !t.IsUndefined() {
			targetOrigin = toStr(t)
		}
	} else if a := call.Arg(1); !a.IsUndefined() {
		targetOrigin = toStr(a)
	}
	switch targetOrigin {
	case "*":
	case "/":
		if !sameOrigin(src, c) {
			return
		}
	default:
		// The URL parser's origin: a scheme's default port is dropped and
		// the host lowercased, so "https://example.com:443" matches.
		u, err := whatwgParse(targetOrigin, nil)
		if err != nil || u.origin() == "null" {
			c.throwDOM("SyntaxError", "Failed to execute 'postMessage' on 'Window': Invalid target origin '"+targetOrigin+"' in a call to 'postMessage'.")
		}
		if u.origin() != c.origin() {
			return
		}
	}
	vm := c.realm()
	data := call.Arg(0)
	var ports js.Value = vm.NewArray().Value()
	sent, done := c.page.beginShare()
	defer done()
	if prep, ok := assertFunction(jsGet(c.native(), "prepareWindowMessage")); ok {
		// polyfill.js: structured serialization with the transfer list.
		r, err := prep(js.Undefined, call.Args()...)
		if err != nil {
			throwErr(err)
		}
		o := toObj(r)
		data, ports = jsGet(o, "data"), jsGet(o, "ports")
	} else if c.helpers.structuredClone != nil {
		v, err := c.helpers.structuredClone(js.Undefined, data)
		if err != nil {
			throwErr(err)
		}
		data = v
	}
	typ := "message"
	if !sent.reaches(c) {
		typ, data, ports = "messageerror", js.Null, vm.NewArray().Value()
	} else if c.isolatedGroup {
		c.takePorts(ports) // shared_memory.go
	}
	origin := src.origin()
	var source js.Value = js.Null
	if f := src.bctx(); f != nil && !src.disposed { // a dead incumbent realm has no window
		source = c.windowFor(f)
	}
	c.queueTask(0, func() {
		ev := c.newEventObject("MessageEvent", typ, false, false)
		c.setEventField(ev, "data", data)
		c.setEventField(ev, "origin", origin)
		c.setEventField(ev, "source", source)
		c.setEventField(ev, "ports", ports)
		c.dispatch(c.window(), ev)
	})
}

// windowOpen implements window.open(url, target, features).
func (c *Context) windowOpen(call *js.Call) (js.Value, error) {
	raw := ""
	if a := call.Arg(0); !isNullish(a) {
		raw = toStr(a)
	}
	entry := c.incumbent()
	u := aboutBlankURL
	if strings.TrimSpace(raw) != "" {
		r, err := entry.resolveNav(raw)
		if err != nil {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'open' on 'Window': Unable to open a window with invalid URL '"+raw+"'.")
		}
		u = r
	}
	target := "_blank"
	if a := call.Arg(1); !isNullish(a) && toStr(a) != "" {
		target = toStr(a)
	}
	noopener, noreferrer := false, false
	if a := call.Arg(2); !isNullish(a) {
		for _, tok := range strings.FieldsFunc(strings.ToLower(toStr(a)), func(r rune) bool { return r == ',' || r == ' ' }) {
			k, v, _ := strings.Cut(tok, "=")
			on := v != "no" && v != "0" && v != "false"
			if k == "noopener" && on {
				noopener = true
			}
			if k == "noreferrer" && on {
				noopener, noreferrer = true, true
			}
		}
	}
	req := &navRequest{url: u, method: http.MethodGet, referrer: entry.navigationReferrer(nil), histIndex: -1,
		nav: &navLimits{initiator: entry}}
	if noreferrer {
		req.referrer = navigationReferrer{}
	}
	f := c.bctx()
	var nf *frame
	switch strings.ToLower(target) {
	case "_self":
		nf = f
	case "_parent":
		nf = f
		if f != nil && f.parent != nil {
			nf = f.parent
		}
	case "_top":
		if f != nil {
			nf = f.top()
		}
	case "_blank":
	default:
		nf = c.findFrame(target)
	}
	if nf == nil {
		name := target
		if strings.EqualFold(target, "_blank") {
			name = ""
		}
		nf = c.openAuxiliary(req, name, noopener)
		if nf == nil || noopener {
			return js.Null, nil
		}
		return c.windowFor(nf), nil
	}
	if (!isAboutBlank(u) || strings.TrimSpace(raw) != "") && (entry == c || entry.mayNavigate(nf)) {
		nf.requestNavigation(req, c)
	}
	return c.windowFor(nf), nil
}

// hyperlinkTarget is the browsing context name a link or form targets: its
// target attribute, else the document's <base target>.
func (c *Context) hyperlinkTarget(n *html.Node, attrName string) string {
	if t, ok := getAttr(n, attrName); ok {
		return t
	}
	if b := findFirst(c.doc, func(x *html.Node) bool { return isTag(x, "base") && hasAttr(x, "target") }); b != nil {
		return attr(b, "target")
	}
	return ""
}

// dispatchForeignEvent dispatches an event object of another realm (seen
// here as a proxy) at a target of c: the dispatch runs in c with its own
// event state; cancelation is reported back to the event's realm.
func (c *Context) dispatchForeignEvent(target, ev *js.Object) (js.Value, bool) {
	src, t := c.foreignTarget(ev.Value())
	if t == nil {
		return js.Undefined, false
	}
	aes := src.events.Get(t)
	if aes == nil {
		return js.Undefined, false
	}
	if aes.dispatching || !aes.initialized {
		c.throwDOM("InvalidStateError", "The event is already being dispatched or not initialized.")
	}
	es := &eventState{typ: aes.typ, bubbles: aes.bubbles, cancelable: aes.cancelable, composed: aes.composed,
		initialized: true, timeStamp: aes.timeStamp, class: aes.class, fields: map[string]js.Value{}}
	for k, v := range aes.fields {
		es.fields[k] = c.importValue(src, v)
	}
	c.events.Set(ev, es)
	aes.trusted = false
	aes.dispatching = true
	aes.target = src.importValue(c, target.Value())
	func() {
		defer func() {
			aes.dispatching = false
			aes.currentTarget = js.Undefined
			aes.phase = 0
			c.events.Delete(ev)
		}()
		c.dispatch(target, ev)
	}()
	if es.defaultPrevented {
		aes.defaultPrevented = true
	}
	return js.Bool(!aes.defaultPrevented), true
}

// enterListener sets window.event of the listener's realm (DOM "inner
// invoke") for the duration of the call; the returned func restores it.
func (c *Context) enterListener(fn js.Value, ev *js.Object) func() {
	realm := c
	var cur js.Value = ev.Value()
	if fo := fn.Object(); fo != nil {
		if d := ctxOf(fo.Realm()); d != nil && d != c && !d.disposed && d.fr != nil {
			realm = d
		}
	}
	r := realm.fx()
	prev := r.currentEvent
	r.currentEvent = cur
	return func() { r.currentEvent = prev }
}

func frameDocRoot(c *Context, n *html.Node) *html.Node {
	r := rootOf(n)
	for c.shadowHosts.get(r) != nil {
		r = rootOf(c.shadowHosts.get(r))
	}
	return r
}

// reflectingWindow maps the window-reflecting event handlers of body and
// frameset elements (onblur, onload, onmessage...) to the Window of the
// element's node document: ok reports a reflected handler, w is nil when
// that document has no window (DOMParser documents...).
func (c *Context) reflectingWindow(t *js.Object, typ string) (w *js.Object, ok bool) {
	n := c.nodeOfObj(t)
	if n == nil || n.Type != html.ElementNode || n.Namespace != "" || !isTag(n, "body", "frameset") {
		return nil, false
	}
	if !bodyForwarded[typ] && !isWindowHandler(typ) {
		return nil, false
	}
	if c.ownerDocument(n) != c.doc || c.disposed {
		return nil, true
	}
	return c.window(), true
}

// frameViewport is the viewport of a child frame. A document of the
// container's origin sees the container's size as it is now, which may lay
// out the document around it. One of another origin cannot tell when that
// happens: it is told in the outer document's frames (sizeFrames), as in
// Chrome, where it runs in another process. A page and the ads in it do not
// lay out the page again and again as they take turns.
func (c *Context) frameViewport() (float64, float64, bool) {
	f := c.bctx()
	if f == nil || f.parent == nil || f.owner == nil || f.element == nil {
		return 0, 0, false
	}
	o := f.owner
	if o.disposed {
		return 0, 0, true
	}
	if c.inFrameViewport {
		size := c.measuringViewport
		return size[0], size[1], true
	}
	live := o.realmIfMade == nil || c.page.paintingFrames // (a frame of the page needs a realm)
	if f.remote == c && !live {
		return f.size[0], f.size[1], true
	}
	w, h, laid := o.frameSize(f.element)
	switch {
	case f.remote == c:
		f.size = [2]float64{w, h}
	case laid && !live && !sameOrigin(c, o):
		f.remote, f.size = c, [2]float64{w, h}
		o.watchFrames()
	}
	return w, h, true
}

// frameSize is the size of the viewport in a frame element: that of its
// content box, or 0x0 when it is not rendered. laid is false for the size
// it declares, during a layout that asks for it.
func (c *Context) frameSize(el *html.Node) (w, h float64, laid bool) {
	// Both the style checks and layout below ask for our viewport
	// several times. In nested frames, measuring the entire parent
	// chain for each of those reads takes exponential work. Its size
	// stays fixed during this measurement, never across script calls.
	outer := !c.inFrameViewport
	if outer {
		if f := c.bctx(); f != nil && f.parent != nil {
			c.measuringViewport[0], c.measuringViewport[1] = c.viewport()
		}
		c.inFrameViewport = true
		defer func() { c.inFrameViewport = false }()
	}
	if !c.isRendered(el) {
		return 0, 0, true
	}
	// the element's laid-out content box, as in Chrome
	if outer {
		b := c.layoutTree().Box(el)
		if b != nil {
			cb := b.ContentBox()
			return math.Floor(cb.W), math.Floor(cb.H), true
		}
	}
	// otherwise its size attributes and inline style: 300x150 without
	w, h = 300.0, 150.0
	dim := func(s string, def float64) float64 {
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.ToLower(s)), "px"))
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v < 0 || v != v {
			return def
		}
		return math.Min(v, 1<<24)
	}
	if isTag(el, "iframe") {
		w, h = dim(attr(el, "width"), w), dim(attr(el, "height"), h)
	}
	for _, sp := range parseStyle(c.styleAttr(el)) {
		switch sp.name {
		case "width":
			w = dim(sp.value, w)
		case "height":
			h = dim(sp.value, h)
		}
	}
	return math.Floor(w), math.Floor(h), false
}

// sizeFrames tells the cross-origin documents in frames the size of their
// viewports.
func (c *Context) sizeFrames() {
	if c.fr == nil {
		return
	}
	remotes := false
	changed := map[*frame][2]float64{}
	for _, f := range c.fr.children {
		if f.remote == nil || f.remote != f.ctx || f.discarded || f.ctx.disposed {
			continue
		}
		remotes = true
		if w, h, laid := c.frameSize(f.element); laid && f.size != [2]float64{w, h} {
			changed[f] = [2]float64{w, h}
		}
	}
	if !remotes {
		c.unwatchFrames()
	}
	if len(changed) == 0 {
		return
	}
	for _, f := range c.childFrames() { // (in tree order)
		if size, ok := changed[f]; ok {
			f.size = size
			if cc := f.ctx; cc.viewportKnown {
				cc.viewportChanged(size[0], size[1])
			}
		}
	}
}

// crossOriginLocation is the view of a cross-origin frame's Location: only
// replace() and the href setter are usable, everything else throws a
// SecurityError. One object per (frame, realm), with a null prototype.
func (c *Context) crossOriginLocation(f *frame) js.Value {
	r := c.fx()
	if l := r.xoLocations[f]; l != nil {
		return l.Value()
	}
	vm := c.realm()
	l := vm.NewObject()
	_ = l.SetPrototype(nil)
	deny := func(what string) {
		c.throwDOM("SecurityError", fmt.Sprintf("Failed to %s 'Location': Blocked a frame with origin \"%s\" from accessing a cross-origin frame.", what, c.origin()))
	}
	navigate := func(raw string, replace bool) {
		entry := c.incumbent()
		if entry.disposed {
			return
		}
		u, err := entry.resolve(raw)
		if err != nil {
			c.throwDOM("SyntaxError", "'"+raw+"' is not a valid URL.")
		}
		if f.ctx != nil && f.ctx.locationReplaces() {
			replace = true
		}
		f.requestNavigation(&navRequest{url: u, method: http.MethodGet, referrer: entry.navigationReferrer(nil), replace: replace, histIndex: -1}, entry)
	}
	for _, name := range []string{"hash", "host", "hostname", "origin", "pathname", "port", "protocol", "search",
		"ancestorOrigins", "assign", "reload", "toString", "valueOf"} {
		name := name
		_ = defineAccessorProp(l, name, newFn(vm, "", func(*js.Call) (js.Value, error) {
			deny("read a named property '" + name + "' from")
			return js.Undefined, nil
		}), newFn(vm, "", func(*js.Call) (js.Value, error) {
			deny("set a named property '" + name + "' on")
			return js.Undefined, nil
		}), false, true)
	}
	_ = defineAccessorProp(l, "href", newFn(vm, "", func(*js.Call) (js.Value, error) { deny("read a named property 'href' from"); return js.Undefined, nil }), newFn(vm, "", func(call *js.Call) (js.Value, error) {
		navigate(call.String(0), false)
		return js.Undefined, nil
	}), false, true)
	_ = defineData(l, "replace", newFn(vm, "", func(call *js.Call) (js.Value, error) {
		navigate(call.String(0), true)
		return js.Undefined, nil
	}), false, true, false)
	if r.xoLocations == nil {
		r.xoLocations = map[*frame]*js.Object{}
	}
	r.xoLocations[f] = l
	return l.Value()
}

// installFrameHelpers adds the native helpers polyfill.js uses to reach the
// other realms of the page: N.bcPost delivers a BroadcastChannel message to
// the same-origin documents of the page (frames and popups), through their
// N.bcDeliver, and to the workers.
func (c *Context) installFrameHelpers() {
	if c.nativeIfMade == nil {
		return
	}
	c.installRealmHelpers(c.native()) // membrane.go
	_ = c.native().Set("bcPost", newFn(c.realm(), "bcPost", func(call *js.Call) (js.Value, error) {
		if ws := c.worker; ws != nil && ws.closing.Load() {
			return js.Undefined, nil // (not eligible for messaging)
		}
		name, value, origin := call.Arg(0), call.Arg(1), call.Arg(2)
		for _, d := range append([]*Context{c.page.ctx}, c.page.frameContexts()...) {
			if d == nil || d == c || d.disposed || d.realmIfMade == nil || d.nativeIfMade == nil || !sameOrigin(d, c) {
				continue
			}
			deliver, ok := assertFunction(jsGet(d.native(), "bcDeliver"))
			if !ok {
				continue
			}
			v := d.importValue(c, value)
			c.callIn(d, func() {
				if _, err := deliver(js.Undefined, name, v, origin); err != nil {
					throwErr(err)
				}
			})
		}
		c.broadcast(toStr(name), toStr(origin), value) // ports.go
		return js.Undefined, nil
	}))
}
