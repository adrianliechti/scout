package browser

// Style sheet links, preloads and @import loading.

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// cssMaxSheetSize bounds a fetched style sheet.
const cssMaxSheetSize = 4 << 20

type cssLinkState struct {
	sheet   *cssSheet
	key     string // URL and CORS setting (scriptKey)
	fetch   *cssFetch
	preload bool // a hint has no sheet and doesn't block scripts or rendering
	// a synthetic (fetching disabled) load is pending
	synthetic bool
	connected bool
}

// cssFetch is a style sheet download.
type cssFetch struct {
	url     *url.URL
	done    chan struct{}
	text    string
	err     bool
	final   *url.URL
	applied bool
	parser  bool // parser-inserted: blocks scripts
	renders bool // rendering waits for it
	media   string
	raw     []byte // the body, until it is applied
	opaque  bool   // from another origin, without CORS
}

// refusedSheet is the download of a style sheet that is not made.
func refusedSheet(u *url.URL) *cssFetch {
	f := &cssFetch{url: u, done: make(chan struct{}), err: true}
	close(f.done)
	return f
}

// cssSubject is what the policy gets to know of the style sheet <link> n.
func cssSubject(n *html.Node) cspSubject {
	return cspSubject{directive: "style-src-elem", nonce: nonceOf(n), node: n}
}

func cssRelTokens(n *html.Node) map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields(strings.ToLower(attr(n, "rel"))) {
		m[t] = true
	}
	return m
}

// cssLinkSheet returns the loaded sheet of a connected stylesheet link.
func (c *Context) cssLinkSheet(n *html.Node) *cssSheet {
	if !c.isConnected(n) {
		return nil
	}
	ls := c.cssState().links[n]
	if ls == nil || ls.sheet == nil {
		return nil
	}
	s := ls.sheet
	media, _ := getAttr(n, "media")
	if s.srcMedia != media {
		s.srcMedia = media
		s.media.setText(media)
		c.cssState().version++
	}
	title := ""
	if rootOf(n) == c.doc {
		title = attr(n, "title")
	}
	s.title = title
	return s
}

func (c *Context) cssSkipStylesheets() bool {
	return c.page != nil && c.page.b != nil && c.page.b.opts.SkipStylesheets
}

// cssLinkInserted starts loading a link that was connected: a link that was
// removed and inserted again loads anew.
func (c *Context) cssLinkInserted(n *html.Node) {
	st := c.cssState()
	if ls := st.links[n]; ls != nil && !ls.connected {
		if ls.sheet != nil {
			ls.sheet.ownerNode = nil
			c.cssSheetChanged(ls.sheet)
		}
		delete(st.links, n)
	}
	c.cssLinkUpdate(n)
}

// cssRemoved runs after a connected node was removed: links that left the
// document load anew when inserted again, and style elements that left it
// lose their sheet (a new one is made when they are inserted again).
func (c *Context) cssRemoved(_ *html.Node) {
	if c.css == nil {
		return
	}
	c.cssAnimSchedule()
	for n, ls := range c.css.links {
		if ls.connected && !c.isConnected(n) {
			ls.connected = false
		}
	}
	for n, s := range c.css.elemSheets {
		if !c.inAnyDocument(n) {
			s.ownerNode = nil
			delete(c.css.elemSheets, n)
		}
	}
}

