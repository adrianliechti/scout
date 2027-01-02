package browser

import (
	"bytes"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// scriptText is the text of a script, one for all the documents that
// fetched it as long as one of them is there.
type scriptText struct{ s string }

type scriptTextCache struct {
	mu   sync.Mutex
	seed maphash.Seed
	m    map[uint64]weak.Pointer[scriptText]
}

var scriptTexts = &scriptTextCache{seed: maphash.MakeSeed(), m: map[uint64]weak.Pointer[scriptText]{}}

func (sc *scriptTextCache) share(s string) *scriptText {
	t := &scriptText{s}
	if len(s) < 4096 {
		return t
	}
	k := maphash.String(sc.seed, s)
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if o := sc.m[k].Value(); o != nil && o.s == s {
		return o
	}
	if len(sc.m) >= 1024 {
		maps.DeleteFunc(sc.m, func(_ uint64, w weak.Pointer[scriptText]) bool { return w.Value() == nil })
	}
	sc.m[k] = weak.Make(t)
	return t
}

// ---------------------------------------------------------------------------
// Script elements

type scriptKind int

const (
	scriptNone scriptKind = iota
	scriptClassic
	scriptModule
)

func scriptKindOf(n *html.Node) scriptKind {
	if n.Namespace != "" && n.Namespace != "svg" {
		return scriptNone
	}
	typ := strings.ToLower(strings.TrimSpace(attr(n, "type")))
	if typ == "" {
		if lang, ok := getAttr(n, "language"); ok && lang != "" && !strings.HasPrefix(strings.ToLower(lang), "javascript") {
			return scriptNone
		}
		return scriptClassic
	}
	switch typ {
	case "module":
		return scriptModule
	case "text/javascript", "application/javascript", "text/ecmascript", "application/ecmascript",
		"application/x-javascript", "application/x-ecmascript", "text/jscript", "text/livescript",
		"text/javascript1.0", "text/javascript1.1", "text/javascript1.2", "text/javascript1.3",
		"text/javascript1.4", "text/javascript1.5", "text/x-javascript", "text/x-ecmascript":
		return scriptClassic
	}
	return scriptNone
}

// Limit speculative CPU work across all tabs. Busy workers must not
// hold up a script which a page is already waiting for.
var preparingScripts = make(chan struct{}, 2)

type scriptFetch struct {
	reports   *scriptReports // only until the parser adopts a speculative load
	access    hintAccess
	options   scriptOptions // event loop only, set when entering the module map
	integrity string
	muted     bool // no-cors classic script with an opaque response
	received  bool // the preload fetched a response, even for a bad HTTP status
	parsed    *js.ModuleSource
	prepared  *js.PreparedScript
	done      chan struct{}
	waiters   []func() // event-loop tasks to queue when done closes
	notified  bool     // completion has run on the event loop
	src       string   // the body, UTF-8 decoded
	url       *url.URL
	reqURL    string
	err       error
	raw       []byte // the body when not ASCII-only, for classic scripts (encoding.go)
	text      *scriptText
	ctype     string // the response's Content-Type
}

// scriptReports joins redirect reports with the real element which
// adopts a speculative request. Both halves run on the document loop,
// in either order. A scan the parser never reaches remains silent.
type scriptReports struct {
	claimed bool
	node    *html.Node
	pending []cspViolation
}

func (r *scriptReports) report(c *Context, v cspViolation) {
	if !r.claimed {
		r.pending = append(r.pending, v)
		return
	}
	v.node = r.node
	c.reportViolation(v)
}

func (f *scriptFetch) claimReports(c *Context, n *html.Node) {
	if r := f.reports; r != nil {
		f.reports = nil
		r.claimed, r.node = true, n
		for _, v := range r.pending {
			v.node = n
			c.queueViolation(v)
		}
		r.pending = nil
	}
}

// scriptCORS is the CORS setting of the script fetch for n, a <script> or
// a <link rel=preload as=script> or <link rel=modulepreload>: "" for a
// no-cors request (a classic script without crossorigin), else the
// credentials of a cors one, "anonymous" (a module's default) or
// "use-credentials".
func scriptCORS(n *html.Node) string {
	if n == nil {
		return ""
	}
	v, ok := getAttr(n, "crossorigin")
	module := false
	switch n.Data {
	case "script":
		module = scriptKindOf(n) == scriptModule
	case "link":
		module = linkRel(n).modulepreload
	}
	if !ok && !module {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(v), "use-credentials") {
		return "use-credentials"
	}
	return "anonymous"
}

// scriptKey keys a script download among the preloads: its URL, and its
// CORS setting, which the consumer's request must match to adopt it.
func scriptKey(u *url.URL, cors string) string {
	if cors == "" {
		return u.String()
	}
	return u.String() + "\x00" + cors
}

// scriptRequest captures element settings on the event loop. A preload
// and the element that consumes it must agree on CORS and destination.
type scriptRequest struct {
	node         *html.Node
	nonce        string
	dynamic      bool
	integrity    string
	integritySet bool // an explicit empty attribute overrides the import map
	kind         scriptKind
	cors         string
	dest         string
	ref          navigationReferrer
	// outside is the realm that made the worker whose module's static
	// imports these are: they are its requests (worker.go).
	outside *Context
}

// runs reports whether the response is JavaScript to run: a script, or a
// module that a worker's first one imports.
func (r scriptRequest) runs() bool {
	return r.dest == "script" || r.dest == "worker" || r.dest == "sharedworker"
}

func (c *Context) scriptRequest(n *html.Node, kind scriptKind) scriptRequest {
	integrity, set := getAttr(n, "integrity")
	return scriptRequest{node: n, nonce: nonceOf(n), kind: kind, cors: scriptCORS(n), dest: "script", ref: c.navigationReferrer(n), integrity: integrity, integritySet: set}
}

// A link or script offers its own nonce and integrity metadata to CSP.
// Imports inherit the nonce through the script's per-realm options.
func (r scriptRequest) subject() cspSubject {
	req := resourceRequest{typ: "Script", dest: r.dest}
	return cspSubject{directive: req.cspDirective(), node: r.node, nonce: r.nonce, integrity: r.integrity, parserMade: !r.dynamic}
}

func (c *Context) scriptAllowed(u *url.URL, r scriptRequest, report bool) bool {
	if r.dest != "style" && c.sandboxed(sandboxScripts) {
		return false
	}
	if r.outside != nil {
		c = r.outside
	}
	return c.cspAllows(r.subject(), c.upgraded(u), report)
}

// refusedScript is the fetch of a script that is not made.
func refusedScript(u *url.URL, err error) *scriptFetch {
	f := &scriptFetch{done: make(chan struct{}), notified: true, url: u, reqURL: u.String(), err: err}
	close(f.done)
	return f
}

func (c *Context) scriptIntegrity(u *url.URL, r scriptRequest) scriptRequest {
	if r.kind == scriptModule && !r.integritySet && c.imports != nil && len(c.imports.integrity) != 0 {
		r.integrity = c.imports.integrity[u.String()]
	}
	return r
}

func (r scriptRequest) key(u *url.URL) string {
	k := scriptKey(u, r.cors)
	if r.dest != "script" {
		k += "\x00" + r.dest
	}
	return k
}

// fetchScript adopts a matching preload, or starts a download. All
// consumers of a module in a realm share a single module map entry.
func (c *Context) fetchScript(u *url.URL, r scriptRequest) *scriptFetch {
	if r.kind == scriptModule {
		return c.moduleSource(u, r)
	}
	if !c.scriptAllowed(u, r, true) {
		return refusedScript(u, errCSP)
	}
	return c.takeScript(u, r)
}

func (c *Context) takeScript(u *url.URL, r scriptRequest) *scriptFetch {
	c.noteFetched(u.String())
	k := r.key(u)
	if f := c.preloads[k]; f != nil && f.access == c.hintAccess(r.nonce, r.dynamic) && integrityCompatible(f.integrity, r.integrity) {
		delete(c.preloads, k)
		f.claimReports(c, r.node)
		return f
	}
	return c.startFetch(u, r, false)
}

// preload starts a speculative fetch of u for a later consumer. A
// speculative module only enters the module map when the parser actually
// reaches the link or script.
func (c *Context) preload(u *url.URL, r scriptRequest, report bool) *scriptFetch {
	r = c.scriptIntegrity(u, r)
	if !c.scriptAllowed(u, r, report) {
		return refusedScript(u, errCSP)
	}
	if r.kind == scriptModule {
		if f := c.moduleSrc[r.moduleKey(u)]; f != nil {
			return f
		}
	}
	if c.preloads == nil {
		c.preloads = map[string]*scriptFetch{}
	}
	k := r.key(u)
	if f := c.preloads[k]; f != nil && f.access == c.hintAccess(r.nonce, r.dynamic) && integrityCompatible(f.integrity, r.integrity) {
		if report {
			f.claimReports(c, r.node)
		}
		return f
	}
	f := c.startFetch(u, r, !report)
	c.preloads[k] = f
	return f
}

// afterScript queues a task when a download completes. Only the event
// loop reads or writes waiters. One completion task wakes all consumers,
// even when several module graphs and link elements share the download.
func (c *Context) afterScript(f *scriptFetch, fn func()) {
	if f.notified {
		c.post(fn)
	} else {
		f.waiters = append(f.waiters, fn)
	}
}

func (c *Context) startFetch(u *url.URL, r scriptRequest, speculative bool) *scriptFetch {
	f := &scriptFetch{done: make(chan struct{}), url: u, reqURL: u.String(), integrity: r.integrity, access: c.hintAccess(r.nonce, r.dynamic)}
	p := c.page
	requests := c.resourceStarted()
	cors := r.cors
	req := resourceRequest{url: u, typ: "Script", loaderID: c.loaderID, referrer: referrerFor(r.ref.policy, r.ref.source, u),
		dest: r.dest, mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"*/*"}}, client: c, owner: r.outside, csp: r.subject()}
	if speculative && len(c.cspList()) > 0 {
		f.reports = &scriptReports{}
		req.csp.preload = f.reports
	}
	if cors != "" {
		c.corsRequest(&req, cors)
		c.elementCORS(&req)
	}
	c.bindBlob(&req)
	ctx, untrack := c.stoppableLoad() // window.stop() aborts it (navigation.go)
	origin := c.requestOrigin(&req)
	fetch := func() {
		defer func() {
			close(f.done)
			c.post(func() {
				untrack()
				f.notified = true
				for _, fn := range f.waiters {
					c.post(fn)
				}
				f.waiters = nil
				requests.finished()
			})
		}()
		defer p.b.recoverLoad("script", &f.err)
		res, err := p.doRequest(ctx, req)
		if err != nil {
			f.err = err
			return
		}
		f.muted, f.err = p.elementResponse(res, req.cors, origin)
		if f.err != nil {
			return
		}
		if r.runs() {
			if why := scriptResponseBlocked(res.headers, res.body, f.muted); why != "" {
				f.err = errors.New(why)
				return
			}
		}
		if err := checkIntegrity(r.integrity, res.url, res.body, f.muted); err != nil {
			f.err = err
			c.post(func() { c.consoleError(err.Error()) })
			return
		}
		f.received = res.status != 0
		if res.status < 200 || res.status >= 300 {
			f.err = fmt.Errorf("HTTP %d", res.status)
			return
		}
		f.setBody(res.body, res.headers.Get("Content-Type")) // encoding.go
		f.url = res.url
		if r.kind != scriptNone && r.runs() && len(f.src) >= 128<<10 && len(f.src) <= 16<<20 && ctx.Err() == nil {
			select {
			case preparingScripts <- struct{}{}:
				defer func() { <-preparingScripts }()
				if r.kind == scriptClassic {
					name := f.url.String()
					base := name
					if f.muted {
						base = "about:blank"
					}
					opts := scriptOptions{nonce: f.access.nonce, credentials: cors == "use-credentials"}
					f.prepared = js.PrepareScriptWithBase(name, f.src, opts.classicKey(base, true))
				} else if isJavaScriptMIME(f.ctype) {
					source := js.PrepareModule(f.url.String(), f.src)
					f.parsed = &source
				}
			default:
			}
		}
	}
	// Small data URLs need no I/O. Preparing them in insertion order
	// avoids a goroutine race between two already-available scripts.
	// scriptASAP and scriptOrdered still run them from a later task.
	if u.Scheme == "data" && len(f.reqURL) <= 8<<10 {
		fetch()
	} else {
		go fetch()
	}
	return f
}

