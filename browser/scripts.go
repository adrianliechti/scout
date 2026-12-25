package browser

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// ---------------------------------------------------------------------------
// Compilation with a shared cache, for the browser's own scripts (compiled
// scripts are shared by every runtime; page scripts are compiled by the
// realm that runs them).

type programCache struct {
	mu    sync.Mutex
	items map[[32]byte]*js.Script
}

var progCache = &programCache{items: map[[32]byte]*js.Script{}}

func (b *Browser) compile(name, src string) (*js.Script, error) {
	key := sha256.Sum256([]byte(name + "\x00" + src))
	progCache.mu.Lock()
	defer progCache.mu.Unlock()
	if p := progCache.items[key]; p != nil {
		return p, nil
	}
	prg, err := js.Compile(name, src)
	if err != nil {
		return nil, err
	}
	progCache.items[key] = prg
	return prg, nil
}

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

type scriptFetch struct {
	done   chan struct{}
	src    string // the body, UTF-8 decoded
	url    *url.URL
	reqURL string
	err    error
	raw    []byte // the body when not ASCII-only, for classic scripts (encoding.go)
	text   *scriptText
	ctype  string // the response's Content-Type
	opaque bool   // from another origin, without CORS: its hash stays secret
}

// refusedScript is the fetch of a script that is not made.
func refusedScript(u *url.URL, err error) *scriptFetch {
	f := &scriptFetch{done: make(chan struct{}), url: u, reqURL: u.String(), err: err}
	close(f.done)
	return f
}

// checkIntegrity fails the finished download f unless it has the integrity
// that its <script> asks for (integrity.go).
func (f *scriptFetch) checkIntegrity(metadata string) {
	if f.err != nil || metadata == "" {
		return
	}
	body := f.raw
	if body == nil {
		body = []byte(f.src)
	}
	f.err = checkIntegrity(metadata, f.url, body, f.opaque)
}