// cssLinkUpdate (re)starts loading a link after it was connected or one of
// its attributes changed.
func (c *Context) cssLinkUpdate(n *html.Node) {
	st := c.cssState()
	ls := st.links[n]
	drop := func() {
		if ls != nil {
			if ls.sheet != nil {
				ls.sheet.ownerNode = nil
				c.cssSheetChanged(ls.sheet)
			}
			delete(st.links, n)
		}
	}
	if !c.isConnected(n) {
		drop()
		return
	}
	rel := cssRelTokens(n)
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" {
		drop()
		return
	}
	u, err := c.resolve(href)
	as := strings.TrimSpace(attr(n, "as"))
	preload := rel["preload"] && !rel["stylesheet"] && !rel["modulepreload"] && strings.EqualFold(as, "style")
	if !rel["stylesheet"] && !preload {
		drop()
		scriptHint := rel["modulepreload"] || (rel["preload"] && strings.EqualFold(as, "script"))
		if err == nil && !scriptHint && (rel["preload"] || rel["prefetch"]) { // script hints: linkConnected (scripts.go)
			want := u.String()
			c.cssQueueEvent(n, "load", func() bool { return st.links[n] == nil && c.isConnected(n) && c.cssLinkURL(n) == want })
		}
		return
	}
	if hasAttr(n, "disabled") {
		drop() // (loaded once it is enabled)
		return
	}
	if !cssStyleTypeOK(n) || preload && !c.cssMediaTextMatches(attr(n, "media")) {
		drop()
		return
	}
	if rel["alternate"] && strings.TrimSpace(attr(n, "title")) == "" {
		drop()
		return
	}
	if err != nil {
		drop()
		c.cssQueueEvent(n, "error", nil)
		return
	}
	cors := scriptCORS(n)
	key := scriptKey(u, cors)
	if ls != nil && ls.key == key && ls.preload == preload &&
		(preload || ls.fetch != nil || ls.sheet != nil || ls.synthetic) {
		return // same resource: nothing to do (media, title... are read live)
	}
	// The current sheet stays until the new resource is processed, which
	// then reuses the sheet object.
	var prev *cssSheet
	if preload {
		drop()
	} else if ls != nil {
		prev = ls.sheet
	}
	ls = &cssLinkState{key: key, connected: true, sheet: prev, preload: preload}
	st.links[n] = ls
	if c.cssSkipStylesheets() {
		// fetching disabled: the load event still fires
		ls.synthetic = true
		c.cssQueueEvent(n, "load", func() bool { return st.links[n] == ls && c.isConnected(n) })
		return
	}
	by := cssSubject(n)
	allowed := c.cspAllows(by, c.upgraded(u), true)
	if allowed {
		c.noteFetched(u.String())
	}
	if preload {
		c.cssPreloadEvent(n, ls, c.cssPreload(u, cors, by))
		return
	}
	// Only a sheet the parser inserted blocks scripts (the replay of an XML
	// document has no parser that marks its links).
	parser := c.parsing && (c.mainParser == nil || c.parserLinks.get(n))
	f := c.cssPreloads[key]
	delete(c.cssPreloads, key)
	if !allowed {
		f = refusedSheet(u)
	} else if f == nil {
		f = c.cssStartFetch(u, cors, nil, parser, by)
	}
	f.media = attr(n, "media")
	f.parser = parser && !rel["alternate"]
	ls.fetch = f
	if f.media == "" || c.cssMediaTextMatches(f.media) {
		switch head := docBody(c.doc) == nil; {
		case head:
			f.renders = f.parser || hasToken(attr(n, "blocking"), "render")
		case f.parser:
			c.cssPauseParser()
		}
	}
	st.inflight++
	c.cssDelayLoad()
	go func() {
		<-f.done
		c.post(func() {
			if c.disposed {
				c.cssUndelayLoad()
				return
			}
			c.cssLinkFetched(n, ls, f, false)
			c.cssArrived(func() {
				c.cssWhenImported(ls.sheet, func(bool) {
					defer c.cssUndelayLoad()
					if !c.disposed {
						c.cssLinkFetched(n, ls, f, true)
					}
				})
			})
		})
	}()
}

// cssPreload shares a download between the preload scanner, style hints
// and the first stylesheet link with the same URL and CORS setting.
func (c *Context) cssPreload(u *url.URL, cors string, by cspSubject) *cssFetch {
	if c.cssSkipStylesheets() || c.page == nil {
		return nil
	}
	if !c.cspAllows(by, c.upgraded(u), false) {
		return refusedSheet(u)
	}
	if c.cssPreloads == nil {
		c.cssPreloads = map[string]*cssFetch{}
	}
	key := scriptKey(u, cors)
	if c.cssPreloads[key] == nil {
		c.cssPreloads[key] = c.cssStartFetch(u, cors, nil, true, by)
	}
	return c.cssPreloads[key]
}

// cssPreloadEvent reports the result without applying the sheet or
// delaying window.load. The load handler may set rel to stylesheet to
// take the download. If it already changed, only the new link fires.
func (c *Context) cssPreloadEvent(n *html.Node, ls *cssLinkState, f *cssFetch) {
	if f == nil {
		return
	}
	go func() {
		<-f.done
		c.post(func() {
			if c.disposed || c.css.links[n] != ls || !c.isConnected(n) {
				return
			}
			typ := "load"
			if f.err {
				typ = "error"
			}
			c.fire(n, typ, false, false)
		})
	}()
}

func (c *Context) cssLinkURL(n *html.Node) string {
	u, err := c.resolve(strings.TrimSpace(attr(n, "href")))
	if err != nil {
		return ""
	}
	return u.String()
}