// resolve resolves ref against the document's base URL.
func (c *Context) resolve(ref string) (*url.URL, error) {
	return c.resolveAgainst(ref, c.baseURL())
}

// resolveAgainst resolves ref against base. The URL parser drops leading
// and trailing C0 controls and spaces, and ASCII tabs and newlines
// anywhere.
func (c *Context) resolveAgainst(ref string, base *url.URL) (*url.URL, error) {
	ref = strings.TrimFunc(ref, func(r rune) bool { return r <= ' ' })
	if strings.ContainsAny(ref, "\t\n\r") {
		ref = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, ref)
	}
	r, err := url.Parse(ref)
	if err != nil || (rawQuery(r.RawQuery) || !canonicalHost(r)) && (httpScheme(r.Scheme) || r.Scheme == "" && httpScheme(base.Scheme)) {
		// Go rejects some input the WHATWG parser accepts, and leaves what
		// a query may not have as it is, such as spaces, and hosts such as
		// 0x7f.1.
		if b, berr := whatwgParse(base.String(), nil); berr == nil {
			if w, werr := whatwgParseEnc(ref, b, c.urlEncoding()); werr == nil {
				return w.toNetURL(), nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
	u := base.ResolveReference(r)
	// The fragment is always the reference's: Go keeps the base's for "#"
	// and "", the WHATWG parser never does (href="#" scrolls to the top).
	u.Fragment, u.RawFragment = r.Fragment, r.RawFragment
	return u, nil
}

// canonicalHost reports whether u's host, if any, is as the WHATWG parser
// writes it.
func canonicalHost(u *url.URL) bool {
	if u.Host == "" {
		return true
	}
	host := u.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	h, err := parseHost(host, false)
	return err == nil && h == host
}

func httpScheme(s string) bool { return s == "http" || s == "https" || s == "ws" || s == "wss" }

// resolveNav resolves a navigation URL (location setters, window.open):
// it fails, like the WHATWG parser, on input that isn't a valid URL even
// where Go's lenient parser would accept it.
func (c *Context) resolveNav(ref string) (*url.URL, error) {
	w := c.parseURLW(ref)
	if w == nil {
		return nil, errInvalidURL
	}
	if u, err := c.resolve(ref); err == nil {
		return u, nil
	}
	return w.toNetURL(), nil
}

// baseAllowed reports whether the policy's base-uri allows the <base> n to
// set u, and tells the page once if not.
func (c *Context) baseAllowed(n *html.Node, u *url.URL) bool {
	s := cspSubject{directive: "base-uri", node: n}
	if c.cspAllows(s, u, false) {
		return true
	}
	if k := u.String(); c.refusedBase != k {
		c.refusedBase = k
		c.cspAllows(s, u, true)
	}
	return false
}

// baseURL returns an immutable snapshot. Keep both the resolved base and
// its serialization until the base element or the fallback changes.
func (c *Context) baseURL() *url.URL {
	fallback := c.fallbackBaseURL() // about:blank/srcdoc: the creator's base
	if c.baseCache != nil && c.baseCacheVer == c.treeVersion && c.baseCacheFallback == *fallback {
		return c.baseCache
	}
	u := *c.computeBaseURL(fallback)
	c.baseCache, c.baseCacheVer, c.baseCacheFallback = &u, c.treeVersion, *fallback
	c.baseCacheText = ""
	return &u
}

func (c *Context) baseURLText() string {
	base := c.baseURL()
	if c.baseCacheText == "" {
		c.baseCacheText = base.String()
	}
	return c.baseCacheText
}

func (c *Context) computeBaseURL(fallback *url.URL) *url.URL {
	if b := findFirst(c.doc, func(n *html.Node) bool { return isTag(n, "base") && hasAttr(n, "href") }); b != nil {
		href := strings.TrimFunc(attr(b, "href"), func(r rune) bool { return r <= ' ' })
		href = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(href)
		if r, err := url.Parse(href); err == nil {
			u := fallback.ResolveReference(r)
			// HTML "set the frozen base URL": data: and javascript: URLs
			// can't be base URLs.
			if u.Scheme != "data" && u.Scheme != "javascript" && c.baseAllowed(b, u) {
				return u
			}
		}
	}
	return fallback
}

func (c *Context) resolveAttrURL(n *html.Node, name string) string {
	v, ok := getAttr(n, name)
	if !ok {
		return ""
	}
	u, err := c.resolve(v)
	if err != nil {
		return v
	}
	return u.String()
}

// parseStep is one node of a document that was parsed as a whole (an XML
// document), in tree order, with the parent the parser put it in.
type parseStep struct {
	n, parent *html.Node
}

func isScriptElement(n *html.Node) bool {
	return isTag(n, "script") || (n.Type == html.ElementNode && n.Namespace == "svg" && n.Data == "script")
}

func scriptSrc(n *html.Node) (string, bool) {
	if n.Namespace == "svg" {
		return getSVGHref(n)
	}
	return getAttr(n, "src")
}

// scriptRun is a prepared script element waiting to execute.
type scriptRun struct {
	options     scriptOptions
	n           *html.Node
	kind        scriptKind
	external    bool
	fetch       *scriptFetch
	source      string   // inline source text, as it was when prepared
	base        *url.URL // base of an inline script, captured at preparation
	ready       bool     // ordered scripts: fetched
	graphLoaded bool     // module scripts: static imports fetched
	graph       *js.ModuleGraph
	graphErr    error
	graphWait   func()
	delaying    bool       // delays the load event
	encoding    string     // classic external scripts: the fallback encoding (encoding.go)
	doc         *html.Node // the preparation-time document
}

func (c *Context) scriptOptions(nonce, cors string) scriptOptions {
	if len(c.cspList()) == 0 {
		nonce = ""
	}
	return scriptOptions{nonce: nonce, credentials: cors == "use-credentials", omit: cors == "omit"}
}

func (c *Context) newScriptRun(n *html.Node, kind scriptKind) *scriptRun {
	return &scriptRun{n: n, kind: kind, options: c.scriptOptions(nonceOf(n), scriptCORS(n))}
}

// parserState receives the scripts a parser prepares: the pending
// parsing-blocking script and the scripts that execute when the document
// has finished parsing.
type parserState struct {
	blocking *scriptRun
	deferred []*scriptRun
	subst    map[*html.Node]*html.Node // tree replay: parser node -> constructed element
}

// collectSteps takes the children of p apart into parse steps (script
// elements keep their content).
func collectSteps(p *html.Node, steps []parseStep) []parseStep {
	var collect func(p *html.Node)
	collect = func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			steps = append(steps, parseStep{n: ch, parent: p})
			if !isScriptElement(ch) {
				collect(ch)
			}
		}
	}
	first := len(steps)
	collect(p)
	for _, st := range steps[first:] {
		if !isScriptElement(st.n) {
			st.n.FirstChild, st.n.LastChild = nil, nil
		}
		st.n.Parent, st.n.PrevSibling, st.n.NextSibling = nil, nil, nil
	}
	p.FirstChild, p.LastChild = nil, nil
	return steps
}