// scriptSubject is what the policy of n's document gets to know of the
// <script> or script <link> n.
func (c *Context) scriptSubject(n *html.Node) cspSubject {
	return cspSubject{directive: "script-src-elem", nonce: nonceOf(n), integrity: attr(n, "integrity"),
		parserMade: c.parserScripts.get(n), node: n}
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
		module = slices.Contains(strings.Fields(strings.ToLower(attr(n, "rel"))), "modulepreload")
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

// fetchScript fetches a script with CORS setting cors (scriptCORS) for by,
// adopting a preload (the preload scanner's or a <link rel=preload/
// modulepreload> hint's) of the same request if any.
func (c *Context) fetchScript(u *url.URL, cors string, importer *url.URL, by cspSubject) *scriptFetch {
	k := scriptKey(u, cors)
	if !c.cspAllows(by, c.upgraded(u), true) {
		delete(c.preloads, k)
		return refusedScript(u, errCSP)
	}
	c.noteFetched(u.String())
	if f := c.preloads[k]; f != nil {
		delete(c.preloads, k)
		return f
	}
	return c.startFetch(u, cors, importer, by)
}

// preload starts a speculative fetch of u for a later consumer, like by.
// What the policy refuses is not fetched; the consumer reports it.
func (c *Context) preload(u *url.URL, cors string, by cspSubject) *scriptFetch {
	if !c.cspAllows(by, c.upgraded(u), false) {
		return refusedScript(u, errCSP)
	}
	if c.preloads == nil {
		c.preloads = map[string]*scriptFetch{}
	}
	k := scriptKey(u, cors)
	if f := c.preloads[k]; f != nil {
		return f
	}
	f := c.startFetch(u, cors, nil, by)
	c.preloads[k] = f
	return f
}

// linkConnected handles <link rel=preload as=script> and
// <link rel=modulepreload> hints: fetch once, fire load/error at the link.
func (c *Context) linkConnected(n *html.Node) {
	if c.linkHints.get(n) || n.Namespace != "" {
		return
	}
	rels := strings.Fields(strings.ToLower(attr(n, "rel")))
	hint := false
	for _, r := range rels {
		if r == "modulepreload" || (r == "preload" && strings.EqualFold(strings.TrimSpace(attr(n, "as")), "script")) {
			hint = true
		}
	}
	href, ok := getAttr(n, "href")
	if !hint || !ok || strings.TrimSpace(href) == "" {
		return
	}
	u, err := c.resolve(href)
	if err != nil {
		return
	}
	c.linkHints.set(n, true)
	if c.hintedURLs == nil {
		c.hintedURLs = map[string]bool{}
	}
	d := c.delayLoad()
	fire := func(typ string) {
		if !c.disposed {
			c.fire(n, typ, false, false)
		}
		if d {
			c.undelayLoad()
		}
	}
	if c.hintedURLs[u.String()] {
		// A duplicate hint: no fetch, a synthetic load event.
		c.post(func() { fire("load") })
		return
	}
	c.hintedURLs[u.String()] = true
	by := c.scriptSubject(n)
	c.cspAllows(by, c.upgraded(u), true) // (reports it)
	f := c.preload(u, scriptCORS(n), by)
	go func() {
		<-f.done
		c.post(func() {
			if f.err != nil {
				fire("error")
			} else {
				fire("load")
			}
		})
	}()
}

// startFetch fetches a script with CORS setting cors (scriptCORS): a
// no-cors request for a classic script, a cors one for a module or a
// script with a crossorigin attribute.
//
// importer is the module that imports it, if one does: the referrer. The
// caller has asked the document's policy about by.
func (c *Context) startFetch(u *url.URL, cors string, importer *url.URL, by cspSubject) *scriptFetch {
	f := &scriptFetch{done: make(chan struct{}), url: u, reqURL: u.String()}
	p := c.page
	p.requestStarted()
	req := resourceRequest{url: u, typ: "Script", loaderID: c.loaderID, referrer: c.referrerTo(u),
		dest: "script", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"*/*"}}, client: c, csp: by}
	if importer != nil {
		req.referrer = referrerFor(c.referrerPolicy(), importer, u)
	}
	if cors != "" {
		c.corsRequest(&req, cors)
	}
	if cors == "use-credentials" {
		c.setCredentialed(u.String())
	}
	c.trustScript(u.String(), by)
	ctx, untrack := c.stoppableLoad() // window.stop() aborts it (navigation.go)
	origin := c.origin()
	go func() {
		defer close(f.done)
		defer c.post(func() { untrack(); p.requestFinished() })
		res, err := p.doRequest(ctx, req)
		if err != nil {
			f.err = err
			return
		}
		if res.status >= 400 {
			f.err = fmt.Errorf("HTTP %d", res.status)
			return
		}
		// (orb.go) a no-cors response from another origin is opaque
		f.opaque = cors == "" && responseCrossOrigin(origin, res)
		if why := scriptResponseBlocked(res.headers, res.body, f.opaque); why != "" {
			f.err = errors.New(why)
			return
		}
		f.setBody(res.body, res.headers.Get("Content-Type")) // encoding.go
		f.url = res.url
	}()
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
	if err != nil {
		// Go rejects some input the WHATWG parser accepts.
		if b, berr := whatwgParse(base.String(), nil); berr == nil {
			if w, werr := whatwgParseEnc(ref, b, c.urlEncoding()); werr == nil {
				return w.toNetURL(), nil
			}
		}
		return nil, err
	}
	u := base.ResolveReference(r)
	// The fragment is always the reference's: Go keeps the base's for "#"
	// and "", the WHATWG parser never does (href="#" scrolls to the top).
	u.Fragment, u.RawFragment = r.Fragment, r.RawFragment
	return u, nil
}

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

func (c *Context) baseURL() *url.URL {
	fallback := c.fallbackBaseURL() // about:blank/srcdoc: the creator's base
	// Cached per tree version and fallback (URL getters call this often).
	fs := fallback.String()
	if c.baseCache != nil && c.baseCacheVer == c.treeVersion && c.baseCacheFallback == fs {
		u := *c.baseCache
		return &u
	}
	u := *c.computeBaseURL(fallback)
	c.baseCache, c.baseCacheVer, c.baseCacheFallback = &u, c.treeVersion, fs
	cp := u
	return &cp
}