// cssStartFetch downloads a style sheet in the background, with CORS
// setting cors (a link's crossorigin attribute, see scriptCORS). importer
// is the sheet that imports it, if one does: the referrer. The caller has
// asked the document's policy about by.
func (c *Context) cssStartFetch(u *url.URL, cors string, importer *url.URL, parser bool, by cspSubject) *cssFetch {
	f := &cssFetch{url: u, done: make(chan struct{}), parser: parser}
	p := c.page
	if p == nil {
		f.err = true
		close(f.done)
		return f
	}
	p.requestStarted()
	req := resourceRequest{url: u, typ: "Stylesheet", loaderID: c.loaderID, referrer: c.referrerTo(u),
		dest: "style", mode: "no-cors", initiator: c.siteURL(), headers: http.Header{"Accept": {"text/css,*/*;q=0.1"}}, client: c, csp: by}
	if importer != nil {
		req.referrer = referrerFor(c.referrerPolicy(), importer, u)
	}
	if cors != "" {
		c.corsRequest(&req, cors)
	}
	timeout := p.b.opts.NavigationTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	origin := c.origin()
	go func() {
		defer close(f.done)
		defer c.post(p.requestFinished)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-p.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		res, err := p.doRequest(ctx, req)
		if err != nil || res.status >= 400 || res.status == 0 {
			f.err = true
			return
		}
		body, bad := decodeBody(res)
		if bad || len(body) > cssMaxSheetSize {
			f.err = true
			return
		}
		f.final, f.raw, f.opaque = res.url, body, cors == "" && responseCrossOrigin(origin, res)
		f.text = cssDecodeSheet(body, res.headers.Get("Content-Type"))
	}()
	return f
}

// cssLinkFetched applies a finished download; event says whether to fire
// load/error now.
func (c *Context) cssLinkFetched(n *html.Node, ls *cssLinkState, f *cssFetch, event bool) {
	st := c.cssState()
	current := st.links[n] == ls && ls.fetch == f && c.isConnected(n)
	if !f.applied {
		f.applied = true
		if st.inflight > 0 {
			st.inflight--
		}
		if want := attr(n, "integrity"); current && !f.err && want != "" {
			if err := checkIntegrity(want, f.final, f.raw, f.opaque); err != nil {
				c.consoleError(err.Error())
				f.err = true
			}
		}
		f.raw = nil
		if current && f.err && ls.sheet != nil {
			s := ls.sheet
			s.ownerNode, ls.sheet = nil, nil
			c.cssSheetChanged(s)
		}
		if current && !f.err {
			s := ls.sheet
			if s == nil {
				s = &cssSheet{c: c}
			}
			s.ownerNode, s.loaded, s.hasHref, s.href = n, true, true, f.url.String()
			if f.final != nil {
				s.base = f.final
			} else {
				s.base = f.url
			}
			media, _ := getAttr(n, "media")
			s.srcMedia = media
			s.media = cssParseMediaListText(media)
			s.media.onChange = func() { setAttrRaw(n, "media", s.media.text()); s.srcMedia = s.media.text() }
			s.disabled = cssRelTokens(n)["alternate"]
			s.quirks = c.cssQuirksMode(n)
			c.cssSetText(s, f.text)
			ls.sheet = s
			c.cssLoadImports(s)
			c.cssSheetChanged(s)
		}
	}
	if !event || !current {
		return
	}
	ls.fetch = nil
	typ := "load"
	if f.err || ls.sheet != nil && ls.sheet.importFailed {
		typ = "error"
	}
	c.fire(n, typ, false, false)
}

// Until a style sheet has loaded, the CSSOM and the cascade do without it,
// as in browsers: a script that measures then sees the page without it. What
// waits are the scripts after a parser-inserted sheet, the parser itself
// after one in the body, and rendering (render_blocking.go) for one in the
// head. Each goes on in a task as the last sheet it waits for arrives.

// cssBlocking visits the downloads of the style sheets that block scripts,
// and of those they import, not applied yet, until visit returns false.
func (c *Context) cssBlocking(visit func(f *cssFetch, apply func()) bool) {
	if c.css == nil || c.css.inflight == 0 {
		return
	}
	blocks := func(f *cssFetch) bool {
		return f != nil && f.parser && !f.applied && (f.media == "" || c.cssMediaTextMatches(f.media))
	}
	for n, ls := range c.css.links {
		if f := ls.fetch; blocks(f) && !visit(f, func() { c.cssLinkFetched(n, ls, f, false) }) {
			return
		}
	}
	for _, imp := range slices.Clone(c.css.imports) {
		if blocks(imp.f) && !visit(imp.f, func() { c.cssImportFetched(imp) }) {
			return
		}
	}
}