// load parses the document's source and runs its scripts as the parser
// reaches them, then fires the load events.
//
// An HTML document is parsed incrementally (liveparse.go): the parser
// stops at each script end tag to run the script, a document.write() goes
// to the insertion point after it, and the parser waits for a
// parsing-blocking script (and the style sheets blocking it) to download
// while the event loop runs other tasks. Mutation observers, custom
// elements and scripts see the tree as the parser builds it.
func (c *Context) load() {
	if c.disposed {
		return
	}
	c.loadPending = true
	if !c.parsePending {
		c.loadTree()
		return
	}
	body := c.source
	c.parsePending, c.source = false, nil
	lp := newLiveParser(c, c.doc)
	// Estimate the node count without tokenizing the document twice.
	nodes := min(bytes.Count(body, []byte("<")), len(body)/3, 64<<10)
	lp.real = make(map[*html.Node]*html.Node, nodes)
	lp.main, lp.pos.body = true, body
	lp.ps = htmlparse.NewDocumentParser(lp.hooks(), c.scripting, body)
	lp.real[lp.ps.Document()] = c.doc
	lp.onDone = func() { c.finishParsing(lp) }
	c.mainParser = lp
	c.parsing = true
	lp.resume()
}

// finishParsing runs "the end" once the main parser reached the end of
// its input.
func (c *Context) finishParsing(lp *liveParser) {
	if c.mainParser != lp {
		return
	}
	// The response and the parser's end-of-input notification are
	// separate tasks for a navigated frame. Scripts' queued tasks can
	// navigate or stop it before the document becomes interactive.
	if f := c.bctx(); f != nil && f.element != nil && !f.creating && c.navTiming != nil {
		// Deliver EOF no earlier than the next performance clock tick
		// after the response. For all but tiny documents it is due now.
		d := max(0, time.Until(c.navTiming.responseEnd.Add(performanceTick)))
		c.queueTask(d, func() {
			if c.mainParser == lp {
				c.endSourceParsing(lp)
			}
		})
		return
	}
	c.endSourceParsing(lp)
}