// changesBase reports whether a change of the DOM can change the document's
// base URL: what it is of holds a <base>.
func changesBase(rec *mutationRecord) bool {
	switch rec.typ {
	case "characterData":
		return false
	case "attributes":
		return isTag(rec.target, "base")
	}
	holds := func(n *html.Node) bool {
		return n.Type == html.ElementNode && (isTag(n, "base") ||
			n.FirstChild != nil && findFirst(n, func(n *html.Node) bool { return isTag(n, "base") }) != nil)
	}
	return slices.ContainsFunc(rec.added, holds) || slices.ContainsFunc(rec.removed, holds)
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

// scriptRun is a prepared script element waiting to execute.
type scriptRun struct {
	n           *html.Node
	kind        scriptKind
	external    bool
	fetch       *scriptFetch
	source      string     // inline source text, as it was when prepared
	ready       bool       // ordered scripts: fetched
	graphLoaded bool       // module scripts: static imports fetched
	delaying    bool       // delays the load event
	encoding    string     // classic external scripts: the fallback encoding (encoding.go)
	doc         *html.Node // the preparation-time document
	by          cspSubject // what the policy knows of it
	integrity   string     // external scripts: what the download must match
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
	if !c.parsePending {
		c.loadTree()
		return
	}
	body := c.source
	c.parsePending, c.source = false, nil
	pos := scanSource(body)
	lp := newLiveParser(c, c.doc)
	lp.real = make(map[*html.Node]*html.Node, pos.tokens)
	lp.main, lp.pos = true, pos
	lp.ps = htmlparse.NewParser(lp.hooks(), c.scripting)
	lp.real[lp.ps.Document()] = c.doc
	lp.onDone = func() { c.finishParsing(lp) }
	c.mainParser = lp
	c.parsing = true
	lp.ps.Write(string(body))
	lp.ps.Close()
	lp.resume()
}

// finishParsing runs "the end" once the main parser reached the end of
// its input.
func (c *Context) finishParsing(lp *liveParser) {
	if c.mainParser != lp {
		return
	}
	c.mainParser = nil
	c.parsing = false
	if c.disposed {
		return
	}
	c.microtaskCheckpoint()
	c.setReadyState("interactive")
	c.runDeferred(lp.sp.deferred, c.afterParsing)
}

// abortParser aborts the main parser (document.open() while it waits): no
// more input is parsed and "the end" does not run.
func (c *Context) abortParser() {
	lp := c.mainParser
	if lp == nil {
		return
	}
	c.mainParser = nil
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
	base := c.url
	for _, st := range steps {
		n := st.n
		if isTag(n, "base") && base == c.url {
			if href, ok := getAttr(n, "href"); ok {
				if r, err := url.Parse(strings.TrimSpace(href)); err == nil {
					base = c.url.ResolveReference(r)
				}
			}
		}
		if isTag(n, "link") || isScriptElement(n) {
			pos := &srcPositions{}
			pos.preloadHint(n)
			pos.preload(c, base, n)
		}
	}

	c.parsing = true
	for _, st := range steps {
		if c.disposed || c.page.pendingNav != nil {
			break
		}
		if b := c.parserInsert(st); b != nil {
			c.runBlocking(b)
		}
	}
	c.parsing = false
	c.sp = nil
	if c.disposed {
		return
	}
	c.microtaskCheckpoint()
	c.setReadyState("interactive")
	c.runDeferred(sp.deferred, c.afterParsing)
}

// runDeferred executes the deferred scripts in order, each once it (and
// its module graph) has downloaded; the event loop runs (async scripts,
// timers) while waiting.
func (c *Context) runDeferred(list []*scriptRun, then func()) {
	c.runDeferredGen(list, then, c.parseGen)
}

// runDeferredGen stops when document.open() aborted the parser (parseGen
// changed): the remaining deferred scripts and "the end" are dropped.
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
			c.runDeferredGen(list[1:], then, gen)
		})
	})
}