// cssBlocksScripts reports whether scripts wait for a style sheet.
func (c *Context) cssBlocksScripts() (blocks bool) {
	c.cssBlocking(func(*cssFetch, func()) bool {
		blocks = true
		return false
	})
	return blocks
}

// cssBlockingWait waits for the style sheets that block scripts, and applies
// them: where a script can't run later (the replay of an XML document).
func (c *Context) cssBlockingWait() {
	for c.cssBlocksScripts() {
		c.cssBlocking(func(f *cssFetch, apply func()) bool {
			select {
			case <-f.done:
				apply()
				return true
			case <-c.page.closed:
				return false
			}
		})
		select {
		case <-c.page.closed:
			return
		default:
		}
	}
}

// cssWhenUnblocked calls fn once no style sheet blocks scripts: at once, or
// from a task.
func (c *Context) cssWhenUnblocked(fn func()) {
	if !c.cssBlocksScripts() {
		fn()
		return
	}
	c.css.waiting = append(c.css.waiting, fn)
}

// cssArrived has what waited for a style sheet that was applied, or failed,
// go on, and loaded run: both from tasks.
func (c *Context) cssArrived(loaded func()) {
	lp := c.mainParser
	if c.cssBlocksScripts() {
		c.post(loaded)
		return
	}
	waiting := c.css.waiting
	c.css.waiting = nil
	for _, fn := range waiting {
		c.post(func() {
			if !c.disposed {
				c.cssWhenUnblocked(fn)
			}
		})
	}
	switch {
	case lp == nil || !lp.waiting:
		c.post(loaded)
	case lp.blocking != nil:
		// The script that waits runs before the load event, and the rest
		// of the document is parsed after it.
		lp.yields = true
		lp.kick()
		c.post(loaded)
	default:
		c.post(loaded)
		lp.kick()
	}
}

// cssRenderBlocking reports whether a style sheet that rendering waits for
// is still loading.
func (c *Context) cssRenderBlocking() bool {
	if c.css == nil || c.css.inflight == 0 {
		return false
	}
	for _, ls := range c.css.links {
		if f := ls.fetch; f != nil && f.renders && !f.applied {
			return true
		}
	}
	for _, imp := range c.css.imports {
		if imp.f.renders && imp.r.importSheet == imp.child {
			return true
		}
	}
	return false
}

// cssPauseParser has the document's parser wait for a style sheet it
// inserted in the body: the content before it may show, what follows would
// show without its styles.
func (c *Context) cssPauseParser() {
	if lp := c.mainParser; lp != nil {
		lp.sheetWait = true
		lp.ps.Pause()
	}
}

// cssDelayLoad/cssUndelayLoad hold the document's load event while a
// style sheet loads (the frames load-delay counter, frames.go).
func (c *Context) cssDelayLoad() {
	if c.readyState == "complete" {
		return
	}
	c.fx().delayCount++
	c.cssState().delays++
}