func (c *Context) endSourceParsing(lp *liveParser) {
	c.mainParser = nil
	c.specURLs = nil
	c.parsing = false
	if c.disposed {
		return
	}
	c.endParsing(lp.sp.deferred, c.afterParsing)
}

// abortParser aborts the main parser (document.open() while it waits): no
// more input is parsed and "the end" does not run.
func (c *Context) abortParser() {
	lp := c.mainParser
	if lp == nil {
		return
	}
	c.mainParser = nil
	c.specURLs = nil
	c.parsing = false
	lp.stop()
}

// loadTree loads a document that was parsed as a whole (an XML document):
// its tree is taken apart and its nodes are inserted again one by one in
// tree order, running scripts as they are inserted, so that a script only
// sees the nodes before it and mutation observers and custom elements see
// parser insertions.
func (c *Context) loadTree() {
	sp := &parserState{}
	steps := collectSteps(c.doc, nil)
	c.sp = sp

	// Speculative fetch of external scripts (the preload scanner),
	// resolved against the <base> seen so far.
	var base *url.URL
	for _, st := range steps {
		n := st.n
		if isTag(n, "meta") && specPolicyBoundary(n) {
			break
		}
		if isTag(n, "base") || isTag(n, "link") || isScriptElement(n) {
			base = c.speculativeFetches([]*html.Node{n}, base, false)
		}
	}

	c.parsing = true
	gen := c.parseGen
	for _, st := range steps {
		if c.parseGen != gen || c.disposed || c.page.pendingNav != nil {
			break
		}
		if b := c.parserInsert(st); b != nil {
			c.runBlocking(b)
		}
	}
	c.parsing = false
	c.sp = nil
	if c.disposed || c.parseGen != gen {
		return
	}
	c.endParsing(sp.deferred, c.afterParsing)
}