// whenScriptReady calls fn once r's source has downloaded and, for a
// module, its static imports too: right away when that is already the
// case, else from a task (delaying the load event meanwhile).
func (c *Context) whenScriptReady(r *scriptRun, fn func()) {
	if r.fetch != nil {
		select {
		case <-r.fetch.done:
		default:
			d := c.delayLoad()
			go func() {
				<-r.fetch.done
				c.post(func() {
					if !c.disposed {
						c.whenScriptReady(r, fn)
					}
					if d {
						c.undelayLoad()
					}
				})
			}()
			return
		}
		r.fetch.checkIntegrity(r.integrity)
	}
	if r.kind != scriptModule || r.graphLoaded {
		fn()
		return
	}
	code, base := r.source, c.url
	if r.fetch != nil {
		if r.fetch.err != nil {
			fn()
			return
		}
		code, base = r.fetch.src, r.fetch.url
	}
	d := false
	sync := true
	cors := "anonymous"
	if scriptCORS(r.n) == "use-credentials" {
		cors = "use-credentials"
	}
	c.loadModuleGraph(base, code, cors, r.by.imports(), func() {
		r.graphLoaded = true
		if !sync && c.disposed {
			return
		}
		fn()
		if d {
			c.undelayLoad()
		}
	})
	sync = false
	if !r.graphLoaded {
		d = c.delayLoad()
	}
}

// afterParsing fires DOMContentLoaded and schedules the load event. A URL
// with a fragment first scrolls to it, now that the whole document is
// there (HTML "try to scroll to the fragment").
func (c *Context) afterParsing() {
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
	if c.disposed {
		return
	}
	c.watchCookiePrompts()
	// Async and ordered scripts, and child frames still loading, delay the
	// load event (frames.go).
	c.finishLoad(func() {
		c.restoreReloadScroll(true)
		c.firingLoad++
		defer func() { c.firingLoad-- }()
		c.setReadyState("complete")
		c.markTiming("loadEventStart")
		if !c.unheard() {
			c.dispatchWithTargetOverride(c.newEventObject("Event", "load", false, false)) // target: the document
		}
		c.markTiming("loadEventEnd")
		if !c.unheard() {
			ev := c.newEventObject("PageTransitionEvent", "pageshow", false, false)
			c.setEventField(ev, "persisted", false)
			c.dispatch(c.window(), ev)
		}
		c.emitFrame(FrameLoaded)
		c.page.onDocumentLoaded(c)
		c.startRefresh()
	})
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
	src, hasSrc := getAttr(n, "src")
	source := childText(n)
	if !hasSrc && source == "" {
		return
	}
	if !c.isConnected(n) {
		return
	}
	kind := scriptKindOf(n)
	importMap := kind == scriptNone && n.Namespace == "" && strings.EqualFold(strings.TrimSpace(attr(n, "type")), "importmap")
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
	by := c.scriptSubject(n)
	if !hasSrc && !c.inlineAllowed(inlineCode{directive: "script-src-elem", refused: "execute inline script",
		src: source, node: n, nonce: by.nonce, element: true}) {
		c.refusedScripts.set(n, true)
		return
	}
	if importMap {
		if hasSrc {
			c.queueScriptError(n)
		}
		return // import maps are read from the document (importMap)
	}
	r := &scriptRun{n: n, kind: kind, doc: c.ownerDocument(n), by: by}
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
		r.external, r.integrity = true, by.integrity
		r.fetch = c.fetchScript(u, scriptCORS(n), nil, by)
		if kind == scriptClassic {
			r.encoding = c.scriptEncoding(n) // encoding.go
		}
	} else {
		r.source = source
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
		for len(c.orderedScripts) > 0 && c.orderedScripts[0].ready && !c.disposed {
			h := c.orderedScripts[0]
			c.orderedScripts = c.orderedScripts[1:]
			c.executeScript(h)
			if h.delaying {
				h.delaying = false
				c.undelayLoad()
			}
		}
	}
	c.post(func() { c.whenScriptReady(r, ready) })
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
	if c.disposed || c.page.jsDepth > 0 {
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
	var code, name string
	var line, col int
	var srcURL *url.URL
	if r.external {
		<-r.fetch.done
		r.fetch.checkIntegrity(r.integrity)
		if r.fetch.err != nil {
			var bad integrityError
			if errors.As(r.fetch.err, &bad) {
				c.consoleError(bad.Error())
			}
			c.page.log.Debug("script failed", "url", r.fetch.url.String(), "err", r.fetch.err)
			c.fire(n, "error", false, false)
			return
		}
		code, name, srcURL = c.externalScriptText(r), r.fetch.url.String(), r.fetch.url // encoding.go
	} else {
		code, srcURL = r.source, c.url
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
		c.runScriptAt(code, name, line, col)
	} else if !r.external && !moduleSyntaxRe.MatchString(code) {
		// An inline module without imports, exports or await runs like a
		// strict script in its own scope (keeping document positions).
		c.currentScript = nil
		p := code
		if !sourceURLRe.MatchString(code) {
			p = c.positioned(n, code)
		}
		c.runScriptSource("(function () {'use strict';"+p+"\n}).call(undefined)", c.url.String())
	} else {
		c.currentScript = nil
		c.runModule(code, srcURL, !r.external, scriptCORS(n) == "use-credentials", r.by)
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
	case "src":
		// Chrome prepares a connected, not yet started script whenever it
		// gets a non-empty src (the spec only on a first src).
		_ = had
		if strings.TrimSpace(attr(n, "src")) != "" && !c.parserScripts.get(n) && c.isConnected(n) {
			c.prepareScript(n)
		}
	}
}