func (c *Context) cssUndelayLoad() {
	st := c.cssState()
	if st.delays == 0 {
		return
	}
	st.delays--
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

// cssDecodeSheet decodes a style sheet: BOM, Content-Type charset, then
// @charset, else UTF-8.
func cssDecodeSheet(body []byte, contentType string) string {
	switch {
	case bytes.HasPrefix(body, []byte{0xEF, 0xBB, 0xBF}):
		return cssDecodeWith("utf-8", body[3:])
	case bytes.HasPrefix(body, []byte{0xFE, 0xFF}):
		return cssDecodeWith("utf-16be", body[2:])
	case bytes.HasPrefix(body, []byte{0xFF, 0xFE}):
		return cssDecodeWith("utf-16le", body[2:])
	}
	if _, params, ok := strings.Cut(contentType, ";"); ok {
		for _, p := range strings.Split(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(strings.TrimSpace(k), "charset") {
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				if newTextDecoder(cssCharsetName(v)) != nil {
					return cssDecodeWith(cssCharsetName(v), body)
				}
			}
		}
	}
	if bytes.HasPrefix(body, []byte(`@charset "`)) {
		rest := body[len(`@charset "`):]
		if i := bytes.Index(rest, []byte(`";`)); i >= 0 {
			name := cssCharsetName(string(rest[:i]))
			if name == "utf-16be" || name == "utf-16le" {
				name = "utf-8"
			}
			if newTextDecoder(name) != nil {
				return cssDecodeWith(name, body)
			}
		}
	}
	return cssDecodeWith("utf-8", body)
}

func cssCharsetName(label string) string {
	l := strings.ToLower(strings.TrimSpace(label))
	switch l {
	case "utf-8", "utf8", "unicode-1-1-utf-8":
		return "utf-8"
	case "utf-16", "utf-16le":
		return "utf-16le"
	case "utf-16be":
		return "utf-16be"
	}
	return l
}

func cssDecodeWith(name string, body []byte) string {
	d := newTextDecoder(name)
	if d == nil {
		d = newTextDecoder("utf-8")
	}
	s, _ := d.decode(body, true, false)
	return s
}

// ---------------------------------------------------------------------------
// @import

// cssLoadImports starts loading the @import rules of a sheet.
func (c *Context) cssLoadImports(s *cssSheet) {
	for _, r := range s.rules {
		if r.kind == cssRuleImport {
			c.cssLoadImport(s, r)
		}
	}
}

// cssImportFetch is the download of an @import rule's sheet.
type cssImportFetch struct {
	root  *cssSheet // of the element
	r     *cssRule
	child *cssSheet
	f     *cssFetch
}

// cssWhenImported calls fn, once the sheets that s imports have loaded, with
// whether all did: at once, or from a task.
func (c *Context) cssWhenImported(s *cssSheet, fn func(ok bool)) {
	if s == nil {
		fn(true)
		return
	}
	for _, imp := range c.css.imports {
		if imp.root == s {
			s.onImported = append(s.onImported, fn)
			return
		}
	}
	fn(!s.importFailed)
}

// cssLoadImport loads an @import rule's sheet (bounded depth).
func (c *Context) cssLoadImport(s *cssSheet, r *cssRule) {
	if r.importSheet != nil || s.constructed || c.cssSkipStylesheets() {
		return
	}
	depth := 0
	for p := s; p != nil && p.ownerRule != nil; p = p.ownerRule.sheet {
		depth++
	}
	if depth > 8 {
		return
	}
	base := s.baseURL()
	ref, err := url.Parse(strings.TrimSpace(r.href))
	if err != nil || base == nil {
		return
	}
	u := base.ResolveReference(ref)
	child := &cssSheet{c: c, ownerRule: r, hasHref: true, href: u.String(), base: u, media: r.media, quirks: s.quirks}
	if child.media == nil {
		child.media = &cssMediaList{}
	}
	r.importSheet = child
	// (it blocks what the sheet blocks that imports it)
	root := s
	for root.ownerRule != nil {
		root = root.ownerRule.sheet
	}
	st := c.cssState()
	by := cspSubject{directive: "style-src-elem", node: root.ownerNode}
	imp := &cssImportFetch{root: root, r: r, child: child}
	if c.cspAllows(by, c.upgraded(u), true) {
		imp.f = c.cssStartFetch(u, "", base, false, by)
	} else {
		imp.f = refusedSheet(u)
	}
	if n := root.ownerNode; n != nil {
		if ls := st.links[n]; ls != nil && ls.fetch != nil {
			imp.f.parser, imp.f.renders, imp.f.media = ls.fetch.parser, ls.fetch.renders, ls.fetch.media
		} else if ls == nil && c.parsing && (c.mainParser == nil || c.parserLinks.get(n)) {
			imp.f.parser = true // a <style>'s
			if docBody(c.doc) == nil {
				imp.f.renders = true
			} else {
				c.cssPauseParser()
			}
		}
	}
	st.inflight++
	st.imports = append(st.imports, imp)
	c.cssDelayLoad()
	go func() {
		<-imp.f.done
		c.post(func() {
			if c.disposed {
				c.cssUndelayLoad()
				return
			}
			c.cssImportFetched(imp)
			c.cssArrived(func() {
				defer c.cssUndelayLoad()
				if !c.disposed {
					fns := imp.root.onImported
					imp.root.onImported = nil
					for _, fn := range fns {
						c.cssWhenImported(imp.root, fn)
					}
				}
			})
		})
	}()
}

// cssImportFetched applies a finished @import download.
func (c *Context) cssImportFetched(imp *cssImportFetch) {
	f := imp.f
	if f.applied {
		return
	}
	f.applied = true
	st := c.cssState()
	if st.inflight > 0 {
		st.inflight--
	}
	if i := slices.Index(st.imports, imp); i >= 0 {
		st.imports = slices.Delete(st.imports, i, i+1)
	}
	if f.err {
		imp.root.importFailed = true
	}
	if imp.r.importSheet != imp.child || f.err {
		return
	}
	if f.final != nil {
		imp.child.base = f.final
	}
	c.cssSetText(imp.child, f.text)
	imp.child.loaded = true
	c.cssLoadImports(imp.child)
	c.cssSheetChanged(imp.child)
}