// endParsing changes the ready state and runs deferred scripts. A script
// or readystatechange listener can open a new document or navigate.
func (c *Context) endParsing(list []*scriptRun, then func()) {
	gen := c.parseGen
	c.microtaskCheckpoint()
	if c.disposed || c.parseGen != gen {
		return
	}
	c.setReadyState("interactive")
	c.runDeferredGen(list, then, gen)
}

// runDeferredGen executes the deferred scripts in order, each once it
// (and its module graph) has downloaded. A change of parseGen aborts
// the remaining scripts and the rest of "the end".
func (c *Context) runDeferredGen(list []*scriptRun, then func(), gen int) {
	if c.disposed || c.parseGen != gen {
		return
	}
	if len(list) == 0 || c.page.pendingNav != nil {
		then()
		return
	}
	r := list[0]
	c.whenScriptReady(r, func() {
		c.cssWhenUnblocked(func() {
			if c.disposed || c.parseGen != gen {
				return
			}
			c.executeScript(r)
			if len(list) > 1 && c.page.yieldScripts() {
				c.page.resumeScripts = func() { c.runDeferredGen(list[1:], then, gen) }
				return
			}
			c.runDeferredGen(list[1:], then, gen)
		})
	})
}

// whenScriptReady calls fn once r's source has downloaded and, for a
// module, its static imports too: right away when that is already the
// case, else from a task (delaying the load event meanwhile).
func (c *Context) whenScriptReady(r *scriptRun, fn func()) {
	if r.kind == scriptModule {
		if r.graphLoaded {
			fn()
			return
		}
		d := c.delayLoad()
		r.graphWait = func() {
			if !c.disposed {
				fn()
			}
			if d {
				c.undelayLoad()
			}
		}
		return
	}
	if r.fetch != nil {
		select {
		case <-r.fetch.done:
		default:
			d := c.delayLoad()
			c.afterScript(r.fetch, func() {
				if !c.disposed {
					fn()
				}
				if d {
					c.undelayLoad()
				}
			})
			return
		}
	}
	fn()
}

// afterParsing fires DOMContentLoaded and schedules the load event. A URL
// with a fragment first scrolls to it, now that the whole document is
// there (HTML "try to scroll to the fragment").
func (c *Context) afterParsing() {
	gen := c.parseGen
	if c.loadType == "traverse" {
		// Drop steps of frames absent from the reloaded document.
		if e := c.histFor().current(); e != nil && e.ctx() == c {
			e.nested = nil
		}
	}
	if c.reloadScroll != nil {
		// Keep :target, but the user may have scrolled away from it.
		c.target, _ = c.indicatedPart()
		c.restoreReloadScroll(false)
	} else if c.url != nil && (c.url.EscapedFragment() != "" || c.emptyFragment) {
		c.scrollToFragment()
	}
	c.markTiming("domContentLoadedEventStart")
	c.fire(c.doc, "DOMContentLoaded", true, false)
	c.markTiming("domContentLoadedEventEnd")
	c.page.emit(LifecycleEvent{Name: "DOMContentLoaded", LoaderID: c.loaderID})
	c.emitFrame(FrameDOMContentLoaded)
	if c.disposed || c.parseGen != gen {
		return
	}
	c.watchCookiePrompts()
	// Async and ordered scripts, and child frames still loading, delay the
	// load event (frames.go).
	c.finishLoad(gen)
}

// dispatchLoad fires the load and pageshow events of the document.
func (c *Context) dispatchLoad(gen int) {
	c.restoreReloadScroll(true)
	c.firingLoad++
	defer func() { c.firingLoad-- }()
	c.setReadyState("complete")
	if c.disposed || gen != c.parseGen {
		return
	}
	c.loadPending = false
	c.markTiming("loadEventStart")
	if !c.unheard() {
		c.dispatchWithTargetOverride(c.newEventObject("Event", "load", false, false))
	}
	c.markTiming("loadEventEnd")
	if f := c.bctx(); f != nil && f.ctx == c && !f.discarded && !f.creating && f.element != nil {
		f.fireElementLoad()
	}
	if c.disposed {
		return
	}
	c.firePageTransition("pageshow")
	c.emitFrame(FrameLoaded)
	c.page.onDocumentLoaded(c)
	c.startRefresh()
}

// Page transitions dispatch at the window with the document as target.
// Both legacy flags are true even though cancellation has no effect.
func (c *Context) firePageTransition(name string) {
	if !c.unheard() {
		c.dispatchWithTargetOverride(c.newEventObject("PageTransitionEvent", name, true, true))
	}
}

// parserInsert inserts the node of one parse step. For a script it then
// prepares it, returning the parser-blocking script to execute, if any.
func (c *Context) parserInsert(st parseStep) *scriptRun {
	sp := c.sp
	n, parent := st.n, st.parent
	if r := sp.subst[parent]; r != nil {
		parent = r
	}
	if !isScriptElement(n) {
		if r := c.parserCreateElement(n); r != n {
			if sp.subst == nil {
				sp.subst = map[*html.Node]*html.Node{}
			}
			sp.subst[n] = r
			n = r
		}
		if n.Parent != nil || c.hostIncludingContains(n, parent) {
			// A callback already gave the element a parent: the parser
			// leaves it there (whatwg/html#12494).
			return nil
		}
		if last := parent.LastChild; n.Type == html.TextNode && last != nil && last.Type == html.TextNode {
			// The parser appends characters to an adjacent Text node.
			c.setData(last, last.Data+n.Data)
			return nil
		}
		c.ceScope(func() {
			prev := parent.LastChild
			parent.AppendChild(n)
			c.queueMutation(mutationRecord{typ: "childList", target: parent, added: []*html.Node{n}, prev: prev})
			c.afterInsert([]*html.Node{n})
		})
		return nil
	}
	// A script created by the parser: parser-inserted, not force-async.
	c.parserScripts.set(n, true)
	c.nonAsync.set(n, true)
	prev := parent.LastChild
	parent.AppendChild(n)
	c.queueMutation(mutationRecord{typ: "childList", target: parent, added: []*html.Node{n}, prev: prev})
	// Pending microtasks (mutation observers of the nodes parsed so far)
	// run before the script is prepared.
	c.microtaskCheckpoint()
	sp.blocking = nil
	c.prepareScript(n)
	b := sp.blocking
	sp.blocking = nil
	return b
}