// ---------------------------------------------------------------------------
// ES modules (modules.go)

// runModule runs module code at u, an inline module script's or the
// source of one fetched from u; credentialed is for a script with
// crossorigin=use-credentials, whose imports send cookies to any origin,
// and by is what the policy knows of the script.
func (c *Context) runModule(code string, u *url.URL, inline, credentialed bool, by cspSubject) {
	key := u.String()
	if inline {
		// A unique key per inline script (a pointer could be reused after
		// garbage collection and alias an earlier module).
		key = fmt.Sprintf("%s#%s%d", u.String(), inlineModuleTag, seqCounter.Add(1))
	}
	if credentialed {
		c.setCredentialed(key)
	}
	c.trustScript(key, by)
	_, _ = c.guard(func() (js.Value, error) {
		c.realm().LoadModule(key, code, func(ns *js.Object, err error) {
			if err != nil && !c.disposed {
				c.reportException(err)
			}
		})
		return js.Undefined, nil
	})
}

// importMap resolves a bare specifier using <script type=importmap>.
func (c *Context) importMap(spec string) string {
	n := findFirst(c.doc, func(n *html.Node) bool {
		return isTag(n, "script") && attr(n, "type") == "importmap" && !c.refusedScripts.get(n)
	})
	if n == nil {
		return ""
	}
	v, err := c.realm().RunScript("", "("+textContent(n)+")")
	if err != nil {
		return ""
	}
	o, ok := asObj(v)
	if !ok {
		return ""
	}
	imports, ok := asObj(jsGet(o, "imports"))
	if !ok {
		return ""
	}
	if t := jsGet(imports, spec); !t.IsUndefined() {
		u, _ := c.resolve(toStr(t))
		return u.String()
	}
	for _, k := range keysOf(imports) {
		if strings.HasSuffix(k, "/") && strings.HasPrefix(spec, k) {
			u, _ := c.resolve(toStr(jsGet(imports, k)) + strings.TrimPrefix(spec, k))
			return u.String()
		}
	}
	return ""
}

// srcPositions maps the inline scripts of a document's source, and its
// elements with event handler attributes, to the line and (UTF-16) column
// where their code starts in the markup, so errors in them report document
// positions; Chrome places handler code where the start tag ends. The
// parser asks as it reaches them, in source order: each lookup searches a
// few entries past the last match.
type srcPositions struct {
	scripts, handlers []srcTok
	j, h              int
	// preloads are what loadTree's preload scanner fetches (preloadHint).
	preloads []string
	// tokens counts the source's tokens, an estimate of its node count.
	tokens int
}

type srcTok struct {
	line, col int
	text      string // script text; for handlers: tag, attribute and value
}

// scanSource tokenizes a document's source for srcPositions.
func scanSource(body []byte) *srcPositions {
	sp := &srcPositions{}
	z := html.NewTokenizer(bytes.NewReader(body))
	off, line, lineStart := 0, 1, 0
	advance := func(to int) {
		for i := off; i < to && i < len(body); i++ {
			if body[i] == '\n' {
				line++
				lineStart = i + 1
			}
		}
		off = to
	}
	inScript := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		raw := len(z.Raw())
		sp.tokens++
		if inScript && tt == html.TextToken {
			advance(off)
			col := utf16Len(string(body[lineStart:off])) + 1
			sp.scripts = append(sp.scripts, srcTok{line, col, string(z.Raw())})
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
		advance(off + raw)
		if handler != "" {
			sp.handlers = append(sp.handlers, srcTok{line, utf16Len(string(body[lineStart:off])) + 1, handler})
		}
	}
	return sp
}

// preloadHint records what the preload scanner of an XML document
// (loadTree) fetches for element n; HTML documents have a speculative
// parser instead (speculate.go): external scripts, script preload hints and style sheets (marked with a
// leading SOH). A <base> before them changes their base URL (the first
// <base> only, marked with a leading NUL).
func (sp *srcPositions) preloadHint(n *html.Node) {
	switch n.Data {
	case "base":
		if href, ok := getAttr(n, "href"); ok {
			for _, p := range sp.preloads {
				if strings.HasPrefix(p, "\x00") {
					return
				}
			}
			sp.preloads = append(sp.preloads, "\x00"+strings.TrimSpace(href))
		}
	case "link":
		rel := " " + strings.ToLower(attr(n, "rel")) + " "
		href := strings.TrimSpace(attr(n, "href"))
		switch {
		case href == "":
		case strings.Contains(rel, " modulepreload ") || (strings.Contains(rel, " preload ") && strings.EqualFold(attr(n, "as"), "script")):
			sp.preloads = append(sp.preloads, scriptHint(n, href))
		case strings.Contains(rel, " stylesheet ") && !strings.Contains(rel, " alternate ") && !hasAttr(n, "disabled"):
			if t := strings.TrimSpace(attr(n, "type")); t == "" || strings.EqualFold(t, "text/css") {
				sp.preloads = append(sp.preloads, "\x01"+href)
			}
		}
	case "script":
		kind := scriptKindOf(n)
		if kind == scriptNone || (kind == scriptClassic && hasAttr(n, "nomodule")) {
			return
		}
		if src := strings.TrimSpace(attr(n, "src")); src != "" {
			sp.preloads = append(sp.preloads, scriptHint(n, src))
		}
	}
}

// scriptHint is the preloads entry of script URL ref for element n: the
// URL, or for a cors fetch, STX, its CORS setting, STX and the URL.
func scriptHint(n *html.Node, ref string) string {
	if cors := scriptCORS(n); cors != "" {
		return "\x02" + cors + "\x02" + ref
	}
	return ref
}

// preload starts the preload scanner's fetches (the source's external
// scripts and style sheets), resolved against base and then the first
// <base>.
func (sp *srcPositions) preload(c *Context, base *url.URL, n *html.Node) {
	for _, ref := range sp.preloads {
		href, cors := strings.TrimLeft(ref, "\x00\x01"), ""
		if ref[0] == 2 {
			cors, href, _ = strings.Cut(ref[1:], "\x02")
		}
		r, err := url.Parse(href)
		if err != nil {
			continue
		}
		switch ref[0] {
		case 0:
			base = base.ResolveReference(r)
		case 1:
			c.cssPreload(base.ResolveReference(r), "", cssSubject(n))
		default:
			c.preload(base.ResolveReference(r), cors, c.specSubject(n))
		}
	}
	sp.preloads = nil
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