// runBlocking executes a parser-blocking script once it has downloaded.
func (c *Context) runBlocking(r *scriptRun) {
	c.microtaskCheckpoint()
	c.cssBlockingWait() // script-blocking style sheets (css_link.go)
	c.executeScript(r)
}

// childText returns the concatenated data of n's Text children.
func childText(n *html.Node) string {
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			sb.WriteString(ch.Data)
		}
	}
	return sb.String()
}

// prepareScript implements "prepare the script element".
func (c *Context) prepareScript(n *html.Node) {
	if c.startedScripts.get(n) || c.disposed {
		return
	}
	if c.page.scriptsOff() {
		return // "if scripting is disabled for el, then return" (scripting.go)
	}
	if c.sandboxed(sandboxScripts) {
		if hasAttr(n, "src") || childText(n) != "" {
			c.scriptsSandboxed("script execution")
		}
		return
	}
	parserInserted := c.parserScripts.get(n)
	c.parserScripts.del(n)
	if parserInserted && !hasAttr(n, "async") {
		c.nonAsync.del(n) // force async
	}
	src, hasSrc := scriptSrc(n)
	source := childText(n)
	if !hasSrc && source == "" {
		return
	}
	if !c.isConnected(n) {
		return
	}
	kind := scriptKindOf(n)
	importMap := kind == scriptNone && n.Namespace == "" && strings.EqualFold(attr(n, "type"), "importmap")
	if kind == scriptNone && !importMap {
		return
	}
	if parserInserted {
		c.parserScripts.set(n, true)
		c.nonAsync.set(n, true)
	}
	c.startedScripts.set(n, true)
	if kind == scriptClassic && hasAttr(n, "nomodule") {
		return
	}
	if !hasSrc && !c.inlineAllowed(inlineCode{directive: "script-src-elem", refused: "execute inline script",
		src: source, node: n, nonce: nonceOf(n), element: true, dynamic: !parserInserted}) {
		return
	}
	if importMap {
		if hasSrc {
			c.queueScriptError(n)
		} else if err := c.registerImportMap(source); err != nil {
			c.reportException(err)
		}
		return
	}
	r := c.newScriptRun(n, kind)
	r.doc = c.ownerDocument(n)
	if hasSrc {
		if strings.TrimSpace(src) == "" {
			c.queueScriptError(n)
			return
		}
		u, err := c.resolve(src)
		if err != nil {
			c.queueScriptError(n)
			return
		}
		r.external = true
		req := c.scriptRequest(n, kind)
		req.dynamic = !parserInserted
		r.fetch = c.fetchScript(u, req)
		if kind == scriptClassic {
			r.encoding = c.scriptEncoding(n) // encoding.go
		}
	} else {
		r.source = source
		r.base = c.baseURL()
	}
	if kind == scriptModule {
		if r.external || moduleSyntaxRe.MatchString(r.source) {
			c.startModuleGraph(r)
		} else {
			r.graphLoaded = true
		}
	}
	async := hasAttr(n, "async")
	switch {
	case parserInserted && !async && ((r.external && kind == scriptClassic && hasAttr(n, "defer")) || kind == scriptModule):
		if c.sp != nil {
			c.sp.deferred = append(c.sp.deferred, r)
		} else {
			c.scriptASAP(r)
		}
	case parserInserted && !async && r.external:
		if c.sp != nil {
			c.sp.blocking = r
		} else {
			c.executeScript(r)
		}
	case r.external || kind == scriptModule:
		if async || !c.nonAsync.get(n) {
			c.scriptASAP(r)
		} else {
			c.scriptOrdered(r)
		}
	default:
		if parserInserted && c.sp != nil && c.cssBlocksScripts() {
			// A style sheet blocks scripts: the inline script waits for it
			// as the pending parsing-blocking script.
			c.sp.blocking = r
			return
		}
		if parserInserted {
			c.cssBlockingWait() // script-blocking style sheets (css_link.go)
		}
		c.executeScript(r)
	}
}

// queueScriptError fires error at a script element from a task.
func (c *Context) queueScriptError(n *html.Node) {
	d := c.delayLoad()
	c.post(func() {
		if !c.disposed {
			c.fire(n, "error", false, false)
		}
		if d {
			c.undelayLoad()
		}
	})
}

// scriptASAP adds r to the set of scripts that execute as soon as
// possible: from a task, once downloaded. While the page is parsed, its
// parser and style sheets go first, that it shows sooner.
func (c *Context) scriptASAP(r *scriptRun) {
	r.delaying = c.delayLoad()
	run := func() {
		if !c.disposed {
			c.executeScript(r)
		}
		if r.delaying {
			r.delaying = false
			c.undelayLoad()
		}
	}
	c.post(func() {
		c.whenScriptReady(r, func() {
			if p := c.page; c == p.ctx && c.mainParser != nil {
				p.later = append(p.later, queuedTask{run, time.Now()})
				return
			}
			run()
		})
	})
}

// scriptOrdered adds r to the list of scripts that execute in order as
// soon as possible.
func (c *Context) scriptOrdered(r *scriptRun) {
	r.delaying = c.delayLoad()
	c.orderedScripts = append(c.orderedScripts, r)
	ready := func() {
		r.ready = true
		if c.orderedScripts[0] == r {
			c.runOrdered()
		}
	}
	c.post(func() { c.whenScriptReady(r, ready) })
}

func (c *Context) runOrdered() {
	for len(c.orderedScripts) > 0 && c.orderedScripts[0].ready && !c.disposed {
		h := c.orderedScripts[0]
		c.orderedScripts = c.orderedScripts[1:]
		c.executeScript(h)
		if h.delaying {
			h.delaying = false
			c.undelayLoad()
		}
		if len(c.orderedScripts) > 0 && c.orderedScripts[0].ready && c.page.yieldScripts() {
			c.page.resumeScripts = c.runOrdered
			return
		}
	}
}

// delayLoad delays the document's load event; undelayLoad releases it.
func (c *Context) delayLoad() bool {
	if c.readyState == "complete" {
		return false
	}
	c.fx().delayCount++
	return true
}

func (c *Context) undelayLoad() {
	r := c.fx()
	if r.delayCount > 0 {
		r.delayCount--
	}
	if r.delayCount == 0 && r.loadWaiter != nil {
		w := r.loadWaiter
		r.loadWaiter = nil
		c.post(func() {
			if !c.disposed {
				w()
			}
		})
	}
}

// microtaskCheckpoint runs pending promise jobs. The engine performs one
// itself when the outermost call into JavaScript returns; this covers jobs
// queued from Go.
func (c *Context) microtaskCheckpoint() {
	if c.disposed || c.rt == nil || c.page.jsDepth > 0 {
		return
	}
	_, _ = c.guard(func() (js.Value, error) { return js.Undefined, c.rt.RunJobs() })
}

func (c *Context) setReadyState(s string) {
	c.readyState = s
	switch s {
	case "interactive":
		c.markTiming("domInteractive")
	case "complete":
		c.markTiming("domComplete")
	}
	c.fire(c.doc, "readystatechange", false, false)
}

// executeScript implements "execute the script element".
func (c *Context) executeScript(r *scriptRun) {
	if c.disposed {
		return
	}
	n := r.n
	if r.doc != nil && c.ownerDocument(n) != r.doc {
		return // moved to another document since it was prepared: no events either
	}
	if r.graphErr != nil {
		var fetchFailure *moduleFetchError
		if errors.As(r.graphErr, &fetchFailure) {
			c.fire(n, "error", false, false)
			return
		}
	}
	var code, name string
	var line, col int
	var srcURL *url.URL
	if r.external {
		<-r.fetch.done
		if r.fetch.err != nil {
			c.page.log.Debug("script failed", "url", r.fetch.url.String(), "err", r.fetch.err)
			c.fire(n, "error", false, false)
			return
		}
		code, name, srcURL = c.externalScriptText(r), r.fetch.url.String(), r.fetch.url // encoding.go
	} else {
		code, srcURL = r.source, r.base
		if p, ok := c.scriptPos.lookup(n); ok {
			// A script of the document's source is named after it and
			// placed where it stands; one the page inserted or wrote is
			// unnamed (<anonymous> in stack traces), as in Chrome. A
			// //# sourceURL= comment renames either (the engine sees it).
			name, line, col = c.url.String(), p[0], p[1]
		}
	}
	prev := c.currentScript
	if r.external || r.kind == scriptModule {
		c.ignoreDestructiveWrites++
		defer func() { c.ignoreDestructiveWrites-- }()
	}
	if r.kind == scriptClassic {
		c.currentScript = n
		if c.shadowHosts.get(c.shadowIncludingRootOnly(n)) != nil {
			c.currentScript = nil
		}
		base := ""
		var prepared *js.PreparedScript
		if r.external {
			prepared = r.fetch.prepared
			if r.fetch.muted {
				base = "about:blank"
			}
		} else if r.base != nil {
			base = r.base.String()
		}
		if base == "" {
			base = name
		}
		base = c.classicImportBase(base, r)
		c.runClassic(code, name, base, line, col, prepared)
	} else if !r.external && !moduleSyntaxRe.MatchString(code) {
		// An inline module without imports, exports or await runs like a
		// strict script in its own scope (keeping document positions).
		c.currentScript = nil
		p := code
		if !sourceURLRe.MatchString(code) {
			p = c.positioned(n, code)
		}
		c.runClassic("(function () {'use strict';"+p+"\n}).call(undefined)", c.url.String(), c.classicImportBase(r.base.String(), r), 0, 0, nil)
	} else {
		c.currentScript = nil
		switch {
		case r.graphErr != nil:
			c.reportException(r.graphErr)
		case r.graph != nil:
			_, _ = c.guard(func() (js.Value, error) {
				r.graph.Evaluate(c.moduleEvaluated)
				return js.Undefined, nil
			})
		default:
			c.runModule(code, srcURL, !r.external, r.options.credentials)
		}
	}
	c.currentScript = prev
	if r.external && !c.disposed {
		c.fire(n, "load", false, false)
	}
}

var moduleSyntaxRe = regexp.MustCompile(`\b(import|export|await)\b`)

var sourceURLRe = regexp.MustCompile(`(?m)^[ \t]*//[#@][ \t]*sourceURL=[ \t]*(\S+)[ \t]*$`)

// shadowIncludingRootOnly returns n's root (not crossing shadow hosts).
func (c *Context) shadowIncludingRootOnly(n *html.Node) *html.Node {
	for n.Parent != nil {
		n = n.Parent
	}
	return n
}

// scriptConnected runs when a script element becomes connected.
func (c *Context) scriptConnected(n *html.Node) {
	if c.parserScripts.get(n) {
		return
	}
	c.prepareScript(n)
}

// scriptChildrenChanged runs when nodes were inserted into script n.
func (c *Context) scriptChildrenChanged(n *html.Node) {
	if c.parserScripts.get(n) || !c.isConnected(n) {
		return
	}
	c.prepareScript(n)
}

// scriptAttrChanged handles the async and src attributes of a script.
func (c *Context) scriptAttrChanged(n *html.Node, name string, had bool) {
	switch name {
	case "async":
		c.nonAsync.set(n, true) // setting async clears force async
	case "src", "href":
		if (n.Namespace == "svg") != (name == "href") {
			return
		}
		// Chrome prepares a connected, not yet started script whenever it
		// gets a non-empty src (the spec only on a first src).
		_ = had
		if strings.TrimSpace(attr(n, name)) != "" && !c.parserScripts.get(n) && c.isConnected(n) {
			c.prepareScript(n)
		}
	}
}

// ---------------------------------------------------------------------------
// ES modules (modules.go)

// runModule runs module code at u, an inline module script's or the
// source of one fetched from u; credentialed is for a script with
// crossorigin=use-credentials, whose imports send cookies to any origin.
func inlineModuleName(u *url.URL) string {
	return fmt.Sprintf("%s#%s%d", u.String(), inlineModuleTag, seqCounter.Add(1))
}

func (c *Context) moduleEvaluated(_ *js.Object, err error) {
	if err != nil && !c.disposed {
		c.reportException(err)
	}
}

func (c *Context) runModule(code string, u *url.URL, inline, credentialed bool) {
	key := u.String()
	if inline {
		// A unique key per inline script (a pointer could be reused after
		// garbage collection and alias an earlier module).
		key = inlineModuleName(u)
	}
	if credentialed {
		c.setImportOptions(key, scriptOptions{credentials: true})
	}
	_, _ = c.guard(func() (js.Value, error) {
		c.realm().LoadModule(key, code, c.moduleEvaluated)
		return js.Undefined, nil
	})
}

// sourceCursor counts only the bytes between successive positions. Many
// sites serve one long line of HTML containing hundreds of inline scripts.
type sourceCursor struct {
	body           []byte
	off, line, col int
}

func (s *sourceCursor) at(end int) [2]int {
	b := s.body[s.off:end]
	s.off = end
	if last := bytes.LastIndexByte(b, '\n'); last >= 0 {
		s.line += bytes.Count(b, []byte{'\n'})
		s.col = 0
		b = b[last+1:]
	}
	// Count UTF-16 code units without copying a long line into a string.
	for _, r := range string(b) {
		s.col++
		if r > 0xffff {
			s.col++
		}
	}
	return [2]int{s.line + 1, s.col + 1}
}

// srcPositions maps the inline scripts of an XML document's source, and its
// elements with event handler attributes, to the line and (UTF-16) column
// where their code starts in the markup, so errors in them report document
// positions; Chrome places handler code where the start tag ends. The
// parser asks as it reaches them, in source order: each lookup searches a
// few entries past the last match.
type srcPositions struct {
	scripts, handlers []srcTok
	j, h              int
}

type srcTok struct {
	line, col int
	text      string // script text; for handlers: tag, attribute and value
}

// scanSource tokenizes a document's source for srcPositions.
func scanSource(body []byte) *srcPositions {
	sp := &srcPositions{}
	z := html.NewTokenizer(bytes.NewReader(body))
	cursor := sourceCursor{body: body}
	off := 0
	inScript := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		raw := len(z.Raw())
		if inScript && tt == html.TextToken {
			pos := cursor.at(off)
			sp.scripts = append(sp.scripts, srcTok{pos[0], pos[1], string(z.Raw())})
		}
		inScript = false
		var handler string
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, more := z.TagName()
			tag := string(name)
			if tt == html.StartTagToken && tag == "script" {
				inScript = true
			}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				if handler == "" && len(k) > 2 && k[0] == 'o' && k[1] == 'n' {
					handler = tag + "\x00" + string(k) + "\x00" + string(v)
				}
			}
		}
		off += raw
		if handler != "" {
			pos := cursor.at(off)
			sp.handlers = append(sp.handlers, srcTok{pos[0], pos[1], handler})
		}
	}
	return sp
}

// script returns where the code of the next inline script of the source
// with this text starts.
func (sp *srcPositions) script(text string) ([2]int, bool) {
	if sp == nil || text == "" {
		return [2]int{}, false
	}
	for k := sp.j; k < len(sp.scripts) && k < sp.j+8; k++ {
		if sp.scripts[k].text == text {
			sp.j = k + 1
			return [2]int{sp.scripts[k].line, sp.scripts[k].col}, true
		}
	}
	return [2]int{}, false
}

// handler returns where the code of the event handler attributes of
// element n of the source starts (where its start tag ends).
func (sp *srcPositions) handler(n *html.Node) ([2]int, bool) {
	if sp == nil || sp.h >= len(sp.handlers) {
		return [2]int{}, false
	}
	for _, a := range n.Attr {
		if a.Namespace != "" || len(a.Key) <= 2 || !strings.HasPrefix(a.Key, "on") {
			continue
		}
		want := n.Data + "\x00" + a.Key + "\x00" + a.Val
		for k := sp.h; k < len(sp.handlers) && k < sp.h+8; k++ {
			if sp.handlers[k].text == want {
				sp.h = k + 1
				return [2]int{sp.handlers[k].line, sp.handlers[k].col}, true
			}
		}
		break
	}
	return [2]int{}, false
}

// scriptPositions maps the inline scripts and handler elements of a
// document that was parsed as a whole (an XML document) to their source
// positions.
func (c *Context) scriptPositions(body []byte, doc *html.Node) {
	sp := scanSource(body)
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode {
				if p, ok := sp.handler(ch); ok {
					c.handlerPos.set(ch, p)
				}
			}
			if isTag(ch, "script") {
				if p, ok := sp.script(childText(ch)); ok {
					c.scriptPos.set(ch, p)
				}
				continue
			}
			walk(ch)
		}
	}
	walk(doc)
}

// positioned pads an inline script's source so that positions in it are
// document positions.
func (c *Context) positioned(n *html.Node, code string) string {
	p, ok := c.scriptPos.lookup(n)
	if !ok || p[0] < 1 || p[1] < 1 {
		return code
	}
	return strings.Repeat("\n", p[0]-1) + strings.Repeat(" ", p[1]-1) + code
}
